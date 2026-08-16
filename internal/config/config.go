// Package config loads runtime configuration from environment variables,
// optionally seeded from a local .env file (never required — CI, Docker, and
// production all set real env vars directly).
package config

import (
	"fmt"
	"os"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	DatabaseURL              string
	MigrationDatabaseURL     string
	RedisURL                 string
	APIKeyPepper             string
	APIAddr                  string
	WorkerPollInterval       time.Duration
	WorkerConcurrency        int
	DispatchTimeout          time.Duration
	SSRFAllowedCIDRs         string
	IngestRateCapacity       float64
	IngestRatePerSecond      float64
	EndpointRateCapacity     float64
	EndpointRatePerSecond    float64
	CircuitFailureThreshold  int
	CircuitCooldown          time.Duration
	MetricsAddr              string
	OTelExporter             string
	OTelExporterOTLPEndpoint string
}

// Load reads configuration from the environment. It silently ignores a
// missing .env file — that's the expected case in CI and production, where
// env vars are set directly by the platform.
func Load() (Config, error) {
	_ = godotenv.Load()

	cfg := Config{
		DatabaseURL:          getEnv("DATABASE_URL", ""),
		MigrationDatabaseURL: getEnv("MIGRATION_DATABASE_URL", ""),
		RedisURL:             getEnv("REDIS_URL", ""),
		APIKeyPepper:         getEnv("API_KEY_PEPPER", ""),
		APIAddr:              getEnv("API_ADDR", ":8080"),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	if cfg.RedisURL == "" {
		return Config{}, fmt.Errorf("REDIS_URL is required")
	}
	if cfg.APIKeyPepper == "" {
		return Config{}, fmt.Errorf("API_KEY_PEPPER is required")
	}

	pollInterval, err := time.ParseDuration(getEnv("WORKER_POLL_INTERVAL", "500ms"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid WORKER_POLL_INTERVAL: %w", err)
	}
	cfg.WorkerPollInterval = pollInterval

	concurrency, err := parseIntEnv("WORKER_CONCURRENCY", 16)
	if err != nil {
		return Config{}, err
	}
	cfg.WorkerConcurrency = concurrency

	dispatchTimeout, err := time.ParseDuration(getEnv("WORKER_DISPATCH_TIMEOUT", "10s"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid WORKER_DISPATCH_TIMEOUT: %w", err)
	}
	cfg.DispatchTimeout = dispatchTimeout

	cfg.SSRFAllowedCIDRs = getEnv("SSRF_ALLOWED_CIDRS", "")

	ingestCapacity, err := parseFloatEnv("INGEST_RATE_LIMIT_CAPACITY", 50)
	if err != nil {
		return Config{}, err
	}
	cfg.IngestRateCapacity = ingestCapacity

	ingestPerSecond, err := parseFloatEnv("INGEST_RATE_LIMIT_PER_SECOND", 10)
	if err != nil {
		return Config{}, err
	}
	cfg.IngestRatePerSecond = ingestPerSecond

	endpointCapacity, err := parseFloatEnv("ENDPOINT_RATE_LIMIT_CAPACITY", 20)
	if err != nil {
		return Config{}, err
	}
	cfg.EndpointRateCapacity = endpointCapacity

	endpointPerSecond, err := parseFloatEnv("ENDPOINT_RATE_LIMIT_PER_SECOND", 5)
	if err != nil {
		return Config{}, err
	}
	cfg.EndpointRatePerSecond = endpointPerSecond

	circuitThreshold, err := parseIntEnv("CIRCUIT_BREAKER_FAILURE_THRESHOLD", 5)
	if err != nil {
		return Config{}, err
	}
	cfg.CircuitFailureThreshold = circuitThreshold

	circuitCooldown, err := time.ParseDuration(getEnv("CIRCUIT_BREAKER_COOLDOWN", "60s"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid CIRCUIT_BREAKER_COOLDOWN: %w", err)
	}
	cfg.CircuitCooldown = circuitCooldown

	cfg.MetricsAddr = getEnv("METRICS_ADDR", ":9091")
	cfg.OTelExporter = getEnv("OTEL_EXPORTER", "")
	cfg.OTelExporterOTLPEndpoint = getEnv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func parseIntEnv(key string, fallback int) (int, error) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	return n, nil
}

func parseFloatEnv(key string, fallback float64) (float64, error) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	var f float64
	if _, err := fmt.Sscanf(v, "%g", &f); err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	return f, nil
}
