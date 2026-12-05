// Package gateway defines the interface every payment provider adapter
// implements, plus helpers shared by the adapters. To add a provider, create
// internal/gateway/<vendor> and register it in internal/app.
package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// ErrEventIgnored is returned by ParseWebhook for a validly signed
// notification the hub does not act on. The hub still answers 200 so the
// provider stops retrying.
var ErrEventIgnored = errors.New("webhook event ignored")

type Gateway interface {
	Provider() domain.Provider

	// ValidateCredentials checks that every required secret is present
	// without calling the provider.
	ValidateCredentials(cred domain.GatewayCredential) error

	CreatePayment(ctx context.Context, cred domain.GatewayCredential, req CreatePaymentRequest) (*CreatePaymentResult, error)
	GetStatus(ctx context.Context, cred domain.GatewayCredential, ref PaymentRef) (*StatusResult, error)

	// ParseWebhook verifies the signature (domain.ErrInvalidSignature if it
	// does not match) and normalizes the notification.
	ParseWebhook(ctx context.Context, cred domain.GatewayCredential, req WebhookRequest) (*WebhookEvent, error)
}

// Charger is implemented by adapters that can save a customer's payment
// method (CreatePaymentRequest.SaveMethod) and charge it later without the
// customer, for subscriptions and other recurring payments.
type Charger interface {
	Charge(ctx context.Context, cred domain.GatewayCredential, req ChargeRequest) (*CreatePaymentResult, error)
}

// ChargeRequest charges a saved payment method.
type ChargeRequest struct {
	PaymentID   string // the provider's order reference, as in CreatePaymentRequest
	MethodToken string // from CreatePaymentResult.MethodToken
	Amount      int64
	Currency    string
	Description string
}

// Acknowledger is implemented by adapters whose vendor expects a particular
// JSON answer to a notification, rather than any 200. Acknowledge is called
// only after the notification was handled (or validly ignored).
type Acknowledger interface {
	Acknowledge(req WebhookRequest) any
}

// Refunder is implemented by adapters whose provider supports API refunds.
type Refunder interface {
	Refund(ctx context.Context, cred domain.GatewayCredential, req RefundRequest) (*RefundResult, error)
}

type CreatePaymentRequest struct {
	PaymentID   string // sent to the provider as its order reference
	Amount      int64
	Currency    string
	Method      domain.Method
	Channel     domain.Channel
	Description string
	Customer    domain.Customer
	ExpiresAt   time.Time // zero: provider default
	ReturnURL   string    // where hosted and e-wallet flows send the customer back
	// NotifyURL is this payment's vendor notification URL on the hub, for
	// vendors that take it per request (Duitku, Tripay). Empty when the
	// hub's public URL is unknown.
	NotifyURL string

	// SaveMethod asks the provider to keep the payment method for later
	// charges (Charger adapters only); CustomerRef is the merchant's own id
	// for the customer.
	SaveMethod  bool
	CustomerRef string
}

type CreatePaymentResult struct {
	ProviderRef   string
	Status        domain.Status
	FailureReason string // one of the domain.Failure* reasons, when Status failed
	Action        domain.PaymentAction
	ExpiresAt     time.Time
	// MethodToken is the provider's id for the saved payment method, when
	// SaveMethod was requested.
	MethodToken string
}

// PaymentRef carries both ids; each adapter uses the one its API needs.
type PaymentRef struct {
	PaymentID   string
	ProviderRef string
}

type StatusResult struct {
	ProviderRef   string
	Status        domain.Status
	FailureReason string // one of the domain.Failure* reasons, when Status failed
	PaidAt        *time.Time
}

// WebhookPath is where a merchant's notifications from provider p arrive.
func WebhookPath(p domain.Provider, merchantID string) string {
	return "/webhooks/" + string(p) + "/" + merchantID
}

type WebhookRequest struct {
	Path    string // some signatures cover the request path (DOKU)
	Headers http.Header
	Body    []byte
}

type WebhookEvent struct {
	PaymentID     string
	ProviderRef   string
	Status        domain.Status
	FailureReason string // one of the domain.Failure* reasons, when Status failed
	PaidAt        *time.Time
}

type RefundRequest struct {
	RefundID string // provider idempotency key: resending the same id must not refund twice
	Ref      PaymentRef
	Amount   int64
	Reason   string
}

type RefundResult struct {
	ProviderRef string
}
