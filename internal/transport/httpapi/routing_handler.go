package httpapi

import (
	"net/http"
	"sort"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type routingRule struct {
	Method    domain.Method     `json:"method,omitempty"`
	Channel   domain.Channel    `json:"channel,omitempty"`
	MinAmount int64             `json:"min_amount,omitempty"`
	MaxAmount int64             `json:"max_amount,omitempty"`
	Providers []domain.Provider `json:"providers"`
}

type routingRequest struct {
	Rules    []routingRule     `json:"rules"`
	Default  []domain.Provider `json:"default"`
	Strategy string            `json:"strategy"`
}

type routingResponse struct {
	Rules     []routingRule     `json:"rules"`
	Default   []domain.Provider `json:"default"`
	Strategy  string            `json:"strategy"`
	UpdatedAt *time.Time        `json:"updated_at,omitempty"`
}

func toRoutingResponse(r domain.Routing) routingResponse {
	out := routingResponse{Rules: []routingRule{}, Default: r.Default, Strategy: r.Strategy}
	if out.Strategy == "" {
		out.Strategy = domain.RoutingOrdered
	}
	for _, rule := range r.Rules {
		out.Rules = append(out.Rules, routingRule(rule))
	}
	if out.Default == nil {
		out.Default = []domain.Provider{}
	}
	if !r.UpdatedAt.IsZero() {
		t := r.UpdatedAt
		out.UpdatedAt = &t
	}
	return out
}

// GET /v1/routing
func (h *handlers) getRouting(w http.ResponseWriter, r *http.Request) {
	routing, err := h.merchants.Routing(r.Context(), merchantFrom(r.Context()).ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRoutingResponse(routing))
}

// PUT /v1/routing replaces all rules.
func (h *handlers) saveRouting(w http.ResponseWriter, r *http.Request) {
	var req routingRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	in := domain.Routing{Default: req.Default, Strategy: req.Strategy}
	for _, rule := range req.Rules {
		in.Rules = append(in.Rules, domain.RoutingRule(rule))
	}
	saved, err := h.merchants.SaveRouting(r.Context(), merchantFrom(r.Context()).ID, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRoutingResponse(saved))
}

type providerHealthEntry struct {
	Provider            domain.Provider `json:"provider"`
	Method              domain.Method   `json:"method"`
	Channel             domain.Channel  `json:"channel"`
	State               string          `json:"state"`
	ConsecutiveFailures int             `json:"consecutive_failures"`
	LastFailureAt       time.Time       `json:"last_failure_at"`
	OpenUntil           *time.Time      `json:"open_until,omitempty"`
}

// GET /v1/providers/health
func (h *handlers) providerHealth(w http.ResponseWriter, _ *http.Request) {
	statuses := h.payments.ProviderHealth()
	out := make([]providerHealthEntry, 0, len(statuses))
	for _, s := range statuses {
		out = append(out, toHealthEntry(s))
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Channel < b.Channel
	})
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

func toHealthEntry(s circuit.Status[usecase.ProviderKey]) providerHealthEntry {
	e := providerHealthEntry{
		Provider: s.Key.Provider, Method: s.Key.Method, Channel: s.Key.Channel,
		State: string(s.State), ConsecutiveFailures: s.ConsecutiveFailures, LastFailureAt: s.LastFailure,
	}
	if !s.OpenUntil.IsZero() {
		t := s.OpenUntil
		e.OpenUntil = &t
	}
	return e
}
