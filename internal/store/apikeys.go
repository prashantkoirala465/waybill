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
	Name          string
	CreatedAt     time.Time
	RevokedAt     *time.Time
	LastUsedAt    *time.Time
}

// CreateAPIKey's RLS WITH CHECK requires applicationID to match whatever the
// enclosing transaction's write context allows — either a bypass
// transaction (the seed/bootstrap path, before any key exists to establish
// a tenant context) or a tenant-scoped transaction already matching
// applicationID (an authenticated caller minting another key for itself).
func CreateAPIKey(ctx context.Context, tx pgx.Tx, applicationID, keyID, hashedSecret, name string) (id string, createdAt time.Time, err error) {
	err = tx.QueryRow(ctx,
		`INSERT INTO api_keys (application_id, key_id, hashed_secret, name) VALUES ($1, $2, $3, $4) RETURNING id, created_at`,
		applicationID, keyID, hashedSecret, name,
	).Scan(&id, &createdAt)
	return id, createdAt, err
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

// ListAPIKeys never returns hashed_secret — nothing in the API surface
// should echo it back, even to its own owner.
func ListAPIKeys(ctx context.Context, tx pgx.Tx, applicationID string) ([]APIKeyRecord, error) {
	rows, err := tx.Query(ctx,
		`SELECT id, application_id, key_id, name, created_at, revoked_at, last_used_at
		 FROM api_keys WHERE application_id = $1 ORDER BY created_at DESC`,
		applicationID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var keys []APIKeyRecord
	for rows.Next() {
		var rec APIKeyRecord
		if err := rows.Scan(&rec.ID, &rec.ApplicationID, &rec.KeyID, &rec.Name, &rec.CreatedAt, &rec.RevokedAt, &rec.LastUsedAt); err != nil {
			return nil, err
		}
		keys = append(keys, rec)
	}
	return keys, rows.Err()
}

// RevokeAPIKey must run inside a tenant-scoped transaction — the
// WHERE application_id clause plus RLS is what stops a caller from revoking
// a key it doesn't own by guessing an ID.
func RevokeAPIKey(ctx context.Context, tx pgx.Tx, applicationID, keyID string) (APIKeyRecord, error) {
	var rec APIKeyRecord
	err := tx.QueryRow(ctx,
		`UPDATE api_keys SET revoked_at = now()
		 WHERE id = $1 AND application_id = $2
		 RETURNING id, application_id, key_id, name, created_at, revoked_at, last_used_at`,
		keyID, applicationID,
	).Scan(&rec.ID, &rec.ApplicationID, &rec.KeyID, &rec.Name, &rec.CreatedAt, &rec.RevokedAt, &rec.LastUsedAt)
	return rec, err
}
