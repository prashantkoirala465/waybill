package ssrf

import (
	"fmt"
	"net"
	"syscall"
	"time"
)

// SafeDialer returns a *net.Dialer whose Control hook runs after DNS
// resolution but before the TCP handshake — the point where the real IP
// being connected to is known, not just the hostname that was looked up.
// That's what makes this immune to DNS rebinding in a way a check at
// registration time alone can never be: an attacker can only rebind DNS
// between requests, not between resolution and connection within the same
// dial.
func SafeDialer(blocklist *Blocklist) *net.Dialer {
	return &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("could not parse resolved address %q", address)
			}
			if blocklist.IsBlocked(ip) {
				return fmt.Errorf("connection to %s is blocked", ip)
			}
			return nil
		},
	}
}
