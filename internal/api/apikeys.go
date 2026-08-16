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
	"github.com/prashantkoirala465/waybill/internal/store"
)

type createAPIKeyRequest struct {
	Name string `json:"name"`
}

type apiKeyResponse struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// apiKeyCreatedResponse only exists on the create response — same reasoning
// as endpointSecretResponse: keeping Key out of the plain apiKeyResponse
// means list/revoke can't leak it even by future-refactor accident.
type apiKeyCreatedResponse struct {
	apiKeyResponse
	Key string `json:"key"` // shown once
}

func toAPIKeyResponse(rec store.APIKeyRecord) apiKeyResponse {
	return apiKeyResponse{
		ID:         rec.ID,
		Name:       rec.Name,
		CreatedAt:  rec.CreatedAt,
		RevokedAt:  rec.RevokedAt,
		LastUsedAt: rec.LastUsedAt,
	}
}

// handleCreateAPIKey mints another key for the caller's own application —
// this is CreateAPIKey's tenant-scoped path (see its doc comment): the
// enclosing transaction already carries the correct waybill.tenant_id, so
// no bypass is needed the way the initial bootstrap key (cmd/seed) requires.
func handleCreateAPIKey(pool *pgxpool.Pool, pepper string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		var req createAPIKeyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Name == "" {
			writeError(w, http.StatusBadRequest, "name is required")
			return
		}

		generated, err := auth.GenerateAPIKey()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		hashedSecret := auth.HashSecret(generated.SecretPart, pepper)
		var keyID string
		var createdAt time.Time
		err = store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			keyID, createdAt, err = store.CreateAPIKey(r.Context(), tx, applicationID, generated.KeyID, hashedSecret, req.Name)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		// Shown once on creation, never recoverable after this response — the
		// stored value is HMAC(pepper, secret), not the secret itself (see
		// auth.HashSecret).
		_ = json.NewEncoder(w).Encode(apiKeyCreatedResponse{
			apiKeyResponse: apiKeyResponse{ID: keyID, Name: req.Name, CreatedAt: createdAt},
			Key:            generated.FullKey,
		})
	}
}

func handleListAPIKeys(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())

		var keys []store.APIKeyRecord
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			keys, err = store.ListAPIKeys(r.Context(), tx, applicationID)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		responses := make([]apiKeyResponse, len(keys))
		for i, k := range keys {
			responses[i] = toAPIKeyResponse(k)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"api_keys": responses})
	}
}

func handleRevokeAPIKey(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applicationID, _ := ApplicationIDFromContext(r.Context())
		keyID := chi.URLParam(r, "id")

		var rec store.APIKeyRecord
		err := store.WithTenantTx(r.Context(), pool, applicationID, func(tx pgx.Tx) error {
			var err error
			rec, err = store.RevokeAPIKey(r.Context(), tx, applicationID, keyID)
			return err
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "api key not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toAPIKeyResponse(rec))
	}
}
