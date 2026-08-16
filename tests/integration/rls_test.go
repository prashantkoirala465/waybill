//go:build integration

package integration

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/auth"
	"github.com/prashantkoirala465/waybill/internal/store"
)

// TestRLS_ApplicationIsolation proves Postgres' RLS policy actually filters
// rows by tenant, not just that the app-layer WHERE clauses happen to — the
// same standard the CONTRIBUTING.md testing philosophy holds every
// tenant-isolation claim to: query as a different tenant and confirm what
// comes back.
func TestRLS_ApplicationIsolation(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	suffix := time.Now().UnixNano()
	appA, err := store.CreateApplication(ctx, pool, fmt.Sprintf("rls-test-a-%d", suffix))
	if err != nil {
		t.Fatalf("create appA: %v", err)
	}
	appB, err := store.CreateApplication(ctx, pool, fmt.Sprintf("rls-test-b-%d", suffix))
	if err != nil {
		t.Fatalf("create appB: %v", err)
	}

	genA, err := auth.GenerateAPIKey()
	if err != nil {
		t.Fatalf("generate key A: %v", err)
	}
	genB, err := auth.GenerateAPIKey()
	if err != nil {
		t.Fatalf("generate key B: %v", err)
	}

	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		if _, _, err := store.CreateAPIKey(ctx, tx, appA.ID, genA.KeyID, "hash-a", "key-a"); err != nil {
			return err
		}
		_, _, err := store.CreateAPIKey(ctx, tx, appB.ID, genB.KeyID, "hash-b", "key-b")
		return err
	})
	if err != nil {
		t.Fatalf("seed api keys: %v", err)
	}

	var visibleKeyIDs []string
	err = store.WithTenantTx(ctx, pool, appA.ID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT key_id FROM api_keys WHERE application_id IN ($1, $2)`, appA.ID, appB.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var keyID string
			if err := rows.Scan(&keyID); err != nil {
				return err
			}
			visibleKeyIDs = append(visibleKeyIDs, keyID)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("tenant-scoped query: %v", err)
	}

	if len(visibleKeyIDs) != 1 || visibleKeyIDs[0] != genA.KeyID {
		t.Fatalf("expected only appA's key (%s) visible under appA's RLS context, got %v",
			genA.KeyID, visibleKeyIDs)
	}
}

// TestRLS_BlocksCrossTenantInsert proves the WITH CHECK half of the policy,
// not just the USING half: a tenant-scoped transaction can't even insert a
// row claiming to belong to a different application_id.
func TestRLS_BlocksCrossTenantInsert(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	suffix := time.Now().UnixNano()
	appA, err := store.CreateApplication(ctx, pool, fmt.Sprintf("rls-check-a-%d", suffix))
	if err != nil {
		t.Fatalf("create appA: %v", err)
	}
	appB, err := store.CreateApplication(ctx, pool, fmt.Sprintf("rls-check-b-%d", suffix))
	if err != nil {
		t.Fatalf("create appB: %v", err)
	}

	err = store.WithTenantTx(ctx, pool, appA.ID, func(tx pgx.Tx) error {
		_, _, err := store.CreateAPIKey(ctx, tx, appB.ID, "should-fail", "hash", "cross-tenant")
		return err
	})
	if err == nil {
		t.Fatal("expected RLS WITH CHECK to reject an insert for a different application_id")
	}
}
