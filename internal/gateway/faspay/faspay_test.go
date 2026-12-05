package faspay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

var (
	cred = domain.GatewayCredential{
		Provider:    domain.ProviderFaspay,
		Environment: domain.EnvironmentSandbox,
		Secrets: map[string]string{
			SecretMerchantID: "99999", SecretMerchantName: "Toko Budi", SecretUserID: "bot31000", SecretPassword: "1p@ssw0rd",
		},
	}
	now = time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC) // 10:00 WIB
)

// Faspay's docs give sha1(md5("bot310001p@ssw0rd310001zx")) as an example.
func TestSignature_DocumentedExample(t *testing.T) {
	if got := signature(cred, "310001zx"); got != "e0ba1b2dc29ab4cb4221df092f44b1c4e6f45c63" {
		t.Errorf("signature = %s", got)
	}
}

func newGateway(t *testing.T, h http.HandlerFunc) *Gateway {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(Options{Endpoints: gateway.Endpoints{Sandbox: srv.URL}, Now: func() time.Time { return now }})
}

func request(m domain.Method, c domain.Channel) gateway.CreatePaymentRequest {
	return gateway.CreatePaymentRequest{
		PaymentID: "pay_1", Amount: 75000, Currency: "IDR", Method: m, Channel: c, Description: "Order 1",
		Customer:  domain.Customer{Name: "Budi", Email: "budi@example.com", Phone: "+62 812-3456-789"},
		ExpiresAt: now.Add(2 * time.Hour),
	}
}

func TestCreatePayment_VirtualAccount(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"request": "Post Data Transaction", "merchant_id": "99999", "merchant": "Toko Budi", "bill_no": "pay_1",
			"bill_date": "2026-12-05 10:00:00", "bill_expired": "2026-12-05 12:00:00", "bill_desc": "Order 1",
			"bill_currency": "IDR", "bill_total": "7500000", "payment_channel": "801", "pay_type": "1",
			"msisdn": "628123456789", "email": "budi@example.com", "cust_name": "Budi", "terminal": "10",
			"signature": signature(cred, "pay_1"),
		}
		if r.URL.Path != "/cvr/300011/10" {
			t.Errorf("path %s", r.URL.Path)
		}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("%s = %v, want %v", k, body[k], v)
			}
		}
		_, _ = io.WriteString(w, `{"response":"Transmission of Purchase Detail Info","trx_id":" 8514999990399725","merchant_id":"99999",
			"bill_no":"pay_1","response_code":"00","response_desc":"Success","redirect_url":"https://faspay.example/pws/x?trx_id=8514999990399725"}`)
	})
	res, err := g.CreatePayment(context.Background(), cred, request(domain.MethodVirtualAccount, domain.ChannelBNI))
	if err != nil {
		t.Fatal(err)
	}
	if res.ProviderRef != "8514999990399725" || res.Action.VirtualAccountNumber != "8514999990399725" ||
		res.Action.RedirectURL == "" || !res.ExpiresAt.Equal(now.Add(2*time.Hour)) {
		t.Errorf("result = %+v", res)
	}
}

func TestCreatePayment_Errors(t *testing.T) {
	ctx := context.Background()
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"response_code":"55","response_desc":"Incorrect User/Password"}`)
	})
	_, err := g.CreatePayment(ctx, cred, request(domain.MethodEWallet, domain.ChannelOVO))
	if !errors.Is(err, domain.ErrProvider) || gateway.OutcomeUnknown(err) {
		t.Errorf("refused: %v", err)
	}
	if _, err := g.CreatePayment(ctx, cred, request(domain.MethodEWallet, domain.ChannelGoPay)); !errors.Is(err, domain.ErrUnsupported) {
		t.Errorf("gopay: %v", err)
	}
	noPhone := request(domain.MethodQRIS, domain.ChannelQRIS)
	noPhone.Customer.Phone = ""
	if _, err := g.CreatePayment(ctx, cred, noPhone); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no phone: %v", err)
	}

	// Faspay's sandbox answers wrong credentials with an empty 200.
	empty := newGateway(t, func(w http.ResponseWriter, r *http.Request) {})
	_, err = empty.CreatePayment(ctx, cred, request(domain.MethodQRIS, domain.ChannelQRIS))
	var pe *gateway.ProviderError
	if !errors.As(err, &pe) || pe.StatusCode != http.StatusUnauthorized || gateway.OutcomeUnknown(err) {
		t.Errorf("empty answer should read as rejected credentials: %v", err)
	}
	if _, err := empty.GetStatus(ctx, cred, gateway.PaymentRef{PaymentID: "pay_1", ProviderRef: "1"}); gateway.OutcomeUnknown(err) {
		t.Errorf("empty status answer: %v", err)
	}

	broken := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"response_code":"96","response_desc":"System Malfunction"}`)
	})
	if _, err := broken.CreatePayment(ctx, cred, request(domain.MethodQRIS, domain.ChannelQRIS)); !gateway.OutcomeUnknown(err) {
		t.Errorf("malfunction should leave the outcome unknown: %v", err)
	}
}

