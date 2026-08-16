package dispatch

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prashantkoirala465/waybill/internal/ssrf"
)

func mustBlocklist(t *testing.T, cidrs string) *ssrf.Blocklist {
	t.Helper()
	bl, err := ssrf.NewBlocklist(cidrs)
	if err != nil {
		t.Fatalf("build blocklist: %v", err)
	}
	return bl
}

// TestClient_SafeDialer_BlocksLoopback proves the SSRF dialer is actually
// wired into the client's transport, not just unit-tested in isolation —
// a real dial attempt to a real local server gets refused.
func TestClient_SafeDialer_BlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewClient(2*time.Second, mustBlocklist(t, "")) // strict: nothing exempted
	result := client.Deliver(t.Context(), "del_1", "evt_1", "order.created", json.RawMessage(`{}`), srv.URL, []string{"secret"}, time.Now())

	if result.Err == nil {
		t.Fatal("expected the SSRF dialer to refuse a connection to a loopback address")
	}
}

// TestClient_SafeDialer_AllowsExplicitlyAllowedRange proves the same dialer
// doesn't block indiscriminately — an explicitly allowlisted range (what
// local dev/CI relies on for the demo receiver) still connects.
func TestClient_SafeDialer_AllowsExplicitlyAllowedRange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewClient(2*time.Second, mustBlocklist(t, "127.0.0.0/8,::1/128"))
	result := client.Deliver(t.Context(), "del_1", "evt_1", "order.created", json.RawMessage(`{}`), srv.URL, []string{"secret"}, time.Now())

	if result.Err != nil {
		t.Fatalf("expected delivery to succeed against an allowlisted address, got error: %v", result.Err)
	}
	if !result.Success() {
		t.Fatalf("expected a 200 response, got status %d", result.StatusCode)
	}
}

// TestClient_DoesNotFollowRedirects proves the zero-redirect policy: a
// receiver's 302 is reported as-is (non-2xx), never silently followed —
// following it would route the *next* request through the same dialer, so
// this isn't a dialer bypass, but auto-following third-party-controlled
// redirects is exactly the kind of surprising behavior an attacker-adjacent
// client shouldn't have.
func TestClient_DoesNotFollowRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirect target should never be reached — the client must not follow the redirect")
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	client := NewClient(2*time.Second, mustBlocklist(t, "127.0.0.0/8,::1/128"))
	result := client.Deliver(t.Context(), "del_1", "evt_1", "order.created", json.RawMessage(`{}`), redirector.URL, []string{"secret"}, time.Now())

	if result.Err != nil {
		t.Fatalf("unexpected error: %v", result.Err)
	}
	if result.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want %d (the redirect response itself, not followed)", result.StatusCode, http.StatusFound)
	}
}

// TestClient_MultipleSecrets_BothSignaturesSent proves a rotation-window
// dispatch actually carries both secrets over the wire, not just that Sign
// can produce a header containing both in isolation.
func TestClient_MultipleSecrets_BothSignaturesSent(t *testing.T) {
	var receivedHeader string
	var receivedBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeader = r.Header.Get(SignatureHeader)
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewClient(2*time.Second, mustBlocklist(t, "127.0.0.0/8,::1/128"))
	deliveryID := "del_rotation"
	result := client.Deliver(t.Context(), deliveryID, "evt_1", "order.created", json.RawMessage(`{"a":1}`), srv.URL,
		[]string{"whsec_current", "whsec_previous"}, time.Now())
	if result.Err != nil {
		t.Fatalf("unexpected error: %v", result.Err)
	}

	if !Verify(receivedHeader, deliveryID, receivedBody, "whsec_current") {
		t.Error("current secret did not verify against the sent signature header")
	}
	if !Verify(receivedHeader, deliveryID, receivedBody, "whsec_previous") {
		t.Error("previous secret did not verify against the sent signature header")
	}
}
