package password_test

import (
	"strings"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/password"
)

func TestHashAndVerify(t *testing.T) {
	h, err := password.Hash("correct horse battery")
	if err != nil || !strings.HasPrefix(h, "pbkdf2-sha256$600000$") {
		t.Fatalf("hash: %q %v", h, err)
	}
	if ok, _ := password.Verify(h, "correct horse battery"); !ok {
		t.Fatal("right password rejected")
	}
	if ok, _ := password.Verify(h, "correct horse batterY"); ok {
		t.Fatal("wrong password accepted")
	}
	if h2, _ := password.Hash("correct horse battery"); h2 == h {
		t.Fatal("hashes not salted")
	}
	if _, err := password.Hash("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := password.Verify("md5$x", "x"); err == nil {
		t.Fatal("unknown format accepted")
	}
}
