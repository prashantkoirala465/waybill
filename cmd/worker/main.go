package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/prashantkoirala465/waybill/internal/config"
	"github.com/prashantkoirala465/waybill/internal/dispatch"
	"github.com/prashantkoirala465/waybill/internal/ratelimit"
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

	logger.Info("worker ready", "concurrency", cfg.WorkerConcurrency, "poll_interval", cfg.WorkerPollInterval)

	blocklist, err := ssrf.NewBlocklist(cfg.SSRFAllowedCIDRs)
	if err != nil {
		return err
	}
	client := dispatch.NewClient(cfg.DispatchTimeout, blocklist)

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
	}, cfg.WorkerConcurrency)

	logger.Info("worker shutting down")
	return nil
}
