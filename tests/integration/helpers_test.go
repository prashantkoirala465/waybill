//go:build integration

package integration

import (
	"log/slog"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/prashantkoirala465/waybill/internal/api"
	"github.com/prashantkoirala465/waybill/internal/ssrf"
)

// generousRateLimit is large enough that no test other than the rate-limit
// test itself should ever hit it.
const (
	generousRateCapacity  = 10000
	generousRatePerSecond = 10000
)

func newTestRouter(pool *pgxpool.Pool, rdb *redis.Client, logger *slog.Logger, pepper string, blocklist *ssrf.Blocklist) http.Handler {
	return api.NewRouter(api.RouterConfig{
		DB:                  pool,
		Redis:               rdb,
		Logger:              logger,
		APIKeyPepper:        pepper,
		Blocklist:           blocklist,
		IngestRateCapacity:  generousRateCapacity,
		IngestRatePerSecond: generousRatePerSecond,
	})
}

func strictBlocklist(t *testing.T) *ssrf.Blocklist {
	t.Helper()
	bl, err := ssrf.NewBlocklist("")
	if err != nil {
		t.Fatalf("build strict blocklist: %v", err)
	}
	return bl
}

func loopbackAllowedBlocklist(t *testing.T) *ssrf.Blocklist {
	t.Helper()
	bl, err := ssrf.NewBlocklist("127.0.0.0/8,::1/128")
	if err != nil {
		t.Fatalf("build loopback-allowed blocklist: %v", err)
	}
	return bl
}
