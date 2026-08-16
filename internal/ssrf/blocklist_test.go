package ssrf

import (
	"net"
	"testing"
)

func TestBlocklist_BlocksPrivateAndReservedRanges(t *testing.T) {
	bl, err := NewBlocklist("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	blocked := []string{
		"127.0.0.1",        // loopback
		"127.0.0.53",       // loopback range, not just .1
		"10.0.0.1",         // RFC1918
		"172.16.0.1",       // RFC1918
		"172.31.255.255",   // RFC1918, top of range
		"192.168.1.1",      // RFC1918
		"169.254.169.254",  // cloud metadata endpoint — the whole reason this package exists
		"169.254.0.1",      // link-local
		"224.0.0.1",        // multicast
		"0.0.0.0",          // unspecified
		"::1",              // IPv6 loopback
		"fc00::1",          // IPv6 unique local (RFC4193)
		"fe80::1",          // IPv6 link-local
		"::ffff:127.0.0.1", // IPv4-mapped IPv6 loopback — must not bypass the IPv4 check
		"::ffff:169.254.169.254",
	}
	for _, addr := range blocked {
		t.Run(addr, func(t *testing.T) {
			ip := net.ParseIP(addr)
			if ip == nil {
				t.Fatalf("test bug: %q did not parse as an IP", addr)
			}
			if !bl.IsBlocked(ip) {
				t.Errorf("expected %s to be blocked", addr)
			}
		})
	}
}

func TestBlocklist_AllowsPublicAddresses(t *testing.T) {
	bl, err := NewBlocklist("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"93.184.216.34", // example.com's long-standing address
		"2606:4700:4700::1111",
	}
	for _, addr := range allowed {
		t.Run(addr, func(t *testing.T) {
			ip := net.ParseIP(addr)
			if ip == nil {
				t.Fatalf("test bug: %q did not parse as an IP", addr)
			}
			if bl.IsBlocked(ip) {
				t.Errorf("expected %s to be allowed", addr)
			}
		})
	}
}

func TestBlocklist_ExplicitAllowlistOverridesPrivateBlock(t *testing.T) {
	bl, err := NewBlocklist("127.0.0.0/8, 172.16.0.0/12")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if bl.IsBlocked(net.ParseIP("127.0.0.1")) {
		t.Error("127.0.0.1 should be allowed once 127.0.0.0/8 is in the allowlist")
	}
	if bl.IsBlocked(net.ParseIP("172.17.0.5")) {
		t.Error("172.17.0.5 should be allowed once 172.16.0.0/12 is in the allowlist")
	}
	// Not everything private is exempted just because *something* is allowlisted.
	if !bl.IsBlocked(net.ParseIP("192.168.1.1")) {
		t.Error("192.168.1.1 should still be blocked — it's not in the allowlist")
	}
	if !bl.IsBlocked(net.ParseIP("169.254.169.254")) {
		t.Error("cloud metadata address should still be blocked regardless of an unrelated allowlist")
	}
}

func TestNewBlocklist_RejectsInvalidCIDR(t *testing.T) {
	if _, err := NewBlocklist("not-a-cidr"); err == nil {
		t.Fatal("expected an error for an invalid CIDR entry")
	}
}
