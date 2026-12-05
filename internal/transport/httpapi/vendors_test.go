package httpapi_test

import (
	"crypto/hmac"
	"crypto/md5"  //nolint:gosec // Faspay's signature scheme
	"crypto/sha1" //nolint:gosec // Faspay's signature scheme
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/duitku"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/faspay"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/ipaymu"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/tripay"
)

func hmacHex(key, msg string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

// vendorFlow creates a payment through the API at a stand-in for the vendor,
// checks the callback URL the hub sent, posts the vendor's signed callback
// and checks that the payment is paid.
// gotCallbackURL is nil for vendors that take the URL from their dashboard;
// wantAck is a fragment the hub's answer to the callback must contain.
func vendorFlow(t *testing.T, provider string, secrets map[string]string, gw gateway.Gateway,
	gotCallbackURL func() string, callback func(paymentID string) *http.Request, wantAck string) {
	t.Helper()
	srv := newTestServerWith(t, []gateway.Gateway{gw})

	var merchant struct {
		ID     string `json:"id"`
		APIKey string `json:"api_key"`
	}
	if code := call(t, srv.Server, "POST", "/v1/merchants", adminToken, nil, map[string]string{"name": "Toko"}, &merchant); code != 201 {
		t.Fatalf("register merchant: %d", code)
	}

	if code := call(t, srv.Server, "PUT", "/v1/gateways/"+provider, merchant.APIKey, nil,
		map[string]any{"environment": "sandbox", "secrets": secrets}, nil); code != 200 {
		t.Fatalf("save gateway: %d", code)
	}
	var p struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Action struct {
			VirtualAccountNumber string `json:"virtual_account_number"`
		} `json:"action"`
	}
	code := call(t, srv.Server, "POST", "/v1/payments", merchant.APIKey, nil, map[string]any{
		"order_id": "INV-1", "provider": provider, "method": "virtual_account", "channel": "bca", "amount": 75000,
		"customer": map[string]string{"name": "Budi", "email": "budi@example.com", "phone": "+6281234567890"},
	}, &p)
	if code != 201 || p.Status != "pending" || p.Action.VirtualAccountNumber != "7007014001444348" {
		t.Fatalf("create: %d %+v", code, p)
	}
	if want := "https://pay.example.test/webhooks/" + provider + "/" + merchant.ID; gotCallbackURL != nil && gotCallbackURL() != want {
		t.Fatalf("callback URL sent to %s = %q, want %q", provider, gotCallbackURL(), want)
	}

	req := callback(p.ID)
	u, _ := url.Parse(srv.URL + "/webhooks/" + provider + "/" + merchant.ID)
	req.URL = u
	req.Host = u.Host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), wantAck) {
		t.Fatalf("callback: %d %s", resp.StatusCode, body)
	}

	if code := call(t, srv.Server, "GET", "/v1/payments/"+p.ID, merchant.APIKey, nil, nil, &p); code != 200 || p.Status != "paid" {
		t.Fatalf("after callback: %d %+v", code, p)
	}
}

func TestVendor_Tripay(t *testing.T) {
	var callbackURL string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MerchantRef string `json:"merchant_ref"`
			CallbackURL string `json:"callback_url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		callbackURL = body.CallbackURL
		_, _ = io.WriteString(w, `{"success":true,"data":{"reference":"DEV-T1","merchant_ref":"`+body.MerchantRef+
			`","status":"UNPAID","pay_code":"7007014001444348","checkout_url":"https://tripay.example/c/DEV-T1"}}`)
	}))
	t.Cleanup(vendor.Close)

	vendorFlow(t, "tripay",
		map[string]string{"api_key": "DEV-k", "private_key": "priv", "merchant_code": "T0001"},
		tripay.New(tripay.Options{Endpoints: gateway.Endpoints{Sandbox: vendor.URL}}),
		func() string { return callbackURL },
		func(paymentID string) *http.Request {
			body := `{"reference":"DEV-T1","merchant_ref":"` + paymentID + `","payment_method_code":"BCAVA","total_amount":75000,` +
				`"is_closed_payment":1,"status":"PAID","paid_at":1765000000,"note":null}`
			req, _ := http.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Callback-Event", "payment_status")
			req.Header.Set("X-Callback-Signature", hmacHex("priv", body))
			return req
		}, `"success":true`)
}

