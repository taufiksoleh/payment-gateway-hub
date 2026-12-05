package duitku_test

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
	"net/url"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/duitku"
)

var (
	cred = domain.GatewayCredential{
		Provider:    domain.ProviderDuitku,
		Environment: domain.EnvironmentSandbox,
		Secrets:     map[string]string{duitku.SecretMerchantCode: "D0001", duitku.SecretAPIKey: "api-key"},
	}
	now = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
)

func sign(msg string) string {
	m := hmac.New(sha256.New, []byte("api-key"))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

func newGateway(t *testing.T, h http.HandlerFunc) *duitku.Gateway {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return duitku.New(duitku.Options{Endpoints: gateway.Endpoints{Sandbox: srv.URL}, Now: func() time.Time { return now }})
}

func request(m domain.Method, c domain.Channel) gateway.CreatePaymentRequest {
	return gateway.CreatePaymentRequest{
		PaymentID: "pay_1", Amount: 40000, Currency: "IDR", Method: m, Channel: c,
		Description: "Order 1",
		Customer:    domain.Customer{Name: "Budi Santoso Wijayakusuma", Email: "budi@example.com", Phone: "08123456789"},
		ExpiresAt:   now.Add(3 * time.Hour),
		ReturnURL:   "https://hub.example/status/pst_1",
		NotifyURL:   "https://hub.example/webhooks/duitku/mch_1",
	}
}

func TestCreatePayment_VirtualAccount(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v2/inquiry" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s %s", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"merchantCode": "D0001", "paymentAmount": float64(40000), "paymentMethod": "BC", "merchantOrderId": "pay_1",
			"productDetails": "Order 1", "email": "budi@example.com", "customerVaName": "Budi Santoso Wijayak",
			"callbackUrl": "https://hub.example/webhooks/duitku/mch_1", "returnUrl": "https://hub.example/status/pst_1",
			"expiryPeriod": float64(180), "signatureVersion": "2",
			"signature": sign("D0001pay_140000budi@example.comBC"),
		}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("%s = %v, want %v", k, body[k], v)
			}
		}
		items, _ := body["itemDetails"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["price"] != float64(40000) {
			t.Errorf("itemDetails = %v", body["itemDetails"])
		}
		_, _ = io.WriteString(w, `{"merchantCode":"D0001","reference":"D0001CX80","paymentUrl":"https://sandbox.duitku.com/topup/x?ref=1",
			"vaNumber":"7007014001444348","qrString":"","amount":"40000","statusCode":"00","statusMessage":"SUCCESS"}`)
	})
	res, err := g.CreatePayment(context.Background(), cred, request(domain.MethodVirtualAccount, domain.ChannelBCA))
	if err != nil {
		t.Fatal(err)
	}
	if res.ProviderRef != "D0001CX80" || res.Status != domain.StatusPending || res.Action.VirtualAccountNumber != "7007014001444348" ||
		res.Action.RedirectURL == "" || !res.ExpiresAt.Equal(now.Add(3*time.Hour)) {
		t.Errorf("result = %+v", res)
	}
}

