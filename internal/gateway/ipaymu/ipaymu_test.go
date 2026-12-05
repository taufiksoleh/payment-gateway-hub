package ipaymu

import (
	"context"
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
)

var (
	cred = domain.GatewayCredential{
		Provider:    domain.ProviderIPaymu,
		Environment: domain.EnvironmentSandbox,
		Secrets:     map[string]string{SecretVA: "1179000899", SecretAPIKey: "SANDBOX-key"},
	}
	now = time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC) // 10:00 WIB
)

func newGateway(t *testing.T, h http.HandlerFunc) *Gateway {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return New(Options{Endpoints: gateway.Endpoints{Sandbox: srv.URL}, Now: func() time.Time { return now }})
}

func request(m domain.Method, c domain.Channel) gateway.CreatePaymentRequest {
	return gateway.CreatePaymentRequest{
		PaymentID: "pay_1", Amount: 75000, Currency: "IDR", Method: m, Channel: c, Description: "Order 1",
		Customer:  domain.Customer{Name: "Budi", Email: "budi@example.com", Phone: "08123456789"},
		ExpiresAt: now.Add(5*time.Hour + time.Minute),
		NotifyURL: "https://hub.example/webhooks/ipaymu/mch_1",
	}
}

func TestCreatePayment_VirtualAccount(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(raw)
		wantSig := hmacHex("SANDBOX-key", "POST:1179000899:"+hex.EncodeToString(sum[:])+":SANDBOX-key")
		if r.URL.Path != "/api/v2/payment/direct" || r.Header.Get("va") != "1179000899" || r.Header.Get("signature") != wantSig ||
			r.Header.Get("timestamp") != "20261205100000" {
			t.Errorf("%s va=%q sig=%q ts=%q", r.URL.Path, r.Header.Get("va"), r.Header.Get("signature"), r.Header.Get("timestamp"))
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{
			"name": "Budi", "phone": "08123456789", "email": "budi@example.com", "amount": float64(75000),
			"notifyUrl": "https://hub.example/webhooks/ipaymu/mch_1", "referenceId": "pay_1",
			"paymentMethod": "va", "paymentChannel": "bni", "expired": float64(6), "feeDirection": "MERCHANT",
		}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("%s = %v, want %v", k, body[k], v)
			}
		}
		_, _ = io.WriteString(w, `{"Status":200,"Message":"success","Data":{"SessionId":"1","TransactionId":3084673,"ReferenceId":"pay_1",
			"Via":"VA","Channel":"BNI","PaymentNo":"578893000000163","PaymentName":"iPaymu PT DEMO","Total":75000,"Fee":3500,"Expired":"2026-12-05 16:00:00"}}`)
	})
	res, err := g.CreatePayment(context.Background(), cred, request(domain.MethodVirtualAccount, domain.ChannelBNI))
	if err != nil {
		t.Fatal(err)
	}
	if res.ProviderRef != "3084673" || res.Action.VirtualAccountNumber != "578893000000163" ||
		!res.ExpiresAt.Equal(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("result = %+v", res)
	}
}

