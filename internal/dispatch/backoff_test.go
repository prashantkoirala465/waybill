package dispatch

import "testing"

func TestNextOutcome_RetriesUntilMaxAttempts(t *testing.T) {
	for attempt := 1; attempt < MaxAttempts; attempt++ {
		retry, backoff := NextOutcome(attempt)
		if !retry {
			t.Errorf("attempt %d: retry = false, want true (below MaxAttempts=%d)", attempt, MaxAttempts)
		}
		if backoff < 0 {
			t.Errorf("attempt %d: backoff = %v, want non-negative", attempt, backoff)
		}
	}
}

func TestNextOutcome_DeadLettersAtMaxAttempts(t *testing.T) {
	retry, backoff := NextOutcome(MaxAttempts)
	if retry {
		t.Errorf("attempt %d: retry = true, want false at MaxAttempts", MaxAttempts)
	}
	if backoff != 0 {
		t.Errorf("attempt %d: backoff = %v, want 0 when not retrying", MaxAttempts, backoff)
	}
}

func TestNextBackoff_WithinBounds(t *testing.T) {
	for attempt := 1; attempt <= MaxAttempts+5; attempt++ {
		for i := 0; i < 20; i++ {
			d := NextBackoff(attempt)
			if d < 0 {
				t.Fatalf("attempt %d: NextBackoff = %v, want non-negative", attempt, d)
			}
			if d > backoffMax {
				t.Fatalf("attempt %d: NextBackoff = %v, want <= backoffMax (%v)", attempt, d, backoffMax)
			}
		}
	}
}

func TestNextBackoff_GrowsWithAttemptNumber(t *testing.T) {
	// Jitter makes any single draw unreliable to compare, so compare the
	// ceiling each attempt draws from indirectly: the max observed over many
	// draws should trend upward for early attempts, before backoffMax caps it.
	maxObserved := func(attempt int, samples int) (m int64) {
		for i := 0; i < samples; i++ {
			if d := int64(NextBackoff(attempt)); d > m {
				m = d
			}
		}
		return m
	}

	early := maxObserved(1, 200)
	later := maxObserved(4, 200)
	if later <= early {
		t.Errorf("expected attempt 4's observed max (%d) to exceed attempt 1's (%d)", later, early)
	}
}
