//go:build integration

package integration

import (
	"bytes"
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

// TestIngestEvent_FanOutAndIdempotency drives the real HTTP handlers (auth,
// ingestion, fan-out, listing) end-to-end against a real Postgres and Redis
// instance — the same standard the RLS tests hold tenant isolation to:
// prove it by actually doing it, not by reading the SQL.
func TestIngestEvent_FanOutAndIdempotency(t *testing.T) {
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

	const pepper = "integration-test-pepper-32-bytes!"
	suffix := time.Now().UnixNano()

	app, err := store.CreateApplication(ctx, pool, fmt.Sprintf("events-test-%d", suffix))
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

	// Endpoint subscribed only to "order.created".
	orderEndpointID := mustCreateEndpoint(t, srv.URL, authHeader, `{"url":"https://example.com/hook-a","subscribed_event_types":["order.created"]}`)
	// Endpoint subscribed to everything (empty subscribed_event_types).
	wildcardEndpointID := mustCreateEndpoint(t, srv.URL, authHeader, `{"url":"https://example.com/hook-b","subscribed_event_types":[]}`)
	// Endpoint subscribed to a different event type entirely — should never match.
	_ = mustCreateEndpoint(t, srv.URL, authHeader, `{"url":"https://example.com/hook-c","subscribed_event_types":["payment.failed"]}`)

	idempotencyKey := fmt.Sprintf("idem-%d", suffix)
	ingestBody := fmt.Sprintf(`{"type":"order.created","payload":{"order_id":"o_1"},"idempotency_key":%q}`, idempotencyKey)

	firstResp := doJSON(t, http.MethodPost, srv.URL+"/v1/events", authHeader, ingestBody)
	if firstResp.status != http.StatusAccepted {
		t.Fatalf("first ingest: status = %d, body = %s", firstResp.status, firstResp.body)
	}
	var first eventEnvelope
	mustUnmarshal(t, firstResp.body, &first)
	if first.Duplicate {
		t.Fatal("first ingest should not be marked duplicate")
	}
	if first.DeliveriesCreated != 2 {
		t.Fatalf("deliveries_created = %d, want 2 (order-specific + wildcard endpoint)", first.DeliveriesCreated)
	}

	// Confirm the right endpoints — and only those — actually got a delivery
	// row. deliveries is RLS-protected, so this verification query has to run
	// under bypass (or a tenant-scoped tx) — a plain pool.Query would see zero
	// rows regardless of what's actually there.
	var gotEndpointIDs []string
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT endpoint_id FROM deliveries WHERE event_id = $1`, first.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			gotEndpointIDs = append(gotEndpointIDs, id)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("query deliveries: %v", err)
	}
	if len(gotEndpointIDs) != 2 {
		t.Fatalf("deliveries for event = %v, want exactly 2 rows", gotEndpointIDs)
	}
	wantSet := map[string]bool{orderEndpointID: true, wildcardEndpointID: true}
	for _, id := range gotEndpointIDs {
		if !wantSet[id] {
			t.Errorf("unexpected endpoint_id %s received a delivery", id)
		}
	}

	// Re-ingesting the same idempotency key must not create more deliveries.
	secondResp := doJSON(t, http.MethodPost, srv.URL+"/v1/events", authHeader, ingestBody)
	if secondResp.status != http.StatusOK {
		t.Fatalf("second ingest: status = %d, body = %s", secondResp.status, secondResp.body)
	}
	var second eventEnvelope
	mustUnmarshal(t, secondResp.body, &second)
	if !second.Duplicate {
		t.Fatal("second ingest with the same idempotency_key should be marked duplicate")
	}
	if second.ID != first.ID {
		t.Fatalf("duplicate ingest returned a different event id: %s vs %s", second.ID, first.ID)
	}

	var deliveryCount int
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM deliveries WHERE event_id = $1`, first.ID).Scan(&deliveryCount)
	})
	if err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	if deliveryCount != 2 {
		t.Fatalf("delivery count after duplicate ingest = %d, want unchanged 2", deliveryCount)
	}

	// GET /v1/events should list the ingested event.
	listResp := doJSON(t, http.MethodGet, srv.URL+"/v1/events", authHeader, "")
	if listResp.status != http.StatusOK {
		t.Fatalf("list events: status = %d, body = %s", listResp.status, listResp.body)
	}
	var listed struct {
		Events []eventEnvelope `json:"events"`
	}
	mustUnmarshal(t, listResp.body, &listed)
	found := false
	for _, e := range listed.Events {
		if e.ID == first.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("ingested event %s not present in GET /v1/events", first.ID)
	}
}

type eventEnvelope struct {
	ID                string `json:"id"`
	Duplicate         bool   `json:"duplicate"`
	DeliveriesCreated int    `json:"deliveries_created"`
}

type httpResult struct {
	status int
	body   []byte
}

func doJSON(t *testing.T, method, url, authHeader, body string) httpResult {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return httpResult{status: resp.StatusCode, body: respBody}
}

func mustUnmarshal(t *testing.T, body []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(body, v); err != nil {
		t.Fatalf("unmarshal %s: %v", body, err)
	}
}

func mustCreateEndpoint(t *testing.T, baseURL, authHeader, body string) string {
	t.Helper()
	resp := doJSON(t, http.MethodPost, baseURL+"/v1/endpoints", authHeader, body)
	if resp.status != http.StatusCreated {
		t.Fatalf("create endpoint: status = %d, body = %s", resp.status, resp.body)
	}
	var created struct {
		ID string `json:"id"`
	}
	mustUnmarshal(t, resp.body, &created)
	return created.ID
}
