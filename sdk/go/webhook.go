package hub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader carries the hub's webhook signature.
const SignatureHeader = "X-Hub-Signature"

// DefaultTolerance is how old (or how far in the future) a webhook's
// timestamp may be.
const DefaultTolerance = 5 * time.Minute

// ErrInvalidSignature is returned for any webhook that fails verification.
var ErrInvalidSignature = errors.New("hub: invalid webhook signature")

// Event is a webhook the hub sends: payment.paid, payment.refunded and so on.
// Events can arrive more than once; de-duplicate on ID.
type Event struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	Data      Payment   `json:"data"`
}

// VerifyWebhook checks the X-Hub-Signature header against the raw request
// body and returns the event. Pass the body exactly as received.
func VerifyWebhook(body []byte, header, secret string) (*Event, error) {
	return VerifyWebhookAt(body, header, secret, DefaultTolerance, time.Now())
}

// VerifyWebhookAt is VerifyWebhook with an explicit tolerance and clock.
func VerifyWebhookAt(body []byte, header, secret string, tolerance time.Duration, now time.Time) (*Event, error) {
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return nil, ErrInvalidSignature
	}
	if age := now.Sub(time.Unix(unix, 0)); age > tolerance || age < -tolerance {
		return nil, ErrInvalidSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	want := mac.Sum(nil)
	ok := false
	for _, s := range sigs {
		got, err := hex.DecodeString(s)
		if err == nil && hmac.Equal(got, want) {
			ok = true
		}
	}
	if !ok {
		return nil, ErrInvalidSignature
	}
	var e Event
	if err := json.Unmarshal(body, &e); err != nil {
		return nil, err
	}
	return &e, nil
}
