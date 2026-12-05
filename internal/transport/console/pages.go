package console

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

const pageSize = 25

func redirect(w http.ResponseWriter, r *http.Request, path, flash string) {
	if flash != "" {
		path += "?flash=" + url.QueryEscape(flash)
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// formInt reads an optional whole number from a form or query value.
func formInt(v, field string) (int64, error) {
	v = strings.TrimSpace(strings.ReplaceAll(v, ".", ""))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, domain.Invalid(field, "must be a whole number")
	}
	return n, nil
}

// formDate reads an optional YYYY-MM-DD date in WIB.
func formDate(v, field string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation("2006-01-02", v, wib)
	if err != nil {
		return time.Time{}, domain.Invalid(field, "must be a date (YYYY-MM-DD)")
	}
	return t, nil
}

// --- overview ---

type statusTotal struct {
	Status domain.Status
	Count  int64
	Amount int64
}

type overviewData struct {
	Totals   []statusTotal
	Payments []domain.Payment
	Dead     []outbox.Delivery
	Health   []circuit.Status[usecase.ProviderKey]
}

func (h *Handler) overview(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	ctx := r.Context()
	now := time.Now()
	stats, err := h.d.Payments.Stats(ctx, a.Merchant.ID, now.AddDate(0, 0, -30), now)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	byStatus := map[domain.Status]*statusTotal{}
	var d overviewData
	for _, s := range stats {
		t := byStatus[s.Status]
		if t == nil {
			t = &statusTotal{Status: s.Status}
			byStatus[s.Status] = t
		}
		t.Count += s.Count
		t.Amount += s.Amount
	}
	for _, t := range byStatus {
		d.Totals = append(d.Totals, *t)
	}
	sort.Slice(d.Totals, func(i, j int) bool { return d.Totals[i].Count > d.Totals[j].Count })

	page, err := h.d.Payments.List(ctx, a.Merchant.ID, usecase.PaymentFilter{Limit: 10})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	d.Payments = page.Payments
	dead, err := h.d.Webhooks.List(ctx, a.Merchant.ID, usecase.ListWebhooksInput{Status: outbox.StatusDead, Limit: 5})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	d.Dead = dead.Webhooks
	for _, s := range h.d.Payments.ProviderHealth() {
		if s.State != circuit.Closed || s.ConsecutiveFailures > 0 {
			d.Health = append(d.Health, s)
		}
	}
	h.render(w, r, http.StatusOK, "overview.html", view{Title: "Overview", Actor: a, Active: "overview", Data: d})
}

// --- payments ---

type paymentsData struct {
	Payments []domain.Payment
	Next     string
	Query    url.Values
	Statuses []domain.Status
}

func paymentFilter(q url.Values) (usecase.PaymentFilter, error) {
	f := usecase.PaymentFilter{
		Status: domain.Status(q.Get("status")), Provider: domain.Provider(q.Get("provider")),
		OrderID: strings.TrimSpace(q.Get("order_id")), Cursor: q.Get("cursor"), Limit: pageSize,
	}
	var err error
	if f.CreatedFrom, err = formDate(q.Get("from"), "from"); err != nil {
		return f, err
	}
	if f.CreatedTo, err = formDate(q.Get("to"), "to"); err != nil {
		return f, err
	}
	if !f.CreatedTo.IsZero() {
		f.CreatedTo = f.CreatedTo.AddDate(0, 0, 1) // the whole "to" day
	}
	return f, nil
}

var allStatuses = []domain.Status{
	domain.StatusPending, domain.StatusPaid, domain.StatusFailed, domain.StatusExpired,
	domain.StatusCancelled, domain.StatusPartiallyRefunded, domain.StatusRefunded,
}

func (h *Handler) payments(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	q := r.URL.Query()
	f, err := paymentFilter(q)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	page, err := h.d.Payments.List(r.Context(), a.Merchant.ID, f)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	next := ""
	if page.NextCursor != "" {
		nq := url.Values{}
		for k, v := range q {
			nq[k] = v
		}
		nq.Set("cursor", page.NextCursor)
		nq.Del("flash")
		next = "/console/payments?" + nq.Encode()
	}
	h.render(w, r, http.StatusOK, "payments.html", view{
		Title: "Payments", Actor: a, Active: "payments",
		Data: paymentsData{Payments: page.Payments, Next: next, Query: q, Statuses: allStatuses},
	})
}

type paymentData struct {
	Payment    *domain.Payment
	Events     []outbox.Delivery
	Refundable int64
	StatusURL  string
}

func (h *Handler) payment(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	p, err := h.d.Payments.Get(r.Context(), a.Merchant.ID, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	events, err := h.d.Webhooks.List(r.Context(), a.Merchant.ID, usecase.ListWebhooksInput{PaymentID: p.ID, Limit: 50})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	d := paymentData{Payment: p, Events: events.Webhooks, StatusURL: h.d.Payments.StatusURL(p)}
	if p.Status == domain.StatusPaid || p.Status == domain.StatusPartiallyRefunded {
		d.Refundable = p.Amount - p.RefundedAmount - p.PendingRefundAmount
	}
	h.render(w, r, http.StatusOK, "payment.html", view{Title: "Payment " + p.OrderID, Actor: a, Active: "payments", Data: d})
}

func (h *Handler) refund(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	amount, err := formInt(r.PostFormValue("amount"), "amount")
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	id := r.PathValue("id")
	if _, err := h.d.Payments.Refund(r.Context(), a.Merchant.ID, id, usecase.RefundInput{
		Amount: amount, Reason: strings.TrimSpace(r.PostFormValue("reason")),
	}); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/payments/"+url.PathEscape(id), "refunded")
}

func (h *Handler) sync(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	id := r.PathValue("id")
	if _, err := h.d.Payments.Sync(r.Context(), a.Merchant.ID, id); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/payments/"+url.PathEscape(id), "synced")
}

// simulate settles a test-provider payment, for developers and finance.
func (h *Handler) simulate(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if !a.Can(domain.PermDevelop) && !a.Can(domain.PermRefund) {
		h.message(w, r, a, http.StatusForbidden, "Not allowed", "Your role doesn't allow this. Ask an owner of the team.")
		return
	}
	id := r.PathValue("id")
	if _, err := h.d.Payments.Simulate(r.Context(), a.Merchant.ID, id, domain.Status(r.PostFormValue("status")), ""); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/payments/"+url.PathEscape(id), "simulated")
}

// --- webhooks ---

type webhooksData struct {
	Webhooks []outbox.Delivery
	Next     string
	Status   string
}

func (h *Handler) webhooks(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	q := r.URL.Query()
	status := outbox.Status(q.Get("status"))
	page, err := h.d.Webhooks.List(r.Context(), a.Merchant.ID, usecase.ListWebhooksInput{Status: status, Limit: pageSize, Cursor: q.Get("cursor")})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	next := ""
	if page.NextCursor != "" {
		next = "/console/webhooks?" + url.Values{"status": {string(status)}, "cursor": {page.NextCursor}}.Encode()
	}
	h.render(w, r, http.StatusOK, "webhooks.html", view{
		Title: "Webhooks", Actor: a, Active: "webhooks", Data: webhooksData{Webhooks: page.Webhooks, Next: next, Status: string(status)},
	})
}

type webhookData struct {
	Webhook *outbox.Delivery
	Payload string
}

func (h *Handler) webhook(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	d, err := h.d.Webhooks.Get(r.Context(), a.Merchant.ID, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	payload := string(d.Payload)
	if !a.Can(domain.PermViewCustomers) {
		payload = "Hidden: the payload holds customer details your role can't see."
	}
	h.render(w, r, http.StatusOK, "webhook.html", view{Title: "Webhook " + d.ID, Actor: a, Active: "webhooks", Data: webhookData{Webhook: d, Payload: payload}})
}

func (h *Handler) replayWebhook(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	id := r.PathValue("id")
	if _, err := h.d.Webhooks.Replay(r.Context(), a.Merchant.ID, id); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/webhooks/"+url.PathEscape(id), "replayed")
}

func (h *Handler) replayAllWebhooks(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if _, err := h.d.Webhooks.ReplayAllDead(r.Context(), a.Merchant.ID); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/webhooks", "replayed_all")
}

// --- gateways ---

type gatewayRow struct {
	Provider    domain.Provider
	Environment domain.Environment
	Keys        []string // secret names; values are never shown
	UpdatedAt   time.Time
	WebhookURL  string
	Configured  bool
}

type gatewaysData struct {
	Gateways []gatewayRow
	Test     *usecase.ConnectionResult
	Tested   domain.Provider
}

func (h *Handler) gateways(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderGateways(w, r, a, http.StatusOK, gatewaysData{})
}

func (h *Handler) renderGateways(w http.ResponseWriter, r *http.Request, a *usecase.Actor, status int, d gatewaysData) {
	creds, err := h.d.Merchants.ListCredentials(r.Context(), a.Merchant.ID)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	saved := map[domain.Provider]domain.GatewayCredential{}
	for _, c := range creds {
		saved[c.Provider] = c
	}
	for _, p := range h.d.Providers {
		row := gatewayRow{Provider: p, WebhookURL: h.d.PublicURL + gateway.WebhookPath(p, a.Merchant.ID)}
		if c, ok := saved[p]; ok {
			row.Configured, row.Environment, row.UpdatedAt = true, c.Environment, c.UpdatedAt
			for k := range c.Secrets {
				row.Keys = append(row.Keys, k)
			}
			sort.Strings(row.Keys)
		}
		d.Gateways = append(d.Gateways, row)
	}
	h.render(w, r, status, "gateways.html", view{Title: "Gateways", Actor: a, Active: "gateways", Data: d})
}

// parseSecrets reads "name=value" lines.
func parseSecrets(text string) (map[string]string, error) {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" {
			return nil, domain.Invalid("secrets", "each line must be name=value")
		}
		out[k] = v
	}
	return out, nil
}

func (h *Handler) saveGateway(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	secrets, err := parseSecrets(r.PostFormValue("secrets"))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	if _, err := h.d.Merchants.SaveCredential(r.Context(), a.Merchant.ID, usecase.SaveCredentialInput{
		Provider: domain.Provider(r.PostFormValue("provider")), Environment: domain.Environment(r.PostFormValue("environment")), Secrets: secrets,
	}); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/gateways", "gateway_saved")
}

func (h *Handler) testGateway(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	p := domain.Provider(r.PathValue("provider"))
	res, err := h.d.Payments.TestConnection(r.Context(), a.Merchant.ID, p)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderGateways(w, r, a, http.StatusOK, gatewaysData{Test: &res, Tested: p})
}

func (h *Handler) deleteGateway(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if err := h.d.Merchants.DeleteCredential(r.Context(), a.Merchant.ID, domain.Provider(r.PathValue("provider"))); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/gateways", "gateway_deleted")
}

// --- API keys ---

type keysData struct {
	Keys   []domain.APIKey
	NewKey string // shown once, right after rotation
}

func (h *Handler) keys(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderKeys(w, r, a, "")
}

func (h *Handler) renderKeys(w http.ResponseWriter, r *http.Request, a *usecase.Actor, newKey string) {
	keys, err := h.d.Merchants.ListAPIKeys(r.Context(), a.Merchant.ID)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "keys.html", view{Title: "API keys", Actor: a, Active: "keys", Data: keysData{Keys: keys, NewKey: newKey}})
}

