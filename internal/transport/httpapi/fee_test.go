package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFees_ScheduleEstimateReportAndSuggestion(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")

	schedule := map[string]any{
		"tax_bps": 1100,
		"rules": []map[string]any{
			{"method": "qris", "max_amount": 500000, "bps": 0, "flat": 0},
			{"method": "virtual_account", "bps": 0, "flat": 4000},
		},
	}
	var saved struct {
		Provider string
		Rules    []map[string]any
		TaxBps   int64 `json:"tax_bps"`
	}
	if code := call(t, srv, "PUT", "/v1/fees/fake", apiKey, nil, schedule, &saved); code != 200 || saved.Provider != "fake" || len(saved.Rules) != 2 || saved.TaxBps != 1100 {
		t.Fatalf("save: %d %+v", code, saved)
	}
	var list struct{ Schedules []map[string]any }
	if code := call(t, srv, "GET", "/v1/fees", apiKey, nil, nil, &list); code != 200 || len(list.Schedules) != 1 {
		t.Fatalf("list: %d %+v", code, list)
	}

	var p struct {
		EstimatedFee *int64 `json:"estimated_fee"`
	}
	call(t, srv, "POST", "/v1/payments", apiKey, nil, paymentBody("INV-FEE"), &p)
	if p.EstimatedFee == nil || *p.EstimatedFee != 4440 {
		t.Fatalf("estimated fee = %v, want 4000 + 11%% tax", p.EstimatedFee)
	}

	today := time.Now().In(time.FixedZone("WIB", 7*3600))
	var report struct {
		Rows  []map[string]any
		Total struct{ Payments int64 }
	}
	r := get(t, srv, apiKey, "/v1/fees/report?from="+today.Format(time.DateOnly)+"&to="+today.AddDate(0, 0, 1).Format(time.DateOnly))
	_ = json.Unmarshal(r.body, &report)
	if r.status != 200 || report.Total.Payments != 1 {
		t.Fatalf("report: %d %s", r.status, r.body)
	}

	// The checkout page marks QRIS, free under this schedule, as suggested.
	l := createLink(t, srv, apiKey, map[string]any{
		"amount": 75000, "description": "Kaos", "channels": vaAndQRIS, "provider": "fake", "suggest_cheapest": true,
	})
	_, page := browser{t, srv}.do("GET", "/pay/"+l.ID, nil)
	qris := page[strings.Index(page, `value="qris:qris"`):]
	if !strings.Contains(qris[:200], "Disarankan") || strings.Count(page, "Disarankan") != 1 {
		t.Fatalf("suggestion not on QRIS only:\n%s", page)
	}

	if code := call(t, srv, "DELETE", "/v1/fees/fake", apiKey, nil, nil, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code := call(t, srv, "DELETE", "/v1/fees/fake", apiKey, nil, nil, nil); code != 404 {
		t.Fatalf("delete again: %d", code)
	}
	for name, body := range map[string]map[string]any{
		"bad method": {"rules": []map[string]any{{"method": "cash", "bps": 1}}},
		"bps > 100%": {"rules": []map[string]any{{"method": "qris", "bps": 20000}}},
	} {
		if r := do(t, srv, "PUT", "/v1/fees/fake", apiKey, "", body); r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	if r := do(t, srv, "PUT", "/v1/fees/paypal", apiKey, "", schedule); r.status != 422 {
		t.Errorf("unknown provider: %d", r.status)
	}
}

func TestRouting_Strategy(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	var got struct{ Strategy string }
	call(t, srv, "GET", "/v1/routing", apiKey, nil, nil, &got)
	if got.Strategy != "ordered" {
		t.Fatalf("default strategy = %q", got.Strategy)
	}
	call(t, srv, "PUT", "/v1/routing", apiKey, nil, map[string]any{"default": []string{"fake"}, "strategy": "cheapest"}, &got)
	if got.Strategy != "cheapest" {
		t.Fatalf("saved strategy = %q", got.Strategy)
	}
	if r := do(t, srv, "PUT", "/v1/routing", apiKey, "", map[string]any{"strategy": "random"}); r.status != 422 {
		t.Fatalf("bad strategy: %d", r.status)
	}
}
