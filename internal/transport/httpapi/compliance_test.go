package httpapi_test

import (
	"strings"
	"testing"
)

func TestAuditLog_RecordsChanges(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	call(t, srv, "PATCH", "/v1/settings", apiKey, nil, map[string]bool{"require_idempotency_key": false}, nil)
	call(t, srv, "GET", "/v1/payments", apiKey, nil, nil, nil)                    // reads are not audited
	do(t, srv, "PUT", "/v1/routing", apiKey, "", map[string]any{"strategy": "x"}) // failures are not audited

	r := get(t, srv, apiKey, "/v1/audit-log?limit=50")
	actions := map[string]bool{}
	for _, line := range strings.Split(string(r.body), `"action":"`)[1:] {
		actions[line[:strings.Index(line, `"`)]] = true
	}
	for _, want := range []string{"PUT /v1/gateways/{provider}", "POST /v1/payments", "PATCH /v1/settings"} {
		if !actions[want] {
			t.Errorf("audit log lacks %q: %s", want, r.body)
		}
	}
	if actions["GET /v1/payments"] || actions["PUT /v1/routing"] {
		t.Errorf("reads or failures were audited: %s", r.body)
	}
	if !strings.Contains(string(r.body), `"actor":"api_key:key_`) || !strings.Contains(string(r.body), `"request_id":"req_`) {
		t.Errorf("entries lack actor or request id: %s", r.body)
	}
}

func TestCustomerData_ExportAndErase(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	body := paymentBody("INV-PII")
	body["customer"] = map[string]string{"name": "Budi", "email": "budi@example.com", "phone": "0812-3456-7890"}
	call(t, srv, "POST", "/v1/payments", apiKey, nil, body, nil)

	r := get(t, srv, apiKey, "/v1/customers/payments?phone=%2B6281234567890")
	if r.status != 200 || !strings.Contains(string(r.body), "INV-PII") || !strings.Contains(string(r.body), "budi@example.com") {
		t.Fatalf("export: %d %s", r.status, r.body)
	}
	var erased struct{ Erased int }
	if code := call(t, srv, "POST", "/v1/customers/erase", apiKey, nil, map[string]string{"email": "BUDI@example.com"}, &erased); code != 200 || erased.Erased != 1 {
		t.Fatalf("erase: %d %+v", code, erased)
	}
	if r := get(t, srv, apiKey, "/v1/customers/payments?email=budi@example.com"); strings.Contains(string(r.body), "INV-PII") {
		t.Fatalf("erased customer still exported: %s", r.body)
	}
	if r := get(t, srv, apiKey, "/v1/customers/payments"); r.status != 422 {
		t.Fatalf("no email or phone: %d", r.status)
	}
}
