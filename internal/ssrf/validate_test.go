package ssrf

import (
	"context"
	"testing"
)

func TestValidateURL_RejectsBadScheme(t *testing.T) {
	bl, _ := NewBlocklist("")
	if err := ValidateURL(context.Background(), bl, "ftp://example.com/hook"); err == nil {
		t.Error("expected non-http(s) scheme to be rejected")
	}
}

func TestValidateURL_RejectsMalformedURL(t *testing.T) {
	bl, _ := NewBlocklist("")
	if err := ValidateURL(context.Background(), bl, "not a url"); err == nil {
		t.Error("expected a malformed URL to be rejected")
	}
}

func TestValidateURL_RejectsLoopbackHost(t *testing.T) {
	bl, _ := NewBlocklist("") // strict: nothing exempted
	if err := ValidateURL(context.Background(), bl, "http://localhost/hook"); err == nil {
		t.Error("expected localhost (resolves to loopback) to be rejected under a strict blocklist")
	}
}

func TestValidateURL_AllowsLoopbackHostWhenExplicitlyAllowlisted(t *testing.T) {
	bl, _ := NewBlocklist("127.0.0.0/8,::1/128")
	if err := ValidateURL(context.Background(), bl, "http://localhost/hook"); err != nil {
		t.Errorf("expected localhost to be allowed once loopback is allowlisted, got: %v", err)
	}
}

func TestValidateURL_RejectsUnresolvableHost(t *testing.T) {
	bl, _ := NewBlocklist("")
	err := ValidateURL(context.Background(), bl, "http://this-host-should-never-resolve.invalid/hook")
	if err == nil {
		t.Error("expected an unresolvable host to be rejected")
	}
}
