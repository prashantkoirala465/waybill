// Package store is the Postgres repository layer. Every tenant-scoped table
// has RLS enabled (see migrations/000001_initial_identity_schema.up.sql); the
// two session GUCs it reads are set here, always inside the same transaction
// the caller's queries run in — Postgres's set_config(..., true) (the "true"
// means LOCAL) only lasts for the current transaction, so there's no risk of
// a stale GUC leaking onto a pooled connection's next, unrelated transaction.
package store

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WithTenantTx runs fn inside a transaction scoped to applicationID: every
// RLS-protected table query fn issues only sees rows belonging to that
// application. Committed on success, rolled back on any error (including a
// panic recovered further up the call stack, since the deferred rollback
// still runs — an uncommitted transaction is simply abandoned).
func WithTenantTx(ctx context.Context, pool *pgxpool.Pool, applicationID string, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT set_config('waybill.tenant_id', $1, true)", applicationID); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// WithBypassTx runs fn inside a transaction that ignores RLS entirely. Used
// narrowly: looking up an api_keys row by key_id before the tenant is known
// (that's the whole point of authenticating), and by future admin-scoped
// code paths that legitimately need cross-tenant visibility.
func WithBypassTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT set_config('waybill.bypass_rls', 'on', true)"); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
