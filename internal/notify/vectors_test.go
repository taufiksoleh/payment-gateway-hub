package notify_test

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/notify"
)

// TestSDKVectors keeps sdk/testdata/webhook-vectors.json, which every SDK
// tests against, in step with the signer.
func TestSDKVectors(t *testing.T) {
	raw, err := os.ReadFile("../../sdk/testdata/webhook-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Secret    string `json:"secret"`
		Body      string `json:"body"`
		Timestamp int64  `json:"timestamp"`
		Header    string `json:"header"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if got := notify.Sign(v.Secret, time.Unix(v.Timestamp, 0), []byte(v.Body)); got != v.Header {
		t.Fatalf("signer gives %s, vectors say %s", got, v.Header)
	}
}
