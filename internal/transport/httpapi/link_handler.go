package httpapi

import (
	"net/http"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type linkChannel struct {
	Method  domain.Method  `json:"method"`
	Channel domain.Channel `json:"channel"`
}

type createLinkRequest struct {
	Amount          int64           `json:"amount"`
	Description     string          `json:"description"`
	Channels        []linkChannel   `json:"channels"`
	Provider        domain.Provider `json:"provider"`
	SingleUse       *bool           `json:"single_use"` // default true
	ExpiresAt       *time.Time      `json:"expires_at"`
	SuggestCheapest bool            `json:"suggest_cheapest"`
}

type linkResponse struct {
	ID              string          `json:"id"`
	URL             string          `json:"url"`
	Status          string          `json:"status"`
	Amount          int64           `json:"amount,omitempty"`
	Description     string          `json:"description"`
	Channels        []linkChannel   `json:"channels"`
	Provider        domain.Provider `json:"provider,omitempty"`
	SingleUse       bool            `json:"single_use"`
	SuggestCheapest bool            `json:"suggest_cheapest"`
	Payments        int             `json:"payments"`
	ExpiresAt       *time.Time      `json:"expires_at,omitempty"`
	PaidAt          *time.Time      `json:"paid_at,omitempty"`
	DeactivatedAt   *time.Time      `json:"deactivated_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

func (h *handlers) linkJSON(l domain.PaymentLink) linkResponse {
	out := linkResponse{
		ID: l.ID, URL: h.links.URL(&l), Status: string(l.Status(time.Now())), Amount: l.Amount,
		Description: l.Description, Provider: l.Provider, SingleUse: l.SingleUse, SuggestCheapest: l.SuggestCheapest, Payments: l.Payments,
		Channels: mapSlice(l.Channels, func(c domain.PaymentChannel) linkChannel { return linkChannel(c) }),
		PaidAt:   l.PaidAt, DeactivatedAt: l.DeactivatedAt, CreatedAt: l.CreatedAt,
	}
	if !l.ExpiresAt.IsZero() {
		t := l.ExpiresAt
		out.ExpiresAt = &t
	}
	return out
}

// POST /v1/payment-links
func (h *handlers) createLink(w http.ResponseWriter, r *http.Request) {
	var req createLinkRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	in := usecase.CreateLinkInput{
		Amount: req.Amount, Description: req.Description, Provider: req.Provider, SingleUse: true, SuggestCheapest: req.SuggestCheapest,
		Channels: mapSlice(req.Channels, func(c linkChannel) domain.PaymentChannel { return domain.PaymentChannel(c) }),
	}
	if req.SingleUse != nil {
		in.SingleUse = *req.SingleUse
	}
	if req.ExpiresAt != nil {
		in.ExpiresAt = *req.ExpiresAt
	}
	l, err := h.links.Create(r.Context(), merchantFrom(r.Context()).ID, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, h.linkJSON(*l))
}

type linkListResponse struct {
	Links      []linkResponse `json:"links"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// GET /v1/payment-links
func (h *handlers) listLinks(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r.URL.Query(), "limit")
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := h.links.List(r.Context(), merchantFrom(r.Context()).ID, limit, r.URL.Query().Get("cursor"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, linkListResponse{Links: mapSlice(page.Links, h.linkJSON), NextCursor: page.NextCursor})
}

// GET /v1/payment-links/{id}
func (h *handlers) getLink(w http.ResponseWriter, r *http.Request) {
	l, err := h.links.Get(r.Context(), merchantFrom(r.Context()).ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.linkJSON(*l))
}

// POST /v1/payment-links/{id}/deactivate
func (h *handlers) deactivateLink(w http.ResponseWriter, r *http.Request) {
	l, err := h.links.Deactivate(r.Context(), merchantFrom(r.Context()).ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h.linkJSON(*l))
}
