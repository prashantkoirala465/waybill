package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// RecordDeliveryAttempt inserts an audit row for one dispatch attempt.
// statusCode is nil when the request never got a response at all (DNS
// failure, connection refused, timeout) — errMsg carries what happened
// instead.
func RecordDeliveryAttempt(
	ctx context.Context, tx pgx.Tx, applicationID, deliveryID string,
	attemptNumber int, statusCode *int, errMsg *string, durationMs int,
) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO delivery_attempts (application_id, delivery_id, attempt_number, status_code, error, duration_ms)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		applicationID, deliveryID, attemptNumber, statusCode, errMsg, durationMs,
	)
	return err
}

// MarkDeliverySucceeded and MarkDeliveryFailed both leave the delivery in a
// terminal state — Phase 3 proves the claim-dispatch-record pipeline works
// end to end with a single attempt. Backoff scheduling (failed -> pending
// again with a future next_attempt_at) and dead-lettering after a max
// attempt count land in Phase 4.

func MarkDeliverySucceeded(ctx context.Context, tx pgx.Tx, deliveryID string) error {
	_, err := tx.Exec(ctx,
		`UPDATE deliveries SET status = 'succeeded', attempt_count = attempt_count + 1 WHERE id = $1`,
		deliveryID,
	)
	return err
}

func MarkDeliveryFailed(ctx context.Context, tx pgx.Tx, deliveryID string) error {
	_, err := tx.Exec(ctx,
		`UPDATE deliveries SET status = 'failed', attempt_count = attempt_count + 1 WHERE id = $1`,
		deliveryID,
	)
	return err
}
