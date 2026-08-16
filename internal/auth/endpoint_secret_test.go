package auth

import "testing"

func TestGenerateEndpointSecret(t *testing.T) {
	first, err := GenerateEndpointSecret()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(first) <= len(EndpointSecretPrefix) {
		t.Fatalf("secret %q too short to contain random material", first)
	}
	if first[:len(EndpointSecretPrefix)] != EndpointSecretPrefix {
		t.Fatalf("secret %q missing prefix %q", first, EndpointSecretPrefix)
	}

	second, err := GenerateEndpointSecret()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first == second {
		t.Error("expected two generated secrets to differ")
	}
}
