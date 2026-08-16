package dispatch

import (
	"testing"
	"time"
)

func TestSignAndVerify_RoundTrip(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"id":"evt_1","type":"order.created","data":{}}`)

	header := Sign("del_1", body, "whsec_secret", now)
	if !Verify(header, "del_1", body, "whsec_secret") {
		t.Fatal("expected Verify to accept a signature Sign just produced")
	}
}

func TestVerify_RejectsTamperedBody(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	header := Sign("del_1", body, "whsec_secret", now)

	tampered := []byte(`{"id":"evt_2"}`)
	if Verify(header, "del_1", tampered, "whsec_secret") {
		t.Fatal("expected Verify to reject a body that doesn't match the signature")
	}
}

func TestVerify_RejectsWrongSecret(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	header := Sign("del_1", body, "whsec_correct", now)

	if Verify(header, "del_1", body, "whsec_wrong") {
		t.Fatal("expected Verify to reject the wrong secret")
	}
}

func TestVerify_RejectsWrongDeliveryID(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	header := Sign("del_1", body, "whsec_secret", now)

	if Verify(header, "del_2", body, "whsec_secret") {
		t.Fatal("expected Verify to reject a signature checked against the wrong delivery id")
	}
}

func TestVerify_RejectsMalformedHeader(t *testing.T) {
	cases := []string{"", "garbage", "t=123", "v1=abc", "t=,v1="}
	for _, header := range cases {
		t.Run(header, func(t *testing.T) {
			if Verify(header, "del_1", []byte("body"), "secret") {
				t.Errorf("expected Verify(%q) to reject a malformed header", header)
			}
		})
	}
}
