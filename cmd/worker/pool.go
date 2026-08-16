package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/prashantkoirala465/waybill/internal/dispatch"
	"github.com/prashantkoirala465/waybill/internal/metrics"
	"github.com/prashantkoirala465/waybill/internal/observability"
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

	// dispatchGrace bounds how long an in-flight dispatch is allowed to run
	// past a shutdown signal — see workerLoop's doc for why it deliberately
	// isn't tied to the shutdown context.
	dispatchGrace time.Duration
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

// workerLoop stops claiming new work as soon as ctx is cancelled (checked at
// the top of every iteration), but a delivery already claimed runs to
// completion on a detached context instead of being aborted mid-dispatch —
// a shutdown signal shouldn't turn a delivery that was about to succeed into
// a recorded failure. dispatchGrace bounds that detached context so a stuck
// dispatch still can't hang the process forever; runPool's WaitGroup is what
// makes the process actually wait for it before exiting.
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

		dispatchCtx, cancel := context.WithTimeout(context.Background(), d.dispatchGrace)
		dispatchAndRecord(dispatchCtx, d, *claimed)
		cancel()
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
	ctx, span := observability.Tracer.Start(ctx, "waybill.dispatch_delivery")
	defer span.End()
	span.SetAttributes(
		attribute.String("waybill.delivery_id", claimed.ID),
		attribute.String("waybill.endpoint_id", claimed.EndpointID),
		attribute.String("waybill.event_type", claimed.EventType),
	)

	now := time.Now()
	var result dispatch.Result
	var dispatched bool

	allowed, err := d.breaker.Allow(ctx, claimed.EndpointID, d.circuitCooldown)
	switch {
	case err != nil:
		result = dispatch.Result{Err: err}
	case !allowed:
		metrics.CircuitBreakerSkipsTotal.Inc()
		result = dispatch.Result{Err: errors.New("circuit breaker open for this endpoint")}
	default:
		rlAllowed, rlErr := d.limiter.Allow(ctx, "ratelimit:endpoint:"+claimed.EndpointID, d.endpointCapacity, d.endpointPerSec)
		switch {
		case rlErr != nil:
			result = dispatch.Result{Err: rlErr}
		case !rlAllowed:
			metrics.EndpointRateLimitSkipsTotal.Inc()
			result = dispatch.Result{Err: errors.New("rate limit exceeded for this endpoint")}
		default:
			dispatched = true
			secrets := []string{claimed.EndpointSecret}
			if claimed.EndpointPreviousSecret != nil && claimed.EndpointPreviousSecretUntil != nil && now.Before(*claimed.EndpointPreviousSecretUntil) {
				secrets = append(secrets, *claimed.EndpointPreviousSecret)
			}
			result = d.client.Deliver(ctx, claimed.ID, claimed.EventID, claimed.EventType, claimed.Payload, claimed.EndpointURL, secrets, now)
			metrics.DeliveryDispatchDuration.Observe(result.Duration.Seconds())
		}
	}

	success := result.Success()
	span.SetAttributes(attribute.Bool("waybill.dispatched", dispatched), attribute.Bool("waybill.success", success))
	if result.Err != nil {
		span.SetStatus(codes.Error, result.Err.Error())
	}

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

	switch {
	case success:
		metrics.DeliveryAttemptsTotal.WithLabelValues("success").Inc()
	case retry:
		metrics.DeliveryAttemptsTotal.WithLabelValues("failure").Inc()
	default:
		metrics.DeliveryAttemptsTotal.WithLabelValues("dead_lettered").Inc()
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

// runPendingGauge samples the pending-delivery count on an interval rather
// than on every claim — it's a dashboard signal, not something any code path
// needs synchronously, so paying a query per sample instead of per dispatch
// is the right trade.
func runPendingGauge(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var count int
			err := store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
				var err error
				count, err = store.CountPendingDeliveries(ctx, tx)
				return err
			})
			if err != nil {
				logger.Error("pending deliveries gauge sample failed", "error", err)
				continue
			}
			metrics.PendingDeliveriesGauge.Set(float64(count))
		}
	}
}
