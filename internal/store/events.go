package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type Event struct {
	ID             string
	ApplicationID  string
	EventType      string
	IdempotencyKey *string
	Payload        json.RawMessage
	CreatedAt      time.Time
}

const eventColumns = "id, application_id, event_type, idempotency_key, payload, created_at"

func scanEvent(row pgx.Row, e *Event) error {
	return row.Scan(&e.ID, &e.ApplicationID, &e.EventType, &e.IdempotencyKey, &e.Payload, &e.CreatedAt)
}

// IngestEvent must run inside a tenant-scoped transaction (WithTenantTx).
//
// When idempotencyKey is non-nil and a prior event with the same
// (application_id, idempotency_key) already exists, the existing row is
// returned with duplicate=true and the caller must skip fan-out — it already
// happened the first time this idempotency key was seen.
func IngestEvent(
	ctx context.Context, tx pgx.Tx, applicationID, eventType string, idempotencyKey *string, payload json.RawMessage,
) (event Event, duplicate bool, err error) {
	if idempotencyKey == nil {
		err = scanEvent(tx.QueryRow(ctx,
			`INSERT INTO events (application_id, event_type, payload) VALUES ($1, $2, $3)
			 RETURNING `+eventColumns,
			applicationID, eventType, payload,
		), &event)
		return event, false, err
	}

	err = scanEvent(tx.QueryRow(ctx,
		`INSERT INTO events (application_id, event_type, idempotency_key, payload) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (application_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		 RETURNING `+eventColumns,
		applicationID, eventType, *idempotencyKey, payload,
	), &event)
	if errors.Is(err, pgx.ErrNoRows) {
		err = scanEvent(tx.QueryRow(ctx,
			`SELECT `+eventColumns+` FROM events WHERE application_id = $1 AND idempotency_key = $2`,
			applicationID, *idempotencyKey,
		), &event)
		return event, true, err
	}
	return event, false, err
}

// FanOutDeliveries creates one pending delivery per enabled endpoint
// subscribed to eventType (or subscribed to everything, via an empty
// subscribed_event_types array) and returns how many were created.
func FanOutDeliveries(ctx context.Context, tx pgx.Tx, applicationID, eventID, eventType string) (int, error) {
	tag, err := tx.Exec(ctx,
		`INSERT INTO deliveries (application_id, event_id, endpoint_id)
		 SELECT $1, $2, id FROM endpoints
		 WHERE application_id = $1 AND is_enabled = true
		   AND (subscribed_event_types = '{}' OR $3 = ANY(subscribed_event_types))`,
		applicationID, eventID, eventType,
	)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

func ListEvents(ctx context.Context, tx pgx.Tx, applicationID string, limit int) ([]Event, error) {
	rows, err := tx.Query(ctx,
		`SELECT `+eventColumns+` FROM events WHERE application_id = $1 ORDER BY created_at DESC LIMIT $2`,
		applicationID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]Event, 0, limit)
	for rows.Next() {
		var e Event
		if err := scanEvent(rows, &e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