func TestCreatePayment_CapsExpiry(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["bill_expired"] != "2027-01-04 10:00:00" {
			t.Errorf("bill_expired = %v", body["bill_expired"])
		}
		_, _ = io.WriteString(w, `{"trx_id":"1","response_code":"00"}`)
	})
	req := request(domain.MethodQRIS, domain.ChannelQRIS)
	req.ExpiresAt = now.Add(90 * 24 * time.Hour)
	if _, err := g.CreatePayment(context.Background(), cred, req); err != nil {
		t.Fatal(err)
	}
}

func TestGetStatus(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/cvr/100004/10" || body["trx_id"] != "8514999990399725" || body["bill_no"] != "pay_1" || body["signature"] != signature(cred, "pay_1") {
			t.Errorf("%s %v", r.URL.Path, body)
		}
		_, _ = io.WriteString(w, `{"trx_id":"8514999990399725","payment_date":"2026-12-05 10:30:00","payment_status_code":"2","response_code":"00"}`)
	})
	st, err := g.GetStatus(context.Background(), cred, gateway.PaymentRef{PaymentID: "pay_1", ProviderRef: "8514999990399725"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != domain.StatusPaid || st.PaidAt == nil || !st.PaidAt.Equal(time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC)) {
		t.Errorf("status = %+v", st)
	}
}

func notify(code string, sign bool) []byte {
	n := map[string]string{
		"request": "Payment Notification", "trx_id": "8514999990399725", "merchant_id": "99999", "merchant": "Toko Budi",
		"bill_no": "pay_1", "payment_reff": "null", "payment_date": "2026-12-05 10:30:00", "payment_status_code": code,
		"payment_status_desc": "x", "bill_total": "7500000", "payment_total": "7500000", "payment_channel_uid": "801",
	}
	if sign {
		n["signature"] = signature(cred, "pay_1", code)
	}
	b, _ := json.Marshal(n)
	return b
}

func TestParseWebhook(t *testing.T) {
	g := New(Options{Now: func() time.Time { return now }})
	ctx := context.Background()
	parse := func(b []byte) (*gateway.WebhookEvent, error) {
		return g.ParseWebhook(ctx, cred, gateway.WebhookRequest{Body: b})
	}
	ev, err := parse(notify("2", true))
	if err != nil {
		t.Fatal(err)
	}
	if ev.PaymentID != "pay_1" || ev.ProviderRef != "8514999990399725" || ev.Status != domain.StatusPaid || ev.PaidAt == nil {
		t.Errorf("event = %+v", ev)
	}
	for code, want := range map[string]domain.Status{"3": domain.StatusFailed, "7": domain.StatusExpired, "8": domain.StatusCancelled} {
		if ev, err := parse(notify(code, true)); err != nil || ev.Status != want {
			t.Errorf("code %s: %+v %v", code, ev, err)
		}
	}
	if _, err := parse(notify("1", true)); !errors.Is(err, gateway.ErrEventIgnored) {
		t.Errorf("in process: %v", err)
	}
	if _, err := parse(notify("2", false)); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("unsigned: %v", err)
	}
	// A signature for another status can't be replayed as "paid".
	var n map[string]string
	_ = json.Unmarshal(notify("7", true), &n)
	n["payment_status_code"] = "2"
	b, _ := json.Marshal(n)
	if _, err := parse(b); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("status swapped: %v", err)
	}

	ack, _ := json.Marshal(g.Acknowledge(gateway.WebhookRequest{Body: notify("2", true)}))
	var a map[string]string
	_ = json.Unmarshal(ack, &a)
	if a["response_code"] != "00" || a["trx_id"] != "8514999990399725" || a["bill_no"] != "pay_1" || a["response_date"] != "2026-12-05 10:00:00" {
		t.Errorf("ack = %s", ack)
	}
}
