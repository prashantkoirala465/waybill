// Package ratelimit implements a Redis-backed token bucket, atomic via a
// single Lua script (see token_bucket.lua) rather than a get-then-set round
// trip from Go — the latter races under concurrent requests to the same key.
//
// Used for per-tenant event ingestion (Phase 5) and reused as-is for
// per-endpoint dispatch limiting (Phase 6) — same primitive, different key
// namespace and limits.
package ratelimit

import (
	"context"
	_ "embed"
	"time"

	"github.com/redis/go-redis/v9"
)

//go:embed token_bucket.lua
var tokenBucketScript string

type TokenBucket struct {
	rdb *redis.Client
}

func NewTokenBucket(rdb *redis.Client) *TokenBucket {
	return &TokenBucket{rdb: rdb}
}

// Allow reports whether one request against key is permitted right now,
// given capacity (max burst) and refillPerSecond (steady-state rate). Keys
// are independent buckets — callers namespace them (e.g.
// "ratelimit:ingest:<application_id>") to get one bucket per tenant/endpoint.
func (t *TokenBucket) Allow(ctx context.Context, key string, capacity, refillPerSecond float64) (bool, error) {
	now := float64(time.Now().UnixNano()) / 1e9
	res, err := t.rdb.Eval(ctx, tokenBucketScript, []string{key}, capacity, refillPerSecond, now, 1).Result()
	if err != nil {
		return false, err
	}
	results, ok := res.([]any)
	if !ok || len(results) < 1 {
		return false, nil
	}
	allowed, _ := results[0].(int64)
	return allowed == 1, nil
}
