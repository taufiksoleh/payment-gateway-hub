package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// audited records every successful change (any method but GET) in the audit
// log. actor names who made it and for which merchant.
func audited(c ComplianceUsecase, log *slog.Logger, actor func(*http.Request) (merchantID, who string)) middleware {
	return func(next http.Handler) http.Handler {
		if c == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				next.ServeHTTP(w, r)
				return
			}
			rec := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			if rec.status >= 400 {
				return
			}
			merchantID, who := actor(r)
			e := domain.AuditEntry{
				MerchantID: merchantID, Actor: who, Action: r.Pattern, Target: r.URL.Path,
				Status: rec.status, RequestID: w.Header().Get("X-Request-Id"),
			}
			if err := c.Record(r.Context(), e); err != nil {
				log.ErrorContext(r.Context(), "audit log", "action", e.Action, "error", err)
			}
		})
	}
}

func merchantActor(r *http.Request) (string, string) {
	return merchantFrom(r.Context()).ID, "api_key:" + apiKeyIDFrom(r.Context())
}

func adminActor(r *http.Request) (string, string) {
	return r.PathValue("id"), "admin"
}

type customerRequest struct {
	Email string `json:"email"`
	Phone string `json:"phone"`
}

// GET /v1/customers/payments?email=&phone=
func (h *handlers) customerPayments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	payments, err := h.compliance.CustomerPayments(r.Context(), merchantFrom(r.Context()).ID, q.Get("email"), q.Get("phone"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"payments": mapSlice(payments, h.paymentJSON)})
}

// POST /v1/customers/erase
func (h *handlers) eraseCustomer(w http.ResponseWriter, r *http.Request) {
	var req customerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	n, err := h.compliance.EraseCustomer(r.Context(), merchantFrom(r.Context()).ID, req.Email, req.Phone)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"erased": n})
}

type auditEntryResponse struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Status    int       `json:"status"`
	RequestID string    `json:"request_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type auditListResponse struct {
	Entries    []auditEntryResponse `json:"entries"`
	NextCursor string               `json:"next_cursor,omitempty"`
}

// GET /v1/audit-log
func (h *handlers) auditLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := queryInt(q, "limit")
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := h.compliance.AuditLog(r.Context(), merchantFrom(r.Context()).ID, limit, q.Get("cursor"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, auditListResponse{
		NextCursor: page.NextCursor,
		Entries: mapSlice(page.Entries, func(e domain.AuditEntry) auditEntryResponse {
			return auditEntryResponse{e.ID, e.Actor, e.Action, e.Target, e.Status, e.RequestID, e.CreatedAt}
		}),
	})
}