func (h *Handler) rotateKey(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	hours, err := formInt(r.PostFormValue("grace_hours"), "grace_hours")
	if err != nil || hours < 0 || hours > 24*7 {
		h.fail(w, r, a, domain.Invalid("grace_hours", "must be between 0 and 168"))
		return
	}
	issued, err := h.d.Merchants.RotateAPIKey(r.Context(), a.Merchant.ID, time.Duration(hours)*time.Hour)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	// Rendered rather than redirected: the raw key exists only now.
	h.renderKeys(w, r, a, issued.Raw)
}

func (h *Handler) revokeKey(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if err := h.d.Merchants.RevokeAPIKey(r.Context(), a.Merchant.ID, r.PathValue("id")); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/keys", "key_revoked")
}

// --- settings ---

type settingsData struct {
	Merchant  *domain.Merchant
	NewSecret string // shown once, right after rotation
}

func (h *Handler) settings(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.render(w, r, http.StatusOK, "settings.html", view{Title: "Settings", Actor: a, Active: "settings", Data: settingsData{Merchant: a.Merchant}})
}

func (h *Handler) saveSettings(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	require := r.PostFormValue("require_idempotency_key") == "on"
	webhookURL := strings.TrimSpace(r.PostFormValue("webhook_url"))
	color := strings.TrimSpace(r.PostFormValue("brand_color"))
	logo := strings.TrimSpace(r.PostFormValue("logo_url"))
	if _, err := h.d.Merchants.UpdateSettings(r.Context(), a.Merchant.ID, usecase.MerchantSettings{
		RequireIdempotencyKey: &require, WebhookURL: &webhookURL, BrandColor: &color, LogoURL: &logo,
	}); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/settings", "settings_saved")
}

