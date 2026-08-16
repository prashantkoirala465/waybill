//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/prashantkoirala465/waybill/internal/api"
	"github.com/prashantkoirala465/waybill/internal/auth"
	"github.com/prashantkoirala465/waybill/internal/store"
)

// TestDeliveryOutcomes_RetryAndDeadLetter proves the DB semantics the worker
// depends on, directly at the store layer: retrying puts the row back to
// pending with a next_attempt_at in the future (so the SKIP LOCKED claim
// query won't pick it up again immediately), and dead-lettering leaves it in
// a terminal state that the claim query never matches at all (status !=
// 'pending').
func TestDeliveryOutcomes_RetryAndDeadLetter(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	suffix := time.Now().UnixNano()
	deliveryID := seedOnePendingDelivery(t, ctx, pool, suffix)

	before := time.Now()
	retryAt := before.Add(90 * time.Second)
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return store.MarkDeliveryRetrying(ctx, tx, deliveryID, 1, retryAt)
	})
	if err != nil {
		t.Fatalf("MarkDeliveryRetrying: %v", err)
	}

	got := fetchDelivery(t, ctx, pool, deliveryID)
	if got.Status != "pending" {
		t.Errorf("status after retry = %q, want pending", got.Status)
	}
	if got.AttemptCount != 1 {
		t.Errorf("attempt_count after retry = %d, want 1", got.AttemptCount)
	}
	if !got.NextAttemptAt.After(before) {
		t.Errorf("next_attempt_at = %v, want after %v (retry delay didn't take effect)", got.NextAttemptAt, before)
	}

	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return store.MarkDeliveryDeadLettered(ctx, tx, deliveryID, 8)
	})
	if err != nil {
		t.Fatalf("MarkDeliveryDeadLettered: %v", err)
	}

	got = fetchDelivery(t, ctx, pool, deliveryID)
	if got.Status != "dead_lettered" {
		t.Errorf("status after dead-letter = %q, want dead_lettered", got.Status)
	}
	if got.AttemptCount != 8 {
		t.Errorf("attempt_count after dead-letter = %d, want 8", got.AttemptCount)
	}
}

