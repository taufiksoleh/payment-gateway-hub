package httpapi_test

import (
	"strings"
	"testing"
)

func TestSavedMethods_API(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	merchant := merchantID(t, srv, apiKey)

	body := map[string]any{
		"order_id": "SUB-0", "provider": "fake", "method": "ewallet", "channel": "ovo", "amount": 99000,
		"save_payment_method": true, "customer_ref": "cust-42", "customer": map[string]string{"phone": "0812"},
	}
	var first struct {
		ID            string `json:"id"`
		SavedMethodID string `json:"saved_method_id"`
	}
	if code := call(t, srv, "POST", "/v1/payments", apiKey, nil, body, &first); code != 201 || first.SavedMethodID == "" {
		t.Fatalf("create with save: %d %+v", code, first)
	}
	r := get(t, srv, apiKey, "/v1/payment-methods?customer_ref=cust-42")
	if r.status != 200 || !strings.Contains(string(r.body), `"status":"pending"`) || strings.Contains(string(r.body), "fake-pm-") {
		t.Fatalf("list (and the provider token must stay hidden): %d %s", r.status, r.body)
	}

	charge := map[string]any{"order_id": "SUB-1", "amount": 99000}
	if r := do(t, srv, "POST", "/v1/payment-methods/"+first.SavedMethodID+"/charges", apiKey, "", charge); r.status != 409 {
		t.Fatalf("charge before authorization: %d %s", r.status, r.body)
	}
	call(t, srv, "POST", "/webhooks/fake/"+merchant, "", map[string]string{"X-Fake-Token": "s3cret"},
		map[string]string{"payment_id": first.ID, "status": "paid"}, nil)

	r = do(t, srv, "POST", "/v1/payment-methods/"+first.SavedMethodID+"/charges", apiKey, "charge-1", charge)
	if r.status != 201 || !strings.Contains(string(r.body), `"status":"paid"`) {
		t.Fatalf("charge: %d %s", r.status, r.body)
	}
	if r := get(t, srv, apiKey, "/v1/payment-methods/"+first.SavedMethodID); !strings.Contains(string(r.body), `"status":"active"`) {
		t.Fatalf("get: %s", r.body)
	}
	if code := call(t, srv, "DELETE", "/v1/payment-methods/"+first.SavedMethodID, apiKey, nil, nil, nil); code != 204 {
		t.Fatalf("revoke: %d", code)
	}
	if r := get(t, srv, apiKey, "/v1/payment-methods/"+first.SavedMethodID); !strings.Contains(string(r.body), `"status":"revoked"`) {
		t.Fatalf("after revoke: %s", r.body)
	}
	body["order_id"], body["method"], body["channel"] = "SUB-X", "qris", "qris"
	if r := do(t, srv, "POST", "/v1/payments", apiKey, "", body); r.status != 422 {
		t.Fatalf("saving QRIS: %d %s", r.status, r.body)
	}
}

func TestBranding_SettingsAndPages(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	var s struct {
		BrandColor string `json:"brand_color"`
		LogoURL    string `json:"logo_url"`
	}
	update := map[string]string{"brand_color": "#d63384", "logo_url": "https://toko.example/logo.png"}
	if code := call(t, srv, "PATCH", "/v1/settings", apiKey, nil, update, &s); code != 200 || s.BrandColor != "#d63384" {
		t.Fatalf("save branding: %d %+v", code, s)
	}
	l := createLink(t, srv, apiKey, map[string]any{"amount": 75000, "description": "Kaos", "channels": vaAndQRIS, "provider": "fake"})
	_, page := browser{t, srv}.do("GET", "/pay/"+l.ID, nil)
	if !strings.Contains(page, "--accent: #d63384") || !strings.Contains(page, `src="https://toko.example/logo.png"`) {
		t.Fatalf("branding missing on checkout:\n%s", page)
	}
	for name, bad := range map[string]map[string]string{
		"css injection": {"brand_color": "red;}body{display:none"},
		"http logo":     {"logo_url": "http://toko.example/logo.png"},
	} {
		if r := do(t, srv, "PATCH", "/v1/settings", apiKey, "", bad); r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
}
