// Package ssrf defends against server-side request forgery through
// customer-registered webhook URLs — this service makes outbound HTTP
// requests to addresses a caller supplies, the textbook SSRF surface.
//
// Defense happens in two places for a reason: ValidateURL at endpoint
// registration time rejects obviously-bad URLs up front (fast feedback), but
// registration-time DNS resolution can go stale by the time a delivery
// actually dispatches — an attacker's DNS can answer with a public IP at
// registration and a cloud metadata address by dispatch time. SafeDialer
// closes that gap by checking the IP actually being connected to, after
// resolution but before the TCP handshake, on every single dispatch.
package ssrf

import (
	"fmt"
	"net"
	"strings"
)

// Blocklist decides whether an IP is safe to connect to. An explicit
// allowlist of CIDRs exists because this project's own local-dev and CI
// environments run their demo webhook receiver on loopback or a Docker
// bridge network — both of which are exactly the ranges production traffic
// needs blocked. Real deployments with legitimate internal targets (an
// enterprise customer's own VPC, say) have the same need. Leave it empty and
// the blocklist is unconditionally strict.
type Blocklist struct {
	allowed []*net.IPNet
}

// NewBlocklist parses a comma-separated list of CIDRs to exempt from the
// otherwise-strict private/loopback/link-local/multicast block. Empty input
// is valid and produces a Blocklist with no exemptions.
func NewBlocklist(allowedCIDRsCSV string) (*Blocklist, error) {
	var nets []*net.IPNet
	for _, entry := range strings.Split(allowedCIDRsCSV, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		_, ipnet, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR %q in SSRF_ALLOWED_CIDRS: %w", entry, err)
		}
		nets = append(nets, ipnet)
	}
	return &Blocklist{allowed: nets}, nil
}

// IsBlocked reports whether ip should be refused. IsPrivate/IsLoopback/
// IsLinkLocalUnicast etc. all correctly unwrap IPv4-mapped IPv6 addresses
// internally — an attacker can't bypass the IPv4 checks by writing the same
// address as ::ffff:a.b.c.d.
//
// IsLinkLocalUnicast covers 169.254.0.0/16, which includes 169.254.169.254 —
// the cloud metadata address every major provider (AWS, GCP, Azure) uses to
// serve instance credentials over plain HTTP. That's the single
// highest-value SSRF target this blocklist exists to stop.
func (b *Blocklist) IsBlocked(ip net.IP) bool {
	for _, n := range b.allowed {
		if n.Contains(ip) {
			return false
		}
	}
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified()
}
