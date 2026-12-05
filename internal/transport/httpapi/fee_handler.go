package httpapi

import (
	"net/http"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type feeRule struct {
	Method    domain.Method  `json:"method"`
	Channel   domain.Channel `json:"channel,omitempty"`
	MinAmount int64          `json:"min_amount,omitempty"`
	MaxAmount int64          `json:"max_amount,omitempty"`
	Bps       int64          `json:"bps"`
	Flat      int64          `json:"flat"`
	MinFee    int64          `json:"min_fee,omitempty"`
	MaxFee    int64          `json:"max_fee,omitempty"`
}

type saveFeesRequest struct {
	Rules  []feeRule `json:"rules"`
	TaxBps int64     `json:"tax_bps"`
}

type feeScheduleResponse struct {
	Provider  domain.Provider `json:"provider"`
	Rules     []feeRule       `json:"rules"`
	TaxBps    int64           `json:"tax_bps"`
	UpdatedAt time.Time       `json:"updated_at"`
}

func toFeeSchedule(s domain.FeeSchedule) feeScheduleResponse {
	return feeScheduleResponse{
		Provider: s.Provider, TaxBps: s.TaxBps, UpdatedAt: s.UpdatedAt,
		Rules: mapSlice(s.Rules, func(r domain.FeeRule) feeRule { return feeRule(r) }),
	}
}

// GET /v1/fees
func (h *handlers) listFees(w http.ResponseWriter, r *http.Request) {
	schedules, err := h.fees.List(r.Context(), merchantFrom(r.Context()).ID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": mapSlice(schedules, toFeeSchedule)})
}

// PUT /v1/fees/{provider}
func (h *handlers) saveFees(w http.ResponseWriter, r *http.Request) {
	var req saveFeesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	saved, err := h.fees.Save(r.Context(), merchantFrom(r.Context()).ID, domain.FeeSchedule{
		Provider: domain.Provider(r.PathValue("provider")), TaxBps: req.TaxBps,
		Rules: mapSlice(req.Rules, func(f feeRule) domain.FeeRule { return domain.FeeRule(f) }),
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toFeeSchedule(*saved))
}

// DELETE /v1/fees/{provider}
func (h *handlers) deleteFees(w http.ResponseWriter, r *http.Request) {
	if err := h.fees.Delete(r.Context(), merchantFrom(r.Context()).ID, domain.Provider(r.PathValue("provider"))); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type feeReportRow struct {
	Provider      domain.Provider `json:"provider"`
	Method        domain.Method   `json:"method"`
	Payments      int64           `json:"payments"`
	Amount        int64           `json:"amount"`
	EstimatedFees int64           `json:"estimated_fees"`
	Unestimated   int64           `json:"unestimated"`
	SettledFees   int64           `json:"settled_fees"`
	Settled       int64           `json:"settled"`
}

// GET /v1/fees/report?from=&to=&provider=
func (h *handlers) feeReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, err := queryDate(q.Get("from"), "from")
	if err != nil {
		writeError(w, r, err)
		return
	}
	to, err := queryDate(q.Get("to"), "to")
	if err != nil {
		writeError(w, r, err)
		return
	}
	rows, err := h.fees.Report(r.Context(), merchantFrom(r.Context()).ID, from, to, domain.Provider(q.Get("provider")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	out := make([]feeReportRow, 0, len(rows))
	var total feeReportRow
	for _, x := range rows {
		row := feeReportRow{x.Provider, x.Method, x.Payments, x.Amount, x.EstimatedFees, x.Unestimated, x.SettledFees, x.SettledCount}
		out = append(out, row)
		total.Payments += row.Payments
		total.Amount += row.Amount
		total.EstimatedFees += row.EstimatedFees
		total.Unestimated += row.Unestimated
		total.SettledFees += row.SettledFees
		total.Settled += row.Settled
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "rows": out, "total": total})
}
