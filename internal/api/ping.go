package api

import (
	"encoding/json"
	"net/http"
)

// handlePing proves auth wiring end-to-end: a valid key gets 200 with its
// own application_id, an invalid or missing one gets 401 from APIKeyAuth
// before this handler ever runs.
func handlePing(w http.ResponseWriter, r *http.Request) {
	applicationID, _ := ApplicationIDFromContext(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":         "ok",
		"application_id": applicationID,
	})
}
