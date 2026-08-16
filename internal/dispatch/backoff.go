package dispatch

import (
	"crypto/rand"
	"math/big"
	"time"
)

// MaxAttempts caps how many times a delivery is retried before it's
// dead-lettered. Delivery is at-least-once, never exactly-once — a receiver
// that cares about duplicates dedupes on delivery_id, same as it would for
// any at-least-once webhook provider.
const MaxAttempts = 8

const (
	backoffBase = 30 * time.Second
	backoffMax  = 12 * time.Hour
)

// NextOutcome decides whether a failed attempt should be retried and, if so,
// how long to wait first. attemptNumber is the attempt that just failed
// (1-indexed).
func NextOutcome(attemptNumber int) (retry bool, backoff time.Duration) {
	if attemptNumber >= MaxAttempts {
		return false, 0
	}
	return true, NextBackoff(attemptNumber)
}

// NextBackoff returns a delay in [0, cap) where cap grows exponentially with
// attemptNumber, capped at backoffMax. Full jitter (uniform over the whole
// range, not a fixed delay plus a small random offset) rather than a fixed
// multiplier: it means every delivery that failed during the same outage
// doesn't retry in lockstep and re-hammer a recovering endpoint at the same
// instant.
func NextBackoff(attemptNumber int) time.Duration {
	shift := attemptNumber - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 10 { // 2^10 * backoffBase already exceeds backoffMax; avoid a large shift regardless
		shift = 10
	}

	ceiling := backoffBase * time.Duration(int64(1)<<uint(shift))
	if ceiling > backoffMax || ceiling <= 0 {
		ceiling = backoffMax
	}

	n, err := rand.Int(rand.Reader, big.NewInt(int64(ceiling)))
	if err != nil {
		return ceiling
	}
	return time.Duration(n.Int64())
}
