//go:build integration

package integration

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// TestEndpointCRUD drives every endpoint-management route end to end: a
// created endpoint is visible via get/list, an update actually persists
// (including re-validating the new URL through SSRF checks), and disabling
// soft-deletes — the row stays gettable, just marked disabled — matching
// store.DisableEndpoint's reasoning for not hard-deleting.
func TestEndpointCRUD(t *testing.T) {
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

	const pepper = "admin-test-pepper-32-bytes-long!"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := newTestRouter(pool, rdb, logger, pepper, strictBlocklist(t))
	srv := httptest.NewServer(router)
	defer srv.Close()

	_, fullKey := setupAppAndKey(t, ctx, pool, pepper, "endpoint-crud-test")
	authHeader := "Bearer " + fullKey

	created := doJSON(t, http.MethodPost, srv.URL+"/v1/endpoints", authHeader,
		`{"url":"https://example.com/hook-a","description":"first","subscribed_event_types":["order.created"]}`)
	if created.status != http.StatusCreated {
		t.Fatalf("create: status = %d, body = %s", created.status, created.body)
	}
	var createdEp struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	mustUnmarshal(t, created.body, &createdEp)
	if createdEp.Secret == "" {
		t.Fatal("expected create response to include a secret")
	}

	got := doJSON(t, http.MethodGet, srv.URL+"/v1/endpoints/"+createdEp.ID, authHeader, "")
	if got.status != http.StatusOK {
		t.Fatalf("get: status = %d, body = %s", got.status, got.body)
	}
	var gotEp struct {
		URL     string `json:"url"`
		Secret  string `json:"secret"`
		Enabled bool   `json:"is_enabled"`
	}
	mustUnmarshal(t, got.body, &gotEp)
	if gotEp.Secret != "" {
		t.Fatal("GET /v1/endpoints/{id} must never include the secret")
	}
	if !gotEp.Enabled {
		t.Fatal("expected a freshly created endpoint to be enabled")
	}

	list := doJSON(t, http.MethodGet, srv.URL+"/v1/endpoints", authHeader, "")
	if list.status != http.StatusOK {
		t.Fatalf("list: status = %d, body = %s", list.status, list.body)
	}
	var listResp struct {
		Endpoints []struct {
			ID string `json:"id"`
		} `json:"endpoints"`
	}
	mustUnmarshal(t, list.body, &listResp)
	found := false
	for _, e := range listResp.Endpoints {
		if e.ID == createdEp.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("created endpoint missing from list")
	}

	updated := doJSON(t, http.MethodPut, srv.URL+"/v1/endpoints/"+createdEp.ID, authHeader,
		`{"url":"https://example.com/hook-b","description":"updated","subscribed_event_types":["payment.failed"]}`)
	if updated.status != http.StatusOK {
		t.Fatalf("update: status = %d, body = %s", updated.status, updated.body)
	}
	var updatedEp struct {
		URL                  string   `json:"url"`
		Description          string   `json:"description"`
		SubscribedEventTypes []string `json:"subscribed_event_types"`
	}
	mustUnmarshal(t, updated.body, &updatedEp)
	if updatedEp.URL != "https://example.com/hook-b" || updatedEp.Description != "updated" {
		t.Fatalf("update did not persist: %+v", updatedEp)
	}

	// Update must re-validate the URL through SSRF checks, same as create.
	badUpdate := doJSON(t, http.MethodPut, srv.URL+"/v1/endpoints/"+createdEp.ID, authHeader,
		`{"url":"http://169.254.169.254/","subscribed_event_types":[]}`)
	if badUpdate.status != http.StatusBadRequest {
		t.Fatalf("update to a blocked URL: status = %d, want 400", badUpdate.status)
	}

	disabled := doJSON(t, http.MethodDelete, srv.URL+"/v1/endpoints/"+createdEp.ID, authHeader, "")
	if disabled.status != http.StatusOK {
		t.Fatalf("disable: status = %d, body = %s", disabled.status, disabled.body)
	}
	var disabledEp struct {
		Enabled bool `json:"is_enabled"`
	}
	mustUnmarshal(t, disabled.body, &disabledEp)
	if disabledEp.Enabled {
		t.Fatal("expected is_enabled=false after disable")
	}

	// Soft-deleted: the row must still be gettable, just disabled.
	afterDisable := doJSON(t, http.MethodGet, srv.URL+"/v1/endpoints/"+createdEp.ID, authHeader, "")
	if afterDisable.status != http.StatusOK {
		t.Fatalf("get after disable: status = %d, want 200 (soft delete, not gone)", afterDisable.status)
	}

	notFound := doJSON(t, http.MethodGet, srv.URL+"/v1/endpoints/00000000-0000-0000-0000-000000000000", authHeader, "")
	if notFound.status != http.StatusNotFound {
		t.Fatalf("get unknown endpoint: status = %d, want 404", notFound.status)
	}
}

