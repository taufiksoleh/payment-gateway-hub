package httpapi

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/dto"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type createPaymentRequest struct {
	OrderID     string        `json:"order_id"`
	Provider    string        `json:"provider"`
	Method      string        `json:"method"`
	Channel     string        `json:"channel"`
	Amount      int64         `json:"amount"`
	Currency    string        `json:"currency"`
	Description string        `json:"description"`
	Customer    *dto.Customer `json:"customer"`
	ExpiresAt   *time.Time    `json:"expires_at"`
	ReturnURL   string        `json:"return_url"`
	SaveMethod  bool          `json:"save_payment_method"`
	CustomerRef string        `json:"customer_ref"`
}

func (req createPaymentRequest) toInput() usecase.CreatePaymentInput {
	in := usecase.CreatePaymentInput{
		OrderID:     req.OrderID,
		Provider:    domain.Provider(req.Provider),
		Method:      domain.Method(req.Method),
		Channel:     domain.Channel(req.Channel),
		Amount:      req.Amount,
		Currency:    req.Currency,
		Description: req.Description,
		ReturnURL:   req.ReturnURL,
		SaveMethod:  req.SaveMethod,
		CustomerRef: req.CustomerRef,
	}
	if req.Customer != nil {
		in.Customer = domain.Customer(*req.Customer)
	}
	if req.ExpiresAt != nil {
		in.ExpiresAt = *req.ExpiresAt
	}
	return in
}

// paymentJSON is a payment as the API returns it, with its status page URL.
func (h *handlers) paymentJSON(p domain.Payment) dto.Payment {
	out := dto.FromPayment(p)
	out.StatusURL = h.payments.StatusURL(&p)
	return out
}

// POST /v1/payments
func (h *handlers) createPayment(w http.ResponseWriter, r *http.Request) {
	var req createPaymentRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	m := merchantFrom(r.Context())
	p, err := h.payments.Create(r.Context(), m.ID, req.toInput())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, h.paymentJSON(*p))
}

// GET /v1/payments/{id}
func (h *handlers) getPayment(w http.ResponseWriter, r *http.Request) {
	m := merchantFrom(r.Context())
	p, err := h.payments.Get(r.Context(), m.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.paymentJSON(*p))
}

// POST /v1/payments/{id}/sync
func (h *handlers) syncPayment(w http.ResponseWriter, r *http.Request) {
	m := merchantFrom(r.Context())
	p, err := h.payments.Sync(r.Context(), m.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.paymentJSON(*p))
}

type simulateRequest struct {
	Status        domain.Status `json:"status"`
	FailureReason string        `json:"failure_reason"`
}

// POST /v1/payments/{id}/simulate settles a test-provider payment.
func (h *handlers) simulatePayment(w http.ResponseWriter, r *http.Request) {
	var req simulateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	p, err := h.payments.Simulate(r.Context(), merchantFrom(r.Context()).ID, r.PathValue("id"), req.Status, req.FailureReason)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.paymentJSON(*p))
}

type refundRequest struct {
	Amount int64  `json:"amount"` // 0: full refund
	Reason string `json:"reason"`
}

// POST /v1/payments/{id}/refunds
func (h *handlers) refundPayment(w http.ResponseWriter, r *http.Request) {
	var req refundRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	m := merchantFrom(r.Context())
	p, err := h.payments.Refund(r.Context(), m.ID, r.PathValue("id"), usecase.RefundInput{Amount: req.Amount, Reason: req.Reason})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.paymentJSON(*p))
}

// POST /webhooks/{provider}/{merchantID}
func (h *handlers) providerWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes))
	if err != nil {
		writeError(w, r, domain.ErrInvalidInput)
		return
	}
	provider := domain.Provider(r.PathValue("provider"))
	req := gateway.WebhookRequest{Path: r.URL.Path, Headers: r.Header, Body: body}
	if err := h.payments.HandleWebhook(r.Context(), provider, r.PathValue("merchantID"), req); err != nil {
		writeError(w, r, err)
		return
	}
	if ack := h.payments.WebhookAck(provider, req); ack != nil {
		writeJSON(w, http.StatusOK, ack)
		return
	}
	// "success" is the answer Tripay expects; other vendors only need a 200.
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "success": true})
}

type paymentListResponse struct {
	Payments   []dto.Payment `json:"payments"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// GET /v1/payments?status=&provider=&method=&order_id=&created_from=&created_to=&limit=&cursor=
func (h *handlers) listPayments(w http.ResponseWriter, r *http.Request) {
	f, err := paymentFilter(r.URL.Query())
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := h.payments.List(r.Context(), merchantFrom(r.Context()).ID, f)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, paymentListResponse{
		Payments:   mapSlice(page.Payments, h.paymentJSON),
		NextCursor: page.NextCursor,
	})
}

func paymentFilter(q url.Values) (usecase.PaymentFilter, error) {
	f := usecase.PaymentFilter{
		Status:   domain.Status(q.Get("status")),
		Provider: domain.Provider(q.Get("provider")),
		Method:   domain.Method(q.Get("method")),
		OrderID:  q.Get("order_id"),
		LinkID:   q.Get("link_id"),
		Cursor:   q.Get("cursor"),
	}
	var err error
	if f.CreatedFrom, err = queryTime(q.Get("created_from"), "created_from"); err != nil {
		return f, err
	}
	if f.CreatedTo, err = queryTime(q.Get("created_to"), "created_to"); err != nil {
		return f, err
	}
	f.Limit, err = queryInt(q, "limit")
	return f, err
}

// queryTime parses an optional RFC 3339 query parameter.
func queryTime(value, field string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	// An unencoded "+" in an offset arrives as a space.
	t, err := time.Parse(time.RFC3339, strings.ReplaceAll(value, " ", "+"))
	if err != nil {
		return time.Time{}, domain.Invalid(field, "must be an RFC 3339 time, e.g. 2026-11-01T00:00:00+07:00")
	}
	return t, nil
}
