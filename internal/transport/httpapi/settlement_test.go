package httpapi_test

import (
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// upload sends a CSV body.
func upload(t *testing.T, srv *httptest.Server, apiKey, query, body string) response {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/v1/settlements/imports?"+query, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "text/csv")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, header: resp.Header, body: b}
}

func get(t *testing.T, srv *httptest.Server, apiKey, path string) response {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, header: resp.Header, body: b}
}

func TestSettlements_ImportReconcileAndExport(t *testing.T) {
	srv := newServer(t)
	apiKey, paymentID := merchantWithPaidPayment(t, srv, "Toko")
	today := time.Now().In(time.FixedZone("WIB", 7*3600)).Format(time.DateOnly)

	report := "Order ID;Gross Amount;Fee;Settlement Date\n" +
		paymentID + ";75.000;2.100;" + today + "\n" +
		"=cmd|' /C calc'!A0;10.000;0;" + today + "\n"

	r := upload(t, srv, apiKey, "provider=fake&filename=nov.csv", report)
	var batch struct {
		Lines, Imported, Matched, Unmatched, Mismatched int
		Filename                                        string
	}
	_ = json.Unmarshal(r.body, &batch)
	if r.status != 201 || batch.Lines != 2 || batch.Imported != 2 || batch.Matched != 1 || batch.Unmatched != 1 || batch.Filename != "nov.csv" {
		t.Fatalf("import: %d %s", r.status, r.body)
	}
	if r := upload(t, srv, apiKey, "provider=fake", report); r.status != 201 || !strings.Contains(string(r.body), `"imported":0`) {
		t.Fatalf("re-import must import nothing: %d %s", r.status, r.body)
	}

	var lines struct {
		Lines []struct {
			PaymentID string `json:"payment_id"`
			Status    string `json:"status"`
			Net       int64  `json:"net"`
		} `json:"lines"`
	}
	r = get(t, srv, apiKey, "/v1/settlements/lines?status=matched")
	_ = json.Unmarshal(r.body, &lines)
	if r.status != 200 || len(lines.Lines) != 1 || lines.Lines[0].PaymentID != paymentID || lines.Lines[0].Net != 72900 {
		t.Fatalf("lines: %d %s", r.status, r.body)
	}

	var rep struct {
		Paid      struct{ Count, Amount int64 }
		Settled   struct{ Count, Gross, Net int64 }
		Unmatched struct{ Count int64 }
		Unsettled struct{ Count int64 }
	}
	from := url.QueryEscape(today)
	r = get(t, srv, apiKey, "/v1/reconciliation?from="+from+"&to="+time.Now().AddDate(0, 0, 2).Format(time.DateOnly))
	_ = json.Unmarshal(r.body, &rep)
	if r.status != 200 || rep.Paid.Count != 1 || rep.Paid.Amount != 75000 || rep.Settled.Count != 1 || rep.Settled.Net != 72900 ||
		rep.Unmatched.Count != 1 || rep.Unsettled.Count != 0 {
		t.Fatalf("report: %d %s", r.status, r.body)
	}

	// A second paid payment has no report row: unsettled at once with
	// grace_days=0, but not within the default three days.
	var p2 struct {
		ID string `json:"id"`
	}
	call(t, srv, "POST", "/v1/payments", apiKey, nil, paymentBody("INV-UNSETTLED"), &p2)
	call(t, srv, "POST", "/webhooks/fake/"+merchantID(t, srv, apiKey), "", map[string]string{"X-Fake-Token": "s3cret"},
		map[string]string{"payment_id": p2.ID, "status": "paid"}, nil)
	unsettled := func(query string) int64 {
		t.Helper()
		var out struct{ Unsettled struct{ Count int64 } }
		r := get(t, srv, apiKey, "/v1/reconciliation?from="+from+"&to="+time.Now().AddDate(0, 0, 2).Format(time.DateOnly)+query)
		_ = json.Unmarshal(r.body, &out)
		return out.Unsettled.Count
	}
	if got := unsettled(""); got != 0 {
		t.Fatalf("default grace: unsettled %d, want 0", got)
	}
	if got := unsettled("&grace_days=0"); got != 1 {
		t.Fatalf("grace_days=0: unsettled %d, want 1", got)
	}

	r = get(t, srv, apiKey, "/v1/settlements/lines/export")
	rows, err := csv.NewReader(strings.NewReader(string(r.body))).ReadAll()
	if err != nil || r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Type"), "text/csv") || len(rows) != 3 || rows[0][0] != "id" {
		t.Fatalf("lines export: %d %v %q", r.status, err, r.body)
	}
	for _, row := range rows[1:] {
		if strings.HasPrefix(row[4], "=") {
			t.Fatalf("formula not neutralised in export: %q", row[4])
		}
	}

	r = get(t, srv, apiKey, "/v1/payments/export?status=paid")
	rows, _ = csv.NewReader(strings.NewReader(string(r.body))).ReadAll()
	if r.status != 200 || len(rows) != 3 || !strings.Contains(r.header.Get("Content-Disposition"), "payments.csv") {
		t.Fatalf("payments export: %d %q", r.status, r.body)
	}
	found := false
	for _, row := range rows[1:] {
		if row[0] == paymentID {
			found = row[8] == "75000" && strings.HasSuffix(row[12], "Z")
		}
	}
	if !found {
		t.Fatalf("paid payment missing or malformed in export: %q", r.body)
	}
}

func TestSettlements_Validation(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	for name, tc := range map[string]struct{ query, body, field string }{
		"no provider":      {"", "order_id,amount,date\nx,1,2026-11-01\n", "provider"},
		"unknown provider": {"provider=paypal", "order_id,amount,date\nx,1,2026-11-01\n", "provider"},
		"missing column":   {"provider=fake", "order_id,date\nx,2026-11-01\n", "gross_column"},
		"named column":     {"provider=fake&gross_column=Total", "order_id,amount,date\nx,1,2026-11-01\n", "gross_column"},
	} {
		r := upload(t, srv, apiKey, tc.query, tc.body)
		if r.status != 422 || !strings.Contains(string(r.body), `"field":"`+tc.field+`"`) {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	for name, path := range map[string]string{
		"report without dates": "/v1/reconciliation",
		"bad date":             "/v1/reconciliation?from=yesterday&to=2026-12-01",
		"bad export filter":    "/v1/payments/export?created_from=nope",
	} {
		if r := get(t, srv, apiKey, path); r.status != 422 {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
}

// merchantID reads the merchant id from the gateway's webhook path.
func merchantID(t *testing.T, srv *httptest.Server, apiKey string) string {
	t.Helper()
	var out struct {
		Gateways []struct {
			WebhookPath string `json:"webhook_path"`
		} `json:"gateways"`
	}
	call(t, srv, "GET", "/v1/gateways", apiKey, nil, nil, &out)
	parts := strings.Split(out.Gateways[0].WebhookPath, "/")
	return parts[len(parts)-1]
}
