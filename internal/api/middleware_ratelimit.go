package api

import (
	"net/http"

	"github.com/prashantkoirala465/waybill/internal/metrics"
	"github.com/prashantkoirala465/waybill/internal/ratelimit"
)

// IngestRateLimit caps event ingestion per tenant (keyed on application_id,
// not IP — same reasoning as everything else in this system that keys on
// the authenticated identity rather than a spoofable client-supplied value).
// This is deliberately a coarse, whole-tenant limit; Phase 6 adds a second,
// finer-grained limiter on the dispatch side, per endpoint.
func IngestRateLimit(bucket *ratelimit.TokenBucket, capacity, refillPerSecond float64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			applicationID, _ := ApplicationIDFromContext(r.Context())

			allowed, err := bucket.Allow(r.Context(), "ratelimit:ingest:"+applicationID, capacity, refillPerSecond)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			if !allowed {
				metrics.IngestRateLimitRejectionsTotal.Inc()
				writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
