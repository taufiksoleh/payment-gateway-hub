// Package console serves the web console at /console: server-rendered pages
// for merchants' teams and the hub's operators. It calls the same use cases
// as the API, so a refund from the console follows the same rules as one
// from the API.
package console

import (
	"context"
	"crypto/subtle"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/ratelimit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

const (
	cookieName = "hub_console"
	// maxPostBytes bounds a form post; settlement reports are the largest.
	maxPostBytes = maxUploadBytes + 1<<20
)

// Deps are the use cases the console works through.
type Deps struct {
	Console        *usecase.ConsoleService
	Payments       *usecase.PaymentService
	Merchants      *usecase.MerchantService
	Webhooks       *usecase.WebhookService
	Links          *usecase.LinkService
	Fees           *usecase.FeeService
	Reconciliation *usecase.ReconciliationService
	Compliance     *usecase.ComplianceService
	Backlog        outbox.BacklogReporter // optional: outbox health on the operator page
	Providers      []domain.Provider
	SignInLimiter  ratelimit.Limiter // optional: limits sign-in attempts per client IP
	PublicURL      string            // the hub's base URL, for invite and webhook links
	SecureCookies  bool              // set when the hub is served over https
	TrustProxy     bool              // take the client IP from X-Forwarded-For
	Logger         *slog.Logger
}

type Handler struct {
	d   Deps
	mux *http.ServeMux
}

// New returns the console, to be mounted at /console/.
func New(d Deps) *Handler {
	d.PublicURL = strings.TrimSuffix(d.PublicURL, "/")
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	h := &Handler{d: d, mux: http.NewServeMux()}
	m := h.mux

	m.HandleFunc("GET /console/login", h.loginPage)
	m.HandleFunc("POST /console/login", h.login)
	m.HandleFunc("GET /console/2fa", h.withSession(h.twoFactorPage, sessionPending))
	m.HandleFunc("POST /console/2fa", h.withSession(h.twoFactor, sessionPending))
	m.HandleFunc("POST /console/logout", h.withSession(h.logout, sessionAny))
	m.HandleFunc("GET /console/invite/{token}", h.invitePage)
	m.HandleFunc("POST /console/invite/{token}", h.acceptInvite)

	page := func(p domain.Permission, fn handlerFunc) http.HandlerFunc { return h.withSession(fn, needs(p)) }
	m.HandleFunc("GET /console/{$}", page(domain.PermView, h.overview))
	m.HandleFunc("POST /console/merchant", h.withSession(h.switchMerchant, sessionVerified))

	m.HandleFunc("GET /console/payments", page(domain.PermView, h.payments))
	m.HandleFunc("GET /console/payments/{id}", page(domain.PermView, h.payment))
	m.HandleFunc("POST /console/payments/{id}/refund", page(domain.PermRefund, h.refund))
	m.HandleFunc("POST /console/payments/{id}/sync", page(domain.PermRefund, h.sync))
	m.HandleFunc("POST /console/payments/{id}/simulate", page(domain.PermView, h.simulate))

	m.HandleFunc("GET /console/webhooks", page(domain.PermView, h.webhooks))
	m.HandleFunc("GET /console/webhooks/{id}", page(domain.PermView, h.webhook))
	m.HandleFunc("POST /console/webhooks/{id}/replay", page(domain.PermDevelop, h.replayWebhook))
	m.HandleFunc("POST /console/webhooks/replay", page(domain.PermDevelop, h.replayAllWebhooks))

	m.HandleFunc("GET /console/gateways", page(domain.PermDevelop, h.gateways))
	m.HandleFunc("POST /console/gateways", page(domain.PermDevelop, h.saveGateway))
	m.HandleFunc("POST /console/gateways/{provider}/test", page(domain.PermDevelop, h.testGateway))
	m.HandleFunc("POST /console/gateways/{provider}/delete", page(domain.PermDevelop, h.deleteGateway))
	m.HandleFunc("GET /console/keys", page(domain.PermDevelop, h.keys))
	m.HandleFunc("POST /console/keys/rotate", page(domain.PermDevelop, h.rotateKey))
	m.HandleFunc("POST /console/keys/{id}/revoke", page(domain.PermDevelop, h.revokeKey))
	m.HandleFunc("GET /console/settings", page(domain.PermDevelop, h.settings))
	m.HandleFunc("POST /console/settings", page(domain.PermDevelop, h.saveSettings))
	m.HandleFunc("POST /console/settings/webhook-secret", page(domain.PermDevelop, h.rotateWebhookSecret))
	m.HandleFunc("GET /console/routing", page(domain.PermDevelop, h.routing))
	m.HandleFunc("POST /console/routing", page(domain.PermDevelop, h.saveRouting))

	m.HandleFunc("GET /console/team", page(domain.PermTeam, h.team))
	m.HandleFunc("POST /console/team/invite", page(domain.PermTeam, h.invite))
	m.HandleFunc("POST /console/team/{user}/role", page(domain.PermTeam, h.setRole))
	m.HandleFunc("POST /console/team/{user}/remove", page(domain.PermTeam, h.removeMember))

	m.HandleFunc("GET /console/reconciliation", page(domain.PermFinance, h.reconciliation))
	m.HandleFunc("POST /console/reconciliation/import", page(domain.PermFinance, h.importSettlements))
	m.HandleFunc("GET /console/exports/payments.csv", page(domain.PermFinance, h.exportPayments))
	m.HandleFunc("GET /console/exports/settlement-lines.csv", page(domain.PermFinance, h.exportLines))
	m.HandleFunc("GET /console/links", page(domain.PermFinance, h.links))
	m.HandleFunc("POST /console/links", page(domain.PermFinance, h.createLink))
	m.HandleFunc("POST /console/links/{id}/deactivate", page(domain.PermFinance, h.deactivateLink))
	m.HandleFunc("GET /console/fees", page(domain.PermFinance, h.fees))
	m.HandleFunc("POST /console/fees", page(domain.PermFinance, h.saveFees))

	m.HandleFunc("GET /console/audit", page(domain.PermView, h.audit))
	m.HandleFunc("GET /console/customers", page(domain.PermCompliance, h.customers))
	m.HandleFunc("POST /console/customers/erase", page(domain.PermCompliance, h.eraseCustomer))

	m.HandleFunc("GET /console/profile", h.withSession(h.profile, sessionVerified))
	m.HandleFunc("POST /console/profile/password", h.withSession(h.changePassword, sessionVerified))
	m.HandleFunc("POST /console/profile/2fa", h.withSession(h.enableTwoFactor, sessionVerified))
	m.HandleFunc("POST /console/profile/2fa/disable", h.withSession(h.disableTwoFactor, sessionVerified))

	op := func(fn handlerFunc) http.HandlerFunc { return h.withSession(fn, operatorOnly) }
	m.HandleFunc("GET /console/ops", op(h.ops))
	m.HandleFunc("POST /console/ops/merchants", op(h.createMerchant))
	m.HandleFunc("GET /console/ops/merchants/{id}", op(h.opsMerchant))
	m.HandleFunc("POST /console/ops/merchants/{id}/keys", op(h.issueKey))
	m.HandleFunc("POST /console/ops/merchants/{id}/owner", op(h.addOwner))
	m.HandleFunc("POST /console/ops/operators", op(h.createOperator))
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hdr := w.Header()
	hdr.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Cache-Control", "no-store")
	// Browsers send Origin on form posts: refuse posts from other sites even
	// before the CSRF token is checked.
	if r.Method == http.MethodPost {
		if o := r.Header.Get("Origin"); o != "" && o != "null" {
			u, err := url.Parse(o)
			if err != nil || (u.Host != r.Host && strings.TrimSuffix(o, "/") != h.d.PublicURL) {
				http.Error(w, "cross-site form post refused", http.StatusForbidden)
				return
			}
		}
	}
	h.mux.ServeHTTP(w, r)
}

// handlerFunc is a console page handler with its signed-in actor.
type handlerFunc func(w http.ResponseWriter, r *http.Request, a *usecase.Actor)

// access decides whether an actor may see a page; it returns where to send
// them instead, or "".
type access func(a *usecase.Actor) (redirect string, allowed bool)

func sessionAny(*usecase.Actor) (string, bool) { return "", true }

func sessionPending(a *usecase.Actor) (string, bool) {
	if a.Session.Verified {
		return "/console/", false
	}
	return "", true
}

func sessionVerified(a *usecase.Actor) (string, bool) {
	if !a.Session.Verified {
		return "/console/2fa", false
	}
	return "", true
}

// operatorsNeedTwoFactor sends operators without two-factor sign-in to set
// it up: they can see every merchant.
func operatorsNeedTwoFactor(a *usecase.Actor) (string, bool) {
	if a.User.Operator && a.User.TOTPSecret == "" {
		return "/console/profile?flash=operator_2fa", false
	}
	return "", true
}

func needs(p domain.Permission) access {
	return func(a *usecase.Actor) (string, bool) {
		if to, ok := sessionVerified(a); !ok {
			return to, false
		}
		if to, ok := operatorsNeedTwoFactor(a); !ok {
			return to, false
		}
		if a.Merchant == nil {
			if a.User.Operator {
				return "/console/ops", false
			}
			return "", false
		}
		return "", a.Can(p)
	}
}

func operatorOnly(a *usecase.Actor) (string, bool) {
	if to, ok := sessionVerified(a); !ok {
		return to, false
	}
	if to, ok := operatorsNeedTwoFactor(a); !ok {
		return to, false
	}
	return "", a.User.Operator
}

// withSession loads the actor, checks access and, for form posts, the CSRF
// token; then it runs fn and records successful posts in the audit log.
func (h *Handler) withSession(fn handlerFunc, allowed access) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, err := h.actor(r)
		if err != nil {
			http.Redirect(w, r, "/console/login", http.StatusSeeOther)
			return
		}
		if to, ok := allowed(a); !ok {
			if to != "" {
				http.Redirect(w, r, to, http.StatusSeeOther)
				return
			}
			h.message(w, r, a, http.StatusForbidden, "Not allowed", "Your role doesn't allow this page. Ask an owner of the team.")
			return
		}
		if r.Method != http.MethodPost {
			fn(w, r, a)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxPostBytes)
		if subtle.ConstantTimeCompare([]byte(r.FormValue("csrf")), []byte(a.Session.CSRF)) != 1 {
			h.message(w, r, a, http.StatusForbidden, "Form expired", "Reload the page and try again.")
			return
		}
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		fn(rec, r, a)
		if rec.status < 400 {
			h.record(r, a, rec.status)
		}
	}
}