func TestVendor_Duitku(t *testing.T) {
	var callbackURL string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CallbackURL string `json:"callbackUrl"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		callbackURL = body.CallbackURL
		_, _ = io.WriteString(w, `{"merchantCode":"D0001","reference":"D0001CX1","paymentUrl":"https://duitku.example/p",`+
			`"vaNumber":"7007014001444348","amount":"75000","statusCode":"00","statusMessage":"SUCCESS"}`)
	}))
	t.Cleanup(vendor.Close)

	vendorFlow(t, "duitku",
		map[string]string{"merchant_code": "D0001", "api_key": "key"},
		duitku.New(duitku.Options{Endpoints: gateway.Endpoints{Sandbox: vendor.URL}}),
		func() string { return callbackURL },
		func(paymentID string) *http.Request {
			form := url.Values{
				"merchantCode": {"D0001"}, "amount": {"75000"}, "merchantOrderId": {paymentID}, "paymentCode": {"BC"},
				"resultCode": {"00"}, "reference": {"D0001CX1"}, "publisherOrderId": {"PUB1"},
			}
			form.Set("signature", hmacHex("key", "D000175000"+paymentID+"D0001CX1BC00PUB1"))
			req, _ := http.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return req
		}, `"success":true`)
}

func TestVendor_IPaymu(t *testing.T) {
	var callbackURL string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			NotifyURL string `json:"notifyUrl"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		callbackURL = body.NotifyURL
		_, _ = io.WriteString(w, `{"Status":200,"Message":"success","Data":{"TransactionId":3084673,"PaymentNo":"7007014001444348","Expired":"2026-12-06 10:00:00"}}`)
	}))
	t.Cleanup(vendor.Close)

	vendorFlow(t, "ipaymu",
		map[string]string{"va": "1179000899", "api_key": "SANDBOX-k"},
		ipaymu.New(ipaymu.Options{Endpoints: gateway.Endpoints{Sandbox: vendor.URL}}),
		func() string { return callbackURL },
		func(paymentID string) *http.Request {
			// Fields sorted by name, encoded as PHP's json_encode would.
			signed := `{"reference_id":"` + paymentID + `","status":"berhasil","status_code":"1","trx_id":"3084673","url":"https:\/\/pay.example.test"}`
			form := url.Values{
				"reference_id": {paymentID}, "status": {"berhasil"}, "status_code": {"1"}, "trx_id": {"3084673"},
				"url": {"https://pay.example.test"}, "signature": {hmacHex("1179000899", signed)},
			}
			req, _ := http.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return req
		}, `"status":"ok"`)
}

func TestVendor_Faspay(t *testing.T) {
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			BillNo    string `json:"bill_no"`
			BillTotal string `json:"bill_total"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.BillTotal != "7500000" {
			t.Errorf("bill_total = %q, want Faspay's two implied decimals", body.BillTotal)
		}
		_, _ = io.WriteString(w, `{"trx_id":"7007014001444348","merchant_id":"99999","bill_no":"`+body.BillNo+
			`","response_code":"00","response_desc":"Success","redirect_url":"https://faspay.example/p"}`)
	}))
	t.Cleanup(vendor.Close)

	sha1md5 := func(s string) string {
		m := md5.Sum([]byte(s))                         //nolint:gosec // Faspay's scheme
		h := sha1.Sum([]byte(hex.EncodeToString(m[:]))) //nolint:gosec // Faspay's scheme
		return hex.EncodeToString(h[:])
	}
	vendorFlow(t, "faspay",
		map[string]string{"merchant_id": "99999", "merchant_name": "Toko", "user_id": "bot99999", "password": "pw"},
		faspay.New(faspay.Options{Endpoints: gateway.Endpoints{Sandbox: vendor.URL}}),
		nil,
		func(paymentID string) *http.Request {
			body, _ := json.Marshal(map[string]string{
				"request": "Payment Notification", "trx_id": "7007014001444348", "merchant_id": "99999", "merchant": "Toko",
				"bill_no": paymentID, "payment_date": "2026-12-05 10:30:00", "payment_status_code": "2",
				"signature": sha1md5("bot99999pw" + paymentID + "2"),
			})
			req, _ := http.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")
			return req
		}, `"response_code":"00"`)
}
