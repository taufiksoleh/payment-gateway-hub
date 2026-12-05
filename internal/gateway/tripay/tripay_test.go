package tripay_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/tripay"
)

var cred = domain.GatewayCredential{
	Provider:    domain.ProviderTripay,
	Environment: domain.EnvironmentSandbox,
	Secrets: map[string]string{
		tripay.SecretAPIKey:       "DEV-api-key",
		tripay.SecretPrivateKey:   "priv-key",
		tripay.SecretMerchantCode: "T0001",
	},
}

func sign(key, msg string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

func newGateway(t *testing.T, h http.HandlerFunc) *tripay.Gateway {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return tripay.New(tripay.Options{Endpoints: gateway.Endpoints{Sandbox: srv.URL}})
}

func TestCreatePayment_VirtualAccount(t *testing.T) {
	expires := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/transaction/create" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer DEV-api-key" {
			t.Errorf("authorization %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"method": "BRIVA", "merchant_ref": "pay_1", "amount": float64(75000),
			"customer_name": "Budi", "customer_email": "budi@example.com",
			"callback_url": "https://hub.example/webhooks/tripay/mch_1", "return_url": "https://shop.example/done",
			"expired_time": float64(expires.Unix()),
			"signature":    sign("priv-key", "T0001pay_175000"),
		}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("%s = %v, want %v", k, body[k], v)
			}
		}
		items, _ := body["order_items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["price"] != float64(75000) {
			t.Errorf("order_items = %v", body["order_items"])
		}
		_, _ = io.WriteString(w, `{"success":true,"message":"","data":{
			"reference":"DEV-T0001123","merchant_ref":"pay_1","status":"UNPAID","pay_code":"57585748548596587",
			"pay_url":null,"checkout_url":"https://tripay.co.id/checkout/DEV-T0001123","expired_time":1796551200,
			"qr_string":null,"qr_url":null}}`)
	})
	res, err := g.CreatePayment(context.Background(), cred, gateway.CreatePaymentRequest{
		PaymentID: "pay_1", Amount: 75000, Currency: "IDR",
		Method: domain.MethodVirtualAccount, Channel: domain.ChannelBRI,
		Customer:  domain.Customer{Name: "Budi", Email: "budi@example.com"},
		ExpiresAt: expires, ReturnURL: "https://shop.example/done",
		NotifyURL: "https://hub.example/webhooks/tripay/mch_1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.ProviderRef != "DEV-T0001123" || res.Status != domain.StatusPending || res.Action.VirtualAccountNumber != "57585748548596587" {
		t.Errorf("result = %+v", res)
	}
	if res.Action.RedirectURL != "https://tripay.co.id/checkout/DEV-T0001123" {
		t.Errorf("redirect = %q", res.Action.RedirectURL)
	}
	if !res.ExpiresAt.Equal(time.Unix(1796551200, 0)) {
		t.Errorf("expires = %v", res.ExpiresAt)
	}
}

func TestCreatePayment_QRIS(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"data":{"reference":"R1","status":"UNPAID","qr_string":"000201...","qr_url":"https://tripay.co.id/qr/R1"}}`)
	})
	res, err := g.CreatePayment(context.Background(), cred, gateway.CreatePaymentRequest{
		PaymentID: "pay_2", Amount: 20000, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS,
		Customer: domain.Customer{Email: "a@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Action.QRString != "000201..." || res.Action.QRImageURL != "https://tripay.co.id/qr/R1" {
		t.Errorf("action = %+v", res.Action)
	}
}

func TestCreatePayment_Errors(t *testing.T) {
	ctx := context.Background()
	refused := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"success":false,"message":"Invalid API Key"}`)
	})
	_, err := refused.CreatePayment(ctx, cred, gateway.CreatePaymentRequest{
		PaymentID: "p", Amount: 10000, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Customer: domain.Customer{Email: "a@b.c"},
	})
	var pe *gateway.ProviderError
	if !errors.As(err, &pe) || pe.Message != "Invalid API Key" || gateway.OutcomeUnknown(err) {
		t.Errorf("refusal: %v", err)
	}

	down := newGateway(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err = down.CreatePayment(ctx, cred, gateway.CreatePaymentRequest{
		PaymentID: "p", Amount: 10000, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Customer: domain.Customer{Email: "a@b.c"},
	})
	if !errors.Is(err, domain.ErrProvider) || !gateway.OutcomeUnknown(err) {
		t.Errorf("outage: %v", err)
	}

	_, err = refused.CreatePayment(ctx, cred, gateway.CreatePaymentRequest{Method: domain.MethodEWallet, Channel: domain.ChannelGoPay})
	if !errors.Is(err, domain.ErrUnsupported) {
		t.Errorf("gopay: %v", err)
	}
	_, err = refused.CreatePayment(ctx, cred, gateway.CreatePaymentRequest{Method: domain.MethodQRIS, Channel: domain.ChannelQRIS})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no email: %v", err)
	}
}

