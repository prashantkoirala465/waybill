// Package auth implements API-key generation and verification: HMAC-SHA256
// over a server-side pepper, not a slow password hash. A 256-bit random key
// is already unbrute-forceable — argon2/bcrypt's deliberate slowness exists
// to defend low-entropy human secrets, and would only add attacker-irrelevant
// latency here. HMAC also gives an indexable, deterministic digest for O(1)
// lookup, which a salted slow hash can't.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

const (
	KeyPrefix   = "wbk_live_"
	keyIDBytes  = 8  // 16 hex chars, indexable, not secret on its own
	secretBytes = 24 // 32 urlsafe-b64 chars, the actual bearer secret
)

type GeneratedKey struct {
	FullKey    string // what the caller puts in Authorization: Bearer <this>
	KeyID      string // indexable prefix, stored in plaintext, used for DB lookup
	SecretPart string // never stored — only its HMAC digest is (see HashSecret)
}

func GenerateAPIKey() (GeneratedKey, error) {
	keyIDRaw := make([]byte, keyIDBytes)
	if _, err := rand.Read(keyIDRaw); err != nil {
		return GeneratedKey{}, err
	}
	keyID := hex.EncodeToString(keyIDRaw)

	secretRaw := make([]byte, secretBytes)
	if _, err := rand.Read(secretRaw); err != nil {
		return GeneratedKey{}, err
	}
	secretPart := base64.RawURLEncoding.EncodeToString(secretRaw)

	return GeneratedKey{
		FullKey:    KeyPrefix + keyID + "." + secretPart,
		KeyID:      keyID,
		SecretPart: secretPart,
	}, nil
}

// ParseAPIKey splits a presented bearer token into (keyID, secretPart). The
// second return value is false if the token is malformed.
func ParseAPIKey(fullKey string) (keyID, secretPart string, ok bool) {
	if !strings.HasPrefix(fullKey, KeyPrefix) {
		return "", "", false
	}
	remainder := strings.TrimPrefix(fullKey, KeyPrefix)
	id, secret, found := strings.Cut(remainder, ".")
	if !found || id == "" || secret == "" {
		return "", "", false
	}
	return id, secret, true
}

// HashSecret computes an HMAC-SHA256 digest keyed by a server-side pepper
// (held only in app config, never in the DB) so a DB dump alone doesn't let
// an attacker precompute/verify guesses offline.
func HashSecret(secretPart, pepper string) string {
	mac := hmac.New(sha256.New, []byte(pepper))
	mac.Write([]byte(secretPart))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifySecret(secretPart, pepper, expectedHash string) bool {
	computed := HashSecret(secretPart, pepper)
	return hmac.Equal([]byte(computed), []byte(expectedHash))
}
