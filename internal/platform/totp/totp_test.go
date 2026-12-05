package totp_test

import (
	"strings"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/totp"
)

// RFC 6238 appendix B test vectors (SHA-1, 8 digits) give 94287082 at
// t=59; the 6-digit code is its last six digits.
func TestCode_RFC6238Vector(t *testing.T) {
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" //nolint:gosec // RFC 6238 test vector: base32 of "12345678901234567890"
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		got, err := totp.Code(secret, time.Unix(unix, 0))
		if err != nil || got != want {
			t.Errorf("t=%d: %s %v, want %s", unix, got, err, want)
		}
	}
}

func TestVerify(t *testing.T) {
	secret, err := totp.NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, _ := totp.Code(secret, now)
	prev, _ := totp.Code(secret, now.Add(-30*time.Second))
	old, _ := totp.Code(secret, now.Add(-2*time.Minute))
	if !totp.Verify(secret, code, now) || !totp.Verify(secret, prev, now) {
		t.Fatal("current or previous code rejected")
	}
	if totp.Verify(secret, old, now) && old != code {
		t.Fatal("stale code accepted")
	}
	if totp.Verify(secret, "12345", now) {
		t.Fatal("short code accepted")
	}
	uri := totp.URI("Payment Gateway Hub", "budi@example.com", secret)
	if !strings.HasPrefix(uri, "otpauth://totp/Payment%20Gateway%20Hub:budi@example.com?") || !strings.Contains(uri, "secret="+secret) {
		t.Fatalf("uri = %s", uri)
	}
}