func (h *Handler) rotateWebhookSecret(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	secret, err := h.d.Merchants.RotateWebhookSecret(r.Context(), a.Merchant.ID)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "settings.html", view{Title: "Settings", Actor: a, Active: "settings", Data: settingsData{Merchant: a.Merchant, NewSecret: secret}})
}

// --- routing ---

// routingJSON is the routing editor's format, the same as the API's.
type routingJSON struct {
	Rules []struct {
		Method    domain.Method     `json:"method,omitempty"`
		Channel   domain.Channel    `json:"channel,omitempty"`
		MinAmount int64             `json:"min_amount,omitempty"`
		MaxAmount int64             `json:"max_amount,omitempty"`
		Providers []domain.Provider `json:"providers"`
	} `json:"rules"`
	Default  []domain.Provider `json:"default"`
	Strategy string            `json:"strategy"`
}

type routingData struct {
	JSON      string
	UpdatedAt time.Time
	Health    []circuit.Status[usecase.ProviderKey]
}

func toRoutingJSON(rt domain.Routing) string {
	var out routingJSON
	out.Default, out.Strategy = rt.Default, rt.Strategy
	if out.Strategy == "" {
		out.Strategy = domain.RoutingOrdered
	}
	if out.Default == nil {
		out.Default = []domain.Provider{}
	}
	out.Rules = make([]struct {
		Method    domain.Method     `json:"method,omitempty"`
		Channel   domain.Channel    `json:"channel,omitempty"`
		MinAmount int64             `json:"min_amount,omitempty"`
		MaxAmount int64             `json:"max_amount,omitempty"`
		Providers []domain.Provider `json:"providers"`
	}, len(rt.Rules))
	for i, rule := range rt.Rules {
		out.Rules[i].Method, out.Rules[i].Channel = rule.Method, rule.Channel
		out.Rules[i].MinAmount, out.Rules[i].MaxAmount, out.Rules[i].Providers = rule.MinAmount, rule.MaxAmount, rule.Providers
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}

func (h *Handler) routing(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	rt, err := h.d.Merchants.Routing(r.Context(), a.Merchant.ID)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderRouting(w, r, a, http.StatusOK, "", routingData{JSON: toRoutingJSON(rt), UpdatedAt: rt.UpdatedAt})
}

func (h *Handler) renderRouting(w http.ResponseWriter, r *http.Request, a *usecase.Actor, status int, msg string, d routingData) {
	d.Health = h.d.Payments.ProviderHealth()
	h.render(w, r, status, "routing.html", view{Title: "Routing", Actor: a, Active: "routing", Error: msg, Data: d})
}

func (h *Handler) saveRouting(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	text := r.PostFormValue("routing")
	var in routingJSON
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		h.renderRouting(w, r, a, http.StatusUnprocessableEntity, "The routing isn't valid JSON: "+err.Error(), routingData{JSON: text})
		return
	}
	rt := domain.Routing{Default: in.Default, Strategy: in.Strategy}
	for _, rule := range in.Rules {
		rt.Rules = append(rt.Rules, domain.RoutingRule{
			Method: rule.Method, Channel: rule.Channel, MinAmount: rule.MinAmount, MaxAmount: rule.MaxAmount, Providers: rule.Providers,
		})
	}
	if _, err := h.d.Merchants.SaveRouting(r.Context(), a.Merchant.ID, rt); err != nil {
		if verr := validation(err); verr != "" {
			h.renderRouting(w, r, a, http.StatusUnprocessableEntity, verr, routingData{JSON: text})
			return
		}
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/routing", "routing_saved")
}

// --- team ---

type teamData struct {
	Members   []usecase.Member
	Invites   []domain.Invite
	InviteURL string // shown once, right after inviting
	Roles     []domain.Role
	Now       time.Time
}

var allRoles = []domain.Role{domain.RoleOwner, domain.RoleDeveloper, domain.RoleFinance, domain.RoleViewer}

func (h *Handler) team(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderTeam(w, r, a, "")
}

func (h *Handler) renderTeam(w http.ResponseWriter, r *http.Request, a *usecase.Actor, inviteURL string) {
	members, invites, err := h.d.Console.Members(r.Context(), a.Merchant.ID)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "team.html", view{
		Title: "Team", Actor: a, Active: "team",
		Data: teamData{Members: members, Invites: invites, InviteURL: inviteURL, Roles: allRoles, Now: time.Now()},
	})
}

