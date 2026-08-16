package ssrf

import (
	"context"
	"fmt"
	"net"
	"net/url"
)

// ValidateURL rejects a candidate endpoint URL if its scheme isn't http(s)
// or if any address it resolves to is blocked. This is the fast, up-front
// half of SSRF defense — see the package doc for why SafeDialer's
// dispatch-time check still matters even after this passes.
func ValidateURL(ctx context.Context, blocklist *Blocklist, rawURL string) error {
	u, err := url.ParseRequestURI(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme must be http or https")
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("URL must have a host")
	}

	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("could not resolve host: %w", err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("host did not resolve to any address")
	}
	for _, addr := range addrs {
		if blocklist.IsBlocked(addr.IP) {
			return fmt.Errorf("endpoint resolves to a disallowed address")
		}
	}
	return nil
}
