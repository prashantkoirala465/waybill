// Package dispatch turns a claimed delivery into a signed outbound HTTP
// request and reports the outcome. Signing follows the same Stripe/Svix-style
// convention deliberately: it's a well-understood scheme customers likely
// already have a verifier for.
package dispatch

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// SignatureHeader is the header name a receiver checks to verify a delivery
// actually came from Waybill and wasn't tampered with in transit.
const SignatureHeader = "Waybill-Signature"

// Sign produces a "t=<unix>,v1=<hex>" header value, HMAC-SHA256 over
// "<deliveryID>.<unix timestamp>.<body>". Including the timestamp in the
// signed payload (not just the header) is what lets a verifier reject old
// signatures as a replay defense — copying the header alone isn't enough to
// forge a valid signature for a different timestamp.
func Sign(deliveryID string, body []byte, secret string, now time.Time) string {
	ts := now.Unix()
	signed := fmt.Sprintf("%s.%d.%s", deliveryID, ts, body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	return fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

// Verify checks a signature header against the delivery it was supposedly
// sent for. Not used server-side today (that's the receiver's job), but
// exercised by tests to prove Sign and Verify agree, and available for future
// admin/replay tooling that needs to double-check a signature.
func Verify(header, deliveryID string, body []byte, secret string) bool {
	ts, sig, ok := parseSignatureHeader(header)
	if !ok {
		return false
	}
	signed := fmt.Sprintf("%s.%s.%s", deliveryID, ts, body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(sig), []byte(expected))
}

func parseSignatureHeader(header string) (ts, sig string, ok bool) {
	for _, part := range strings.Split(header, ",") {
		k, v, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sig = v
		}
	}
	return ts, sig, ts != "" && sig != ""
}
