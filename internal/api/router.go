package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func NewRouter(db *pgxpool.Pool, rdb *redis.Client, logger *slog.Logger, apiKeyPepper string) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(requestLogger(logger))
	r.Use(middleware.Recoverer)

	r.Get("/healthz", (&HealthChecker{DB: db, Redis: rdb}).ServeHTTP)

	r.Route("/v1", func(v chi.Router) {
		v.Use(APIKeyAuth(db, apiKeyPepper))
		v.Get("/ping", handlePing)
		v.Post("/endpoints", handleCreateEndpoint(db))
		v.Post("/events", handleIngestEvent(db))
		v.Get("/events", handleListEvents(db))
		v.Post("/deliveries/{id}/replay", handleReplayDelivery(db))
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