func (h *Handler) invite(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	token, err := h.d.Console.Invite(r.Context(), a, r.PostFormValue("email"), domain.Role(r.PostFormValue("role")))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderTeam(w, r, a, h.d.PublicURL+"/console/invite/"+token)
}

func (h *Handler) setRole(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if err := h.d.Console.SetRole(r.Context(), a.Merchant.ID, r.PathValue("user"), domain.Role(r.PostFormValue("role"))); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/team", "role_changed")
}

func (h *Handler) removeMember(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if err := h.d.Console.RemoveMember(r.Context(), a.Merchant.ID, r.PathValue("user")); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/team", "member_removed")
}

// --- audit log ---

type auditData struct {
	Entries []domain.AuditEntry
	Next    string
}

func (h *Handler) audit(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	page, err := h.d.Compliance.AuditLog(r.Context(), a.Merchant.ID, pageSize, r.URL.Query().Get("cursor"))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	next := ""
	if page.NextCursor != "" {
		next = "/console/audit?cursor=" + url.QueryEscape(page.NextCursor)
	}
	h.render(w, r, http.StatusOK, "audit.html", view{Title: "Audit log", Actor: a, Active: "audit", Data: auditData{Entries: page.Entries, Next: next}})
}

// --- customers ---

type customersData struct {
	Email, Phone string
	Searched     bool
	Payments     []domain.Payment
	Erased       int
	ErasedDone   bool
}

