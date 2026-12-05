package hub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	hub "github.com/taufiksoleh/payment-gateway-hub/sdk/go"
)

func TestWebhookVectors(t *testing.T) {
	raw, err := os.ReadFile("../testdata/webhook-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Secret, Body string
		Tolerance    int64 `json:"tolerance_seconds"`
		Cases        []struct {
			Name, Header string
			Now          int64
			Valid        bool
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cases {
		e, err := hub.VerifyWebhookAt([]byte(v.Body), c.Header, v.Secret, time.Duration(v.Tolerance)*time.Second, time.Unix(c.Now, 0))
		if c.Valid && (err != nil || e.ID != "evt_1" || e.Type != "payment.paid") {
			t.Errorf("%s: %v %+v", c.Name, err, e)
		}
		if !c.Valid && !errors.Is(err, hub.ErrInvalidSignature) {
			t.Errorf("%s: accepted", c.Name)
		}
	}
	if _, err := hub.VerifyWebhookAt([]byte(v.Body), v.Cases[0].Header, "wrong secret", time.Hour, time.Unix(1700000000, 0)); err == nil {
		t.Error("wrong secret accepted")
	}
}

func TestClient(t *testing.T) {
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, body = r, nil
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/payments":
			if r.Method == "GET" {
				_, _ = w.Write([]byte(`{"payments":[{"id":"pay_1","status":"paid"}],"next_cursor":"pay_1"}`))
				return
			}
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":"pay_1","status":"pending","action":{"virtual_account_number":"8808"}}`))
		default:
			w.Header().Set("X-Request-Id", "req_1")
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"payment not found"}}`))
		}
	}))
	defer srv.Close()
	c := hub.New(srv.URL+"/", "key_1")
	ctx := context.Background()

	p, err := c.CreatePayment(ctx, hub.CreatePayment{OrderID: "INV-1", Method: "virtual_account", Channel: "bca", Amount: 75000}, hub.IdempotencyKey("INV-1"))
	if err != nil || p.Action.VirtualAccountNumber != "8808" {
		t.Fatalf("create: %+v %v", p, err)
	}
	if got.Header.Get("Authorization") != "Bearer key_1" || got.Header.Get("Idempotency-Key") != "INV-1" {
		t.Errorf("headers: %v", got.Header)
	}
	if !bytes.Equal(body, []byte(`{"order_id":"INV-1","method":"virtual_account","channel":"bca","amount":75000}`)) {
		t.Errorf("body: %s", body)
	}

	page, err := c.ListPayments(ctx, hub.PaymentFilter{Status: "paid", Limit: 10})
	if err != nil || len(page.Payments) != 1 || page.NextCursor != "pay_1" || got.URL.RawQuery != "limit=10&status=paid" {
		t.Fatalf("list: %+v %v %s", page, err, got.URL.RawQuery)
	}

	_, err = c.GetPayment(ctx, "pay/../x")
	var herr *hub.Error
	if !errors.As(err, &herr) || herr.StatusCode != 404 || herr.Code != "not_found" || herr.RequestID != "req_1" {
		t.Fatalf("error: %v", err)
	}
	if got.URL.EscapedPath() != "/v1/payments/pay%2F..%2Fx" {
		t.Errorf("id not escaped: %s", got.URL.EscapedPath())
	}
}

// TestAgainstHub runs the test-mode flow against a real hub when HUB_URL
// and HUB_ADMIN_TOKEN are set (CI starts one).
func TestAgainstHub(t *testing.T) {
	base, admin := os.Getenv("HUB_URL"), os.Getenv("HUB_ADMIN_TOKEN")
	if base == "" || admin == "" {
		t.Skip("HUB_URL and HUB_ADMIN_TOKEN not set")
	}
	ctx := context.Background()
	apiKey := registerMerchant(t, base, admin)
	c := hub.New(base, apiKey)

	order := "GO-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	p, err := c.CreatePayment(ctx, hub.CreatePayment{OrderID: order, Provider: "test", Method: "virtual_account", Channel: "bca", Amount: 75000}, hub.IdempotencyKey(order))
	if err != nil || p.Status != "pending" || p.Action.VirtualAccountNumber == "" {
		t.Fatalf("create: %+v %v", p, err)
	}
	if p, err = c.SimulatePayment(ctx, p.ID, "paid", ""); err != nil || p.Status != "paid" {
		t.Fatalf("simulate: %+v %v", p, err)
	}
	if p, err = c.Refund(ctx, p.ID, 25000, "test", hub.IdempotencyKey(order+"-r")); err != nil || p.Status != "partially_refunded" {
		t.Fatalf("refund: %+v %v", p, err)
	}
	if page, err := c.ListPayments(ctx, hub.PaymentFilter{OrderID: order}); err != nil || len(page.Payments) != 1 {
		t.Fatalf("list: %+v %v", page, err)
	}
	if ev, err := c.PaymentEvents(ctx, p.ID); err != nil || len(ev) != 2 || ev[0].Type == "" {
		t.Fatalf("events: %+v %v", ev, err)
	}
	var herr *hub.Error
	if _, err := c.SimulatePayment(ctx, p.ID, "paid", ""); !errors.As(err, &herr) || herr.Code != "invalid_state" {
		t.Fatalf("second simulate: %v", err)
	}
}

func registerMerchant(t *testing.T, base, admin string) string {
	t.Helper()
	do := func(method, path, token, body string) map[string]any {
		req, _ := http.NewRequestWithContext(context.Background(), method, base+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if resp.StatusCode >= 300 {
			t.Fatalf("%s %s: %d %v", method, path, resp.StatusCode, out)
		}
		return out
	}
	key := do("POST", "/v1/merchants", admin, `{"name":"Go SDK test"}`)["api_key"].(string)
	do("PUT", "/v1/gateways/test", key, `{"environment":"sandbox"}`)
	return key
}
