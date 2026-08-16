package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/store"
)

type deliverySummaryResponse struct {
	ID            string     `json:"id"`
	EventID       string     `json:"event_id"`
	EndpointID    string     `json:"endpoint_id"`
	Status        string     `json:"status"`
	AttemptCount  int        `json:"attempt_count"`
	NextAttemptAt time.Time  `json:"next_attempt_at"`
	LastAttemptAt *time.Time `json:"last_attempt_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

func toDeliverySummaryResponse(d store.Delivery) deliverySummaryResponse {
	return deliverySummaryResponse{
		ID:            d.ID,
		EventID:       d.EventID,
		EndpointID:    d.EndpointID,
		Status:        d.Status,
		AttemptCount:  d.AttemptCount,
		NextAttemptAt: d.NextAttemptAt,
		LastAttemptAt: d.LastAttemptAt,
		CreatedAt:     d.CreatedAt,
	}
}

var validDeliveryStatuses = map[string]bool{
	"pending": true, "delivering": true, "succeeded": true, "failed": true, "dead_lettered": true,
}

func handleListDeliveries(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		filter := store.DeliveryFilter{Limit: 50}
		if status := r.URL.Query().Get("status"); status != "" {
			if !validDeliveryStatuses[status] {
				writeError(w, http.StatusBadRequest, "invalid status filter")
				return
			}
			filter.Status = status
		}
		filter.EndpointID = r.URL.Query().Get("endpoint_id")
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
				filter.Limit = n
			}
		}

		var deliveries []store.Delivery
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			deliveries, err = store.ListDeliveries(r.Context(), tx, applicationID, filter)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		responses := make([]deliverySummaryResponse, len(deliveries))
		for i, d := range deliveries {
			responses[i] = toDeliverySummaryResponse(d)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"deliveries": responses})
	}
}

type deliveryAttemptResponse struct {
	AttemptNumber int       `json:"attempt_number"`
	StatusCode    *int      `json:"status_code,omitempty"`
	Error         *string   `json:"error,omitempty"`
	DurationMs    int       `json:"duration_ms"`
	AttemptedAt   time.Time `json:"attempted_at"`
}

type deliveryDetailResponse struct {
	deliverySummaryResponse
	Attempts []deliveryAttemptResponse `json:"attempts"`
}

func handleGetDelivery(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		deliveryID := chi.URLParam(r, "id")

		var delivery store.Delivery
		var attempts []store.DeliveryAttempt
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			delivery, err = store.GetDelivery(r.Context(), tx, applicationID, deliveryID)
			if err != nil {
				return err
			}
			attempts, err = store.ListDeliveryAttempts(r.Context(), tx, applicationID, deliveryID)
			return err
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "delivery not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		attemptResponses := make([]deliveryAttemptResponse, len(attempts))
		for i, a := range attempts {
			attemptResponses[i] = deliveryAttemptResponse{
				AttemptNumber: a.AttemptNumber,
				StatusCode:    a.StatusCode,
				Error:         a.Error,
				DurationMs:    a.DurationMs,
				AttemptedAt:   a.AttemptedAt,
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(deliveryDetailResponse{
			deliverySummaryResponse: toDeliverySummaryResponse(delivery),
			Attempts:                attemptResponses,
		})
	}
}
