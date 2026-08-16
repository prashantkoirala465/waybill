package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/store"
)

type ingestEventRequest struct {
	Type           string          `json:"type"`
	Payload        json.RawMessage `json:"payload"`
	IdempotencyKey *string         `json:"idempotency_key,omitempty"`
}

type eventResponse struct {
	ID                string          `json:"id"`
	Type              string          `json:"type"`
	Payload           json.RawMessage `json:"payload"`
	IdempotencyKey    *string         `json:"idempotency_key,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	Duplicate         bool            `json:"duplicate,omitempty"`
	DeliveriesCreated int             `json:"deliveries_created,omitempty"`
}

func toEventResponse(e store.Event) eventResponse {
	return eventResponse{
		ID:             e.ID,
		Type:           e.EventType,
		Payload:        e.Payload,
		IdempotencyKey: e.IdempotencyKey,
		CreatedAt:      e.CreatedAt,
	}
}

// handleIngestEvent writes the event and fans it out to every matching
// enabled endpoint in the same transaction — a crash between "event
// committed" and "deliveries created" would otherwise silently drop
// deliveries with no record they were ever supposed to happen (see
// docs ADR-0001 on why the queue is Postgres itself, not a second broker).
func handleIngestEvent(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		var req ingestEventRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Type == "" {
			writeError(w, http.StatusBadRequest, "type is required")
			return
		}
		if len(req.Payload) == 0 {
			req.Payload = json.RawMessage("{}")
		}

		var event store.Event
		var duplicate bool
		var deliveriesCreated int
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			event, duplicate, err = store.IngestEvent(r.Context(), tx, applicationID, req.Type, req.IdempotencyKey, req.Payload)
			if err != nil {
				return err
			}
			if duplicate {
				return nil
			}
			deliveriesCreated, err = store.FanOutDeliveries(r.Context(), tx, applicationID, event.ID, event.EventType)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		resp := toEventResponse(event)
		resp.Duplicate = duplicate
		resp.DeliveriesCreated = deliveriesCreated

		status := http.StatusAccepted
		if duplicate {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func handleListEvents(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		limit := 50
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
				limit = n
			}
		}

		var events []store.Event
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			events, err = store.ListEvents(r.Context(), tx, applicationID, limit)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		responses := make([]eventResponse, len(events))
		for i, e := range events {
			responses[i] = toEventResponse(e)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"events": responses})
	}
}
