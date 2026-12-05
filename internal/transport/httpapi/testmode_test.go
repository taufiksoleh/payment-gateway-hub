package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestTestMode(t *testing.T) {
	srv := newServer(t)
	var m struct {
		APIKey string `json:"api_key"`
	}
	call(t, srv, "POST", "/v1/merchants", adminToken, nil, map[string]string{"name": "Toko"}, &m)

	if code := call(t, srv, "PUT", "/v1/gateways/test", m.APIKey, nil, map[string]any{"environment": "production"}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("test provider in production: %d", code)
	}
	if code := call(t, srv, "PUT", "/v1/gateways/test", m.APIKey, nil, map[string]any{"environment": "sandbox"}, nil); code != http.StatusOK {
		t.Fatalf("connect test provider: %d", code)
	}

	type payment struct {
		ID            string `json:"id"`
		Status        string `json:"status"`
		Provider      string `json:"provider"`
		FailureReason string `json:"failure_reason"`
		Action        struct {
			VirtualAccountNumber string `json:"virtual_account_number"`
			QRString             string `json:"qr_string"`
		} `json:"action"`
	}
	create := func(order string, amount int64, method, channel string) (int, payment) {
		var p payment
		code := call(t, srv, "POST", "/v1/payments", m.APIKey, nil, map[string]any{
			"order_id": order, "provider": "test", "method": method, "channel": channel, "amount": amount,
		}, &p)
		return code, p
	}

	code, va := create("T-1", 75000, "virtual_account", "bca")
	if code != http.StatusCreated || va.Status != "pending" || !strings.HasPrefix(va.Action.VirtualAccountNumber, "8808") {
		t.Fatalf("create VA: %d %+v", code, va)
	}
	if code, qr := create("T-2", 10000, "qris", "qris"); code != http.StatusCreated || qr.Action.QRString == "" {
		t.Fatalf("create QRIS: %d %+v", code, qr)
	}

	var got payment
	if code := call(t, srv, "POST", "/v1/payments/"+va.ID+"/simulate", m.APIKey, nil, map[string]string{"status": "refunded"}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad status: %d", code)
	}
	if code := call(t, srv, "POST", "/v1/payments/"+va.ID+"/simulate", m.APIKey, nil, map[string]string{"status": "paid"}, &got); code != http.StatusOK || got.Status != "paid" {
		t.Fatalf("simulate paid: %d %+v", code, got)
	}
	if code := call(t, srv, "POST", "/v1/payments/"+va.ID+"/simulate", m.APIKey, nil, map[string]string{"status": "expired"}, nil); code != http.StatusConflict {
		t.Fatalf("simulate twice: %d", code)
	}
	r := get(t, srv, m.APIKey, "/v1/payments/"+va.ID+"/events")
	if r.status != http.StatusOK || !strings.Contains(string(r.body), `"type":"payment.paid"`) {
		t.Fatalf("paid event: %d %s", r.status, r.body)
	}
	if code := call(t, srv, "POST", "/v1/payments/"+va.ID+"/refunds", m.APIKey, nil, map[string]any{"amount": 5000}, &got); code != http.StatusOK || got.Status != "partially_refunded" {
		t.Fatalf("refund: %d %+v", code, got)
	}

	_, ex := create("T-3", 20000, "retail_outlet", "alfamart")
	if code := call(t, srv, "POST", "/v1/payments/"+ex.ID+"/simulate", m.APIKey, nil, map[string]string{"status": "failed", "failure_reason": "fraud_suspected"}, &got); code != http.StatusOK || got.FailureReason != "fraud_suspected" {
		t.Fatalf("simulate failed: %d %+v", code, got)
	}

	if code, declined := create("T-4", 10998, "virtual_account", "bca"); code != http.StatusCreated || declined.Status != "failed" || declined.FailureReason != "declined" {
		t.Fatalf("magic decline: %d %+v", code, declined)
	}
	if code, _ := create("T-5", 10999, "virtual_account", "bca"); code != http.StatusBadGateway {
		t.Fatalf("magic outage without another provider: %d", code)
	}

	// Payments at other providers can't be simulated.
	call(t, srv, "PUT", "/v1/gateways/fake", m.APIKey, nil, map[string]any{"environment": "sandbox", "secrets": map[string]string{"token": "x"}}, nil)
	var real payment
	call(t, srv, "POST", "/v1/payments", m.APIKey, nil, map[string]any{"order_id": "R-1", "provider": "fake", "method": "qris", "channel": "qris", "amount": 1000}, &real)
	if code := call(t, srv, "POST", "/v1/payments/"+real.ID+"/simulate", m.APIKey, nil, map[string]string{"status": "paid"}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("simulate a real payment: %d", code)
	}

	// With routing, the simulated outage fails over to the next provider.
	if code := call(t, srv, "PUT", "/v1/routing", m.APIKey, nil, map[string]any{"rules": []any{}, "default": []string{"test", "fake"}, "strategy": "ordered"}, nil); code != http.StatusOK {
		t.Fatalf("routing: %d", code)
	}
	var over payment
	code = call(t, srv, "POST", "/v1/payments", m.APIKey, nil, map[string]any{"order_id": "T-6", "method": "virtual_account", "channel": "bca", "amount": 10999}, &over)
	if code != http.StatusCreated || over.Provider != "fake" {
		t.Fatalf("failover: %d %+v", code, over)
	}
}
