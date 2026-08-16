package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/auth"
	"github.com/prashantkoirala465/waybill/internal/store"
)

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
	Secret               string    `json:"secret,omitempty"` // only populated on create — shown once
	CreatedAt            time.Time `json:"created_at"`
}

// validEndpointURL only checks the URL is well-formed absolute http(s) — it
// is NOT the SSRF defense. That lands in Phase 5, at both registration time
// and (more importantly) dispatch time, since a registration-only check is
// vulnerable to DNS rebinding between the two.
func validEndpointURL(raw string) bool {
	u, err := url.ParseRequestURI(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func handleCreateEndpoint(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		var req createEndpointRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if !validEndpointURL(req.URL) {
			writeError(w, http.StatusBadRequest, "url must be an absolute http(s) URL")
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
		_ = json.NewEncoder(w).Encode(endpointResponse{
			ID:                   ep.ID,
			URL:                  ep.URL,
			Description:          ep.Description,
			SubscribedEventTypes: ep.SubscribedEventTypes,
			IsEnabled:            ep.IsEnabled,
			Secret:               secret,
			CreatedAt:            ep.CreatedAt,
		})
	}
}
