// Package testgw is the hub's built-in test provider, "test". It needs no
// vendor account and moves no money: payments stay pending until the
// merchant simulates an outcome with POST /v1/payments/{id}/simulate (or the
// console), and every other part of the hub (routing, webhooks, refunds,
// links, recurring charges) works as with a real provider.
//
// Magic amounts let merchants test failure handling:
//   - an amount ending in 999 fails at creation as a provider outage (503),
//     so routing fails over to the next provider;
//   - an amount ending in 998 is declined at creation.
package testgw

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

// Provider is the test provider's name.
const Provider domain.Provider = "test"

type Gateway struct{ now func() time.Time }

// New returns the test provider.
func New() *Gateway { return &Gateway{now: time.Now} }

var (
	_ gateway.Gateway  = (*Gateway)(nil)
	_ gateway.Refunder = (*Gateway)(nil)
	_ gateway.Charger  = (*Gateway)(nil)
)

func (g *Gateway) Provider() domain.Provider { return Provider }

// ValidateCredentials accepts sandbox credentials only: the test provider
// must never stand in for a production account. Secrets are not needed.
func (g *Gateway) ValidateCredentials(cred domain.GatewayCredential) error {
	if cred.Environment != domain.EnvironmentSandbox {
		return domain.Invalid("environment", "must be sandbox for the test provider")
	}
	return nil
}

// ref derives a stable provider reference from the hub's payment id.
func ref(paymentID string) string {
	sum := sha256.Sum256([]byte(paymentID))
	return "test_" + hex.EncodeToString(sum[:8])
}

// digits returns n decimal digits derived from s, for VA numbers and codes.
func digits(s string, n int) string {
	sum := sha256.Sum256([]byte(s))
	out := make([]byte, n)
	for i := range out {
		out[i] = '0' + sum[i]%10
	}
	return string(out)
}

func (g *Gateway) CreatePayment(_ context.Context, _ domain.GatewayCredential, req gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	switch req.Amount % 1000 {
	case 999:
		return nil, &gateway.ProviderError{Provider: Provider, StatusCode: 503, Message: "simulated outage (amount ends in 999)"}
	case 998:
		return &gateway.CreatePaymentResult{ProviderRef: ref(req.PaymentID), Status: domain.StatusFailed, FailureReason: domain.FailureDeclined}, nil
	}
	expires := req.ExpiresAt
	if expires.IsZero() {
		expires = g.now().Add(24 * time.Hour)
	}
	res := &gateway.CreatePaymentResult{ProviderRef: ref(req.PaymentID), Status: domain.StatusPending, ExpiresAt: expires}
	switch req.Method {
	case domain.MethodVirtualAccount:
		res.Action.VirtualAccountNumber = "8808" + digits(req.PaymentID, 12)
	case domain.MethodQRIS:
		res.Action.QRString = "00020101021226TESTMODE" + digits(req.PaymentID, 16) + "5303360540" + strconv.FormatInt(req.Amount, 10) + "5802ID6304TEST"
	case domain.MethodRetailOutlet:
		res.Action.PaymentCode = "TEST" + digits(req.PaymentID, 8)
	case domain.MethodEWallet, domain.MethodCard:
		// No hosted page: test payments are completed by simulation.
	}
	if req.SaveMethod {
		res.MethodToken = "test_pm_" + digits(req.CustomerRef+req.PaymentID, 12)
	}
	return res, nil
}

// GetStatus always reports pending: outcomes are applied by simulation,
// and the hub ignores a pending status for a finished payment.
func (g *Gateway) GetStatus(_ context.Context, _ domain.GatewayCredential, r gateway.PaymentRef) (*gateway.StatusResult, error) {
	return &gateway.StatusResult{ProviderRef: r.ProviderRef, Status: domain.StatusPending}, nil
}

// ParseWebhook rejects every request: the test provider sends no webhooks.
func (g *Gateway) ParseWebhook(context.Context, domain.GatewayCredential, gateway.WebhookRequest) (*gateway.WebhookEvent, error) {
	return nil, domain.ErrInvalidSignature
}

func (g *Gateway) Refund(_ context.Context, _ domain.GatewayCredential, req gateway.RefundRequest) (*gateway.RefundResult, error) {
	return &gateway.RefundResult{ProviderRef: "test_rf_" + digits(req.RefundID, 12)}, nil
}

// Charge succeeds at once, like an e-wallet with enough balance; an amount
// ending in 998 is declined.
func (g *Gateway) Charge(_ context.Context, _ domain.GatewayCredential, req gateway.ChargeRequest) (*gateway.CreatePaymentResult, error) {
	if req.MethodToken == "" {
		return nil, fmt.Errorf("%w: no saved method", domain.ErrInvalidInput)
	}
	if req.Amount%1000 == 998 {
		return &gateway.CreatePaymentResult{ProviderRef: ref(req.PaymentID), Status: domain.StatusFailed, FailureReason: domain.FailureInsufficientBalance}, nil
	}
	return &gateway.CreatePaymentResult{ProviderRef: ref(req.PaymentID), Status: domain.StatusPaid}, nil
}