func (h *Handler) actor(r *http.Request) (*usecase.Actor, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, err
	}
	return h.d.Console.Resolve(r.Context(), c.Value)
}

func (h *Handler) record(r *http.Request, a *usecase.Actor, status int) {
	if h.d.Compliance == nil || r.URL.Path == "/console/2fa" || r.URL.Path == "/console/logout" {
		return
	}
	merchantID := ""
	if a.Merchant != nil {
		merchantID = a.Merchant.ID
	}
	err := h.d.Compliance.Record(context.WithoutCancel(r.Context()), domain.AuditEntry{
		MerchantID: merchantID, Actor: "console:" + a.User.ID, Action: r.Pattern, Target: r.URL.Path,
		Status: status, RequestID: r.Header.Get("X-Request-Id"),
	})
	if err != nil {
		h.d.Logger.ErrorContext(r.Context(), "audit log", "action", r.Pattern, "error", err)
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (h *Handler) setSession(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: "/console", Expires: expires,
		HttpOnly: true, Secure: h.d.SecureCookies, SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clearSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/console", MaxAge: -1,
		HttpOnly: true, Secure: h.d.SecureCookies, SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clientIP(r *http.Request) string {
	if h.d.TrustProxy {
		// The proxy appends the peer address, so the last entry is the one
		// the client cannot forge.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

//go:embed templates/*.html
var templateFiles embed.FS

var templates = template.Must(template.New("").Funcs(funcs).ParseFS(templateFiles, "templates/*.html"))

// view is what every page template gets.
type view struct {
	Title  string
	Actor  *usecase.Actor
	Flash  string
	Error  string
	Active string // nav section
	Data   any
}

// CSRF is the token every form posts back.
func (v view) CSRF() string {
	if v.Actor == nil {
		return ""
	}
	return v.Actor.Session.CSRF
}

// Can reports whether the signed-in user may do p at the current merchant.
func (v view) Can(p string) bool {
	return v.Actor != nil && v.Actor.Can(domain.Permission(p))
}

// Operator reports whether the signed-in user runs the hub.
func (v view) Operator() bool {
	return v.Actor != nil && v.Actor.User.Operator && v.Actor.Session.Verified
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, status int, name string, v view) {
	if f := r.URL.Query().Get("flash"); f != "" && v.Flash == "" {
		v.Flash = flashes[f]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := templates.ExecuteTemplate(w, name, v); err != nil {
		h.d.Logger.ErrorContext(r.Context(), "render console page", "template", name, "error", err)
	}
}

func (h *Handler) message(w http.ResponseWriter, r *http.Request, a *usecase.Actor, status int, title, text string) {
	h.render(w, r, status, "message.html", view{Title: title, Actor: a, Data: text})
}

// fail shows err on the page; unexpected errors get a generic message.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, a *usecase.Actor, err error) {
	var verr *domain.ValidationError
	switch {
	case errors.As(err, &verr):
		h.message(w, r, a, http.StatusUnprocessableEntity, "Check your input", verr.Error())
	case errors.Is(err, domain.ErrNotFound):
		h.message(w, r, a, http.StatusNotFound, "Not found", "It doesn't exist, or isn't yours.")
	case errors.Is(err, domain.ErrInvalidInput), errors.Is(err, domain.ErrConflict),
		errors.Is(err, domain.ErrInvalidTransition), errors.Is(err, domain.ErrUnsupported):
		h.message(w, r, a, http.StatusConflict, "Can't do that", err.Error())
	case errors.Is(err, domain.ErrProvider):
		h.message(w, r, a, http.StatusBadGateway, "The payment provider failed", err.Error())
	default:
		h.d.Logger.ErrorContext(r.Context(), "console", "path", r.URL.Path, "error", err)
		h.message(w, r, a, http.StatusInternalServerError, "Something went wrong", "Try again in a moment.")
	}
}

// flashes are the messages pages show after a redirect, by key, so no
// request can make a page say arbitrary things.
var flashes = map[string]string{
	"refunded":        "Refund sent to the provider.",
	"synced":          "Status pulled from the provider.",
	"simulated":       "Test payment updated; webhooks are on their way.",
	"replayed":        "Webhook queued again.",
	"replayed_all":    "Dead webhooks queued again.",
	"gateway_saved":   "Credentials saved.",
	"gateway_deleted": "Credentials removed.",
	"key_revoked":     "API key revoked.",
	"settings_saved":  "Settings saved.",
	"routing_saved":   "Routing saved.",
	"role_changed":    "Role changed.",
	"member_removed":  "Member removed.",
	"link_off":        "Payment link deactivated.",
	"fees_saved":      "Fee schedule saved.",
	"password":        "Password changed. Other browsers were signed out.",
	"2fa_on":          "Two-factor sign-in is on.",
	"2fa_off":         "Two-factor sign-in is off.",
	"operator_2fa":    "Operators must turn on two-factor sign-in before using the console.",
	"operator_added":  "Operator added.",
	"owner_added":     "Owner added.",
}
