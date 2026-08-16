//go:build integration

package integration

import (
	"context"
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

func setupAppAndKey(t *testing.T, ctx context.Context, pool *pgxpool.Pool, pepper, namePrefix string) (applicationID, fullKey string) {
	t.Helper()
	suffix := time.Now().UnixNano()

	app, err := store.CreateApplication(ctx, pool, fmt.Sprintf("%s-%d", namePrefix, suffix))
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	generated, err := auth.GenerateAPIKey()
	if err != nil {
		t.Fatalf("generate api key: %v", err)
	}
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		_, _, err := store.CreateAPIKey(ctx, tx, app.ID, generated.KeyID, auth.HashSecret(generated.SecretPart, pepper), "test key")
		return err
	})
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}
	return app.ID, generated.FullKey
}

// TestCreateEndpoint_RejectsSSRFTarget proves the registration handler
// actually wires ssrf.ValidateURL in, end to end over real HTTP — a URL
// resolving to a blocked address is rejected with 400, not silently accepted
// and only caught later at dispatch time.
func TestCreateEndpoint_RejectsSSRFTarget(t *testing.T) {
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

	const pepper = "security-test-pepper-32-bytes!!!"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := newTestRouter(pool, rdb, logger, pepper, strictBlocklist(t)) // strict: registration must reject loopback
	srv := httptest.NewServer(router)
	defer srv.Close()

	_, fullKey := setupAppAndKey(t, ctx, pool, pepper, "ssrf-test")
	authHeader := "Bearer " + fullKey

	cases := []struct {
		name string
		body string
	}{
		{"loopback", `{"url":"http://127.0.0.1:9999/hook"}`},
		{"cloud-metadata", `{"url":"http://169.254.169.254/latest/meta-data/"}`},
		{"link-local", `{"url":"http://169.254.1.1/hook"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := doJSON(t, http.MethodPost, srv.URL+"/v1/endpoints", authHeader, tc.body)
			if resp.status != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s, want 400", resp.status, resp.body)
			}
		})
	}
}

// TestRotateEndpointSecret_GraceWindow proves the DB semantics: rotating
// moves the old secret to previous_secret with a future expiry and installs
// a new current secret — the piece dispatch.NextOutcome-style dual-signing
// depends on.
func TestRotateEndpointSecret_GraceWindow(t *testing.T) {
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

	const pepper = "rotation-test-pepper-32-bytes!!!"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := newTestRouter(pool, rdb, logger, pepper, loopbackAllowedBlocklist(t))
	srv := httptest.NewServer(router)
	defer srv.Close()

	_, fullKey := setupAppAndKey(t, ctx, pool, pepper, "rotation-test")
	authHeader := "Bearer " + fullKey

	created := doJSON(t, http.MethodPost, srv.URL+"/v1/endpoints", authHeader, `{"url":"http://127.0.0.1:9/hook"}`)
	if created.status != http.StatusCreated {
		t.Fatalf("create endpoint: status = %d, body = %s", created.status, created.body)
	}
	var createdEp struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, created.body, &createdEp)

	rotated := doJSON(t, http.MethodPost, srv.URL+"/v1/endpoints/"+createdEp.ID+"/rotate-secret", authHeader, "")
	if rotated.status != http.StatusOK {
		t.Fatalf("rotate: status = %d, body = %s", rotated.status, rotated.body)
	}
	var rotatedEp struct {
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, rotated.body, &rotatedEp)

	if rotatedEp.Secret == createdEp.Secret {
		t.Fatal("rotated secret should differ from the original")
	}

	var currentSecret, previousSecret string
	var previousExpiresAt time.Time
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT secret, previous_secret, previous_secret_expires_at FROM endpoints WHERE id = $1`,
			createdEp.ID,
		).Scan(&currentSecret, &previousSecret, &previousExpiresAt)
	})
	if err != nil {
		t.Fatalf("query endpoint: %v", err)
	}

	if currentSecret != rotatedEp.Secret {
		t.Errorf("stored current secret = %q, want the rotated secret %q", currentSecret, rotatedEp.Secret)
	}
	if previousSecret != createdEp.Secret {
		t.Errorf("stored previous_secret = %q, want the original secret %q", previousSecret, createdEp.Secret)
	}
	if !previousExpiresAt.After(time.Now()) {
		t.Errorf("previous_secret_expires_at = %v, want a time in the future", previousExpiresAt)
	}

	// Rotating an endpoint that isn't ours (or doesn't exist) must 404.
	notFound := doJSON(t, http.MethodPost, srv.URL+"/v1/endpoints/00000000-0000-0000-0000-000000000000/rotate-secret", authHeader, "")
	if notFound.status != http.StatusNotFound {
		t.Fatalf("rotate unknown endpoint: status = %d, want 404", notFound.status)
	}
}

// TestIngestRateLimit_BlocksExcessRequests proves the token bucket is really
// wired into POST /v1/events and really backed by Redis, not just that the
// Lua script itself is correct in isolation.
func TestIngestRateLimit_BlocksExcessRequests(t *testing.T) {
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

	const pepper = "ratelimit-test-pepper-32-bytes!!"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	// A tiny, deliberately tight bucket — capacity 2, near-zero refill — so
	// the third request in quick succession is guaranteed to be rejected.
	router := api.NewRouter(api.RouterConfig{
		DB:                  pool,
		Redis:               rdb,
		Logger:              logger,
		APIKeyPepper:        pepper,
		Blocklist:           strictBlocklist(t),
		IngestRateCapacity:  2,
		IngestRatePerSecond: 0.001,
	})
	srv := httptest.NewServer(router)
	defer srv.Close()

	_, fullKey := setupAppAndKey(t, ctx, pool, pepper, "ratelimit-test")
	authHeader := "Bearer " + fullKey

	body := `{"type":"order.created","payload":{}}`
	var lastStatus int
	for i := 0; i < 3; i++ {
		resp := doJSON(t, http.MethodPost, srv.URL+"/v1/events", authHeader, body)
		lastStatus = resp.status
		if i < 2 && resp.status != http.StatusAccepted {
			t.Fatalf("request %d: status = %d, want 202 (within capacity)", i, resp.status)
		}
	}
	if lastStatus != http.StatusTooManyRequests {
		t.Fatalf("third request: status = %d, want 429 (capacity exhausted)", lastStatus)
	}
}
