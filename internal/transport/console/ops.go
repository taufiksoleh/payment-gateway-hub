package console

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// The operator pages run the hub: merchants, operators and system health.

type opsData struct {
	Merchants  []domain.Merchant
	Next       string
	Operators  []domain.ConsoleUser
	Backlog    *outbox.Backlog
	Health     []circuit.Status[usecase.ProviderKey]
	NewAPIKey  string // shown once, right after creating a merchant
	NewMerchID string
}

func (h *Handler) ops(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderOps(w, r, a, opsData{})
}

func (h *Handler) renderOps(w http.ResponseWriter, r *http.Request, a *usecase.Actor, d opsData) {
	ctx := r.Context()
	var err error
	var next string
	if d.Merchants, next, err = h.d.Console.Merchants(ctx, pageSize, r.URL.Query().Get("cursor")); err != nil {
		h.fail(w, r, a, err)
		return
	}
	if next != "" {
		d.Next = "/console/ops?cursor=" + url.QueryEscape(next)
	}
	if d.Operators, err = h.d.Console.Operators(ctx); err != nil {
		h.fail(w, r, a, err)
		return
	}
	if h.d.Backlog != nil {
		b, err := h.d.Backlog.Backlog(ctx)
		if err != nil {
			h.fail(w, r, a, err)
			return
		}
		d.Backlog = &b
	}
	d.Health = h.d.Payments.ProviderHealth()
	h.render(w, r, http.StatusOK, "ops.html", view{Title: "Operations", Actor: a, Active: "ops", Data: d})
}

func (h *Handler) createMerchant(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	reg, err := h.d.Merchants.Register(r.Context(), usecase.RegisterMerchantInput{
		Name: strings.TrimSpace(r.PostFormValue("name")), WebhookURL: strings.TrimSpace(r.PostFormValue("webhook_url")),
	})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderOps(w, r, a, opsData{NewAPIKey: reg.APIKey, NewMerchID: reg.Merchant.ID})
}

type opsMerchantData struct {
	Merchant  *domain.Merchant
	Members   []usecase.Member
	Invites   []domain.Invite
	Keys      []domain.APIKey
	NewKey    string
	InviteURL string
}

func (h *Handler) opsMerchant(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderOpsMerchant(w, r, a, opsMerchantData{})
}

func (h *Handler) renderOpsMerchant(w http.ResponseWriter, r *http.Request, a *usecase.Actor, d opsMerchantData) {
	ctx := r.Context()
	id := r.PathValue("id")
	var err error
	if d.Merchant, err = h.d.Merchants.Merchant(ctx, id); err != nil {
		h.fail(w, r, a, err)
		return
	}
	if d.Members, d.Invites, err = h.d.Console.Members(ctx, id); err != nil {
		h.fail(w, r, a, err)
		return
	}
	if d.Keys, err = h.d.Merchants.ListAPIKeys(ctx, id); err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "ops_merchant.html", view{Title: d.Merchant.Name, Actor: a, Active: "ops", Data: d})
}

func (h *Handler) issueKey(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	issued, _, err := h.d.Merchants.IssueAPIKey(r.Context(), r.PathValue("id"), r.PostFormValue("revoke_existing") == "on")
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderOpsMerchant(w, r, a, opsMerchantData{NewKey: issued.Raw})
}

// addOwner invites the merchant's first owner; the operator never sees
// their password.
func (h *Handler) addOwner(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	token, err := h.d.Console.InviteTo(r.Context(), r.PathValue("id"), a.User.ID, r.PostFormValue("email"), domain.RoleOwner)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderOpsMerchant(w, r, a, opsMerchantData{InviteURL: h.d.PublicURL + "/console/invite/" + token})
}

func (h *Handler) createOperator(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if _, err := h.d.Console.CreateUser(r.Context(), r.PostFormValue("email"), strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("password"), true); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/ops", "operator_added")
}