func TestGetStatus(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/transaction/detail" || r.URL.Query().Get("reference") != "DEV-T0001123" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{"reference":"DEV-T0001123","status":"PAID","paid_at":"1582856000"}}`)
	})
	st, err := g.GetStatus(context.Background(), cred, gateway.PaymentRef{PaymentID: "pay_1", ProviderRef: "DEV-T0001123"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != domain.StatusPaid || st.PaidAt == nil || st.PaidAt.Unix() != 1582856000 {
		t.Errorf("status = %+v", st)
	}
	if _, err := g.GetStatus(context.Background(), cred, gateway.PaymentRef{PaymentID: "pay_1"}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no reference: %v", err)
	}
}

func webhook(body, signature, event string) gateway.WebhookRequest {
	h := http.Header{}
	h.Set("X-Callback-Signature", signature)
	if event != "" {
		h.Set("X-Callback-Event", event)
	}
	return gateway.WebhookRequest{Headers: h, Body: []byte(body)}
}

func TestParseWebhook(t *testing.T) {
	g := tripay.New(tripay.Options{})
	ctx := context.Background()
	body := `{"reference":"DEV-T0001123","merchant_ref":"pay_1","payment_method":"BRI Virtual Account","payment_method_code":"BRIVA",` +
		`"total_amount":75000,"fee_merchant":2000,"fee_customer":0,"total_fee":2000,"amount_received":73000,` +
		`"is_closed_payment":1,"status":"PAID","paid_at":1608133017,"note":null}`

	ev, err := g.ParseWebhook(ctx, cred, webhook(body, sign("priv-key", body), "payment_status"))
	if err != nil {
		t.Fatal(err)
	}
	if ev.PaymentID != "pay_1" || ev.ProviderRef != "DEV-T0001123" || ev.Status != domain.StatusPaid || ev.PaidAt == nil || ev.PaidAt.Unix() != 1608133017 {
		t.Errorf("event = %+v", ev)
	}

	if _, err := g.ParseWebhook(ctx, cred, webhook(body+" ", sign("priv-key", body), "payment_status")); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("tampered: %v", err)
	}
	if _, err := g.ParseWebhook(ctx, cred, webhook(body, "", "payment_status")); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("unsigned: %v", err)
	}

	expired := `{"reference":"R","merchant_ref":"pay_2","is_closed_payment":1,"status":"EXPIRED"}`
	if ev, err := g.ParseWebhook(ctx, cred, webhook(expired, sign("priv-key", expired), "")); err != nil || ev.Status != domain.StatusExpired {
		t.Errorf("expired: %+v %v", ev, err)
	}
	open := `{"reference":"R","merchant_ref":"x","is_closed_payment":0,"status":"PAID"}`
	if _, err := g.ParseWebhook(ctx, cred, webhook(open, sign("priv-key", open), "payment_status")); !errors.Is(err, gateway.ErrEventIgnored) {
		t.Errorf("open payment: %v", err)
	}
	if _, err := g.ParseWebhook(ctx, cred, webhook(open, sign("priv-key", open), "other_event")); !errors.Is(err, gateway.ErrEventIgnored) {
		t.Errorf("other event: %v", err)
	}
}
