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

// Sign produces a "t=<unix>,v1=<hex>[,v1=<hex>...]" header value — one v1
// entry per secret, HMAC-SHA256 over "<deliveryID>.<unix timestamp>.<body>".
// Including the timestamp in the signed payload (not just the header) is
// what lets a verifier reject old signatures as a replay defense — copying
// the header alone isn't enough to forge a valid signature for a different
// timestamp.
//
// More than one secret only ever happens during a rotation grace window
// (see store.RotateEndpointSecret): signing with both the current and the
// still-valid previous secret means a receiver's verifier doesn't have to
// switch over atomically the instant a rotation happens — it can just check
// whichever v1 entry matches its own secret.
func Sign(deliveryID string, body []byte, secrets []string, now time.Time) string {
	ts := now.Unix()
	var b strings.Builder
	fmt.Fprintf(&b, "t=%d", ts)
	for _, secret := range secrets {
		signed := fmt.Sprintf("%s.%d.%s", deliveryID, ts, body)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(signed))
		fmt.Fprintf(&b, ",v1=%s", hex.EncodeToString(mac.Sum(nil)))
	}
	return b.String()
}

// Verify checks a signature header against one secret, accepting if any of
// the header's v1 entries match. Not used server-side today (that's the
// receiver's job), but exercised by tests to prove Sign and Verify agree,
// and available for future admin/replay tooling that needs to double-check
// a signature.
func Verify(header, deliveryID string, body []byte, secret string) bool {
	ts, sigs, ok := parseSignatureHeader(header)
	if !ok {
		return false
	}
	signed := fmt.Sprintf("%s.%s.%s", deliveryID, ts, body)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	expected := hex.EncodeToString(mac.Sum(nil))
	for _, sig := range sigs {
		if hmac.Equal([]byte(sig), []byte(expected)) {
			return true
		}
	}
	return false
}

func parseSignatureHeader(header string) (ts string, sigs []string, ok bool) {
	for _, part := range strings.Split(header, ",") {
		k, v, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	return ts, sigs, ts != "" && len(sigs) > 0
}
