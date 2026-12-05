// Package httpapi is the REST API. Handlers translate between HTTP and use
// case calls; business rules live in internal/usecase.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	apidocs "github.com/taufiksoleh/payment-gateway-hub/docs/api"
	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/idempotency"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type PaymentUsecase interface {
	Create(ctx context.Context, merchantID string, in usecase.CreatePaymentInput) (*domain.Payment, error)
	Get(ctx context.Context, merchantID, paymentID string) (*domain.Payment, error)
	List(ctx context.Context, merchantID string, f usecase.PaymentFilter) (*usecase.PaymentPage, error)
	Sync(ctx context.Context, merchantID, paymentID string) (*domain.Payment, error)
	Refund(ctx context.Context, merchantID, paymentID string, in usecase.RefundInput) (*domain.Payment, error)
	HandleWebhook(ctx context.Context, provider domain.Provider, merchantID string, req gateway.WebhookRequest) error
	WebhookAck(provider domain.Provider, req gateway.WebhookRequest) any
	ProviderHealth() []circuit.Status[usecase.ProviderKey]
	ByStatusToken(ctx context.Context, token string) (*domain.Payment, error)
	Stats(ctx context.Context, merchantID string, from, to time.Time) ([]usecase.PaymentStats, error)
	TestConnection(ctx context.Context, merchantID string, provider domain.Provider) (usecase.ConnectionResult, error)
	SavedMethods(ctx context.Context, merchantID, customerRef string, limit int, cursor string) (*usecase.SavedMethodPage, error)
	SavedMethod(ctx context.Context, merchantID, methodID string) (*usecase.SavedMethodView, error)
	RevokeSavedMethod(ctx context.Context, merchantID, methodID string) error
	Charge(ctx context.Context, merchantID, methodID string, in usecase.ChargeInput) (*domain.Payment, error)
	StatusURL(p *domain.Payment) string
	Simulate(ctx context.Context, merchantID, paymentID string, status domain.Status, failureReason string) (*domain.Payment, error)
}

type MerchantUsecase interface {
	Register(ctx context.Context, in usecase.RegisterMerchantInput) (*usecase.RegisteredMerchant, error)
	Authenticate(ctx context.Context, apiKey string) (*usecase.Principal, error)
	RotateAPIKey(ctx context.Context, merchantID string, grace time.Duration) (*usecase.IssuedAPIKey, error)
	ListAPIKeys(ctx context.Context, merchantID string) ([]domain.APIKey, error)
	RevokeAPIKey(ctx context.Context, merchantID, keyID string) error
	IssueAPIKey(ctx context.Context, merchantID string, revokeExisting bool) (*usecase.IssuedAPIKey, int, error)
	SaveCredential(ctx context.Context, merchantID string, in usecase.SaveCredentialInput) (*domain.GatewayCredential, error)
	ListCredentials(ctx context.Context, merchantID string) ([]domain.GatewayCredential, error)
	DeleteCredential(ctx context.Context, merchantID string, p domain.Provider) error
	UpdateSettings(ctx context.Context, merchantID string, in usecase.MerchantSettings) (*domain.Merchant, error)
	Routing(ctx context.Context, merchantID string) (domain.Routing, error)
	SaveRouting(ctx context.Context, merchantID string, r domain.Routing) (domain.Routing, error)
	Merchant(ctx context.Context, merchantID string) (*domain.Merchant, error)
	RotateWebhookSecret(ctx context.Context, merchantID string) (string, error)
}

type FeeUsecase interface {
	List(ctx context.Context, merchantID string) ([]domain.FeeSchedule, error)
	Save(ctx context.Context, merchantID string, s domain.FeeSchedule) (*domain.FeeSchedule, error)
	Delete(ctx context.Context, merchantID string, p domain.Provider) error
	Report(ctx context.Context, merchantID string, from, to time.Time, provider domain.Provider) ([]usecase.FeeReportRow, error)
}

type ComplianceUsecase interface {
	CustomerPayments(ctx context.Context, merchantID, email, phone string) ([]domain.Payment, error)
	EraseCustomer(ctx context.Context, merchantID, email, phone string) (int, error)
	Record(ctx context.Context, e domain.AuditEntry) error
	AuditLog(ctx context.Context, merchantID string, limit int, cursor string) (*usecase.AuditPage, error)
}

type LinkUsecase interface {
	Create(ctx context.Context, merchantID string, in usecase.CreateLinkInput) (*domain.PaymentLink, error)
	Get(ctx context.Context, merchantID, linkID string) (*domain.PaymentLink, error)
	List(ctx context.Context, merchantID string, limit int, cursor string) (*usecase.LinkPage, error)
	Deactivate(ctx context.Context, merchantID, linkID string) (*domain.PaymentLink, error)
	URL(l *domain.PaymentLink) string
	Checkout(ctx context.Context, linkID string) (*usecase.Checkout, error)
	Pay(ctx context.Context, linkID string, in usecase.PayInput) (*domain.Payment, error)
}

