package faspay

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

type notification struct {
	TrxID             string `json:"trx_id"`
	MerchantID        string `json:"merchant_id"`
	Merchant          string `json:"merchant"`
	BillNo            string `json:"bill_no"`
	PaymentDate       string `json:"payment_date"`
	PaymentStatusCode string `json:"payment_status_code"`
	Signature         string `json:"signature"`
}

// ParseWebhook verifies a JSON payment notification, signed
// sha1(md5(user_id + password + bill_no + payment_status_code)).
func (g *Gateway) ParseWebhook(_ context.Context, cred domain.GatewayCredential, req gateway.WebhookRequest) (*gateway.WebhookEvent, error) {
	var n notification
	if err := json.Unmarshal(req.Body, &n); err != nil {
		return nil, fmt.Errorf("%w: faspay notification: %w", domain.ErrInvalidInput, err)
	}
	want := signature(cred, n.BillNo, n.PaymentStatusCode)
	got := strings.ToLower(strings.TrimSpace(n.Signature))
	if got == "" || cred.Secret(SecretPassword) == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 ||
		n.MerchantID != cred.Secret(SecretMerchantID) {
		return nil, domain.ErrInvalidSignature
	}
	status := mapStatus(n.PaymentStatusCode)
	if status == domain.StatusPending || n.BillNo == "" {
		return nil, gateway.ErrEventIgnored
	}
	ev := &gateway.WebhookEvent{PaymentID: n.BillNo, ProviderRef: strings.TrimSpace(n.TrxID), Status: status}
	if status == domain.StatusPaid {
		ev.PaidAt = gateway.ParseTime(timeLayout, n.PaymentDate, gateway.WIB)
	}
	return ev, nil
}

// Acknowledge builds the answer Faspay expects; without it Faspay resends
// the notification.
func (g *Gateway) Acknowledge(req gateway.WebhookRequest) any {
	var n notification
	_ = json.Unmarshal(req.Body, &n) // already parsed successfully by ParseWebhook
	return map[string]string{
		"response":      "Payment Notification",
		"trx_id":        n.TrxID,
		"merchant_id":   n.MerchantID,
		"merchant":      n.Merchant,
		"bill_no":       n.BillNo,
		"response_code": "00",
		"response_desc": "Success",
		"response_date": g.now().In(gateway.WIB).Format(timeLayout),
	}
}
