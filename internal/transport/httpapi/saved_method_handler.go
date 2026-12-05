package httpapi

import (
	"net/http"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type savedMethodResponse struct {
	ID              string     `json:"id"`
	CustomerRef     string     `json:"customer_ref"`
	Provider        string     `json:"provider"`
	Method          string     `json:"method"`
	Channel         string     `json:"channel"`
	Status          string     `json:"status"`
	SourcePaymentID string     `json:"source_payment_id"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

func toSavedMethod(v usecase.SavedMethodView) savedMethodResponse {
	m := v.Method
	return savedMethodResponse{
		ID: m.ID, CustomerRef: m.CustomerRef, Provider: string(m.Provider), Method: string(m.Method),
		Channel: string(m.Channel), Status: string(v.Status), SourcePaymentID: m.SourcePaymentID,
		RevokedAt: m.RevokedAt, CreatedAt: m.CreatedAt,
	}
}

type savedMethodListResponse struct {
	Methods    []savedMethodResponse `json:"payment_methods"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

// GET /v1/payment-methods?customer_ref=&limit=&cursor=
func (h *handlers) listSavedMethods(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(q, "limit")
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := h.payments.SavedMethods(r.Context(), merchantFrom(r.Context()).ID, q.Get("customer_ref"), limit, q.Get("cursor"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, savedMethodListResponse{Methods: mapSlice(page.Methods, toSavedMethod), NextCursor: page.NextCursor})
}

// GET /v1/payment-methods/{id}
func (h *handlers) getSavedMethod(w http.ResponseWriter, r *http.Request) {
	v, err := h.payments.SavedMethod(r.Context(), merchantFrom(r.Context()).ID, r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSavedMethod(*v))
}

// DELETE /v1/payment-methods/{id}
func (h *handlers) revokeSavedMethod(w http.ResponseWriter, r *http.Request) {
	if err := h.payments.RevokeSavedMethod(r.Context(), merchantFrom(r.Context()).ID, r.PathValue("id")); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type chargeRequest struct {
	OrderID     string `json:"order_id"`
	Amount      int64  `json:"amount"`
	Description string `json:"description"`
}

// POST /v1/payment-methods/{id}/charges
func (h *handlers) chargeSavedMethod(w http.ResponseWriter, r *http.Request) {
	var req chargeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	p, err := h.payments.Charge(r.Context(), merchantFrom(r.Context()).ID, r.PathValue("id"),
		usecase.ChargeInput{OrderID: req.OrderID, Amount: req.Amount, Description: req.Description})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, h.paymentJSON(*p))
}
