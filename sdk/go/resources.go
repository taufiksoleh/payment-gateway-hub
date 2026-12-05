package hub

import (
	"context"
	"encoding/json"
	"time"
)

// Payment is a payment as the API returns it.
type Payment struct {
	ID                  string            `json:"id"`
	OrderID             string            `json:"order_id"`
	Provider            string            `json:"provider"`
	ProviderRef         string            `json:"provider_ref,omitempty"`
	Method              string            `json:"method"`
	Channel             string            `json:"channel"`
	Amount              int64             `json:"amount"`
	Currency            string            `json:"currency"`
	RefundedAmount      int64             `json:"refunded_amount"`
	PendingRefundAmount int64             `json:"pending_refund_amount,omitempty"`
	ProviderAttempts    []ProviderAttempt `json:"provider_attempts,omitempty"`
	// Status is pending, paid, failed, expired, cancelled,
	// partially_refunded or refunded.
	Status        string     `json:"status"`
	FailureReason string     `json:"failure_reason,omitempty"`
	Description   string     `json:"description,omitempty"`
	Customer      *Customer  `json:"customer,omitempty"`
	EstimatedFee  *int64     `json:"estimated_fee,omitempty"`
	SavedMethodID string     `json:"saved_method_id,omitempty"`
	LinkID        string     `json:"link_id,omitempty"`
	StatusURL     string     `json:"status_url,omitempty"`
	Action        Action     `json:"action"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	PaidAt        *time.Time `json:"paid_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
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

// Action tells the customer how to pay.
type Action struct {
	VirtualAccountNumber string `json:"virtual_account_number,omitempty"`
	BillerCode           string `json:"biller_code,omitempty"`
	QRString             string `json:"qr_string,omitempty"`
	QRImageURL           string `json:"qr_image_url,omitempty"`
	RedirectURL          string `json:"redirect_url,omitempty"`
	DeepLinkURL          string `json:"deep_link_url,omitempty"`
	PaymentCode          string `json:"payment_code,omitempty"`
}

// CreatePayment opens a payment. Leave Provider empty to let routing pick.
type CreatePayment struct {
	OrderID           string     `json:"order_id"`
	Provider          string     `json:"provider,omitempty"`
	Method            string     `json:"method"`
	Channel           string     `json:"channel"`
	Amount            int64      `json:"amount"`
	Currency          string     `json:"currency,omitempty"`
	Description       string     `json:"description,omitempty"`
	Customer          *Customer  `json:"customer,omitempty"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	ReturnURL         string     `json:"return_url,omitempty"`
	SavePaymentMethod bool       `json:"save_payment_method,omitempty"`
	CustomerRef       string     `json:"customer_ref,omitempty"`
}

func (c *Client) CreatePayment(ctx context.Context, in CreatePayment, opts ...RequestOption) (*Payment, error) {
	var p Payment
	return &p, c.do(ctx, "POST", "/v1/payments", in, &p, opts...)
}

func (c *Client) GetPayment(ctx context.Context, id string) (*Payment, error) {
	var p Payment
	return &p, c.do(ctx, "GET", "/v1/payments/"+esc(id), nil, &p)
}

// PaymentFilter narrows ListPayments; zero fields don't filter. Dates are
// YYYY-MM-DD.
type PaymentFilter struct {
	Status, Provider, Method, OrderID string
	CreatedFrom, CreatedTo            string
	Limit                             int
	Cursor                            string
}

type PaymentPage struct {
	Payments   []Payment `json:"payments"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

// ListPayments returns a page, newest first; pass NextCursor as Cursor for
// the next one.
func (c *Client) ListPayments(ctx context.Context, f PaymentFilter) (*PaymentPage, error) {
	var page PaymentPage
	q := query("status", f.Status, "provider", f.Provider, "method", f.Method, "order_id", f.OrderID,
		"created_from", f.CreatedFrom, "created_to", f.CreatedTo, "limit", itoa(f.Limit), "cursor", f.Cursor)
	return &page, c.do(ctx, "GET", "/v1/payments"+q, nil, &page)
}

// Refund refunds amount (zero: everything refundable).
func (c *Client) Refund(ctx context.Context, paymentID string, amount int64, reason string, opts ...RequestOption) (*Payment, error) {
	var p Payment
	in := map[string]any{}
	if amount > 0 {
		in["amount"] = amount
	}
	if reason != "" {
		in["reason"] = reason
	}
	return &p, c.do(ctx, "POST", "/v1/payments/"+esc(paymentID)+"/refunds", in, &p, opts...)
}

// SyncPayment pulls the latest status from the vendor.
func (c *Client) SyncPayment(ctx context.Context, id string) (*Payment, error) {
	var p Payment
	return &p, c.do(ctx, "POST", "/v1/payments/"+esc(id)+"/sync", nil, &p)
}

// SimulatePayment settles a test-provider payment (test mode): status is
// paid, failed, expired or cancelled.
func (c *Client) SimulatePayment(ctx context.Context, id, status, failureReason string) (*Payment, error) {
	var p Payment
	in := map[string]string{"status": status}
	if failureReason != "" {
		in["failure_reason"] = failureReason
	}
	return &p, c.do(ctx, "POST", "/v1/payments/"+esc(id)+"/simulate", in, &p)
}

// PaymentLink is a shareable checkout page.
type PaymentLink struct {
	ID              string        `json:"id"`
	URL             string        `json:"url"`
	Status          string        `json:"status"`
	Amount          int64         `json:"amount,omitempty"`
	Description     string        `json:"description"`
	Channels        []LinkChannel `json:"channels"`
	Provider        string        `json:"provider,omitempty"`
	SingleUse       bool          `json:"single_use"`
	SuggestCheapest bool          `json:"suggest_cheapest"`
	Payments        int           `json:"payments"`
	ExpiresAt       *time.Time    `json:"expires_at,omitempty"`
	PaidAt          *time.Time    `json:"paid_at,omitempty"`
	DeactivatedAt   *time.Time    `json:"deactivated_at,omitempty"`
	CreatedAt       time.Time     `json:"created_at"`
}

type LinkChannel struct {
	Method  string `json:"method"`
	Channel string `json:"channel"`
}

// CreatePaymentLink makes a link; Amount zero lets the customer enter it.
type CreatePaymentLink struct {
	Amount          int64         `json:"amount,omitempty"`
	Description     string        `json:"description"`
	Channels        []LinkChannel `json:"channels"`
	Provider        string        `json:"provider,omitempty"`
	SingleUse       *bool         `json:"single_use,omitempty"` // default true
	ExpiresAt       *time.Time    `json:"expires_at,omitempty"`
	SuggestCheapest bool          `json:"suggest_cheapest,omitempty"`
}

func (c *Client) CreatePaymentLink(ctx context.Context, in CreatePaymentLink) (*PaymentLink, error) {
	var l PaymentLink
	return &l, c.do(ctx, "POST", "/v1/payment-links", in, &l)
}

func (c *Client) GetPaymentLink(ctx context.Context, id string) (*PaymentLink, error) {
	var l PaymentLink
	return &l, c.do(ctx, "GET", "/v1/payment-links/"+esc(id), nil, &l)
}

func (c *Client) DeactivatePaymentLink(ctx context.Context, id string) (*PaymentLink, error) {
	var l PaymentLink
	return &l, c.do(ctx, "POST", "/v1/payment-links/"+esc(id)+"/deactivate", nil, &l)
}

// Webhook is one delivery of an event to your webhook URL.
type Webhook struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	PaymentID     string          `json:"payment_id"`
	Status        string          `json:"status"` // pending, delivered or dead
	Attempts      int             `json:"attempts"`
	LastError     string          `json:"last_error,omitempty"`
	NextAttemptAt *time.Time      `json:"next_attempt_at,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	DeliveredAt   *time.Time      `json:"delivered_at,omitempty"`
	DeadAt        *time.Time      `json:"dead_at,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

type WebhookPage struct {
	Webhooks   []Webhook `json:"webhooks"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

// ListWebhooks lists deliveries; status is "", pending, delivered or dead.
func (c *Client) ListWebhooks(ctx context.Context, status string, limit int, cursor string) (*WebhookPage, error) {
	var page WebhookPage
	return &page, c.do(ctx, "GET", "/v1/webhooks"+query("status", status, "limit", itoa(limit), "cursor", cursor), nil, &page)
}

// PaymentEvents lists the webhooks sent for one payment.
func (c *Client) PaymentEvents(ctx context.Context, paymentID string) ([]Webhook, error) {
	var out struct {
		Events []Webhook `json:"events"`
	}
	err := c.do(ctx, "GET", "/v1/payments/"+esc(paymentID)+"/events", nil, &out)
	return out.Events, err
}

// ReplayWebhook queues a delivery again.
func (c *Client) ReplayWebhook(ctx context.Context, id string) (*Webhook, error) {
	var w Webhook
	return &w, c.do(ctx, "POST", "/v1/webhooks/"+esc(id)+"/replay", nil, &w)
}
