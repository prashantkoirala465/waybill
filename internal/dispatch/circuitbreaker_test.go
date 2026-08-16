package dispatch

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func newTestCircuitBreaker(t *testing.T) (*CircuitBreaker, string) {
	t.Helper()
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		t.Skip("REDIS_URL not set — skipping circuit breaker test")
	}
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	rdb := redis.NewClient(opts)
	t.Cleanup(func() { _ = rdb.Close() })

	endpointID := fmt.Sprintf("cb-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = rdb.Del(context.Background(), circuitKey(endpointID)).Err() })

	return NewCircuitBreaker(rdb), endpointID
}

func TestCircuitBreaker_ClosedByDefault(t *testing.T) {
	cb, endpointID := newTestCircuitBreaker(t)
	allowed, err := cb.Allow(context.Background(), endpointID, time.Minute)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Error("expected a fresh endpoint with no recorded history to be allowed (closed)")
	}
}

func TestCircuitBreaker_OpensAtFailureThreshold(t *testing.T) {
	cb, endpointID := newTestCircuitBreaker(t)
	ctx := context.Background()
	const threshold = 3

	for i := 0; i < threshold-1; i++ {
		if err := cb.Report(ctx, endpointID, false, threshold, time.Hour); err != nil {
			t.Fatalf("report %d: %v", i, err)
		}
		allowed, err := cb.Allow(ctx, endpointID, time.Minute)
		if err != nil {
			t.Fatalf("allow after report %d: %v", i, err)
		}
		if !allowed {
			t.Fatalf("expected still-allowed after %d/%d failures", i+1, threshold)
		}
	}

	if err := cb.Report(ctx, endpointID, false, threshold, time.Hour); err != nil {
		t.Fatalf("final report: %v", err)
	}
	allowed, err := cb.Allow(ctx, endpointID, time.Minute)
	if err != nil {
		t.Fatalf("allow after threshold reached: %v", err)
	}
	if allowed {
		t.Fatal("expected the circuit to be open (not allowed) once the failure threshold is hit")
	}
}

func TestCircuitBreaker_HalfOpenAllowsExactlyOneProbe(t *testing.T) {
	cb, endpointID := newTestCircuitBreaker(t)
	ctx := context.Background()

	if err := cb.Report(ctx, endpointID, false, 1, time.Hour); err != nil {
		t.Fatalf("report: %v", err)
	}
	// Circuit is now open. A near-zero cooldown means it's immediately
	// eligible to transition to half_open on the next Allow check.
	cooldown := 10 * time.Millisecond
	time.Sleep(20 * time.Millisecond)

	first, err := cb.Allow(ctx, endpointID, cooldown)
	if err != nil {
		t.Fatalf("first allow: %v", err)
	}
	if !first {
		t.Fatal("expected the first Allow after cooldown to succeed (the probe)")
	}

	second, err := cb.Allow(ctx, endpointID, cooldown)
	if err != nil {
		t.Fatalf("second allow: %v", err)
	}
	if second {
		t.Fatal("expected a second concurrent Allow to be refused — only one probe should be in flight")
	}
}

func TestCircuitBreaker_SuccessfulProbeCloses(t *testing.T) {
	cb, endpointID := newTestCircuitBreaker(t)
	ctx := context.Background()

	if err := cb.Report(ctx, endpointID, false, 1, time.Hour); err != nil {
		t.Fatalf("report failure: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if allowed, err := cb.Allow(ctx, endpointID, 10*time.Millisecond); err != nil || !allowed {
		t.Fatalf("expected the probe to be allowed, allowed=%v err=%v", allowed, err)
	}

	if err := cb.Report(ctx, endpointID, true, 1, time.Hour); err != nil {
		t.Fatalf("report success: %v", err)
	}

	// Closed now — repeated Allow calls should all succeed, not just one.
	for i := 0; i < 3; i++ {
		allowed, err := cb.Allow(ctx, endpointID, time.Hour)
		if err != nil {
			t.Fatalf("allow %d: %v", i, err)
		}
		if !allowed {
			t.Fatalf("expected closed state to allow repeatedly, call %d was refused", i)
		}
	}
}

func TestCircuitBreaker_FailedProbeReopens(t *testing.T) {
	cb, endpointID := newTestCircuitBreaker(t)
	ctx := context.Background()

	if err := cb.Report(ctx, endpointID, false, 1, time.Hour); err != nil {
		t.Fatalf("report failure: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if allowed, err := cb.Allow(ctx, endpointID, 10*time.Millisecond); err != nil || !allowed {
		t.Fatalf("expected the probe to be allowed, allowed=%v err=%v", allowed, err)
	}

	if err := cb.Report(ctx, endpointID, false, 1, time.Hour); err != nil {
		t.Fatalf("report probe failure: %v", err)
	}

	allowed, err := cb.Allow(ctx, endpointID, time.Hour) // long cooldown: must not have just re-opened and immediately elapsed
	if err != nil {
		t.Fatalf("allow after failed probe: %v", err)
	}
	if allowed {
		t.Fatal("expected a failed probe to reopen the circuit, not close it")
	}
}

func TestCircuitBreaker_StaleHalfOpenProbeRecovers(t *testing.T) {
	cb, endpointID := newTestCircuitBreaker(t)
	ctx := context.Background()

	original := halfOpenProbeTimeout
	halfOpenProbeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { halfOpenProbeTimeout = original })

	if err := cb.Report(ctx, endpointID, false, 1, time.Hour); err != nil {
		t.Fatalf("report failure: %v", err)
	}
	time.Sleep(20 * time.Millisecond)

	// Enter half_open via the first probe, but never report its outcome —
	// simulates a worker crashing mid-dispatch.
	if allowed, err := cb.Allow(ctx, endpointID, 10*time.Millisecond); err != nil || !allowed {
		t.Fatalf("expected the first probe to be allowed, allowed=%v err=%v", allowed, err)
	}
	if allowed, err := cb.Allow(ctx, endpointID, 10*time.Millisecond); err != nil || allowed {
		t.Fatalf("expected a second probe to be refused immediately, allowed=%v err=%v", allowed, err)
	}

	time.Sleep(halfOpenProbeTimeout + 20*time.Millisecond)

	allowed, err := cb.Allow(ctx, endpointID, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("allow after stale half_open timeout: %v", err)
	}
	if !allowed {
		t.Fatal("expected a fresh probe to be allowed once the stale half_open probe timed out")
	}
}
