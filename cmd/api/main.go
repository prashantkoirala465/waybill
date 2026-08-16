package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/prashantkoirala465/waybill/internal/api"
	"github.com/prashantkoirala465/waybill/internal/config"
	"github.com/prashantkoirala465/waybill/internal/observability"
	"github.com/prashantkoirala465/waybill/internal/ssrf"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(logger); err != nil {
		logger.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTracing, err := observability.ConfigureTracing(ctx, "waybill-api", cfg.OTelExporter, cfg.OTelExporterOTLPEndpoint)
	if err != nil {
		return err
	}
	defer func() { _ = shutdownTracing(context.Background()) }()

	db, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return err
	}
	rdb := redis.NewClient(redisOpts)
	defer func() { _ = rdb.Close() }()

	if err := db.Ping(ctx); err != nil {
		return err
	}
	if err := rdb.Ping(ctx).Err(); err != nil {
		return err
	}

	blocklist, err := ssrf.NewBlocklist(cfg.SSRFAllowedCIDRs)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr: cfg.APIAddr,
		Handler: api.NewRouter(api.RouterConfig{
			DB:                  db,
			Redis:               rdb,
			Logger:              logger,
			APIKeyPepper:        cfg.APIKeyPepper,
			Blocklist:           blocklist,
			IngestRateCapacity:  cfg.IngestRateCapacity,
			IngestRatePerSecond: cfg.IngestRatePerSecond,
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("api server listening", "addr", cfg.APIAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
