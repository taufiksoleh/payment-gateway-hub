package console_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/testgw"
	"github.com/taufiksoleh/payment-gateway-hub/internal/notify"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/ratelimit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/totp"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/console"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

const pw = "correct horse battery"

type fixture struct {
	srv        *httptest.Server
	console    *usecase.ConsoleService
	payments   *usecase.PaymentService
	merchants  *usecase.MerchantService
	audit      *usecase.ComplianceService
	fake       *gatewaytest.Fake
	merchantID string
}

func setup(t *testing.T, limiter ratelimit.Limiter) *fixture {
	t.Helper()
	ctx := context.Background()
	fake := gatewaytest.New("fake")
	registry := gateway.NewRegistry(fake, testgw.New())
	merchantRepo := memory.NewMerchantRepo()
	creds := memory.NewCredentialRepo()
	routing := memory.NewRoutingRepo()
	ob := memory.NewOutbox(notify.EncodeEvent)
	paymentRepo := memory.NewPaymentRepo(ob)
	fees := memory.NewFeeRepo()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	payments := usecase.NewPaymentService(usecase.PaymentServiceDeps{
		Payments: paymentRepo, Claims: memory.NewOrderClaims(), Creds: creds, Gateways: registry, Routing: routing,
		Health: circuit.New[usecase.ProviderKey](5, time.Minute), Fees: fees, SavedMethods: memory.NewSavedMethodRepo(),
		PublicURL: "https://pay.example.test", Logger: log,
	})
	merchants := usecase.NewMerchantService(usecase.MerchantServiceDeps{
		Merchants: merchantRepo, Keys: memory.NewAPIKeyRepo(), Creds: creds, Gateways: registry, Routing: routing,
	})
	settlements := memory.NewSettlementRepo(paymentRepo)
	compliance := usecase.NewComplianceService(usecase.ComplianceServiceDeps{Payments: paymentRepo, Audit: memory.NewAuditRepo()})
	consoleSvc := usecase.NewConsoleService(memory.NewConsoleRepo(), merchantRepo, nil)

	h := console.New(console.Deps{
		Console: consoleSvc, Payments: payments, Merchants: merchants, Webhooks: usecase.NewWebhookService(ob),
		Links: usecase.NewLinkService(usecase.LinkServiceDeps{
			Links: memory.NewLinkRepo(paymentRepo), Fees: fees, Routing: routing, Merchants: merchantRepo, Payments: payments,
			Gateways: registry, PublicURL: "https://pay.example.test",
		}),
		Fees:           usecase.NewFeeService(usecase.FeeServiceDeps{Fees: fees, Settlements: settlements, Gateways: registry}),
		Reconciliation: usecase.NewReconciliationService(usecase.ReconciliationServiceDeps{Payments: paymentRepo, Settlements: settlements, Gateways: registry}),
		Compliance:     compliance, Backlog: ob, Providers: registry.Providers(), SignInLimiter: limiter,
		PublicURL: "https://pay.example.test", Logger: log,
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	reg, err := merchants.Register(ctx, usecase.RegisterMerchantInput{Name: "Toko Budi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := merchants.SaveCredential(ctx, reg.Merchant.ID, usecase.SaveCredentialInput{
		Provider: "fake", Environment: domain.EnvironmentSandbox, Secrets: map[string]string{"token": "s3cret"},
	}); err != nil {
		t.Fatal(err)
	}
	return &fixture{srv: srv, console: consoleSvc, payments: payments, merchants: merchants, audit: compliance, fake: fake, merchantID: reg.Merchant.ID}
}

// member creates a user with role at the fixture's merchant.
func (f *fixture) member(t *testing.T, email string, role domain.Role) *domain.ConsoleUser {
	t.Helper()
	u, err := f.console.CreateUser(context.Background(), email, strings.Split(email, "@")[0], pw, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.console.AddMember(context.Background(), u.ID, f.merchantID, role); err != nil {
		t.Fatal(err)
	}
	return u
}

func (f *fixture) paidPayment(t *testing.T, orderID string) *domain.Payment {
	t.Helper()
	ctx := context.Background()
	p, err := f.payments.Create(ctx, f.merchantID, usecase.CreatePaymentInput{
		OrderID: orderID, Provider: "fake", Method: domain.MethodVirtualAccount, Channel: "bca", Amount: 50000,
		Customer: domain.Customer{Name: "Budi Santoso", Email: "budi@example.com", Phone: "081234567890"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.fake.StatusRes = &gateway.StatusResult{ProviderRef: p.ProviderRef, Status: domain.StatusPaid}
	defer func() { f.fake.StatusRes = nil }()
	if p, err = f.payments.Sync(ctx, f.merchantID, p.ID); err != nil || p.Status != domain.StatusPaid {
		t.Fatalf("sync to paid: %v %v", p, err)
	}
	return p
}

// browser is a client with a cookie jar that doesn't follow redirects.
type browser struct {
	t    *testing.T
	base string
	c    *http.Client
	csrf string
}

func (f *fixture) browser(t *testing.T) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: f.srv.URL, c: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (b *browser) do(req *http.Request) (int, string, http.Header) {
	b.t.Helper()
	resp, err := b.c.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if m := csrfField.FindSubmatch(body); m != nil {
		b.csrf = string(m[1])
	}
	return resp.StatusCode, string(body), resp.Header
}

func (b *browser) get(path string) (int, string, http.Header) {
	b.t.Helper()
	req, _ := http.NewRequestWithContext(b.t.Context(), "GET", b.base+path, nil)
	return b.do(req)
}

// post sends a form with the page's CSRF token unless form sets its own.
func (b *browser) post(path string, form url.Values) (int, string, http.Header) {
	b.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	if _, ok := form["csrf"]; !ok {
		form.Set("csrf", b.csrf)
	}
	req, _ := http.NewRequestWithContext(b.t.Context(), "POST", b.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

func (b *browser) signIn(email string) {
	b.t.Helper()
	code, _, hdr := b.post("/console/login", url.Values{"email": {email}, "password": {pw}})
	if code != http.StatusSeeOther {
		b.t.Fatalf("sign in %s: %d", email, code)
	}
	if loc := hdr.Get("Location"); loc == "/console/" {
		b.get("/console/") // picks up the CSRF token
	}
}

func TestSignIn(t *testing.T) {
	f := setup(t, nil)
	f.member(t, "owner@toko.example", domain.RoleOwner)
	b := f.browser(t)

	if code, _, hdr := b.get("/console/"); code != http.StatusSeeOther || hdr.Get("Location") != "/console/login" {
		t.Fatalf("signed out: %d %s", code, hdr.Get("Location"))
	}
	if code, body, _ := b.post("/console/login", url.Values{"email": {"owner@toko.example"}, "password": {"wrong password!!"}}); code != http.StatusUnauthorized || !strings.Contains(body, "Wrong email or password") {
		t.Fatalf("wrong password: %d", code)
	}
	code, _, hdr := b.post("/console/login", url.Values{"email": {"Owner@Toko.example"}, "password": {pw}})
	if code != http.StatusSeeOther || hdr.Get("Location") != "/console/" {
		t.Fatalf("sign in: %d %s", code, hdr.Get("Location"))
	}
	cookie := hdr.Get("Set-Cookie")
	for _, want := range []string{"HttpOnly", "SameSite=Strict", "Path=/console"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("cookie %q lacks %s", cookie, want)
		}
	}
	code, body, hdr := b.get("/console/")
	if code != http.StatusOK || !strings.Contains(body, "Toko Budi") {
		t.Fatalf("overview: %d", code)
	}
	if csp := hdr.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("CSP: %q", csp)
	}

	b.post("/console/logout", nil)
	if code, _, _ := b.get("/console/"); code != http.StatusSeeOther {
		t.Fatalf("after sign out: %d", code)
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	f := setup(t, nil)
	f.member(t, "owner@toko.example", domain.RoleOwner)
	b := f.browser(t)
	b.signIn("owner@toko.example")

	if code, _, _ := b.post("/console/settings", url.Values{"csrf": {"forged"}, "webhook_url": {""}}); code != http.StatusForbidden {
		t.Fatalf("forged CSRF token: %d", code)
	}
	req, _ := http.NewRequestWithContext(t.Context(), "POST", f.srv.URL+"/console/settings", strings.NewReader(url.Values{"csrf": {b.csrf}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	if code, _, _ := b.do(req); code != http.StatusForbidden {
		t.Fatalf("cross-site post: %d", code)
	}
	if code, _, hdr := b.post("/console/settings", url.Values{"webhook_url": {"https://toko.example/hook"}}); code != http.StatusSeeOther {
		t.Fatalf("save settings: %d %s", code, hdr.Get("Location"))
	}
	m, _ := f.merchants.Merchant(context.Background(), f.merchantID)
	if m.WebhookURL != "https://toko.example/hook" {
		t.Fatalf("webhook URL not saved: %q", m.WebhookURL)
	}
	page, err := f.audit.AuditLog(context.Background(), f.merchantID, 10, "")
	if err != nil || len(page.Entries) == 0 || !strings.HasPrefix(page.Entries[0].Actor, "console:") || page.Entries[0].Action != "POST /console/settings" {
		t.Fatalf("audit: %+v %v", page, err)
	}
}

func TestRoles(t *testing.T) {
	f := setup(t, nil)
	f.member(t, "viewer@toko.example", domain.RoleViewer)
	f.member(t, "finance@toko.example", domain.RoleFinance)
	p := f.paidPayment(t, "INV-1")

	viewer := f.browser(t)
	viewer.signIn("viewer@toko.example")
	code, body, _ := viewer.get("/console/payments/" + p.ID)
	if code != http.StatusOK || strings.Contains(body, "budi@example.com") || strings.Contains(body, "Budi Santoso") {
		t.Fatalf("viewer sees customer details unmasked: %d", code)
	}
	if strings.Contains(body, "/refund") {
		t.Error("viewer is offered a refund")
	}
	for _, path := range []string{"/console/gateways", "/console/keys", "/console/team", "/console/reconciliation", "/console/customers", "/console/ops"} {
		if code, _, _ := viewer.get(path); code != http.StatusForbidden {
			t.Errorf("viewer GET %s: %d, want 403", path, code)
		}
	}
	if code, _, _ := viewer.post("/console/payments/"+p.ID+"/refund", nil); code != http.StatusForbidden {
		t.Fatalf("viewer refund: %d", code)
	}

	finance := f.browser(t)
	finance.signIn("finance@toko.example")
	code, body, _ = finance.get("/console/payments/" + p.ID)
	if code != http.StatusOK || !strings.Contains(body, "budi@example.com") {
		t.Fatalf("finance payment page: %d", code)
	}
	if code, _, hdr := finance.post("/console/payments/"+p.ID+"/refund", url.Values{"amount": {"20000"}, "reason": {"damaged"}}); code != http.StatusSeeOther {
		t.Fatalf("refund: %d %s", code, hdr.Get("Location"))
	}
	got, _ := f.payments.Get(context.Background(), f.merchantID, p.ID)
	if got.RefundedAmount != 20000 || got.Status != domain.StatusPartiallyRefunded {
		t.Fatalf("after refund: %+v", got)
	}
	code, body, hdr := finance.get("/console/exports/payments.csv")
	if code != http.StatusOK || !strings.HasPrefix(hdr.Get("Content-Type"), "text/csv") || !strings.Contains(body, "INV-1") {
		t.Fatalf("CSV export: %d %s", code, hdr.Get("Content-Type"))
	}
	if code, _, _ := finance.get("/console/gateways"); code != http.StatusForbidden {
		t.Fatalf("finance gateways: %d", code)
	}
}

func TestTeamInvite(t *testing.T) {
	f := setup(t, nil)
	f.member(t, "owner@toko.example", domain.RoleOwner)
	owner := f.browser(t)
	owner.signIn("owner@toko.example")
	owner.get("/console/team")

	code, body, _ := owner.post("/console/team/invite", url.Values{"email": {"dev@toko.example"}, "role": {"developer"}})
	link := regexp.MustCompile(`https://pay\.example\.test(/console/invite/[^<"]+)`).FindStringSubmatch(body)
	if code != http.StatusOK || link == nil {
		t.Fatalf("invite: %d", code)
	}

	dev := f.browser(t)
	if code, body, _ := dev.get(link[1]); code != http.StatusOK || !strings.Contains(body, "developer") {
		t.Fatalf("invite page: %d", code)
	}
	if code, _, _ := dev.post(link[1], url.Values{"name": {"Dev"}, "password": {"short"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("short password: %d", code)
	}
	if code, _, _ := dev.post(link[1], url.Values{"name": {"Dev"}, "password": {pw}}); code != http.StatusSeeOther {
		t.Fatalf("accept: %d", code)
	}
	if code, _, _ := dev.get("/console/gateways"); code != http.StatusOK {
		t.Fatalf("developer gateways: %d", code)
	}
	if code, _, _ := dev.get(link[1]); code != http.StatusNotFound {
		t.Fatalf("used invite: %d", code)
	}

	members, _, _ := f.console.Members(context.Background(), f.merchantID)
	var ownerID string
	for _, m := range members {
		if m.Role == domain.RoleOwner {
			ownerID = m.User.ID
		}
	}
	owner.get("/console/team")
	if code, _, _ := owner.post("/console/team/"+ownerID+"/remove", nil); code != http.StatusConflict {
		t.Fatalf("removing the last owner: %d", code)
	}
}

func TestTwoFactorAndOperator(t *testing.T) {
	f := setup(t, nil)
	ctx := context.Background()
	if _, err := f.console.CreateUser(ctx, "ops@hub.example", "Ops", pw, true); err != nil {
		t.Fatal(err)
	}
	ops := f.browser(t)
	ops.signIn("ops@hub.example")

	// Operators must turn on two-factor sign-in first.
	if code, _, hdr := ops.get("/console/ops"); code != http.StatusSeeOther || !strings.HasPrefix(hdr.Get("Location"), "/console/profile") {
		t.Fatalf("operator without 2FA: %d %s", code, hdr.Get("Location"))
	}
	_, body, _ := ops.get("/console/profile")
	m := regexp.MustCompile(`name="secret" value="([A-Z2-7]+)"`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, "data:image/png;base64,") {
		t.Fatal("profile shows no two-factor setup")
	}
	secret := m[1]
	if code, _, _ := ops.post("/console/profile/2fa", url.Values{"secret": {secret}, "code": {"000000"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong code: %d", code)
	}
	now, _ := totp.Code(secret, time.Now())
	if code, _, _ := ops.post("/console/profile/2fa", url.Values{"secret": {secret}, "code": {now}}); code != http.StatusSeeOther {
		t.Fatalf("enable 2FA: %d", code)
	}

	if code, body, _ := ops.get("/console/ops"); code != http.StatusOK || !strings.Contains(body, "Toko Budi") {
		t.Fatalf("ops page: %d", code)
	}
	code, body, _ := ops.post("/console/ops/merchants", url.Values{"name": {"Warung Sari"}})
	if code != http.StatusOK || !strings.Contains(body, "Warung Sari") || !regexp.MustCompile(`class="secret">[^<]+<`).MatchString(body) {
		t.Fatalf("create merchant: %d", code)
	}
	code, body, _ = ops.post("/console/ops/merchants/"+f.merchantID+"/owner", url.Values{"email": {"owner@toko.example"}})
	if code != http.StatusOK || !strings.Contains(body, "/console/invite/") {
		t.Fatalf("owner invite: %d", code)
	}
	// Operators can open any merchant, read-only.
	if code, _, _ := ops.post("/console/merchant", url.Values{"merchant_id": {f.merchantID}}); code != http.StatusSeeOther {
		t.Fatalf("switch merchant: %d", code)
	}
	if code, _, _ := ops.get("/console/payments"); code != http.StatusOK {
		t.Fatalf("operator payments: %d", code)
	}
	if code, _, _ := ops.get("/console/gateways"); code != http.StatusForbidden {
		t.Fatalf("operator gateways: %d", code)
	}

	// A new sign-in now asks for a code.
	again := f.browser(t)
	code, _, hdr := again.post("/console/login", url.Values{"email": {"ops@hub.example"}, "password": {pw}})
	if code != http.StatusSeeOther || hdr.Get("Location") != "/console/2fa" {
		t.Fatalf("sign in with 2FA: %d %s", code, hdr.Get("Location"))
	}
	if code, _, hdr := again.get("/console/ops"); code != http.StatusSeeOther || hdr.Get("Location") != "/console/2fa" {
		t.Fatalf("before the code: %d %s", code, hdr.Get("Location"))
	}
	again.get("/console/2fa")
	if code, _, _ := again.post("/console/2fa", url.Values{"code": {"000000"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong code: %d", code)
	}
	now, _ = totp.Code(secret, time.Now())
	if code, _, _ := again.post("/console/2fa", url.Values{"code": {now}}); code != http.StatusSeeOther {
		t.Fatalf("code: %d", code)
	}
	if code, _, _ := again.get("/console/ops"); code != http.StatusOK {
		t.Fatalf("after the code: %d", code)
	}
}

func TestSignInRateLimit(t *testing.T) {
	f := setup(t, ratelimit.NewTokenBucket(2, 2))
	b := f.browser(t)
	form := url.Values{"email": {"nobody@toko.example"}, "password": {"whatever password"}}
	for range 2 {
		if code, _, _ := b.post("/console/login", form); code != http.StatusUnauthorized {
			t.Fatalf("attempt: %d", code)
		}
	}
	if code, _, _ := b.post("/console/login", form); code != http.StatusTooManyRequests {
		t.Fatalf("third attempt: %d", code)
	}
}

func TestPagesRender(t *testing.T) {
	f := setup(t, nil)
	f.member(t, "owner@toko.example", domain.RoleOwner)
	f.paidPayment(t, "INV-9")
	b := f.browser(t)
	b.signIn("owner@toko.example")
	for _, path := range []string{
		"/console/", "/console/payments", "/console/payments?status=paid&from=2020-01-01", "/console/webhooks", "/console/webhooks?status=dead",
		"/console/gateways", "/console/keys", "/console/settings", "/console/routing", "/console/team", "/console/reconciliation",
		"/console/links", "/console/fees", "/console/audit", "/console/customers?email=budi@example.com", "/console/profile",
		"/console/exports/settlement-lines.csv",
	} {
		if code, body, _ := b.get(path); code != http.StatusOK {
			t.Errorf("GET %s: %d %.200s", path, code, body)
		}
	}

	// Forms that change things.
	steps := []struct {
		path string
		form url.Values
		want int
	}{
		{"/console/routing", url.Values{"routing": {`{"rules":[],"default":["fake"],"strategy":"ordered"}`}}, http.StatusSeeOther},
		{"/console/routing", url.Values{"routing": {`{"rules":`}}, http.StatusUnprocessableEntity},
		{"/console/fees", url.Values{"provider": {"fake"}, "schedule": {`{"rules":[{"method":"virtual_account","bps":0,"flat":4000}],"tax_bps":1100}`}}, http.StatusSeeOther},
		{"/console/links", url.Values{"description": {"Kaos"}, "amount": {"75000"}, "channels": {"virtual_account/bca"}, "single_use": {"on"}}, http.StatusOK},
		{"/console/gateways", url.Values{"provider": {"fake"}, "environment": {"sandbox"}, "secrets": {"token=new"}}, http.StatusSeeOther},
		{"/console/gateways/fake/test", nil, http.StatusOK},
		{"/console/keys/rotate", url.Values{"grace_hours": {"1"}}, http.StatusOK},
		{"/console/settings/webhook-secret", nil, http.StatusOK},
		{"/console/webhooks/replay", nil, http.StatusSeeOther},
		{"/console/customers/erase", url.Values{"email": {"budi@example.com"}, "confirm": {"no"}}, http.StatusUnprocessableEntity},
		{"/console/customers/erase", url.Values{"email": {"budi@example.com"}, "confirm": {"ERASE"}}, http.StatusOK},
	}
	for _, s := range steps {
		if code, body, _ := b.post(s.path, s.form); code != s.want {
			t.Errorf("POST %s: %d, want %d: %.300s", s.path, code, s.want, body)
		}
	}
	ps, _ := f.audit.CustomerPayments(context.Background(), f.merchantID, "budi@example.com", "")
	if len(ps) != 0 {
		t.Fatalf("customer still findable after erasure: %d", len(ps))
	}
}

func TestSimulateTestPayment(t *testing.T) {
	f := setup(t, nil)
	ctx := context.Background()
	f.member(t, "dev@toko.example", domain.RoleDeveloper)
	f.member(t, "viewer@toko.example", domain.RoleViewer)
	if _, err := f.merchants.SaveCredential(ctx, f.merchantID, usecase.SaveCredentialInput{Provider: "test", Environment: domain.EnvironmentSandbox}); err != nil {
		t.Fatal(err)
	}
	p, err := f.payments.Create(ctx, f.merchantID, usecase.CreatePaymentInput{OrderID: "T-1", Provider: "test", Method: domain.MethodQRIS, Channel: "qris", Amount: 15000})
	if err != nil {
		t.Fatal(err)
	}

	viewer := f.browser(t)
	viewer.signIn("viewer@toko.example")
	if _, body, _ := viewer.get("/console/payments/" + p.ID); strings.Contains(body, "Simulate paid") {
		t.Error("viewer is offered simulation")
	}
	if code, _, _ := viewer.post("/console/payments/"+p.ID+"/simulate", url.Values{"status": {"paid"}}); code != http.StatusForbidden {
		t.Fatalf("viewer simulate: %d", code)
	}

	dev := f.browser(t)
	dev.signIn("dev@toko.example")
	if _, body, _ := dev.get("/console/payments/" + p.ID); !strings.Contains(body, "Simulate paid") {
		t.Fatal("developer is not offered simulation")
	}
	if code, _, _ := dev.post("/console/payments/"+p.ID+"/simulate", url.Values{"status": {"paid"}}); code != http.StatusSeeOther {
		t.Fatalf("simulate: %d", code)
	}
	got, _ := f.payments.Get(ctx, f.merchantID, p.ID)
	if got.Status != domain.StatusPaid || got.PaidAt == nil {
		t.Fatalf("after simulate: %+v", got)
	}
}
