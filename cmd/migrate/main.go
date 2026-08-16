// Command migrate applies or rolls back the schema in migrations/, embedded
// into this binary at build time (see migrations/embed.go). Runs against
// MIGRATION_DATABASE_URL — the owner role, not the app's least-privilege
// runtime role — since it needs CREATE ROLE/GRANT privileges.
package main

import (
	"database/sql"
	"errors"
	"log/slog"
	"os"

	"github.com/golang-migrate/migrate/v4"
	pgxmigrate "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/prashantkoirala465/waybill/internal/config"
	"github.com/prashantkoirala465/waybill/migrations"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(logger, os.Args); err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.MigrationDatabaseURL == "" {
		return errors.New("MIGRATION_DATABASE_URL is required")
	}

	direction := "up"
	if len(args) > 1 {
		direction = args[1]
	}
	if direction != "up" && direction != "down" {
		return errors.New("usage: migrate [up|down]")
	}

	db, err := sql.Open("pgx", cfg.MigrationDatabaseURL)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	driver, err := pgxmigrate.WithInstance(db, &pgxmigrate.Config{})
	if err != nil {
		return err
	}

	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return err
	}

	m, err := migrate.NewWithInstance("iofs", src, "pgx5", driver)
	if err != nil {
		return err
	}

	if direction == "up" {
		err = m.Up()
	} else {
		err = m.Down()
	}
	if err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}

	logger.Info("migration complete", "direction", direction)
	return nil
}
