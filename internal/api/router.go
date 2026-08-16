package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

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
	r.Use(middleware.Recoverer)

	r.Get("/healthz", (&HealthChecker{DB: cfg.DB, Redis: cfg.Redis}).ServeHTTP)

	bucket := ratelimit.NewTokenBucket(cfg.Redis)
	ingestLimit := IngestRateLimit(bucket, cfg.IngestRateCapacity, cfg.IngestRatePerSecond)

	r.Route("/v1", func(v chi.Router) {
		v.Use(APIKeyAuth(cfg.DB, cfg.APIKeyPepper))
		v.Get("/ping", handlePing)
		v.Post("/endpoints", handleCreateEndpoint(cfg.DB, cfg.Blocklist))
		v.Post("/endpoints/{id}/rotate-secret", handleRotateEndpointSecret(cfg.DB))
		v.With(ingestLimit).Post("/events", handleIngestEvent(cfg.DB))
		v.Get("/events", handleListEvents(cfg.DB))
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
