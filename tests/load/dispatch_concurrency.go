package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/store"
)

func decodeJSON(r io.Reader, v any) error {
	return json.NewDecoder(r).Decode(v)
}

// runDispatchConcurrencyScenario ingests a batch of events targeting one
// endpoint and, once a real worker pool (started separately — see the
// README) has drained them, verifies directly against Postgres that the
// SKIP LOCKED claim never let two workers process the same attempt. That's
// the actual property under test: concurrent workers pulling from the same
// deliveries table with no double-claim and no separate broker (ADR-0001).
func runDispatchConcurrencyScenario(ctx context.Context) error {
	baseURL := getenv("LOAD_BASE_URL", "http://localhost:8080")
	apiKey := os.Getenv("LOAD_API_KEY")
	databaseURL := os.Getenv("LOAD_DATABASE_URL")
	if apiKey == "" || databaseURL == "" {
		return fmt.Errorf("LOAD_API_KEY and LOAD_DATABASE_URL are both required")
	}
	receiverAddr := getenv("LOAD_RECEIVER_ADDR", ":9999")
	receiverURL := getenv("LOAD_RECEIVER_URL", "http://localhost"+receiverAddr+"/hook")
	const eventCount = 300

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()

	var receivedCount int64
	srv := &http.Server{
		Addr: receiverAddr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedCount++
			w.WriteHeader(http.StatusOK)
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.ListenAndServe() }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	time.Sleep(200 * time.Millisecond) // let the listener actually bind before registering the endpoint

	fmt.Printf("dispatch-concurrency: registering endpoint at %s\n", receiverURL)
	client := &http.Client{Timeout: 10 * time.Second}
	endpointID, err := registerEndpoint(ctx, client, baseURL, apiKey, receiverURL)
	if err != nil {
		return fmt.Errorf("register endpoint: %w", err)
	}

	fmt.Printf("ingesting %d events...\n", eventCount)
	start := time.Now()
	runID := start.UnixNano() // unique per run: a re-run must not collide idempotency keys with a prior (possibly aborted) run's events
	for i := 0; i < eventCount; i++ {
		body := []byte(fmt.Sprintf(`{"type":"load.dispatch","payload":{},"idempotency_key":"dispatch-load-%d-%d"}`, runID, i))

		// This scenario is about proving SKIP LOCKED correctness under
		// concurrent dispatch, not the ingestion rate limiter (that's
		// scenario A) — so a real client's expected behavior, backing off
		// and retrying on 429, is what keeps this scenario from being
		// artificially capped by the same per-tenant bucket it isn't
		// trying to measure.
		for {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/events", bytes.NewReader(body))
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+apiKey)
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("ingest event %d: %w", i, err)
			}
			status := resp.StatusCode
			_ = resp.Body.Close()

			if status == http.StatusAccepted {
				break
			}
			if status == http.StatusTooManyRequests {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return fmt.Errorf("ingest event %d: status %d", i, status)
		}
	}
	fmt.Printf("ingested %d events in %v — now waiting for a running worker pool to drain them\n", eventCount, time.Since(start))

	// 300 deliveries to a single endpoint, throttled by the per-endpoint
	// dispatch rate limiter (20 burst + 5/sec refill by default — see
	// ENDPOINT_RATE_LIMIT_CAPACITY/PER_SECOND) takes at least (300-20)/5 ≈ 56s
	// to fully drain even with the receiver responding instantly. That's the
	// rate limiter working as designed, not the worker being slow — the wait
	// window has to be generous enough to see the actual drain, not just the
	// early burst.
	pending, err := waitForDrain(ctx, pool, endpointID, 90*time.Second)
	if err != nil {
		return err
	}
	if pending > 0 {
		fmt.Printf("WARNING: %d deliveries still not terminal after the wait window — worker pool may not be running, or is slower than the window\n", pending)
	}

	return reportInvariants(ctx, pool, endpointID, eventCount, receivedCount)
}

