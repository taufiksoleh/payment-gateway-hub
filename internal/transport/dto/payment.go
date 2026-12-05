// Package dto holds the JSON shapes shared by the REST API and outbound
// webhooks, so both render payments identically.
package dto

import (
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type Payment struct {
	ID             string `json:"id"`
	OrderID        string `json:"order_id"`
	Provider       string `json:"provider"`
	ProviderRef    string `json:"provider_ref,omitempty"`
	Method         string `json:"method"`
	Channel        string `json:"channel"`
	Amount         int64  `json:"amount"`
	Currency       string `json:"currency"`
	RefundedAmount int64  `json:"refunded_amount"`
	PendingRefund  int64  `json:"pending_refund_amount,omitempty"`
	// ProviderAttempts lists providers that failed before Provider took the
	// payment (failover).
	ProviderAttempts []ProviderAttempt `json:"provider_attempts,omitempty"`
	Status           string            `json:"status"`
	FailureReason    string            `json:"failure_reason,omitempty"`
	Description      string            `json:"description,omitempty"`
	Customer         *Customer         `json:"customer,omitempty"`
	// EstimatedFee is the provider fee the merchant's fee schedule predicts.
	EstimatedFee *int64 `json:"estimated_fee,omitempty"`
	// SavedMethodID is the saved payment method this payment saved or charged.
	SavedMethodID string `json:"saved_method_id,omitempty"`
	// LinkID is the payment link the customer paid through.
	LinkID string `json:"link_id,omitempty"`
	// StatusURL is the customer's status page. API responses only: send it
	// to the customer, who can follow the payment there.
	StatusURL string     `json:"status_url,omitempty"`
	Action    Action     `json:"action"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	PaidAt    *time.Time `json:"paid_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type ProviderAttempt struct {
	Provider string    `json:"provider"`
	Error    string    `json:"error"`
	At       time.Time `json:"at"`
}

type Customer struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
	Phone string `json:"phone,omitempty"`
}

type Action struct {
	VirtualAccountNumber string `json:"virtual_account_number,omitempty"`
	BillerCode           string `json:"biller_code,omitempty"`
	QRString             string `json:"qr_string,omitempty"`
	QRImageURL           string `json:"qr_image_url,omitempty"`
	RedirectURL          string `json:"redirect_url,omitempty"`
	DeepLinkURL          string `json:"deep_link_url,omitempty"`
	PaymentCode          string `json:"payment_code,omitempty"`
}

func FromPayment(p domain.Payment) Payment {
	out := Payment{
		ID:             p.ID,
		OrderID:        p.OrderID,
		Provider:       string(p.Provider),
		ProviderRef:    p.ProviderRef,
		Method:         string(p.Method),
		Channel:        string(p.Channel),
		Amount:         p.Amount,
		Currency:       p.Currency,
		RefundedAmount: p.RefundedAmount,
		PendingRefund:  p.PendingRefundAmount,
		Status:         string(p.Status),
		FailureReason:  p.FailureReason,
		Description:    p.Description,
		LinkID:         p.LinkID,
		SavedMethodID:  p.SavedMethodID,
		EstimatedFee:   p.EstimatedFee,
		Action:         Action(p.Action),
		PaidAt:         p.PaidAt,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
	}
	for _, a := range p.ProviderAttempts {
		out.ProviderAttempts = append(out.ProviderAttempts, ProviderAttempt{Provider: string(a.Provider), Error: a.Error, At: a.At})
	}
	if p.Customer != (domain.Customer{}) {
		c := Customer(p.Customer)
		out.Customer = &c
	}
	if !p.ExpiresAt.IsZero() {
		t := p.ExpiresAt
		out.ExpiresAt = &t
	}
	return out
}

// Event is the body of an outbound webhook.
type Event struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	Data      Payment   `json:"data"`
}
