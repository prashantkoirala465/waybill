// Command seed creates one application and one API key for local
// development, printing the full key exactly once — same as the production
// flow, since the secret is never stored in recoverable form.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/auth"
	"github.com/prashantkoirala465/waybill/internal/config"
	"github.com/prashantkoirala465/waybill/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(); err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	app, err := store.CreateApplication(ctx, pool, "seed-app")
	if err != nil {
		return err
	}

	var generated auth.GeneratedKey
	err = store.WithBypassTx(ctx, pool, func(tx pgx.Tx) error {
		var genErr error
		generated, genErr = auth.GenerateAPIKey()
		if genErr != nil {
			return genErr
		}
		hashed := auth.HashSecret(generated.SecretPart, cfg.APIKeyPepper)
		_, _, err := store.CreateAPIKey(ctx, tx, app.ID, generated.KeyID, hashed, "seed key")
		return err
	})
	if err != nil {
		return err
	}

	fmt.Printf("application_id: %s\n", app.ID)
	fmt.Printf("api_key (shown once): %s\n", generated.FullKey)
	return nil
}
