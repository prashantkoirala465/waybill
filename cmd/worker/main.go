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
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/prashantkoirala465/waybill/internal/config"
	"github.com/prashantkoirala465/waybill/internal/dispatch"
	"github.com/prashantkoirala465/waybill/internal/observability"
	"github.com/prashantkoirala465/waybill/internal/ratelimit"
	"github.com/prashantkoirala465/waybill/internal/ssrf"
)

const pendingGaugeInterval = 15 * time.Second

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

	shutdownTracing, err := observability.ConfigureTracing(ctx, "waybill-worker", cfg.OTelExporter, cfg.OTelExporterOTLPEndpoint)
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

	metricsSrv := &http.Server{Addr: cfg.MetricsAddr, Handler: promhttp.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		logger.Info("metrics server listening", "addr", cfg.MetricsAddr)
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("metrics server failed", "error", err)
		}
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = metricsSrv.Shutdown(shutdownCtx)
	}()

	go runPendingGauge(ctx, logger, db, pendingGaugeInterval)

	logger.Info("worker ready", "concurrency", cfg.WorkerConcurrency, "poll_interval", cfg.WorkerPollInterval)

	blocklist, err := ssrf.NewBlocklist(cfg.SSRFAllowedCIDRs)
	if err != nil {
		return err
	}
	client := dispatch.NewClient(cfg.DispatchTimeout, blocklist)

	go func() {
		<-ctx.Done()
		logger.Info("shutdown signal received, draining in-flight deliveries")
	}()

	// A claimed-but-not-yet-dispatched delivery gets its own detached context
	// bounded by this — see workerLoop's doc for why that context is
	// deliberately not derived from ctx. A few seconds of margin over the
	// dispatch timeout itself covers the DB write that records the outcome.
	dispatchGrace := cfg.DispatchTimeout + 5*time.Second

	runPool(ctx, deps{
		logger:           logger,
		pool:             db,
		client:           client,
		limiter:          ratelimit.NewTokenBucket(rdb),
		breaker:          dispatch.NewCircuitBreaker(rdb),
		pollInterval:     cfg.WorkerPollInterval,
		endpointCapacity: cfg.EndpointRateCapacity,
		endpointPerSec:   cfg.EndpointRatePerSecond,
		circuitThreshold: cfg.CircuitFailureThreshold,
		circuitCooldown:  cfg.CircuitCooldown,
		dispatchGrace:    dispatchGrace,
	}, cfg.WorkerConcurrency)

	logger.Info("worker shutting down")
	return nil
}
