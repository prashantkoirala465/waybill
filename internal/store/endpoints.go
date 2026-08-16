package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type Endpoint struct {
	ID                   string
	ApplicationID        string
	URL                  string
	Description          string
	SubscribedEventTypes []string
	IsEnabled            bool
	CreatedAt            time.Time
}

const endpointColumns = "id, application_id, url, description, subscribed_event_types, is_enabled, created_at"

func scanEndpoint(row pgx.Row, e *Endpoint) error {
	return row.Scan(&e.ID, &e.ApplicationID, &e.URL, &e.Description, &e.SubscribedEventTypes, &e.IsEnabled, &e.CreatedAt)
}

// CreateEndpoint must run inside a tenant-scoped transaction (WithTenantTx):
// endpoints is RLS-protected.
//
// An empty eventTypes slice subscribes to every event type — matched in
// FanOutDeliveries by checking subscribed_event_types = '{}' first.
func CreateEndpoint(
	ctx context.Context, tx pgx.Tx, applicationID, url, secret, description string, eventTypes []string,
) (Endpoint, error) {
	var e Endpoint
	err := scanEndpoint(tx.QueryRow(ctx,
		`INSERT INTO endpoints (application_id, url, secret, description, subscribed_event_types)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING `+endpointColumns,
		applicationID, url, secret, description, eventTypes,
	), &e)
	return e, err
}

func ListEndpoints(ctx context.Context, tx pgx.Tx, applicationID string, limit int) ([]Endpoint, error) {
	rows, err := tx.Query(ctx,
		`SELECT `+endpointColumns+` FROM endpoints WHERE application_id = $1 ORDER BY created_at DESC LIMIT $2`,
		applicationID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	endpoints := make([]Endpoint, 0, limit)
	for rows.Next() {
		var e Endpoint
		if err := scanEndpoint(rows, &e); err != nil {
			return nil, err
		}
		endpoints = append(endpoints, e)
	}
	return endpoints, rows.Err()
}

func GetEndpoint(ctx context.Context, tx pgx.Tx, applicationID, endpointID string) (Endpoint, error) {
	var e Endpoint
	err := scanEndpoint(tx.QueryRow(ctx,
		`SELECT `+endpointColumns+` FROM endpoints WHERE id = $1 AND application_id = $2`,
		endpointID, applicationID,
	), &e)
	return e, err
}

// UpdateEndpointFields holds the mutable subset of an endpoint's fields —
// separate from Endpoint itself so a partial update can't accidentally
// overwrite is_enabled/disabled_at, which DisableEndpoint owns exclusively.
type UpdateEndpointFields struct {
	URL                  string
	Description          string
	SubscribedEventTypes []string
}

func UpdateEndpoint(ctx context.Context, tx pgx.Tx, applicationID, endpointID string, fields UpdateEndpointFields) (Endpoint, error) {
	var e Endpoint
	err := scanEndpoint(tx.QueryRow(ctx,
		`UPDATE endpoints SET url = $3, description = $4, subscribed_event_types = $5
		 WHERE id = $1 AND application_id = $2
		 RETURNING `+endpointColumns,
		endpointID, applicationID, fields.URL, fields.Description, fields.SubscribedEventTypes,
	), &e)
	return e, err
}

// DisableEndpoint soft-deletes: no DELETE grant exists for waybill_app on
// this table (see migrations/000001), and hard-deleting would orphan or
// cascade-delete real delivery/attempt history that's still meaningful
// after an endpoint stops receiving traffic.
func DisableEndpoint(ctx context.Context, tx pgx.Tx, applicationID, endpointID string) (Endpoint, error) {
	var e Endpoint
	err := scanEndpoint(tx.QueryRow(ctx,
		`UPDATE endpoints SET is_enabled = false, disabled_at = now()
		 WHERE id = $1 AND application_id = $2
		 RETURNING `+endpointColumns,
		endpointID, applicationID,
	), &e)
	return e, err
}

// RotateEndpointSecret moves the current signing secret to previous_secret
// (valid until previousSecretExpiresAt) and installs newSecret as current.
// Deliveries dispatched before the grace window ends are signed with both
// (see dispatch.Sign), so a receiver's verifier doesn't have to switch over
// the instant this call returns.
func RotateEndpointSecret(
	ctx context.Context, tx pgx.Tx, applicationID, endpointID, newSecret string, previousSecretExpiresAt time.Time,
) (Endpoint, error) {
	var e Endpoint
	err := scanEndpoint(tx.QueryRow(ctx,
		`UPDATE endpoints
		 SET previous_secret = secret, previous_secret_expires_at = $3, secret = $4
		 WHERE id = $1 AND application_id = $2
		 RETURNING `+endpointColumns,
		endpointID, applicationID, previousSecretExpiresAt, newSecret,
	), &e)
	return e, err
}
