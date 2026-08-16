package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/store"
)

type replayResponse struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	NextAttemptAt string `json:"next_attempt_at"`
}

// handleReplayDelivery creates a new delivery for the same (event, endpoint)
// pair an existing delivery targeted — see store.ReplayDelivery for why a
// fresh row rather than resetting the original.
func handleReplayDelivery(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		deliveryID := chi.URLParam(r, "id")

		var replay store.Delivery
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			replay, err = store.ReplayDelivery(r.Context(), tx, applicationID, deliveryID)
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

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(replayResponse{
			ID:            replay.ID,
			Status:        replay.Status,
			NextAttemptAt: replay.NextAttemptAt.Format(time.RFC3339),
		})
	}
}
