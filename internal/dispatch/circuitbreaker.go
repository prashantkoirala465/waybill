package dispatch

import (
	"context"
	_ "embed"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed circuit_breaker_allow.lua
var circuitAllowScript string

//go:embed circuit_breaker_report.lua
var circuitReportScript string

// halfOpenProbeTimeout bounds how long a circuit can sit in half_open before
// a fresh probe is allowed regardless — see circuit_breaker_allow.lua. Well
// above the default dispatch timeout (10s) so it only ever kicks in for a
// probe whose worker died without reporting back, not a slow-but-alive one.
// A var, not a const, so tests can shrink it rather than sleeping 30s.
var halfOpenProbeTimeout = 30 * time.Second

// CircuitBreaker tracks per-endpoint health in Redis so the state is shared
// across every worker process, not just goroutines within one — a delivery
// claimed by worker B needs to see that worker A's last three dispatches to
// this endpoint all failed.
//
// State lives entirely in Redis, not Postgres: it's operational, ephemeral,
// and read on every single dispatch — exactly the profile Redis fits and
// Postgres, as the durability-critical queue (see ADR-0001), deliberately
// doesn't need to carry.
type CircuitBreaker struct {
	rdb *redis.Client
}

func NewCircuitBreaker(rdb *redis.Client) *CircuitBreaker {
	return &CircuitBreaker{rdb: rdb}
}

func circuitKey(endpointID string) string {
	return "circuit:endpoint:" + endpointID
}

// nowSeconds returns fractional (sub-second) Unix seconds — time.Time.Unix()
// alone truncates to whole seconds, which breaks any cooldown or timeout
// comparison shorter than ~1s and adds up to 1s of rounding error even for
// longer ones. Same approach ratelimit.TokenBucket already uses.
func nowSeconds() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}

// Allow reports whether a dispatch to endpointID should proceed right now.
func (c *CircuitBreaker) Allow(ctx context.Context, endpointID string, cooldown time.Duration) (bool, error) {
	now := nowSeconds()
	res, err := c.rdb.Eval(ctx, circuitAllowScript, []string{circuitKey(endpointID)},
		now, cooldown.Seconds(), halfOpenProbeTimeout.Seconds()).Result()
	if err != nil {
		return false, err
	}
	allowed, _ := res.(int64)
	return allowed == 1, nil
}

// Report records a real dispatch outcome. Only call this after an actual
// HTTP attempt was made — reporting a "failure" for a request the breaker
// itself skipped would re-trigger the open transition's opened_at reset on
// every skip and the cooldown would never actually elapse.
func (c *CircuitBreaker) Report(ctx context.Context, endpointID string, success bool, failureThreshold int, ttl time.Duration) error {
	s := 0
	if success {
		s = 1
	}
	now := nowSeconds()
	return c.rdb.Eval(ctx, circuitReportScript, []string{circuitKey(endpointID)},
		s, now, failureThreshold, ttl.Seconds()).Err()
}
