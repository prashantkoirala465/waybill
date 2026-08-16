package ratelimit

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func newTestBucket(t *testing.T) (*TokenBucket, string) {
	t.Helper()
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		t.Skip("REDIS_URL not set — skipping token bucket test")
	}
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatalf("parse redis url: %v", err)
	}
	rdb := redis.NewClient(opts)
	t.Cleanup(func() { _ = rdb.Close() })

	key := fmt.Sprintf("tokenbucket-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { _ = rdb.Del(context.Background(), key).Err() })

	return NewTokenBucket(rdb), key
}

func TestTokenBucket_AllowsUpToCapacity(t *testing.T) {
	bucket, key := newTestBucket(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		allowed, err := bucket.Allow(ctx, key, 3, 0.001)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		if !allowed {
			t.Fatalf("request %d: expected allowed within capacity (3)", i)
		}
	}
}

func TestTokenBucket_BlocksBeyondCapacity(t *testing.T) {
	bucket, key := newTestBucket(t)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if _, err := bucket.Allow(ctx, key, 2, 0.001); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}

	allowed, err := bucket.Allow(ctx, key, 2, 0.001)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if allowed {
		t.Fatal("expected the 3rd request against a capacity-2 bucket to be refused")
	}
}

func TestTokenBucket_RefillsOverTime(t *testing.T) {
	bucket, key := newTestBucket(t)
	ctx := context.Background()

	// Drain a 1-token bucket, refilling at 20/s — should be refilled well
	// within 100ms.
	if allowed, err := bucket.Allow(ctx, key, 1, 20); err != nil || !allowed {
		t.Fatalf("expected the first request to be allowed, allowed=%v err=%v", allowed, err)
	}
	if allowed, err := bucket.Allow(ctx, key, 1, 20); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if allowed {
		t.Fatal("expected the immediately-following request to be refused (bucket just drained)")
	}

	time.Sleep(100 * time.Millisecond)

	allowed, err := bucket.Allow(ctx, key, 1, 20)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Fatal("expected the bucket to have refilled after 100ms at 20 tokens/sec")
	}
}

func TestTokenBucket_IndependentKeys(t *testing.T) {
	bucket, keyA := newTestBucket(t)
	keyB := keyA + "-b"
	ctx := context.Background()
	defer func() { _ = bucket.rdb.Del(ctx, keyB).Err() }()

	if allowed, err := bucket.Allow(ctx, keyA, 1, 0.001); err != nil || !allowed {
		t.Fatalf("keyA first request: allowed=%v err=%v", allowed, err)
	}
	if allowed, err := bucket.Allow(ctx, keyA, 1, 0.001); err != nil {
		t.Fatalf("unexpected error: %v", err)
	} else if allowed {
		t.Fatal("expected keyA to be exhausted")
	}

	// keyB has its own independent bucket — must not be affected by keyA.
	allowed, err := bucket.Allow(ctx, keyB, 1, 0.001)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Fatal("expected keyB to have its own full bucket, unaffected by keyA")
	}
}