func registerEndpoint(ctx context.Context, client *http.Client, baseURL, apiKey, url string) (string, error) {
	body := []byte(fmt.Sprintf(`{"url":%q,"subscribed_event_types":["load.dispatch"]}`, url))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/endpoints", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(resp.Body, &created); err != nil {
		return "", err
	}
	return created.ID, nil
}

// waitForDrain polls until every delivery for endpointID is out of
// pending/delivering, or the timeout elapses. Returns however many are
// still non-terminal when it gives up.
func waitForDrain(ctx context.Context, pool *pgxpool.Pool, endpointID string, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		var pending int
		err := store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx,
				`SELECT count(*) FROM deliveries WHERE endpoint_id = $1 AND status IN ('pending', 'delivering')`,
				endpointID,
			).Scan(&pending)
		})
		if err != nil {
			return 0, fmt.Errorf("poll drain state: %w", err)
		}
		if pending == 0 || time.Now().After(deadline) {
			return pending, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func reportInvariants(ctx context.Context, pool *pgxpool.Pool, endpointID string, expected int, receivedCount int64) error {
	var succeeded, failed, deadLettered int
	var duplicateAttempts int
	var mismatchedAttemptCounts int

	err := store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM deliveries WHERE endpoint_id = $1 AND status = 'succeeded'`, endpointID,
		).Scan(&succeeded); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM deliveries WHERE endpoint_id = $1 AND status = 'failed'`, endpointID,
		).Scan(&failed); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM deliveries WHERE endpoint_id = $1 AND status = 'dead_lettered'`, endpointID,
		).Scan(&deadLettered); err != nil {
			return err
		}

		// Two attempt rows for the same delivery claiming the same
		// attempt_number is exactly what SKIP LOCKED exists to prevent — two
		// workers both claiming and dispatching the same delivery at once.
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM (
			   SELECT delivery_id, attempt_number, count(*) c
			   FROM delivery_attempts
			   WHERE delivery_id IN (SELECT id FROM deliveries WHERE endpoint_id = $1)
			   GROUP BY delivery_id, attempt_number
			   HAVING count(*) > 1
			 ) dup`, endpointID,
		).Scan(&duplicateAttempts); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM (
			   SELECT d.id, d.attempt_count, count(a.id) actual
			   FROM deliveries d
			   LEFT JOIN delivery_attempts a ON a.delivery_id = d.id
			   WHERE d.endpoint_id = $1
			   GROUP BY d.id, d.attempt_count
			   HAVING d.attempt_count != count(a.id)
			 ) mismatch`, endpointID,
		).Scan(&mismatchedAttemptCounts); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("query invariants: %w", err)
	}

	fmt.Println()
	fmt.Printf("expected deliveries:          %d\n", expected)
	fmt.Printf("succeeded:                    %d\n", succeeded)
	fmt.Printf("failed (not yet dead-letter): %d\n", failed)
	fmt.Printf("dead-lettered:                %d\n", deadLettered)
	fmt.Printf("receiver actually got:        %d requests\n", receivedCount)
	fmt.Printf("duplicate (delivery,attempt) rows: %d  (must be 0 — SKIP LOCKED correctness)\n", duplicateAttempts)
	fmt.Printf("attempt_count/attempts mismatches: %d  (must be 0 — bookkeeping correctness)\n", mismatchedAttemptCounts)

	if duplicateAttempts > 0 || mismatchedAttemptCounts > 0 {
		return fmt.Errorf("invariant violation detected — see counts above")
	}
	if succeeded != expected {
		fmt.Printf("NOTE: %d/%d deliveries did not end up succeeded — check the worker log for real failures vs. the wait window being too short\n", expected-succeeded, expected)
	}
	fmt.Println("no double-claim, no bookkeeping mismatch — SKIP LOCKED held under concurrent load")
	return nil
}