type ReconciliationUsecase interface {
	Import(ctx context.Context, merchantID string, in usecase.ImportInput) (*domain.SettlementBatch, error)
	Lines(ctx context.Context, merchantID string, f usecase.SettlementLineFilter) (*usecase.SettlementLinePage, error)
	Report(ctx context.Context, merchantID string, in usecase.ReportInput) (*usecase.ReconciliationReport, error)
}

// ConsoleUsecase bootstraps web console users through the admin API.
type ConsoleUsecase interface {
	CreateUser(ctx context.Context, email, name, pw string, operator bool) (*domain.ConsoleUser, error)
	InviteTo(ctx context.Context, merchantID, invitedBy, email string, role domain.Role) (string, error)
}

type WebhookUsecase interface {
	List(ctx context.Context, merchantID string, in usecase.ListWebhooksInput) (*usecase.WebhookPage, error)
	Get(ctx context.Context, merchantID, id string) (*outbox.Delivery, error)
	Replay(ctx context.Context, merchantID, id string) (*outbox.Delivery, error)
	ReplayAllDead(ctx context.Context, merchantID string) (int64, error)
}

type Deps struct {
	Payments       PaymentUsecase
	Merchants      MerchantUsecase
	Webhooks       WebhookUsecase
	Reconciliation ReconciliationUsecase
	Links          LinkUsecase
	Fees           FeeUsecase
	Compliance     ComplianceUsecase
	ConsoleUsers   ConsoleUsecase // optional: the admin console-user endpoints
	Console        http.Handler   // optional: the web console, served at /console/
	PublicURL      string         // the hub's base URL, for console invite links
	Providers      []domain.Provider
	AdminToken     string
	Idempotency    idempotency.Store
	RateLimits     RateLimits // zero value: no limits
	Logger         *slog.Logger

	// Instrument, if set, wraps the route table directly, where r.Pattern
	// (the matched route) is available. Used for metrics.
	Instrument func(http.Handler) http.Handler
}