// TestAPIKeyLifecycle proves a minted key actually authenticates real
// requests and a revoked one actually stops working — not just that the DB
// row's revoked_at column gets set.
func TestAPIKeyLifecycle(t *testing.T) {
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

	const pepper = "apikey-lifecycle-pepper-32-bytes"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := newTestRouter(pool, rdb, logger, pepper, strictBlocklist(t))
	srv := httptest.NewServer(router)
	defer srv.Close()

	_, fullKey := setupAppAndKey(t, ctx, pool, pepper, "apikey-lifecycle-test")
	authHeader := "Bearer " + fullKey

	created := doJSON(t, http.MethodPost, srv.URL+"/v1/api-keys", authHeader, `{"name":"second key"}`)
	if created.status != http.StatusCreated {
		t.Fatalf("create api key: status = %d, body = %s", created.status, created.body)
	}
	var createdKey struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	mustUnmarshal(t, created.body, &createdKey)
	if createdKey.Key == "" {
		t.Fatal("expected create response to include the full key")
	}
	newAuthHeader := "Bearer " + createdKey.Key

	pingResp := doJSON(t, http.MethodGet, srv.URL+"/v1/ping", newAuthHeader, "")
	if pingResp.status != http.StatusOK {
		t.Fatalf("ping with new key: status = %d, want 200", pingResp.status)
	}

	list := doJSON(t, http.MethodGet, srv.URL+"/v1/api-keys", authHeader, "")
	if list.status != http.StatusOK {
		t.Fatalf("list api keys: status = %d, body = %s", list.status, list.body)
	}
	if bytes.Contains(list.body, []byte(createdKey.Key)) {
		t.Fatal("list response must never include the raw key value")
	}

	revoked := doJSON(t, http.MethodDelete, srv.URL+"/v1/api-keys/"+createdKey.ID, authHeader, "")
	if revoked.status != http.StatusOK {
		t.Fatalf("revoke: status = %d, body = %s", revoked.status, revoked.body)
	}

	pingAfterRevoke := doJSON(t, http.MethodGet, srv.URL+"/v1/ping", newAuthHeader, "")
	if pingAfterRevoke.status != http.StatusUnauthorized {
		t.Fatalf("ping with revoked key: status = %d, want 401", pingAfterRevoke.status)
	}

	// The original (still-valid) key must be unaffected.
	pingOriginal := doJSON(t, http.MethodGet, srv.URL+"/v1/ping", authHeader, "")
	if pingOriginal.status != http.StatusOK {
		t.Fatalf("ping with original key after revoking the other one: status = %d, want 200", pingOriginal.status)
	}
}

// TestDeliveryQueries drives GET /v1/deliveries and GET /v1/deliveries/{id}
// against a real ingested event's fan-out.
func TestDeliveryQueries(t *testing.T) {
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

	const pepper = "delivery-query-test-pepper-32-by"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := newTestRouter(pool, rdb, logger, pepper, strictBlocklist(t))
	srv := httptest.NewServer(router)
	defer srv.Close()

	_, fullKey := setupAppAndKey(t, ctx, pool, pepper, "delivery-query-test")
	authHeader := "Bearer " + fullKey

	endpointID := mustCreateEndpoint(t, srv.URL, authHeader, `{"url":"https://example.com/hook","subscribed_event_types":["order.created"]}`)

	ingested := doJSON(t, http.MethodPost, srv.URL+"/v1/events", authHeader,
		`{"type":"order.created","payload":{},"idempotency_key":"delivery-query-demo"}`)
	if ingested.status != http.StatusAccepted {
		t.Fatalf("ingest: status = %d, body = %s", ingested.status, ingested.body)
	}

	listPending := doJSON(t, http.MethodGet, srv.URL+"/v1/deliveries?status=pending", authHeader, "")
	if listPending.status != http.StatusOK {
		t.Fatalf("list deliveries: status = %d, body = %s", listPending.status, listPending.body)
	}
	var listResp struct {
		Deliveries []struct {
			ID         string `json:"id"`
			Status     string `json:"status"`
			EndpointID string `json:"endpoint_id"`
		} `json:"deliveries"`
	}
	mustUnmarshal(t, listPending.body, &listResp)
	if len(listResp.Deliveries) == 0 {
		t.Fatal("expected at least one pending delivery")
	}
	var deliveryID string
	for _, d := range listResp.Deliveries {
		if d.EndpointID == endpointID {
			deliveryID = d.ID
		}
	}
	if deliveryID == "" {
		t.Fatal("did not find the delivery for the endpoint just created")
	}

	invalidStatus := doJSON(t, http.MethodGet, srv.URL+"/v1/deliveries?status=not-a-real-status", authHeader, "")
	if invalidStatus.status != http.StatusBadRequest {
		t.Fatalf("list with invalid status filter: status = %d, want 400", invalidStatus.status)
	}

	detail := doJSON(t, http.MethodGet, srv.URL+"/v1/deliveries/"+deliveryID, authHeader, "")
	if detail.status != http.StatusOK {
		t.Fatalf("get delivery: status = %d, body = %s", detail.status, detail.body)
	}
	var detailResp struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Attempts []any  `json:"attempts"`
	}
	mustUnmarshal(t, detail.body, &detailResp)
	if detailResp.Status != "pending" {
		t.Fatalf("delivery status = %q, want pending (no worker ran in this test)", detailResp.Status)
	}
	if len(detailResp.Attempts) != 0 {
		t.Fatalf("expected zero attempts before any worker dispatch, got %d", len(detailResp.Attempts))
	}

	notFound := doJSON(t, http.MethodGet, srv.URL+"/v1/deliveries/00000000-0000-0000-0000-000000000000", authHeader, "")
	if notFound.status != http.StatusNotFound {
		t.Fatalf("get unknown delivery: status = %d, want 404", notFound.status)
	}
}
