package duitku

import (
	"context"
	"crypto/hmac"
	"fmt"
	"net/url"
	"strings"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

// ParseWebhook verifies a form-encoded callback. Its signature (version 2,
// matching the inquiry's signatureVersion) is HMAC-SHA256 keyed with the API
// key over merchantCode + amount + merchantOrderId + reference + paymentCode
// + resultCode + publisherOrderId.
func (g *Gateway) ParseWebhook(_ context.Context, cred domain.GatewayCredential, req gateway.WebhookRequest) (*gateway.WebhookEvent, error) {
	form, err := url.ParseQuery(string(req.Body))
	if err != nil {
		return nil, fmt.Errorf("%w: duitku callback: %w", domain.ErrInvalidInput, err)
	}
	apiKey, merchantCode := cred.Secret(SecretAPIKey), cred.Secret(SecretMerchantCode)
	got := strings.ToLower(strings.TrimSpace(form.Get("signature")))
	want := sign(apiKey, form.Get("merchantCode")+form.Get("amount")+form.Get("merchantOrderId")+
		form.Get("reference")+form.Get("paymentCode")+form.Get("resultCode")+form.Get("publisherOrderId"))
	if got == "" || apiKey == "" || !hmac.Equal([]byte(got), []byte(want)) {
		return nil, domain.ErrInvalidSignature
	}
	// A valid signature from another of the merchant's Duitku projects
	// can't happen with one API key per project, but check anyway.
	if form.Get("merchantCode") != merchantCode {
		return nil, domain.ErrInvalidSignature
	}

	ev := &gateway.WebhookEvent{PaymentID: form.Get("merchantOrderId"), ProviderRef: form.Get("reference")}
	switch form.Get("resultCode") {
	case "00":
		ev.Status = domain.StatusPaid
	case "01":
		ev.Status = domain.StatusFailed
	default:
		return nil, gateway.ErrEventIgnored
	}
	if ev.PaymentID == "" {
		return nil, gateway.ErrEventIgnored
	}
	return ev, nil
}
