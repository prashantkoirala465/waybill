package auth

import "testing"

func TestGenerateAndParseAPIKey_RoundTrip(t *testing.T) {
	generated, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	keyID, secretPart, ok := ParseAPIKey(generated.FullKey)
	if !ok {
		t.Fatal("expected ParseAPIKey to succeed on a freshly generated key")
	}
	if keyID != generated.KeyID {
		t.Errorf("keyID = %q, want %q", keyID, generated.KeyID)
	}
	if secretPart != generated.SecretPart {
		t.Errorf("secretPart = %q, want %q", secretPart, generated.SecretPart)
	}
}

func TestParseAPIKey_Malformed(t *testing.T) {
	cases := []string{
		"",
		"not-a-key-at-all",
		"wbk_live_",
		"wbk_live_onlykeyid",
		"wbk_live_.onlysecret",
		"wbk_live_keyid.",
		"wrong_prefix_keyid.secret",
	}
	for _, in := range cases {
		t.Run(in, func(t *testing.T) {
			if _, _, ok := ParseAPIKey(in); ok {
				t.Errorf("expected ParseAPIKey(%q) to fail", in)
			}
		})
	}
}

func TestHashAndVerifySecret(t *testing.T) {
	hashed := HashSecret("my-secret", "pepper")
	if !VerifySecret("my-secret", "pepper", hashed) {
		t.Error("expected VerifySecret to succeed with the correct secret and pepper")
	}
	if VerifySecret("wrong-secret", "pepper", hashed) {
		t.Error("expected VerifySecret to fail with the wrong secret")
	}
	if VerifySecret("my-secret", "wrong-pepper", hashed) {
		t.Error("expected VerifySecret to fail with the wrong pepper")
	}
}

func TestGenerateAPIKey_Unique(t *testing.T) {
	first, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	second, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first.FullKey == second.FullKey {
		t.Error("expected two generated keys to differ")
	}
}
