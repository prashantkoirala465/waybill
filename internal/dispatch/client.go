package dispatch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// Result is what a dispatch attempt produced — exactly one of StatusCode (a
// response was received, even a non-2xx one) or Err (the request never got a
// response at all: DNS failure, connection refused, timeout).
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

func NewClient(timeout time.Duration) *Client {
	return &Client{http: &http.Client{Timeout: timeout}}
}

// envelope is the wire format a receiver's endpoint actually sees — not the
// bare event payload, so a receiver can read the event's id/type without
// re-deriving them from context it doesn't have.
type envelope struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Deliver signs and POSTs one delivery attempt. Redirects are followed by
// Go's default http.Client behavior here — the zero-redirect policy is a
// deliberate SSRF defense that lands in Phase 5 alongside the IP-range
// dialer checks, not a Phase 3 concern.
func (c *Client) Deliver(
	ctx context.Context, deliveryID, eventID, eventType string, payload json.RawMessage, endpointURL, secret string, now time.Time,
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
	req.Header.Set(SignatureHeader, Sign(deliveryID, body, secret, now))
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