// TestReplayDelivery_CreatesFreshPendingRow drives the real HTTP replay
// endpoint: a dead-lettered delivery gets replayed into a brand new pending
// row targeting the same event and endpoint, while the original row (and its
// terminal status) is untouched.
func TestReplayDelivery_CreatesFreshPendingRow(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()

	redisOpts, err := redis.ParseURL(os.Getenv("REDIS_URL"))
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	rdb := redis.NewClient(redisOpts)
	defer func() { _ = rdb.Close() }()

	const pepper = "reliability-test-pepper-32-bytes"
	suffix := time.Now().UnixNano()

	app, err := store.CreateApplication(ctx, pool, fmt.Sprintf("replay-test-%d", suffix))
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	generated, err := auth.GenerateAPIKey()
	if err != nil {
		t.Fatalf("generate api key: %v", err)
	}
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return store.CreateAPIKey(ctx, tx, app.ID, generated.KeyID, auth.HashSecret(generated.SecretPart, pepper), "test key")
	})
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := api.NewRouter(pool, rdb, logger, pepper)
	srv := httptest.NewServer(router)
	defer srv.Close()

	authHeader := "Bearer " + generated.FullKey
	endpointID := mustCreateEndpoint(t, srv.URL, authHeader, `{"url":"https://example.com/hook","subscribed_event_types":["order.created"]}`)

	ingestResp := doJSON(t, http.MethodPost, srv.URL+"/v1/events", authHeader,
		fmt.Sprintf(`{"type":"order.created","payload":{"order_id":"o_1"},"idempotency_key":"replay-%d"}`, suffix))
	if ingestResp.status != http.StatusAccepted {
		t.Fatalf("ingest: status = %d, body = %s", ingestResp.status, ingestResp.body)
	}
	var ingested eventEnvelope
	mustUnmarshal(t, ingestResp.body, &ingested)

	var originalDeliveryID string
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM deliveries WHERE event_id = $1`, ingested.ID).Scan(&originalDeliveryID)
	})
	if err != nil {
		t.Fatalf("find original delivery: %v", err)
	}

	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return store.MarkDeliveryDeadLettered(ctx, tx, originalDeliveryID, 8)
	})
	if err != nil {
		t.Fatalf("dead-letter original: %v", err)
	}

	replayResp := doJSON(t, http.MethodPost, srv.URL+"/v1/deliveries/"+originalDeliveryID+"/replay", authHeader, "")
	if replayResp.status != http.StatusCreated {
		t.Fatalf("replay: status = %d, body = %s", replayResp.status, replayResp.body)
	}
	var replay struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	mustUnmarshal(t, replayResp.body, &replay)

	if replay.ID == originalDeliveryID {
		t.Fatal("replay returned the same delivery id as the original — expected a fresh row")
	}
	if replay.Status != "pending" {
		t.Fatalf("replay status = %q, want pending", replay.Status)
	}

	originalAfter := fetchDelivery(t, ctx, pool, originalDeliveryID)
	if originalAfter.Status != "dead_lettered" {
		t.Fatalf("original delivery status after replay = %q, want unchanged dead_lettered", originalAfter.Status)
	}

	replayed := fetchDelivery(t, ctx, pool, replay.ID)
	if replayed.EndpointID != endpointID {
		t.Fatalf("replayed delivery endpoint_id = %s, want %s", replayed.EndpointID, endpointID)
	}
	if replayed.EventID != ingested.ID {
		t.Fatalf("replayed delivery event_id = %s, want %s", replayed.EventID, ingested.ID)
	}

	// Replaying a delivery that isn't ours (or doesn't exist) must 404, not
	// leak whether the ID exists for another tenant.
	notFoundResp := doJSON(t, http.MethodPost, srv.URL+"/v1/deliveries/00000000-0000-0000-0000-000000000000/replay", authHeader, "")
	if notFoundResp.status != http.StatusNotFound {
		t.Fatalf("replay of unknown delivery: status = %d, want 404", notFoundResp.status)
	}
}

func seedOnePendingDelivery(t *testing.T, ctx context.Context, pool *pgxpool.Pool, suffix int64) (deliveryID string) {
	t.Helper()

	app, err := store.CreateApplication(ctx, pool, fmt.Sprintf("outcomes-test-%d", suffix))
	if err != nil {
		t.Fatalf("create application: %v", err)
	}

	err = store.WithTenantTx(ctx, pool, app.ID, func(tx pgx.Tx) error {
		secret, genErr := auth.GenerateEndpointSecret()
		if genErr != nil {
			return genErr
		}
		endpoint, epErr := store.CreateEndpoint(ctx, tx, app.ID, "https://example.com/hook", secret, "", []string{})
		if epErr != nil {
			return epErr
		}

		payload := json.RawMessage(`{}`)
		event, _, evErr := store.IngestEvent(ctx, tx, app.ID, "order.created", nil, payload)
		if evErr != nil {
			return evErr
		}

		return tx.QueryRow(ctx,
			`INSERT INTO deliveries (application_id, event_id, endpoint_id) VALUES ($1, $2, $3) RETURNING id`,
			app.ID, event.ID, endpoint.ID,
		).Scan(&deliveryID)
	})
	if err != nil {
		t.Fatalf("seed pending delivery: %v", err)
	}
	return deliveryID
}

func fetchDelivery(t *testing.T, ctx context.Context, pool *pgxpool.Pool, deliveryID string) store.Delivery {
	t.Helper()
	var d store.Delivery
	err := store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id, application_id, event_id, endpoint_id, status, attempt_count, next_attempt_at, last_attempt_at, created_at
			 FROM deliveries WHERE id = $1`,
			deliveryID,
		).Scan(&d.ID, &d.ApplicationID, &d.EventID, &d.EndpointID, &d.Status, &d.AttemptCount, &d.NextAttemptAt, &d.LastAttemptAt, &d.CreatedAt)
	})
	if err != nil {
		t.Fatalf("fetch delivery %s: %v", deliveryID, err)
	}
	return d
}
