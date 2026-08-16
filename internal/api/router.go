package api

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"

	"github.com/prashantkoirala465/waybill/internal/metrics"
	"github.com/prashantkoirala465/waybill/internal/ratelimit"
	"github.com/prashantkoirala465/waybill/internal/ssrf"
)

type RouterConfig struct {
	DB                  *pgxpool.Pool
	Redis               *redis.Client
	Logger              *slog.Logger
	APIKeyPepper        string
	Blocklist           *ssrf.Blocklist
	IngestRateCapacity  float64
	IngestRatePerSecond float64
}

func NewRouter(cfg RouterConfig) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(requestLogger(cfg.Logger))
	r.Use(requestMetrics)
	r.Use(middleware.Recoverer)

	r.Get("/healthz", (&HealthChecker{DB: cfg.DB, Redis: cfg.Redis}).ServeHTTP)
	r.Handle("/metrics", promhttp.Handler())

	bucket := ratelimit.NewTokenBucket(cfg.Redis)
	ingestLimit := IngestRateLimit(bucket, cfg.IngestRateCapacity, cfg.IngestRatePerSecond)

	r.Route("/v1", func(v chi.Router) {
		v.Use(APIKeyAuth(cfg.DB, cfg.APIKeyPepper))
		v.Get("/ping", handlePing)

		v.Post("/endpoints", handleCreateEndpoint(cfg.DB, cfg.Blocklist))
		v.Get("/endpoints", handleListEndpoints(cfg.DB))
		v.Get("/endpoints/{id}", handleGetEndpoint(cfg.DB))
		v.Put("/endpoints/{id}", handleUpdateEndpoint(cfg.DB, cfg.Blocklist))
		v.Delete("/endpoints/{id}", handleDisableEndpoint(cfg.DB))
		v.Post("/endpoints/{id}/rotate-secret", handleRotateEndpointSecret(cfg.DB))

		v.Post("/api-keys", handleCreateAPIKey(cfg.DB, cfg.APIKeyPepper))
		v.Get("/api-keys", handleListAPIKeys(cfg.DB))
		v.Delete("/api-keys/{id}", handleRevokeAPIKey(cfg.DB))

		v.With(ingestLimit).Post("/events", handleIngestEvent(cfg.DB))
		v.Get("/events", handleListEvents(cfg.DB))

		v.Get("/deliveries", handleListDeliveries(cfg.DB))
		v.Get("/deliveries/{id}", handleGetDelivery(cfg.DB))
		v.Post("/deliveries/{id}/replay", handleReplayDelivery(cfg.DB))
	})

	return r
}

// requestLogger emits one structured log line per request, tagged with the
// same request ID chi's RequestID middleware attaches — the correlation ID
// that ties a client-visible request to worker-side dispatch logs later.
func requestLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			logger.Info("request",
				"request_id", middleware.GetReqID(r.Context()),
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
			)
		})
	}
}

// requestMetrics records the same route pattern chi resolved (e.g.
// "/v1/endpoints/{id}/rotate-secret"), not the raw request path — the
// latter would create a new label value per distinct endpoint/delivery ID,
// exactly the unbounded-cardinality trap internal/metrics' package doc
// warns about. The pattern is only fully known after routing completes, so
// it's read after next.ServeHTTP returns, same as requestLogger reads the
// response status.
func requestMetrics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		duration := time.Since(start).Seconds()

		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}

		metrics.HTTPRequestsTotal.WithLabelValues(r.Method, route, strconv.Itoa(ww.Status())).Inc()
		metrics.HTTPRequestDuration.WithLabelValues(r.Method, route).Observe(duration)
	})
}
