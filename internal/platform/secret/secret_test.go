package secret_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/secret"
)

func k(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func TestCipher_RoundTripAndRandomNonce(t *testing.T) {
	c, err := secret.NewCipher(k(7))
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte(`{"server_key":"SB-Mid-server-abc"}`)
	a, _ := c.Encrypt(plain)
	b, _ := c.Encrypt(plain)
	if bytes.Equal(a, b) {
		t.Fatal("same plaintext should encrypt differently")
	}
	if got, err := c.Decrypt(a); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("round trip: %q %v", got, err)
	}
	a[len(a)-1] ^= 1
	if _, err := c.Decrypt(a); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
}

func TestCipher_Rotation(t *testing.T) {
	old, _ := secret.NewCipher(k(1))
	fromOld, _ := old.Encrypt([]byte("customer"))

	rotated, _ := secret.NewCipher(k(2), k(1))
	if got, err := rotated.Decrypt(fromOld); err != nil || string(got) != "customer" {
		t.Fatalf("retired key data unreadable after rotation: %v", err)
	}
	if rotated.IsCurrent(fromOld) {
		t.Fatal("old data reported as current")
	}
	fresh, _ := rotated.Encrypt([]byte("customer"))
	if !rotated.IsCurrent(fresh) {
		t.Fatal("new data not on the current key")
	}
	if _, err := old.Decrypt(fresh); err == nil {
		t.Fatal("data under the new key decrypted with only the old key")
	}
}

func TestCipher_ReadsCiphertextFromBeforeKeyIDs(t *testing.T) {
	// The format before rotation: nonce || sealed, no header.
	c, _ := secret.NewCipher(k(9))
	legacy := legacySeal(t, k(9), []byte("old secret"))
	if got, err := c.Decrypt(legacy); err != nil || string(got) != "old secret" {
		t.Fatalf("legacy ciphertext: %q %v", got, err)
	}
}

func TestCipher_StringsAndIndex(t *testing.T) {
	c, _ := secret.NewCipher(k(3))
	enc, _ := c.EncryptString("budi@example.com")
	if enc == "budi@example.com" || enc[:4] != "enc:" {
		t.Fatalf("not encrypted: %q", enc)
	}
	if got, _ := c.DecryptString(enc); got != "budi@example.com" {
		t.Fatalf("decrypt string: %q", got)
	}
	if got, _ := c.DecryptString("plain legacy"); got != "plain legacy" {
		t.Fatal("legacy plaintext not passed through")
	}
	if e, _ := c.EncryptString(""); e != "" {
		t.Fatal("empty string encrypted")
	}
	first, again := c.Index("x"), c.Index("x")
	if first != again || first == c.Index("y") || c.Index("") != "" {
		t.Fatal("index not deterministic and keyed")
	}
	other, _ := secret.NewCipher(k(4))
	if other.Index("x") == c.Index("x") {
		t.Fatal("index doesn't depend on the key")
	}
	if !c.StringIsCurrent(enc) || c.StringIsCurrent("plain") || !c.StringIsCurrent("") {
		t.Fatal("StringIsCurrent wrong")
	}
}

func TestNewCipherFromBase64(t *testing.T) {
	cur := base64.StdEncoding.EncodeToString(k(5))
	old := base64.StdEncoding.EncodeToString(k(6))
	if _, err := secret.NewCipherFromBase64(cur, " "+old+" ,"); err != nil {
		t.Fatal(err)
	}
	if _, err := secret.NewCipherFromBase64("not-base64!", ""); err == nil {
		t.Fatal("bad key accepted")
	}
	if _, err := secret.NewCipherFromBase64(base64.StdEncoding.EncodeToString(k(5)[:16]), ""); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestUnwrapWithVault(t *testing.T) {
	dataKey := base64.StdEncoding.EncodeToString(k(8)) // what `openssl rand -base64 32` prints
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/v1/transit/decrypt/hub" || r.Header.Get("X-Vault-Token") != "s.token" || in["ciphertext"] != "vault:v1:abc" {
			http.Error(w, `{"errors":["permission denied"]}`, http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"plaintext": base64.StdEncoding.EncodeToString([]byte(dataKey))}})
	}))
	defer srv.Close()

	key, err := secret.UnwrapWithVault(context.Background(), srv.Client(), srv.URL, "s.token", "hub", "vault:v1:abc")
	if err != nil || !bytes.Equal(key, k(8)) {
		t.Fatalf("unwrap: %v", err)
	}
	if _, err := secret.UnwrapWithVault(context.Background(), srv.Client(), srv.URL, "wrong", "hub", "vault:v1:abc"); err == nil {
		t.Fatal("vault error not reported")
	}
}
