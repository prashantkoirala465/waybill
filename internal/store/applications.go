package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Application is the tenant root. It isn't itself RLS-protected — same
// reasoning as api_keys' application_id column: a caller only ever knows its
// own application_id (from a verified API key), so there's no cross-tenant
// row to filter out at this table.
type Application struct {
	ID        string
	Name      string
	IsActive  bool
	CreatedAt time.Time
}

func CreateApplication(ctx context.Context, pool *pgxpool.Pool, name string) (Application, error) {
	var app Application
	err := pool.QueryRow(ctx,
		`INSERT INTO applications (name) VALUES ($1) RETURNING id, name, is_active, created_at`,
		name,
	).Scan(&app.ID, &app.Name, &app.IsActive, &app.CreatedAt)
	return app, err
}
