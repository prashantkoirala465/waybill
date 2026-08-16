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