func NewRouter(d Deps) http.Handler {
	h := &handlers{
		payments: d.Payments, merchants: d.Merchants, webhooks: d.Webhooks, reconciliation: d.Reconciliation, links: d.Links,
		fees: d.Fees, compliance: d.Compliance, consoleUsers: d.ConsoleUsers, publicURL: d.PublicURL, providers: d.Providers,
	}
	ip := clientIP(d.RateLimits.TrustProxy)
	perIP := rateLimit(d.RateLimits.PerIP, "ip", ip)
	perMerchant := rateLimit(d.RateLimits.PerMerchant, "merchant", merchantKey)
	perAdminIP := rateLimit(d.RateLimits.Admin, "admin", ip)
	auth := requireMerchant(d.Merchants)
	idem := idempotent(d.Idempotency, d.Logger)

	// Middleware stacks, outermost first. Limits run before what they
	// protect, so bad API keys and failed admin tokens are counted.
	public := func(fn http.HandlerFunc) http.Handler { return perIP(fn) }
	audit := audited(d.Compliance, d.Logger, merchantActor)
	auditAdmin := audited(d.Compliance, d.Logger, adminActor)
	merchant := func(fn http.HandlerFunc) http.Handler { return perIP(auth(perMerchant(audit(fn)))) }
	merchantIdem := func(fn http.HandlerFunc) http.Handler { return perIP(auth(perMerchant(audit(idem(fn))))) }
	admin := func(fn http.HandlerFunc) http.Handler {
		return perIP(perAdminIP(requireAdmin(d.AdminToken)(auditAdmin(fn))))
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.health)
	mux.Handle("GET /v1/providers", public(h.listProviders))
	mux.Handle("GET /openapi.yaml", public(serveBytes("application/yaml", apidocs.Spec)))
	mux.Handle("GET /docs", public(serveBytes("text/html; charset=utf-8", apidocs.Page)))

	mux.Handle("POST /v1/merchants", admin(h.registerMerchant))
	mux.Handle("POST /v1/merchants/{id}/api-keys", admin(h.issueAPIKey))
	if d.ConsoleUsers != nil {
		mux.Handle("POST /v1/operators", admin(h.createOperator))
		mux.Handle("POST /v1/merchants/{id}/console-invites", admin(h.createConsoleInvite))
	}
	if d.Console != nil {
		mux.Handle("/console/", public(d.Console.ServeHTTP))
	}

	mux.Handle("GET /v1/api-keys", merchant(h.listAPIKeys))
	mux.Handle("POST /v1/api-keys/rotate", merchant(h.rotateAPIKey))
	mux.Handle("DELETE /v1/api-keys/{id}", merchant(h.revokeAPIKey))

	mux.Handle("GET /v1/settings", merchant(h.getSettings))
	mux.Handle("PATCH /v1/settings", merchant(h.updateSettings))
	mux.Handle("POST /v1/settings/webhook-secret/rotate", merchant(h.rotateWebhookSecret))

	mux.Handle("GET /v1/routing", merchant(h.getRouting))
	mux.Handle("PUT /v1/routing", merchant(h.saveRouting))
	mux.Handle("GET /v1/providers/health", merchant(h.providerHealth))
	mux.Handle("GET /v1/fees", merchant(h.listFees))
	mux.Handle("GET /v1/fees/report", merchant(h.feeReport))
	mux.Handle("PUT /v1/fees/{provider}", merchant(h.saveFees))
	mux.Handle("DELETE /v1/fees/{provider}", merchant(h.deleteFees))

	mux.Handle("GET /v1/gateways", merchant(h.listGateways))
	mux.Handle("PUT /v1/gateways/{provider}", merchant(h.saveGateway))
	mux.Handle("DELETE /v1/gateways/{provider}", merchant(h.deleteGateway))
	mux.Handle("POST /v1/gateways/{provider}/test", merchant(h.testGateway))

	mux.Handle("POST /v1/payments", merchantIdem(h.createPayment))
	mux.Handle("GET /v1/payments", merchant(h.listPayments))
	mux.Handle("GET /v1/payments/export", merchant(h.exportPayments))
	mux.Handle("GET /v1/payments/{id}", merchant(h.getPayment))
	mux.Handle("GET /v1/payments/{id}/events", merchant(h.paymentEvents))
	mux.Handle("GET /v1/stats", merchant(h.stats))
	mux.Handle("POST /v1/payments/{id}/sync", merchant(h.syncPayment))
	mux.Handle("POST /v1/payments/{id}/simulate", merchant(h.simulatePayment))
	mux.Handle("POST /v1/payments/{id}/refunds", merchantIdem(h.refundPayment))

	mux.Handle("GET /v1/customers/payments", merchant(h.customerPayments))
	mux.Handle("POST /v1/customers/erase", merchant(h.eraseCustomer))
	mux.Handle("GET /v1/audit-log", merchant(h.auditLog))

	mux.Handle("GET /v1/payment-methods", merchant(h.listSavedMethods))
	mux.Handle("GET /v1/payment-methods/{id}", merchant(h.getSavedMethod))
	mux.Handle("DELETE /v1/payment-methods/{id}", merchant(h.revokeSavedMethod))
	mux.Handle("POST /v1/payment-methods/{id}/charges", merchantIdem(h.chargeSavedMethod))

	mux.Handle("POST /v1/payment-links", merchant(h.createLink))
	mux.Handle("GET /v1/payment-links", merchant(h.listLinks))
	mux.Handle("GET /v1/payment-links/{id}", merchant(h.getLink))
	mux.Handle("POST /v1/payment-links/{id}/deactivate", merchant(h.deactivateLink))

	// Customer pages, opened by shoppers rather than merchants.
	mux.Handle("GET /pay/{id}", public(h.checkoutPage))
	mux.Handle("POST /pay/{id}", public(h.submitCheckout))
	mux.Handle("GET /status/{token}", public(h.paymentStatusPage))
	mux.Handle("GET /status/{token}/qr.png", public(h.paymentQR))

	mux.Handle("POST /v1/settlements/imports", merchant(h.importSettlements))
	mux.Handle("GET /v1/settlements/lines", merchant(h.listSettlementLines))
	mux.Handle("GET /v1/settlements/lines/export", merchant(h.exportSettlementLines))
	mux.Handle("GET /v1/reconciliation", merchant(h.reconciliationReport))

	mux.Handle("GET /v1/webhooks", merchant(h.listWebhooks))
	mux.Handle("GET /v1/webhooks/{id}", merchant(h.getWebhook))
	mux.Handle("POST /v1/webhooks/{id}/replay", merchant(h.replayWebhook))
	mux.Handle("POST /v1/webhooks/replay", merchant(h.replayDeadWebhooks))

	// Provider callbacks, authenticated by the provider's signature.
	mux.HandleFunc("POST /webhooks/{provider}/{merchantID}", h.providerWebhook)

	instrument := d.Instrument
	if instrument == nil {
		instrument = func(h http.Handler) http.Handler { return h }
	}
	return chain(mux, recoverer, instrument, requestLogger(d.Logger), requestID)
}

type handlers struct {
	payments       PaymentUsecase
	merchants      MerchantUsecase
	webhooks       WebhookUsecase
	reconciliation ReconciliationUsecase
	links          LinkUsecase
	fees           FeeUsecase
	compliance     ComplianceUsecase
	consoleUsers   ConsoleUsecase
	publicURL      string
	providers      []domain.Provider
}

// serveBytes serves an embedded file.
func serveBytes(contentType string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(body)
	}
}

func (h *handlers) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *handlers) listProviders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": h.providers})
}
