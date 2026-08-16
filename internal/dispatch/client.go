package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/prashantkoirala465/waybill/internal/ssrf"
)

// Result is what a dispatch attempt produced — exactly one of StatusCode (a
// response was received, even a non-2xx one) or Err (the request never got a
// response at all: DNS failure, connection refused, timeout — including one
// refused by the SSRF-safe dialer).
type Result struct {
	StatusCode int
	Duration   time.Duration
	Err        error
}

func (r Result) Success() bool {
	return r.Err == nil && r.StatusCode >= 200 && r.StatusCode < 300
}

type Client struct {
	http *http.Client
}

// NewClient builds a delivery client whose transport dials through
// ssrf.SafeDialer (checks the resolved IP, not just the hostname, right
// before connecting — see the ssrf package doc) and never automatically
// follows redirects. Both matter for the same reason: a receiver's server is
// attacker-influenced by definition, so nothing about where this client
// actually ends up connecting can be trusted to registration-time validation
// alone.
func NewClient(timeout time.Duration, blocklist *ssrf.Blocklist) *Client {
	transport := &http.Transport{
		DialContext: ssrf.SafeDialer(blocklist).DialContext,
	}
	return &Client{http: &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// envelope is the wire format a receiver's endpoint actually sees — not the
// bare event payload, so a receiver can read the event's id/type without
// re-deriving them from context it doesn't have.
type envelope struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Deliver signs and POSTs one delivery attempt. secrets is usually a single
// current signing secret; it carries two only during an endpoint's rotation
// grace window (see store.RotateEndpointSecret and Sign's doc).
func (c *Client) Deliver(
	ctx context.Context, deliveryID, eventID, eventType string, payload json.RawMessage,
	endpointURL string, secrets []string, now time.Time,
) Result {
	body, err := json.Marshal(envelope{ID: eventID, Type: eventType, Data: payload})
	if err != nil {
		return Result{Err: err}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(body))
	if err != nil {
		return Result{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SignatureHeader, Sign(deliveryID, body, secrets, now))
	req.Header.Set("Waybill-Delivery-Id", deliveryID)

	start := time.Now()
	resp, err := c.http.Do(req)
	duration := time.Since(start)
	if err != nil {
		return Result{Duration: duration, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	// Drain (bounded) so the underlying connection can be reused for the next
	// request instead of being closed — we don't care about the response body.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))

	return Result{StatusCode: resp.StatusCode, Duration: duration}
}
