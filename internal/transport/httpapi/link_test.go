package httpapi_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// browser fetches pages like a shopper's browser, without following
// redirects so tests can check where they point.
type browser struct {
	t   *testing.T
	srv *httptest.Server
}

// browserResponse is what a page request returned; the body is read and closed.
type browserResponse struct {
	StatusCode int
	Header     http.Header
}

func (b browser) do(method, path string, form url.Values) (browserResponse, string) {
	b.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequestWithContext(b.t.Context(), method, b.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return browserResponse{StatusCode: resp.StatusCode, Header: resp.Header}, string(raw)
}

type link struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Status   string `json:"status"`
	Payments int    `json:"payments"`
}

func createLink(t *testing.T, srv *httptest.Server, apiKey string, body map[string]any) link {
	t.Helper()
	var l link
	if code := call(t, srv, "POST", "/v1/payment-links", apiKey, nil, body, &l); code != 201 {
		t.Fatalf("create link: %d", code)
	}
	return l
}

var vaAndQRIS = []map[string]string{
	{"method": "virtual_account", "channel": "bca"},
	{"method": "qris", "channel": "qris"},
}

func TestLinks_API(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")

	l := createLink(t, srv, apiKey, map[string]any{"amount": 75000, "description": "Kaos hitam L", "channels": vaAndQRIS, "provider": "fake"})
	if l.URL != "https://pay.example.test/pay/"+l.ID || l.Status != "active" {
		t.Fatalf("link = %+v", l)
	}
	var page struct{ Links []link }
	if code := call(t, srv, "GET", "/v1/payment-links", apiKey, nil, nil, &page); code != 200 || len(page.Links) != 1 {
		t.Fatalf("list: %d %+v", code, page)
	}
	if code := call(t, srv, "POST", "/v1/payment-links/"+l.ID+"/deactivate", apiKey, nil, nil, &l); code != 200 || l.Status != "deactivated" {
		t.Fatalf("deactivate: %d %+v", code, l)
	}

	other, _ := merchantWithPaidPayment(t, srv, "Toko Lain")
	if code := call(t, srv, "GET", "/v1/payment-links/"+l.ID, other, nil, nil, nil); code != 404 {
		t.Fatalf("another merchant's link: %d", code)
	}
	for name, body := range map[string]map[string]any{
		"no channels":      {"amount": 75000, "description": "x"},
		"no description":   {"amount": 75000, "channels": vaAndQRIS},
		"unknown provider": {"description": "x", "channels": vaAndQRIS, "provider": "paypal"},
	} {
		if r := do(t, srv, "POST", "/v1/payment-links", apiKey, "", body); r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
}

func TestCheckout_PayThroughSingleUseLink(t *testing.T) {
	srv, fake := newServerWithFake(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko Budi")
	merchant := merchantID(t, srv, apiKey)
	l := createLink(t, srv, apiKey, map[string]any{"amount": 75000, "description": "Kaos hitam L", "channels": vaAndQRIS, "provider": "fake"})
	b := browser{t, srv}

	resp, page := b.do("GET", "/pay/"+l.ID, nil)
	if resp.StatusCode != 200 || !strings.Contains(page, "Kaos hitam L") || !strings.Contains(page, "Rp75.000") ||
		!strings.Contains(page, "Toko Budi") || !strings.Contains(page, `value="qris:qris"`) {
		t.Fatalf("checkout page: %d\n%s", resp.StatusCode, page)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("page headers: %v", resp.Header)
	}

	resp, _ = b.do("POST", "/pay/"+l.ID, url.Values{"channel": {"virtual_account:bca"}, "name": {"Budi"}, "phone": {"0812"}})
	statusPath := resp.Header.Get("Location")
	if resp.StatusCode != 303 || !strings.HasPrefix(statusPath, "/status/pst_") {
		t.Fatalf("submit: %d %q", resp.StatusCode, statusPath)
	}
	created := fake.Creates[len(fake.Creates)-1]
	if created.ReturnURL != "https://pay.example.test"+statusPath || created.Customer.Name != "Budi" || created.Amount != 75000 ||
		!strings.HasPrefix(created.NotifyURL, "https://pay.example.test/webhooks/fake/mch_") {
		t.Fatalf("provider request: %+v", created)
	}

	resp, page = b.do("GET", statusPath, nil)
	if resp.StatusCode != 200 || !strings.Contains(page, "8800123456") || !strings.Contains(page, "Menunggu pembayaran") ||
		!strings.Contains(page, `http-equiv="refresh"`) {
		t.Fatalf("status page: %d\n%s", resp.StatusCode, page)
	}

	// A single-use link with a pending payment sends the customer back to it.
	if resp, _ = b.do("GET", "/pay/"+l.ID, nil); resp.StatusCode != 303 || resp.Header.Get("Location") != statusPath {
		t.Fatalf("revisit while pending: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// The merchant sees the payment, with its link and status URL.
	var list struct {
		Payments []struct {
			ID        string `json:"id"`
			LinkID    string `json:"link_id"`
			StatusURL string `json:"status_url"`
		}
	}
	call(t, srv, "GET", "/v1/payments?link_id="+l.ID, apiKey, nil, nil, &list)
	if len(list.Payments) != 1 || list.Payments[0].LinkID != l.ID || list.Payments[0].StatusURL != "https://pay.example.test"+statusPath {
		t.Fatalf("payments of the link: %+v", list)
	}

	call(t, srv, "POST", "/webhooks/fake/"+merchant, "", map[string]string{"X-Fake-Token": "s3cret"},
		map[string]string{"payment_id": list.Payments[0].ID, "status": "paid"}, nil)
	if resp, page = b.do("GET", "/pay/"+l.ID, nil); resp.StatusCode != 410 || !strings.Contains(page, "Sudah dibayar") {
		t.Fatalf("paid link: %d\n%s", resp.StatusCode, page)
	}
	if _, page = b.do("GET", statusPath, nil); !strings.Contains(page, "Lunas") || strings.Contains(page, `http-equiv="refresh"`) {
		t.Fatalf("paid status page:\n%s", page)
	}
	call(t, srv, "GET", "/v1/payment-links/"+l.ID, apiKey, nil, nil, &l)
	if l.Status != "completed" || l.Payments != 1 {
		t.Fatalf("link after payment: %+v", l)
	}
}

func TestCheckout_OpenAmountAndErrors(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	l := createLink(t, srv, apiKey, map[string]any{"description": "Donasi", "channels": vaAndQRIS, "provider": "fake", "single_use": false})
	b := browser{t, srv}

	if _, page := b.do("GET", "/pay/"+l.ID, nil); !strings.Contains(page, `name="amount"`) {
		t.Fatal("open-amount link shows no amount field")
	}
	resp, page := b.do("POST", "/pay/"+l.ID, url.Values{"channel": {"qris:qris"}, "amount": {"500"}, "name": {"Sari"}})
	if resp.StatusCode != 422 || !strings.Contains(page, "Jumlah harus antara") || !strings.Contains(page, `value="Sari"`) {
		t.Fatalf("amount too small: %d\n%s", resp.StatusCode, page)
	}
	if resp, _ = b.do("POST", "/pay/"+l.ID, url.Values{"channel": {"ewallet:ovo"}, "amount": {"50000"}}); resp.StatusCode != 422 {
		t.Fatalf("channel not offered: %d", resp.StatusCode)
	}
	// A multi-use link takes several payments.
	for range 2 {
		if resp, _ = b.do("POST", "/pay/"+l.ID, url.Values{"channel": {"qris:qris"}, "amount": {"50000"}}); resp.StatusCode != 303 {
			t.Fatalf("multi-use payment: %d", resp.StatusCode)
		}
	}

	call(t, srv, "POST", "/v1/payment-links/"+l.ID+"/deactivate", apiKey, nil, nil, nil)
	if resp, _ = b.do("GET", "/pay/"+l.ID, nil); resp.StatusCode != 410 {
		t.Fatalf("deactivated: %d", resp.StatusCode)
	}
	if resp, _ = b.do("POST", "/pay/"+l.ID, url.Values{"channel": {"qris:qris"}, "amount": {"50000"}}); resp.StatusCode != 410 {
		t.Fatalf("pay on deactivated: %d", resp.StatusCode)
	}
	if resp, _ = b.do("GET", "/pay/plk_unknown", nil); resp.StatusCode != 404 {
		t.Fatalf("unknown link: %d", resp.StatusCode)
	}
	if resp, _ = b.do("GET", "/status/pst_unknown", nil); resp.StatusCode != 404 {
		t.Fatalf("unknown status token: %d", resp.StatusCode)
	}
}

func TestStatusPage_RendersQRCode(t *testing.T) {
	srv, fake := newServerWithFake(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	fake.Action = &domain.PaymentAction{QRString: "00020101021226670016COM.NOBUBANK.WWW"}

	var p struct {
		StatusURL string `json:"status_url"`
	}
	body := paymentBody("INV-QR")
	body["method"], body["channel"] = "qris", "qris"
	call(t, srv, "POST", "/v1/payments", apiKey, nil, body, &p)
	path := strings.TrimPrefix(p.StatusURL, "https://pay.example.test")

	b := browser{t, srv}
	if _, page := b.do("GET", path, nil); !strings.Contains(page, `src="`+path+`/qr.png"`) {
		t.Fatalf("no QR image on the status page:\n%s", page)
	}
	resp, png := b.do("GET", path+"/qr.png", nil)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" || !bytes.HasPrefix([]byte(png), []byte("\x89PNG")) {
		t.Fatalf("qr.png: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}