func TestCreatePayment_ExpiryLimits(t *testing.T) {
	cases := map[domain.Channel]float64{domain.ChannelBRI: 2, domain.ChannelBCA: 0, domain.ChannelBSI: 3}
	for ch, want := range cases {
		g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			got, _ := body["expired"].(float64)
			if got != want {
				t.Errorf("%s: expired = %v, want %v", ch, body["expired"], want)
			}
			_, _ = io.WriteString(w, `{"Status":200,"Data":{"TransactionId":1,"PaymentNo":"1"}}`)
		})
		if _, err := g.CreatePayment(context.Background(), cred, request(domain.MethodVirtualAccount, ch)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCreatePayment_Errors(t *testing.T) {
	ctx := context.Background()
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"Status":401,"Message":"unauthorized"}`)
	})
	_, err := g.CreatePayment(ctx, cred, request(domain.MethodQRIS, domain.ChannelQRIS))
	var pe *gateway.ProviderError
	if !errors.As(err, &pe) || pe.StatusCode != 401 || pe.Message != "unauthorized" {
		t.Errorf("unauthorized: %v", err)
	}
	if _, err := g.CreatePayment(ctx, cred, request(domain.MethodEWallet, domain.ChannelOVO)); !errors.Is(err, domain.ErrUnsupported) {
		t.Errorf("ovo: %v", err)
	}
	noPhone := request(domain.MethodQRIS, domain.ChannelQRIS)
	noPhone.Customer.Phone = ""
	if _, err := g.CreatePayment(ctx, cred, noPhone); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no phone: %v", err)
	}
}

func TestGetStatus(t *testing.T) {
	g := newGateway(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/api/v2/transaction" || body["transactionId"] != float64(4719) || body["account"] != "1179000899" {
			t.Errorf("%s %v", r.URL.Path, body)
		}
		_, _ = io.WriteString(w, `{"Status":200,"Success":true,"Data":{"TransactionId":4719,"Status":6,"StatusDesc":"Berhasil","SuccessDate":"2026-12-05 10:30:00"}}`)
	})
	st, err := g.GetStatus(context.Background(), cred, gateway.PaymentRef{PaymentID: "pay_1", ProviderRef: "4719"})
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != domain.StatusPaid || st.PaidAt == nil || !st.PaidAt.Equal(time.Date(2026, 12, 5, 3, 30, 0, 0, time.UTC)) {
		t.Errorf("status = %+v", st)
	}
	if _, err := g.GetStatus(context.Background(), cred, gateway.PaymentRef{ProviderRef: ""}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("no reference: %v", err)
	}
}

// The expected strings were produced by PHP 8.3's ksort and json_encode.
func TestPHPSortedJSON(t *testing.T) {
	form := url.Values{
		"trx_id": {"184854"}, "reference_id": {"pay_1"}, "url": {"https://x.example/a"},
		"buyer_name": {"Budi é 😀"}, "status_code": {"1"}, "additional_info": {"[]"},
	}
	fields, err := parseCallback([]byte(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := phpSortedJSON(fields)
	if want := `{"additional_info":"[]","buyer_name":"Budi ` + `\u00e9 \ud83d\ude00` + `","reference_id":"pay_1","status_code":"1","trx_id":"184854","url":"https:\/\/x.example\/a"}`; string(got) != want {
		t.Errorf("form:\n got %s\nwant %s", got, want)
	}

	fields, err = parseCallback([]byte(`{"trx_id":193205,"status_code":1,"is_escrow":false,"additional_info":[],"url":"https:\/\/y.example","fee":"1050","nested":{"b":1,"a":"x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	got, _ = phpSortedJSON(fields)
	if want := `{"additional_info":[],"fee":"1050","is_escrow":false,"nested":{"b":1,"a":"x"},"status_code":1,"trx_id":193205,"url":"https:\/\/y.example"}`; string(got) != want {
		t.Errorf("json:\n got %s\nwant %s", got, want)
	}
}

func signedForm(statusCode string) url.Values {
	f := url.Values{
		"trx_id": {"184854"}, "sid": {"f5aaa61d"}, "reference_id": {"pay_1"}, "status": {"berhasil"},
		"status_code": {statusCode}, "total": {"75000"}, "paid_at": {"2026-12-05 10:10:51"}, "via": {"va"},
		"channel": {"bni"}, "url": {"https://hub.example/webhooks/ipaymu/mch_1"}, "additional_info": {"[]"},
	}
	fields, _ := parseCallback([]byte(f.Encode()))
	signed, _ := phpSortedJSON(fields)
	f.Set("signature", hmacHex("1179000899", string(signed)))
	return f
}

func TestParseWebhook(t *testing.T) {
	g := New(Options{})
	ctx := context.Background()
	parse := func(body []byte, h http.Header) (*gateway.WebhookEvent, error) {
		if h == nil {
			h = http.Header{}
		}
		return g.ParseWebhook(ctx, cred, gateway.WebhookRequest{Headers: h, Body: body})
	}

	ev, err := parse([]byte(signedForm("1").Encode()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if ev.PaymentID != "pay_1" || ev.ProviderRef != "184854" || ev.Status != domain.StatusPaid ||
		ev.PaidAt == nil || !ev.PaidAt.Equal(time.Date(2026, 12, 5, 3, 10, 51, 0, time.UTC)) {
		t.Errorf("event = %+v", ev)
	}
	if ev, err := parse([]byte(signedForm("-2").Encode()), nil); err != nil || ev.Status != domain.StatusExpired {
		t.Errorf("expired: %+v %v", ev, err)
	}
	if _, err := parse([]byte(signedForm("0").Encode()), nil); !errors.Is(err, gateway.ErrEventIgnored) {
		t.Errorf("pending: %v", err)
	}

	tampered := signedForm("1")
	tampered.Set("total", "1")
	if _, err := parse([]byte(tampered.Encode()), nil); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("tampered: %v", err)
	}

	// A JSON callback signed in the X-Signature header.
	body := `{"trx_id":193205,"reference_id":"pay_2","status":"berhasil","status_code":1,"paid_off":150000,"is_escrow":false,"additional_info":[],"url":"https:\/\/hub.example\/x"}`
	fields, _ := parseCallback([]byte(body))
	signed, _ := phpSortedJSON(fields)
	h := http.Header{}
	h.Set("X-Signature", hmacHex("1179000899", string(signed)))
	if ev, err := parse([]byte(body), h); err != nil || ev.PaymentID != "pay_2" || ev.ProviderRef != "193205" || ev.Status != domain.StatusPaid {
		t.Errorf("json: %+v %v", ev, err)
	}
	if _, err := parse([]byte(body), nil); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Errorf("json unsigned: %v", err)
	}
}
