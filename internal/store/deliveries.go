package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type Delivery struct {
	ID            string
	ApplicationID string
	EventID       string
	EndpointID    string
	Status        string
	AttemptCount  int
	NextAttemptAt time.Time
	LastAttemptAt *time.Time
	CreatedAt     time.Time
}

const deliveryColumns = "id, application_id, event_id, endpoint_id, status, attempt_count, next_attempt_at, last_attempt_at, created_at"

func scanDelivery(row pgx.Row, d *Delivery) error {
	return row.Scan(
		&d.ID, &d.ApplicationID, &d.EventID, &d.EndpointID, &d.Status,
		&d.AttemptCount, &d.NextAttemptAt, &d.LastAttemptAt, &d.CreatedAt,
	)
}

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

func MarkDeliverySucceeded(ctx context.Context, tx pgx.Tx, deliveryID string, attemptNumber int) error {
	_, err := tx.Exec(ctx,
		`UPDATE deliveries SET status = 'succeeded', attempt_count = $2 WHERE id = $1`,
		deliveryID, attemptNumber,
	)
	return err
}

// MarkDeliveryRetrying puts the delivery back to pending with a future
// next_attempt_at — the SKIP LOCKED claim query in internal/queue only picks
// up rows where next_attempt_at <= now(), so this is what actually enforces
// the backoff delay computed by dispatch.NextBackoff.
func MarkDeliveryRetrying(ctx context.Context, tx pgx.Tx, deliveryID string, attemptNumber int, nextAttemptAt time.Time) error {
	_, err := tx.Exec(ctx,
		`UPDATE deliveries SET status = 'pending', attempt_count = $2, next_attempt_at = $3 WHERE id = $1`,
		deliveryID, attemptNumber, nextAttemptAt,
	)
	return err
}

func MarkDeliveryDeadLettered(ctx context.Context, tx pgx.Tx, deliveryID string, attemptNumber int) error {
	_, err := tx.Exec(ctx,
		`UPDATE deliveries SET status = 'dead_lettered', attempt_count = $2 WHERE id = $1`,
		deliveryID, attemptNumber,
	)
	return err
}

// ReplayDelivery creates a fresh delivery row for the same (event, endpoint)
// pair a prior delivery targeted, rather than resetting the original row —
// the original's delivery_attempts history (and its own terminal status,
// e.g. dead_lettered) stays intact as a record of what actually happened.
// Must run inside a tenant-scoped transaction: the WHERE application_id
// clause plus RLS is what stops a caller from replaying a delivery it
// doesn't own by guessing an ID.
func ReplayDelivery(ctx context.Context, tx pgx.Tx, applicationID, originalDeliveryID string) (Delivery, error) {
	var eventID, endpointID string
	err := tx.QueryRow(ctx,
		`SELECT event_id, endpoint_id FROM deliveries WHERE id = $1 AND application_id = $2`,
		originalDeliveryID, applicationID,
	).Scan(&eventID, &endpointID)
	if err != nil {
		return Delivery{}, err
	}

	var d Delivery
	err = scanDelivery(tx.QueryRow(ctx,
		`INSERT INTO deliveries (application_id, event_id, endpoint_id, status, next_attempt_at)
		 VALUES ($1, $2, $3, 'pending', now())
		 RETURNING `+deliveryColumns,
		applicationID, eventID, endpointID,
	), &d)
	return d, err
}

// DeliveryFilter narrows ListDeliveries — zero value means no filter on
// that field.
type DeliveryFilter struct {
	Status     string
	EndpointID string
	Limit      int
}

func ListDeliveries(ctx context.Context, tx pgx.Tx, applicationID string, filter DeliveryFilter) ([]Delivery, error) {
	query := `SELECT ` + deliveryColumns + ` FROM deliveries WHERE application_id = $1`
	args := []any{applicationID}

	if filter.Status != "" {
		args = append(args, filter.Status)
		query += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if filter.EndpointID != "" {
		args = append(args, filter.EndpointID)
		query += fmt.Sprintf(" AND endpoint_id = $%d", len(args))
	}
	args = append(args, filter.Limit)
	query += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", len(args))

	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	deliveries := make([]Delivery, 0, filter.Limit)
	for rows.Next() {
		var d Delivery
		if err := scanDelivery(rows, &d); err != nil {
			return nil, err
		}
		deliveries = append(deliveries, d)
	}
	return deliveries, rows.Err()
}

func GetDelivery(ctx context.Context, tx pgx.Tx, applicationID, deliveryID string) (Delivery, error) {
	var d Delivery
	err := scanDelivery(tx.QueryRow(ctx,
		`SELECT `+deliveryColumns+` FROM deliveries WHERE id = $1 AND application_id = $2`,
		deliveryID, applicationID,
	), &d)
	return d, err
}

type DeliveryAttempt struct {
	ID            string
	DeliveryID    string
	AttemptNumber int
	StatusCode    *int
	Error         *string
	DurationMs    int
	AttemptedAt   time.Time
}

// ListDeliveryAttempts scopes by applicationID directly (delivery_attempts
// carries its own application_id column, not just a foreign key to
// deliveries) — same denormalize-for-RLS pattern as deliveries and events,
// and it's what the table's own tenant_isolation policy checks against.
func ListDeliveryAttempts(ctx context.Context, tx pgx.Tx, applicationID, deliveryID string) ([]DeliveryAttempt, error) {
	rows, err := tx.Query(ctx,
		`SELECT id, delivery_id, attempt_number, status_code, error, duration_ms, attempted_at
		 FROM delivery_attempts WHERE application_id = $1 AND delivery_id = $2 ORDER BY attempt_number`,
		applicationID, deliveryID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var attempts []DeliveryAttempt
	for rows.Next() {
		var a DeliveryAttempt
		if err := rows.Scan(&a.ID, &a.DeliveryID, &a.AttemptNumber, &a.StatusCode, &a.Error, &a.DurationMs, &a.AttemptedAt); err != nil {
			return nil, err
		}
		attempts = append(attempts, a)
	}
	return attempts, rows.Err()
}

// CountPendingDeliveries must run inside a bypass transaction — it's a
// cross-tenant aggregate for the worker's periodic gauge sample, not a
// customer-facing query.
func CountPendingDeliveries(ctx context.Context, tx pgx.Tx) (int, error) {
	var count int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM deliveries WHERE status = 'pending'`).Scan(&count)
	return count, err
}
