package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/prashantkoirala465/waybill/internal/auth"
	"github.com/prashantkoirala465/waybill/internal/store"
)

type contextKey string

const applicationIDContextKey contextKey = "application_id"

// ApplicationIDFromContext returns the authenticated caller's application ID.
// Only valid inside a handler reached through APIKeyAuth.
func ApplicationIDFromContext(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(applicationIDContextKey).(string)
	return id, ok
}

// APIKeyAuth verifies the Authorization: Bearer <key> header against the
// api_keys table and, on success, attaches the caller's application_id to
// the request context. The initial key_id lookup runs under bypass RLS
// (store.WithBypassTx) since the tenant isn't known until after it succeeds.
func APIKeyAuth(pool *pgxpool.Pool, pepper string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok {
				writeUnauthorized(w)
				return
			}

			keyID, secretPart, ok := auth.ParseAPIKey(token)
			if !ok {
				writeUnauthorized(w)
				return
			}

			var rec store.APIKeyRecord
			err := store.WithBypassTx(r.Context(), pool, func(tx pgx.Tx) error {
				var err error
				rec, err = store.LookupAPIKeyByKeyID(r.Context(), tx, keyID)
				return err
			})
			if err != nil {
				writeUnauthorized(w)
				return
			}
			if rec.RevokedAt != nil {
				writeUnauthorized(w)
				return
			}
			if !auth.VerifySecret(secretPart, pepper, rec.HashedSecret) {
				writeUnauthorized(w)
				return
			}

			ctx := context.WithValue(r.Context(), applicationIDContextKey, rec.ApplicationID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return "", false
	}
	token := strings.TrimPrefix(header, prefix)
	if token == "" {
		return "", false
	}
	return token, true
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid or missing API key"})
}
