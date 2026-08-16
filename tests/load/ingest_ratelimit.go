package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// runIngestRateLimitScenario hammers POST /v1/events with far more
// concurrent throughput than the per-tenant token bucket allows and reports
// how many requests actually got through. The point isn't a pass/fail
// assertion (exact timing varies run to run) — it's proving the bucket
// holds a tight, predictable cap under real concurrent load instead of
// leaking extra admissions the way a naive get-then-set rate limiter would
// under a race. See internal/ratelimit's package doc for why the token
// bucket is a single atomic Lua script for exactly this reason.
func runIngestRateLimitScenario(ctx context.Context) error {
	baseURL := getenv("LOAD_BASE_URL", "http://localhost:8080")
	apiKey := os.Getenv("LOAD_API_KEY")
	if apiKey == "" {
		return fmt.Errorf("LOAD_API_KEY is required")
	}
	duration := 5 * time.Second
	concurrency := 30

	fmt.Printf("ingest-ratelimit: %d concurrent workers hammering POST /v1/events for %v\n", concurrency, duration)

	ctx, cancel := context.WithTimeout(ctx, duration+2*time.Second)
	defer cancel()

	deadline := time.Now().Add(duration)
	var total, accepted, rejected, otherStatus int64
	var seq int64

	client := &http.Client{Timeout: 5 * time.Second}
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				n := atomic.AddInt64(&seq, 1)
				body := []byte(fmt.Sprintf(`{"type":"load.test","payload":{},"idempotency_key":"load-%d"}`, n))
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/events", bytes.NewReader(body))
				if err != nil {
					continue
				}
				req.Header.Set("Authorization", "Bearer "+apiKey)
				req.Header.Set("Content-Type", "application/json")

				resp, err := client.Do(req)
				atomic.AddInt64(&total, 1)
				if err != nil {
					atomic.AddInt64(&otherStatus, 1)
					continue
				}
				switch resp.StatusCode {
				case http.StatusAccepted:
					atomic.AddInt64(&accepted, 1)
				case http.StatusTooManyRequests:
					atomic.AddInt64(&rejected, 1)
				default:
					atomic.AddInt64(&otherStatus, 1)
				}
				_ = resp.Body.Close()
			}
		}()
	}
	wg.Wait()

	fmt.Printf("total requests:    %d\n", total)
	fmt.Printf("202 accepted:      %d\n", accepted)
	fmt.Printf("429 rate-limited:  %d\n", rejected)
	fmt.Printf("other:             %d\n", otherStatus)
	fmt.Printf("throughput:        %.0f req/sec attempted\n", float64(total)/duration.Seconds())
	fmt.Println("accepted count should sit close to capacity + (duration * refill_rate) — see INGEST_RATE_LIMIT_CAPACITY/PER_SECOND in .env")
	return nil
}
