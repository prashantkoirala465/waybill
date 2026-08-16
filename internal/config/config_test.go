package config

import (
	"testing"
	"time"
)

func withEnv(t *testing.T, kv map[string]string, fn func()) {
	t.Helper()
	for k, v := range kv {
		t.Setenv(k, v)
	}
	fn()
}

func TestLoad_MissingRequiredVar(t *testing.T) {
	cases := []string{"DATABASE_URL", "REDIS_URL", "API_KEY_PEPPER"}
	base := map[string]string{
		"DATABASE_URL":   "postgres://localhost/db",
		"REDIS_URL":      "redis://localhost:6379/0",
		"API_KEY_PEPPER": "pepper",
	}
	for _, missing := range cases {
		t.Run(missing, func(t *testing.T) {
			// The CI job sets these at job level, so t.Setenv them all here —
			// omitting `missing` from the map would leave the ambient CI value
			// in place instead of actually testing the missing-var path.
			env := make(map[string]string, len(base))
			for k, v := range base {
				env[k] = v
			}
			env[missing] = ""
			withEnv(t, env, func() {
				if _, err := Load(); err == nil {
					t.Fatalf("expected error when %s is missing", missing)
				}
			})
		})
	}
}

func TestLoad_Defaults(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":   "postgres://localhost/db",
		"REDIS_URL":      "redis://localhost:6379/0",
		"API_KEY_PEPPER": "pepper",
	}, func() {
		cfg, err := Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.APIAddr != ":8080" {
			t.Errorf("APIAddr = %q, want :8080", cfg.APIAddr)
		}
		if cfg.WorkerPollInterval != 500*time.Millisecond {
			t.Errorf("WorkerPollInterval = %v, want 500ms", cfg.WorkerPollInterval)
		}
		if cfg.WorkerConcurrency != 16 {
			t.Errorf("WorkerConcurrency = %d, want 16", cfg.WorkerConcurrency)
		}
		if cfg.DispatchTimeout != 10*time.Second {
			t.Errorf("DispatchTimeout = %v, want 10s", cfg.DispatchTimeout)
		}
		if cfg.SSRFAllowedCIDRs != "" {
			t.Errorf("SSRFAllowedCIDRs = %q, want empty (strict by default)", cfg.SSRFAllowedCIDRs)
		}
		if cfg.IngestRateCapacity != 50 {
			t.Errorf("IngestRateCapacity = %v, want 50", cfg.IngestRateCapacity)
		}
		if cfg.IngestRatePerSecond != 10 {
			t.Errorf("IngestRatePerSecond = %v, want 10", cfg.IngestRatePerSecond)
		}
		if cfg.EndpointRateCapacity != 20 {
			t.Errorf("EndpointRateCapacity = %v, want 20", cfg.EndpointRateCapacity)
		}
		if cfg.EndpointRatePerSecond != 5 {
			t.Errorf("EndpointRatePerSecond = %v, want 5", cfg.EndpointRatePerSecond)
		}
		if cfg.CircuitFailureThreshold != 5 {
			t.Errorf("CircuitFailureThreshold = %d, want 5", cfg.CircuitFailureThreshold)
		}
		if cfg.CircuitCooldown != 60*time.Second {
			t.Errorf("CircuitCooldown = %v, want 60s", cfg.CircuitCooldown)
		}
	})
}

func TestLoad_InvalidIngestRateCapacity(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":               "postgres://localhost/db",
		"REDIS_URL":                  "redis://localhost:6379/0",
		"API_KEY_PEPPER":             "pepper",
		"INGEST_RATE_LIMIT_CAPACITY": "not-a-number",
	}, func() {
		if _, err := Load(); err == nil {
			t.Fatal("expected error for invalid INGEST_RATE_LIMIT_CAPACITY")
		}
	})
}

func TestLoad_InvalidPollInterval(t *testing.T) {
	withEnv(t, map[string]string{
		"DATABASE_URL":         "postgres://localhost/db",
		"REDIS_URL":            "redis://localhost:6379/0",
		"API_KEY_PEPPER":       "pepper",
		"WORKER_POLL_INTERVAL": "not-a-duration",
	}, func() {
		if _, err := Load(); err == nil {
			t.Fatal("expected error for invalid WORKER_POLL_INTERVAL")
		}
	})
}