func (h *Handler) customers(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	q := r.URL.Query()
	d := customersData{Email: strings.TrimSpace(q.Get("email")), Phone: strings.TrimSpace(q.Get("phone"))}
	if d.Email != "" || d.Phone != "" {
		ps, err := h.d.Compliance.CustomerPayments(r.Context(), a.Merchant.ID, d.Email, d.Phone)
		if err != nil {
			h.fail(w, r, a, err)
			return
		}
		d.Payments, d.Searched = ps, true
	}
	h.render(w, r, http.StatusOK, "customers.html", view{Title: "Customers", Actor: a, Active: "customers", Data: d})
}

func (h *Handler) eraseCustomer(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	email, phone := strings.TrimSpace(r.PostFormValue("email")), strings.TrimSpace(r.PostFormValue("phone"))
	if r.PostFormValue("confirm") != "ERASE" {
		h.fail(w, r, a, domain.Invalid("confirm", "type ERASE to confirm"))
		return
	}
	n, err := h.d.Compliance.EraseCustomer(r.Context(), a.Merchant.ID, email, phone)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "customers.html", view{
		Title: "Customers", Actor: a, Active: "customers",
		Data: customersData{Email: email, Phone: phone, Erased: n, ErasedDone: true},
	})
}

// validation returns the message of a validation error, or "".
func validation(err error) string {
	if v, ok := asValidation(err); ok {
		return v.Error()
	}
	return ""
}