func TestCreatePayment_QRISCapsExpiry(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			PaymentMethod string `json:"paymentMethod"`
			ExpiryPeriod  int64  `json:"expiryPeriod"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.PaymentMethod != "SP" || body.ExpiryPeriod != 60 {
			t.Errorf("body = %+v", body)
		}
		_, _ = io.WriteString(w, `{"reference":"R2","qrString":"00020101","statusCode":"00"}`)
	})
	res, err := g.CreatePayment(context.Background(), cred, request(domain.MethodQRIS, domain.ChannelQRIS))
	if err != nil {
		t.Fatal(err)
	}
	if res.Action.QRString != "00020101" || !res.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Errorf("result = %+v", res)
	}
}

func TestCreatePayment_Errors(t *testing.T) {
	ctx := context.Background()
	rejected := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"Message":"Minimum Payment 10000 IDR"}`)
	})
	_, err := rejected.CreatePayment(ctx, cred, request(domain.MethodVirtualAccount, domain.ChannelBNI))
	var pe *gateway.ProviderError
	if !errors.As(err, &pe) || pe.Message != "Minimum Payment 10000 IDR" || gateway.OutcomeUnknown(err) {
		t.Errorf("rejected: %v", err)
	}

	if _, err := rejected.CreatePayment(ctx, cred, request(domain.MethodEWallet, domain.ChannelGoPay)); !errors.Is(err, domain.ErrUnsupported) {
		t.Errorf("gopay: %v", err)
	}
	noEmail := request(domain.MethodQRIS, domain.ChannelQRIS)
	noEmail.Customer.Email = ""
	if _, err := rejected.CreatePayment(ctx, cred, noEmail); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no email: %v", err)
	}
	noURL := request(domain.MethodQRIS, domain.ChannelQRIS)
	noURL.NotifyURL = ""
	if _, err := rejected.CreatePayment(ctx, cred, noURL); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no callback URL: %v", err)
	}
}

func TestGetStatus(t *testing.T) {
	for code, want := range map[string]domain.Status{"00": domain.StatusPaid, "01": domain.StatusPending, "02": domain.StatusFailed} {
		g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if r.URL.Path != "/transactionStatus" || body["merchantOrderId"] != "pay_1" || body["signature"] != sign("D0001pay_1") {
				t.Errorf("%s %v", r.URL.Path, body)
			}
			_, _ = io.WriteString(w, `{"merchantOrderId":"pay_1","reference":"D0001CX80","amount":"40000","fee":"0.00","statusCode":"`+code+`"}`)
		})
		st, err := g.GetStatus(context.Background(), cred, gateway.PaymentRef{PaymentID: "pay_1"})
		if err != nil || st.Status != want || st.ProviderRef != "D0001CX80" {
			t.Errorf("code %s: %+v %v", code, st, err)
		}
	}
}

func callback(resultCode string) url.Values {
	f := url.Values{
		"merchantCode": {"D0001"}, "amount": {"40000"}, "merchantOrderId": {"pay_1"}, "productDetail": {"Order 1"},
		"paymentCode": {"BC"}, "resultCode": {resultCode}, "reference": {"D0001CX80"}, "publisherOrderId": {"MGUHWKJX3M1KMSQN5"},
	}
	f.Set("signature", sign("D000140000pay_1D0001CX80BC"+resultCode+"MGUHWKJX3M1KMSQN5"))
	return f
}

func TestParseWebhook(t *testing.T) {
	g := duitku.New(duitku.Options{})
	ctx := context.Background()
	parse := func(f url.Values) (*gateway.WebhookEvent, error) {
		return g.ParseWebhook(ctx, cred, gateway.WebhookRequest{Body: []byte(f.Encode())})
	}

	ev, err := parse(callback("00"))
	if err != nil {
		t.Fatal(err)
	}
	if ev.PaymentID != "pay_1" || ev.ProviderRef != "D0001CX80" || ev.Status != domain.StatusPaid {
		t.Errorf("event = %+v", ev)
	}
	if ev, err := parse(callback("01")); err != nil || ev.Status != domain.StatusFailed {
		t.Errorf("failed: %+v %v", ev, err)
	}

	tampered := callback("00")
	tampered.Set("amount", "1000")
	if _, err := parse(tampered); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("tampered: %v", err)
	}
	unsigned := callback("00")
	unsigned.Del("signature")
	if _, err := parse(unsigned); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("unsigned: %v", err)
	}
	other := callback("00")
	other.Set("merchantCode", "D9999")
	other.Set("signature", sign("D999940000pay_1D0001CX80BC00MGUHWKJX3M1KMSQN5"))
	if _, err := parse(other); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("other project: %v", err)
	}
}
