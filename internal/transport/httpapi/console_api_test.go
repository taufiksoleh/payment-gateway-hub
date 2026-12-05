package httpapi_test

import (
	"strings"
	"testing"
	"time"

	"net/http"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/httpapi"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

func TestEventsStatsAndSettingsEndpoints(t *testing.T) {
	srv, fake := newServerWithFake(t)
	apiKey, paymentID := merchantWithPaidPayment(t, srv, "Toko")

	if r := get(t, srv, apiKey, "/v1/payments/"+paymentID+"/events"); r.status != 200 || !strings.Contains(string(r.body), `"type":"payment.paid"`) {
		t.Fatalf("events: %d %s", r.status, r.body)
	}
	if r := get(t, srv, apiKey, "/v1/webhooks?payment_id=nope"); !strings.Contains(string(r.body), `"webhooks":[]`) {
		t.Fatalf("payment filter: %s", r.body)
	}

	day := time.Now().In(time.FixedZone("WIB", 7*3600))
	r := get(t, srv, apiKey, "/v1/stats?from="+day.Format(time.DateOnly)+"&to="+day.AddDate(0, 0, 1).Format(time.DateOnly))
	if r.status != 200 || !strings.Contains(string(r.body), `"status":"paid","count":1,"amount":75000`) {
		t.Fatalf("stats: %d %s", r.status, r.body)
	}

	var s struct {
		WebhookURL string `json:"webhook_url"`
	}
	if code := call(t, srv, "PATCH", "/v1/settings", apiKey, nil, map[string]string{"webhook_url": "https://toko.example/hook"}, &s); code != 200 || s.WebhookURL != "https://toko.example/hook" {
		t.Fatalf("webhook url: %d %+v", code, s)
	}
	if r := do(t, srv, "PATCH", "/v1/settings", apiKey, "", map[string]string{"webhook_url": "ftp://x"}); r.status != 422 {
		t.Fatalf("bad webhook url: %d", r.status)
	}
	var sec struct {
		WebhookSecret string `json:"webhook_secret"`
	}
	if code := call(t, srv, "POST", "/v1/settings/webhook-secret/rotate", apiKey, nil, nil, &sec); code != 200 || !strings.HasPrefix(sec.WebhookSecret, "whsec_") {
		t.Fatalf("rotate secret: %d %+v", code, sec)
	}

	var conn struct {
		OK      bool
		Message string
	}
	call(t, srv, "POST", "/v1/gateways/fake/test", apiKey, nil, nil, &conn)
	if !conn.OK {
		t.Fatalf("test connection: %+v", conn)
	}
	fake.StatusErr = &gateway.ProviderError{Provider: "fake", StatusCode: 401, Message: "bad key"}
	call(t, srv, "POST", "/v1/gateways/fake/test", apiKey, nil, nil, &conn)
	if conn.OK || !strings.Contains(conn.Message, "rejected the credentials") {
		t.Fatalf("rejected credentials: %+v", conn)
	}
}

func TestAdmin_ConsoleUsers(t *testing.T) {
	merchants := memory.NewMerchantRepo()
	consoleSvc := usecase.NewConsoleService(memory.NewConsoleRepo(), merchants, nil)
	srv := newTestServer(t, func(d *httpapi.Deps) {
		d.Merchants = usecase.NewMerchantService(usecase.MerchantServiceDeps{
			Merchants: merchants, Keys: memory.NewAPIKeyRepo(), Creds: memory.NewCredentialRepo(),
			Gateways: gateway.NewRegistry(gatewaytest.New("fake")), Routing: memory.NewRoutingRepo(),
		})
		d.ConsoleUsers = consoleSvc
		d.PublicURL = "https://pay.example.test"
	})

	var op struct {
		ID       string `json:"id"`
		Email    string `json:"email"`
		Operator bool   `json:"operator"`
	}
	body := map[string]string{"email": "Ops@Hub.example", "name": "Ops", "password": "correct horse battery"}
	if code := call(t, srv.Server, "POST", "/v1/operators", "", nil, body, nil); code != http.StatusUnauthorized {
		t.Fatalf("without admin token: %d", code)
	}
	if code := call(t, srv.Server, "POST", "/v1/operators", adminToken, nil, body, &op); code != http.StatusCreated || !op.Operator || op.Email != "ops@hub.example" {
		t.Fatalf("create operator: %d %+v", code, op)
	}
	if code := call(t, srv.Server, "POST", "/v1/operators", adminToken, nil, body, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate operator: %d", code)
	}

	var m struct {
		ID string `json:"id"`
	}
	call(t, srv.Server, "POST", "/v1/merchants", adminToken, nil, map[string]string{"name": "Toko"}, &m)
	var inv struct {
		URL string `json:"url"`
	}
	code := call(t, srv.Server, "POST", "/v1/merchants/"+m.ID+"/console-invites", adminToken, nil, map[string]string{"email": "owner@toko.example"}, &inv)
	if code != http.StatusCreated || !strings.HasPrefix(inv.URL, "https://pay.example.test/console/invite/inv_") {
		t.Fatalf("invite: %d %+v", code, inv)
	}
	token := strings.TrimPrefix(inv.URL, "https://pay.example.test/console/invite/")
	if got, _, err := consoleSvc.FindInvite(t.Context(), token); err != nil || got.Role != domain.RoleOwner {
		t.Fatalf("invite stored: %+v %v", got, err)
	}
	if code := call(t, srv.Server, "POST", "/v1/merchants/mch_nope/console-invites", adminToken, nil, map[string]string{"email": "a@b.example"}, nil); code != http.StatusNotFound {
		t.Fatalf("unknown merchant: %d", code)
	}
}
