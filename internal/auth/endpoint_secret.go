package auth

import (
	"crypto/rand"
	"encoding/base64"
)

// EndpointSecretPrefix mirrors Stripe/Svix's whsec_ convention so the value
// is recognizable at a glance as a webhook signing secret, not an API key.
const EndpointSecretPrefix = "whsec_"

const endpointSecretBytes = 32

// GenerateEndpointSecret returns a new HMAC signing secret for an endpoint.
// Unlike an API key, this is stored recoverable (not hashed) — dispatch has
// to read it back to sign every outgoing delivery.
func GenerateEndpointSecret() (string, error) {
	raw := make([]byte, endpointSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return EndpointSecretPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}
