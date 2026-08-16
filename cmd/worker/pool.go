package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/dispatch"
	"github.com/prashantkoirala465/waybill/internal/queue"
	"github.com/prashantkoirala465/waybill/internal/ratelimit"
	"github.com/prashantkoirala465/waybill/internal/store"
)

// deps bundles everything a dispatch cycle needs — grew past the point
// where threading each piece through every function signature stayed
// readable once per-endpoint rate limiting and the circuit breaker joined
// the plain HTTP client.
type deps struct {
	logger  *slog.Logger
	pool    *pgxpool.Pool
	client  *dispatch.Client
	limiter *ratelimit.TokenBucket
	breaker *dispatch.CircuitBreaker

	pollInterval     time.Duration
	endpointCapacity float64
	endpointPerSec   float64
	circuitThreshold int
	circuitCooldown  time.Duration
}

const circuitStateTTL = 24 * time.Hour

// runPool starts concurrency independent claim-dispatch-record loops. Each
// claims one delivery at a time rather than the pool sharing out a single
// batch — simpler, and it means concurrency in flight is exactly
// concurrency, never more, with no bookkeeping to reconcile leftover batch
// items against goroutines that are still busy.
func runPool(ctx context.Context, d deps, concurrency int) {
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			workerLoop(ctx, d, workerID)
		}(i)
	}
	wg.Wait()
}

func workerLoop(ctx context.Context, d deps, workerID int) {
	for {
		if ctx.Err() != nil {
			return
		}

		claimed, err := claimOne(ctx, d.pool)
		if err != nil {
			d.logger.Error("claim failed", "worker_id", workerID, "error", err)
			sleepOrDone(ctx, d.pollInterval)
			continue
		}
		if claimed == nil {
			sleepOrDone(ctx, d.pollInterval)
			continue
		}

		dispatchAndRecord(ctx, d, *claimed)
	}
}

func claimOne(ctx context.Context, pool *pgxpool.Pool) (*queue.ClaimedDelivery, error) {
	var claimed []queue.ClaimedDelivery
	err := store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		var err error
		claimed, err = queue.ClaimBatch(ctx, tx, 1)
		return err
	})
	if err != nil || len(claimed) == 0 {
		return nil, err
	}
	return &claimed[0], nil
}

// dispatchAndRecord checks the circuit breaker and the per-endpoint rate
// limiter before making an HTTP call at all. Either one blocking the
// request produces a synthetic Result{Err: ...} that flows through the
// exact same attempt-recording, backoff, and dead-letter path as a real
// dispatch failure — an endpoint whose circuit stays open (or that's
// permanently over its rate limit) eventually dead-letters its queued
// deliveries instead of retrying them against it forever. The circuit
// breaker itself is only ever told about a REAL dispatch outcome (see
// CircuitBreaker.Report) — reporting a skip as a failure would keep
// resetting its own cooldown.
func dispatchAndRecord(ctx context.Context, d deps, claimed queue.ClaimedDelivery) {
	now := time.Now()
	var result dispatch.Result
	var dispatched bool

	allowed, err := d.breaker.Allow(ctx, claimed.EndpointID, d.circuitCooldown)
	switch {
	case err != nil:
		result = dispatch.Result{Err: err}
	case !allowed:
		result = dispatch.Result{Err: errors.New("circuit breaker open for this endpoint")}
	default:
		rlAllowed, rlErr := d.limiter.Allow(ctx, "ratelimit:endpoint:"+claimed.EndpointID, d.endpointCapacity, d.endpointPerSec)
		switch {
		case rlErr != nil:
			result = dispatch.Result{Err: rlErr}
		case !rlAllowed:
			result = dispatch.Result{Err: errors.New("rate limit exceeded for this endpoint")}
		default:
			dispatched = true
			secrets := []string{claimed.EndpointSecret}
			if claimed.EndpointPreviousSecret != nil && claimed.EndpointPreviousSecretUntil != nil && now.Before(*claimed.EndpointPreviousSecretUntil) {
				secrets = append(secrets, *claimed.EndpointPreviousSecret)
			}
			result = d.client.Deliver(ctx, claimed.ID, claimed.EventID, claimed.EventType, claimed.Payload, claimed.EndpointURL, secrets, now)
		}
	}

	success := result.Success()

	if dispatched {
		if err := d.breaker.Report(ctx, claimed.EndpointID, success, d.circuitThreshold, circuitStateTTL); err != nil {
			d.logger.Error("circuit breaker report failed", "endpoint_id", claimed.EndpointID, "error", err)
		}
	}

	attemptNumber := claimed.AttemptCount + 1
	var statusCode *int
	var errMsg *string
	if result.Err != nil {
		msg := result.Err.Error()
		errMsg = &msg
	} else {
		statusCode = &result.StatusCode
	}

	var retry bool
	var backoff time.Duration
	var nextAttemptAt time.Time
	if !success {
		retry, backoff = dispatch.NextOutcome(attemptNumber)
		nextAttemptAt = time.Now().Add(backoff)
	}

	err = store.WithBypassTx(ctx, d.pool, func(tx pgx.Tx) error {
		if err := store.RecordDeliveryAttempt(ctx, tx, claimed.ApplicationID, claimed.ID, attemptNumber, statusCode, errMsg, int(result.Duration.Milliseconds())); err != nil {
			return err
		}
		switch {
		case success:
			return store.MarkDeliverySucceeded(ctx, tx, claimed.ID, attemptNumber)
		case retry:
			return store.MarkDeliveryRetrying(ctx, tx, claimed.ID, attemptNumber, nextAttemptAt)
		default:
			return store.MarkDeliveryDeadLettered(ctx, tx, claimed.ID, attemptNumber)
		}
	})
	if err != nil {
		d.logger.Error("record delivery outcome failed", "delivery_id", claimed.ID, "error", err)
		return
	}

	d.logger.Info("delivery attempt",
		"delivery_id", claimed.ID,
		"endpoint_id", claimed.EndpointID,
		"attempt_number", attemptNumber,
		"dispatched", dispatched,
		"success", success,
		"status_code", statusCode,
		"retry", retry,
		"backoff", backoff,
		"duration_ms", result.Duration.Milliseconds(),
	)
}

func sleepOrDone(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
