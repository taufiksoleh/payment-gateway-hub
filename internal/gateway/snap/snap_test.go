package snap_test

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/snap"
)

func TestTimestamp(t *testing.T) {
	ts := snap.Timestamp(time.Date(2026, 12, 5, 10, 0, 0, 0, time.FixedZone("WIB", 7*3600)))
	if ts != "2026-12-05T10:00:00+07:00" {
		t.Fatalf("timestamp = %s", ts)
	}
}

func TestTransactionSignature(t *testing.T) {
	body := []byte(`{ "partnerReferenceNo": "pay_1",
	   "amount": {"value": "10000.00", "currency": "IDR"} }`)
	ts := "2026-12-05T10:00:00+07:00"
	s, err := snap.TransactionStringToSign("post", "/v1.0/transfer-va/create-va", "tok", body, ts)
	if err != nil {
		t.Fatal(err)
	}
	min := `{"partnerReferenceNo":"pay_1","amount":{"value":"10000.00","currency":"IDR"}}`
	sum := sha256.Sum256([]byte(min))
	want := "POST:/v1.0/transfer-va/create-va:tok:" + hex.EncodeToString(sum[:]) + ":" + ts
	if s != want {
		t.Fatalf("string to sign:\n got %s\nwant %s", s, want)
	}

	sig, _ := snap.TransactionSignature("secret", "POST", "/v1.0/transfer-va/create-va", "tok", body, ts)
	mac := hmac.New(sha512.New, []byte("secret"))
	mac.Write([]byte(want))
	if sig != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("HMAC-SHA512 signature mismatch")
	}
	if _, err := snap.TransactionStringToSign("GET", "/x", "tok", nil, ts); err != nil {
		t.Fatalf("empty body: %v", err)
	}
	if _, err := snap.TransactionStringToSign("POST", "/x", "tok", []byte("not json"), ts); err == nil {
		t.Fatal("non-JSON body accepted")
	}
}

func TestAsymmetricSignatures(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	ts := snap.Timestamp(time.Now())

	sig, err := snap.AccessTokenSignature(key, "client-key", ts)
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.VerifyAccessTokenSignature(&key.PublicKey, "client-key", ts, sig); err != nil {
		t.Fatal(err)
	}
	if err := snap.VerifyAccessTokenSignature(&key.PublicKey, "other", ts, sig); err == nil {
		t.Fatal("signature verified for another client key")
	}

	body := []byte(`{"virtualAccountNo": "8800123"}`)
	nsig, _ := snap.SignNotification(key, "POST", "/notify", body, ts)
	if err := snap.VerifyNotification(&key.PublicKey, "POST", "/notify", []byte(`{"virtualAccountNo":"8800123"}`), ts, nsig); err != nil {
		t.Fatalf("minified body must verify the same: %v", err)
	}
	if err := snap.VerifyNotification(&key.PublicKey, "POST", "/notify", []byte(`{"virtualAccountNo":"9"}`), ts, nsig); err == nil {
		t.Fatal("tampered notification verified")
	}
}

func TestParseKeys(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(key)
	for name, block := range map[string]*pem.Block{
		"pkcs1": {Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
		"pkcs8": {Type: "PRIVATE KEY", Bytes: pkcs8},
	} {
		if _, err := snap.ParsePrivateKey(string(pem.EncodeToMemory(block))); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	pkix, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if _, err := snap.ParsePublicKey(string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkix}))); err != nil {
		t.Fatal(err)
	}
	if _, err := snap.ParsePrivateKey("nope"); err == nil {
		t.Fatal("non-PEM accepted")
	}
}
