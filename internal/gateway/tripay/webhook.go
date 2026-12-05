package tripay

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

type callback struct {
	Reference       string  `json:"reference"`
	MerchantRef     string  `json:"merchant_ref"`
	Status          string  `json:"status"`
	IsClosedPayment int     `json:"is_closed_payment"`
	PaidAt          flexInt `json:"paid_at"`
}

// ParseWebhook verifies X-Callback-Signature, an HMAC-SHA256 of the raw body
// keyed with the private key, then reads a payment_status callback.
func (g *Gateway) ParseWebhook(_ context.Context, cred domain.GatewayCredential, req gateway.WebhookRequest) (*gateway.WebhookEvent, error) {
	got := strings.ToLower(strings.TrimSpace(req.Headers.Get(SignatureHeader)))
	want := hmacHex(cred.Secret(SecretPrivateKey), string(req.Body))
	if got == "" || cred.Secret(SecretPrivateKey) == "" || !hmac.Equal([]byte(got), []byte(want)) {
		return nil, domain.ErrInvalidSignature
	}
	if ev := req.Headers.Get(eventHeader); ev != "" && ev != "payment_status" {
		return nil, gateway.ErrEventIgnored
	}

	var cb callback
	if err := json.Unmarshal(req.Body, &cb); err != nil {
		return nil, fmt.Errorf("%w: tripay callback: %w", domain.ErrInvalidInput, err)
	}
	// Open payments (reusable pay codes) aren't created by the hub.
	if cb.IsClosedPayment != 1 || cb.MerchantRef == "" {
		return nil, gateway.ErrEventIgnored
	}
	status := mapStatus(cb.Status)
	if status == domain.StatusPending {
		return nil, gateway.ErrEventIgnored
	}
	ev := &gateway.WebhookEvent{PaymentID: cb.MerchantRef, ProviderRef: cb.Reference, Status: status}
	if status == domain.StatusPaid {
		ev.PaidAt = cb.PaidAt.time()
	}
	return ev, nil
}
