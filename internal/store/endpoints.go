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

// CreateEndpoint must run inside a tenant-scoped transaction (WithTenantTx):
// endpoints is RLS-protected.
//
// An empty eventTypes slice subscribes to every event type — matched in
// FanOutDeliveries by checking subscribed_event_types = '{}' first.
func CreateEndpoint(
	ctx context.Context, tx pgx.Tx, applicationID, url, secret, description string, eventTypes []string,
) (Endpoint, error) {
	var e Endpoint
	err := tx.QueryRow(ctx,
		`INSERT INTO endpoints (application_id, url, secret, description, subscribed_event_types)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, application_id, url, description, subscribed_event_types, is_enabled, created_at`,
		applicationID, url, secret, description, eventTypes,
	).Scan(&e.ID, &e.ApplicationID, &e.URL, &e.Description, &e.SubscribedEventTypes, &e.IsEnabled, &e.CreatedAt)
	return e, err
}
