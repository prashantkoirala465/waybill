package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/auth"
	"github.com/prashantkoirala465/waybill/internal/ssrf"
	"github.com/prashantkoirala465/waybill/internal/store"
)

// secretRotationGrace is how long an endpoint's previous secret keeps
// verifying after a rotation — long enough for a receiver's operator to
// notice and deploy the new one without every delivery in between failing
// signature checks.
const secretRotationGrace = 24 * time.Hour

type createEndpointRequest struct {
	URL                  string   `json:"url"`
	Description          string   `json:"description"`
	SubscribedEventTypes []string `json:"subscribed_event_types"`
}

type endpointResponse struct {
	ID                   string    `json:"id"`
	URL                  string    `json:"url"`
	Description          string    `json:"description"`
	SubscribedEventTypes []string  `json:"subscribed_event_types"`
	IsEnabled            bool      `json:"is_enabled"`
	CreatedAt            time.Time `json:"created_at"`
}

// endpointSecretResponse only exists on the two responses that actually
// carry a secret (create, rotate) — keeping Secret out of the plain
// endpointResponse means list/get/update/disable can't leak it even by
// future-refactor accident, not just by omitempty convention.
type endpointSecretResponse struct {
	endpointResponse
	Secret string `json:"secret"` // shown once
}

func toEndpointResponse(e store.Endpoint) endpointResponse {
	return endpointResponse{
		ID:                   e.ID,
		URL:                  e.URL,
		Description:          e.Description,
		SubscribedEventTypes: e.SubscribedEventTypes,
		IsEnabled:            e.IsEnabled,
		CreatedAt:            e.CreatedAt,
	}
}

func handleCreateEndpoint(pool *pgxpool.Pool, blocklist *ssrf.Blocklist) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		var req createEndpointRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if err := ssrf.ValidateURL(r.Context(), blocklist, req.URL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.SubscribedEventTypes == nil {
			req.SubscribedEventTypes = []string{}
		}

		secret, err := auth.GenerateEndpointSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		var ep store.Endpoint
		err = store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			ep, err = store.CreateEndpoint(r.Context(), tx, applicationID, req.URL, secret, req.Description, req.SubscribedEventTypes)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		// #nosec G117 -- intentional: returning the signing secret on creation
		// is the point (the caller needs it to verify delivery signatures). It
		// is stored recoverable server-side by design (see CreateEndpoint) —
		// unlike an API key, the server has to read it back to sign deliveries.
		_ = json.NewEncoder(w).Encode(endpointSecretResponse{endpointResponse: toEndpointResponse(ep), Secret: secret})
	}
}

// handleRotateEndpointSecret issues a new signing secret and gives the old
// one a fixed grace window (secretRotationGrace) during which dispatch signs
// with both — see store.RotateEndpointSecret and dispatch.Sign.
func handleRotateEndpointSecret(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		endpointID := chi.URLParam(r, "id")

		newSecret, err := auth.GenerateEndpointSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		expiresAt := time.Now().Add(secretRotationGrace)

		var ep store.Endpoint
		err = store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			ep, err = store.RotateEndpointSecret(r.Context(), tx, applicationID, endpointID, newSecret, expiresAt)
			return err
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "endpoint not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		// #nosec G117 -- see handleCreateEndpoint: same shown-once pattern.
		_ = json.NewEncoder(w).Encode(endpointSecretResponse{endpointResponse: toEndpointResponse(ep), Secret: newSecret})
	}
}

func handleListEndpoints(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		var endpoints []store.Endpoint
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			endpoints, err = store.ListEndpoints(r.Context(), tx, applicationID, 200)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		responses := make([]endpointResponse, len(endpoints))
		for i, e := range endpoints {
			responses[i] = toEndpointResponse(e)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"endpoints": responses})
	}
}

func handleGetEndpoint(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		endpointID := chi.URLParam(r, "id")

		var ep store.Endpoint
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			ep, err = store.GetEndpoint(r.Context(), tx, applicationID, endpointID)
			return err
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "endpoint not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toEndpointResponse(ep))
	}
}

type updateEndpointRequest struct {
	URL                  string   `json:"url"`
	Description          string   `json:"description"`
	SubscribedEventTypes []string `json:"subscribed_event_types"`
}

// handleUpdateEndpoint re-validates the URL through the same SSRF checks as
// creation — an update is exactly as capable of pointing this service at a
// blocked address as a create is, and skipping the check here would make
// "create with a safe URL, then update to a bad one" a live bypass.
func handleUpdateEndpoint(pool *pgxpool.Pool, blocklist *ssrf.Blocklist) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		endpointID := chi.URLParam(r, "id")

		var req updateEndpointRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if err := ssrf.ValidateURL(r.Context(), blocklist, req.URL); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.SubscribedEventTypes == nil {
			req.SubscribedEventTypes = []string{}
		}

		var ep store.Endpoint
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			ep, err = store.UpdateEndpoint(r.Context(), tx, applicationID, endpointID, store.UpdateEndpointFields{
				URL:                  req.URL,
				Description:          req.Description,
				SubscribedEventTypes: req.SubscribedEventTypes,
			})
			return err
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "endpoint not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toEndpointResponse(ep))
	}
}

// handleDisableEndpoint is the DELETE route's handler — see
// store.DisableEndpoint for why this is a soft disable, not a row deletion.
func handleDisableEndpoint(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		endpointID := chi.URLParam(r, "id")

		var ep store.Endpoint
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			ep, err = store.DisableEndpoint(r.Context(), tx, applicationID, endpointID)
			return err
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "endpoint not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toEndpointResponse(ep))
	}
}
