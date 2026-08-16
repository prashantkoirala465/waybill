// Package queue implements the SKIP LOCKED claim that lets multiple worker
// processes pull from the deliveries table concurrently with no double-claim
// and no separate broker — see docs ADR-0001 for why Postgres is the queue.
package queue

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// ClaimedDelivery carries everything a worker needs to dispatch — the
// delivery row itself plus the event and endpoint data joined in, so no
// second round trip is needed before making the HTTP call.
//
// EndpointPreviousSecret/Expiry are non-nil only during an endpoint's
// rotation grace window (see store.RotateEndpointSecret) — the worker signs
// with both the current and previous secret while the grace window is still
// open.
type ClaimedDelivery struct {
	ID                          string
	ApplicationID               string
	EventID                     string
	EndpointID                  string
	AttemptCount                int
	EventType                   string
	Payload                     json.RawMessage
	EndpointURL                 string
	EndpointSecret              string
	EndpointPreviousSecret      *string
	EndpointPreviousSecretUntil *time.Time
}

const claimQuery = `
WITH claimed AS (
    UPDATE deliveries
    SET status = 'delivering', last_attempt_at = now()
    WHERE id IN (
        SELECT id FROM deliveries
        WHERE status = 'pending' AND next_attempt_at <= now()
        ORDER BY next_attempt_at
        LIMIT $1
        FOR UPDATE SKIP LOCKED
    )
    RETURNING id, application_id, event_id, endpoint_id, attempt_count
)
SELECT claimed.id, claimed.application_id, claimed.event_id, claimed.endpoint_id, claimed.attempt_count,
       events.event_type, events.payload,
       endpoints.url, endpoints.secret, endpoints.previous_secret, endpoints.previous_secret_expires_at
FROM claimed
JOIN events ON events.id = claimed.event_id
JOIN endpoints ON endpoints.id = claimed.endpoint_id
`

// ClaimBatch must run inside a bypass-RLS transaction (store.WithBypassTx):
// a worker processes deliveries across every tenant, not one at a time, so
// there's no single waybill.tenant_id GUC that would make sense to set here.
//
// Claim and commit happen in a short transaction separate from the dispatch
// HTTP call that follows — holding a transaction open across a network call
// with its own multi-second timeout would needlessly extend how long the
// claimed row's lock (and the connection pool slot) is held.
func ClaimBatch(ctx context.Context, tx pgx.Tx, batchSize int) ([]ClaimedDelivery, error) {
	rows, err := tx.Query(ctx, claimQuery, batchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ClaimedDelivery
	for rows.Next() {
		var d ClaimedDelivery
		if err := rows.Scan(
			&d.ID, &d.ApplicationID, &d.EventID, &d.EndpointID, &d.AttemptCount,
			&d.EventType, &d.Payload,
			&d.EndpointURL, &d.EndpointSecret, &d.EndpointPreviousSecret, &d.EndpointPreviousSecretUntil,
		); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
