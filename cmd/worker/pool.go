package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/dispatch"
	"github.com/prashantkoirala465/waybill/internal/queue"
	"github.com/prashantkoirala465/waybill/internal/store"
)

// runPool starts cfg.WorkerConcurrency independent claim-dispatch-record
// loops. Each claims one delivery at a time rather than the pool sharing
// out a single batch — simpler, and it means concurrency in flight is
// exactly WorkerConcurrency, never more, with no bookkeeping to reconcile
// leftover batch items against goroutines that are still busy.
func runPool(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, client *dispatch.Client, concurrency int, pollInterval time.Duration) {
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			workerLoop(ctx, logger, pool, client, pollInterval, workerID)
		}(i)
	}
	wg.Wait()
}

func workerLoop(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, client *dispatch.Client, pollInterval time.Duration, workerID int) {
	for {
		if ctx.Err() != nil {
			return
		}

		claimed, err := claimOne(ctx, pool)
		if err != nil {
			logger.Error("claim failed", "worker_id", workerID, "error", err)
			sleepOrDone(ctx, pollInterval)
			continue
		}
		if claimed == nil {
			sleepOrDone(ctx, pollInterval)
			continue
		}

		dispatchAndRecord(ctx, logger, pool, client, *claimed)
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

func dispatchAndRecord(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, client *dispatch.Client, d queue.ClaimedDelivery) {
	now := time.Now()
	secrets := []string{d.EndpointSecret}
	if d.EndpointPreviousSecret != nil && d.EndpointPreviousSecretUntil != nil && now.Before(*d.EndpointPreviousSecretUntil) {
		secrets = append(secrets, *d.EndpointPreviousSecret)
	}
	result := client.Deliver(ctx, d.ID, d.EventID, d.EventType, d.Payload, d.EndpointURL, secrets, now)

	attemptNumber := d.AttemptCount + 1
	var statusCode *int
	var errMsg *string
	if result.Err != nil {
		msg := result.Err.Error()
		errMsg = &msg
	} else {
		statusCode = &result.StatusCode
	}
	success := result.Success()

	var retry bool
	var backoff time.Duration
	var nextAttemptAt time.Time
	if !success {
		retry, backoff = dispatch.NextOutcome(attemptNumber)
		nextAttemptAt = time.Now().Add(backoff)
	}

	err := store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		if err := store.RecordDeliveryAttempt(ctx, tx, d.ApplicationID, d.ID, attemptNumber, statusCode, errMsg, int(result.Duration.Milliseconds())); err != nil {
			return err
		}
		switch {
		case success:
			return store.MarkDeliverySucceeded(ctx, tx, d.ID, attemptNumber)
		case retry:
			return store.MarkDeliveryRetrying(ctx, tx, d.ID, attemptNumber, nextAttemptAt)
		default:
			return store.MarkDeliveryDeadLettered(ctx, tx, d.ID, attemptNumber)
		}
	})
	if err != nil {
		logger.Error("record delivery outcome failed", "delivery_id", d.ID, "error", err)
		return
	}

	logger.Info("delivery attempt",
		"delivery_id", d.ID,
		"endpoint_id", d.EndpointID,
		"attempt_number", attemptNumber,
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
