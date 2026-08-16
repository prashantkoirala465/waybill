package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type APIKeyRecord struct {
	ID            string
	ApplicationID string
	KeyID         string
	HashedSecret  string
	RevokedAt     *time.Time
}

// CreateAPIKey must run inside a bypass transaction (see WithBypassTx): the
// row's application_id is only known to the caller, not yet to Postgres's
// RLS GUCs, so a tenant-scoped transaction's WITH CHECK policy would reject
// the insert.
func CreateAPIKey(ctx context.Context, tx pgx.Tx, applicationID, keyID, hashedSecret, name string) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO api_keys (application_id, key_id, hashed_secret, name) VALUES ($1, $2, $3, $4)`,
		applicationID, keyID, hashedSecret, name,
	)
	return err
}

// LookupAPIKeyByKeyID must run inside a bypass transaction: the caller
// doesn't know which tenant this key belongs to until after this lookup.
func LookupAPIKeyByKeyID(ctx context.Context, tx pgx.Tx, keyID string) (APIKeyRecord, error) {
	var rec APIKeyRecord
	err := tx.QueryRow(ctx,
		`SELECT id, application_id, key_id, hashed_secret, revoked_at FROM api_keys WHERE key_id = $1`,
		keyID,
	).Scan(&rec.ID, &rec.ApplicationID, &rec.KeyID, &rec.HashedSecret, &rec.RevokedAt)
	return rec, err
}
