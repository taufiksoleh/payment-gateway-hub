package httpapi

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/settlementcsv"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/dto"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// maxSettlementBytes bounds an uploaded settlement report.
const maxSettlementBytes = 10 << 20

type settlementBatchResponse struct {
	ID         string    `json:"id"`
	Provider   string    `json:"provider"`
	Filename   string    `json:"filename,omitempty"`
	ImportedAt time.Time `json:"imported_at"`
	Lines      int       `json:"lines"`
	Imported   int       `json:"imported"`
	Matched    int       `json:"matched"`
	Unmatched  int       `json:"unmatched"`
	Mismatched int       `json:"mismatched"`
}

type settlementLineResponse struct {
	ID          string    `json:"id"`
	BatchID     string    `json:"batch_id"`
	Provider    string    `json:"provider"`
	Type        string    `json:"type"`
	Reference   string    `json:"reference,omitempty"`
	ProviderRef string    `json:"provider_ref,omitempty"`
	Gross       int64     `json:"gross"`
	Fee         int64     `json:"fee"`
	Tax         int64     `json:"tax"`
	Net         int64     `json:"net"`
	SettledAt   time.Time `json:"settled_at"`
	PaymentID   string    `json:"payment_id,omitempty"`
	Status      string    `json:"status"`
}

func toLineResponse(l domain.SettlementLine) settlementLineResponse {
	return settlementLineResponse{
		ID: l.ID, BatchID: l.BatchID, Provider: string(l.Provider), Type: string(l.Type),
		Reference: l.Reference, ProviderRef: l.ProviderRef, Gross: l.Gross, Fee: l.Fee, Tax: l.Tax, Net: l.Net,
		SettledAt: l.SettledAt, PaymentID: l.PaymentID, Status: string(l.Status),
	}
}

// POST /v1/settlements/imports?provider=&filename=&<field>_column=
// The body is the provider's settlement report as CSV.
func (h *handlers) importSettlements(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	provider := domain.Provider(q.Get("provider"))
	if provider == "" {
		writeError(w, r, domain.Invalid("provider", "is required"))
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxSettlementBytes+1))
	if err != nil {
		writeError(w, r, domain.Invalid("body", "cannot be read"))
		return
	}
	if len(data) > maxSettlementBytes {
		writeError(w, r, domain.Invalid("body", "is larger than 10 MB; split the report"))
		return
	}
	cols := settlementcsv.Columns{
		Reference: q.Get("reference_column"), ProviderRef: q.Get("provider_ref_column"), Type: q.Get("type_column"),
		Gross: q.Get("gross_column"), Fee: q.Get("fee_column"), Tax: q.Get("tax_column"),
		Net: q.Get("net_column"), SettledAt: q.Get("settled_at_column"),
	}
	lines, err := settlementcsv.Parse(data, provider, cols, usecase.MaxSettlementRows)
	if err != nil {
		writeError(w, r, err)
		return
	}
	b, err := h.reconciliation.Import(r.Context(), merchantFrom(r.Context()).ID, usecase.ImportInput{
		Provider: provider, Filename: q.Get("filename"), Lines: lines,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, settlementBatchResponse{
		ID: b.ID, Provider: string(b.Provider), Filename: b.Filename, ImportedAt: b.ImportedAt,
		Lines: b.Lines, Imported: b.Imported, Matched: b.Matched, Unmatched: b.Unmatched, Mismatched: b.Mismatched,
	})
}

type settlementLineListResponse struct {
	Lines      []settlementLineResponse `json:"lines"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}

func lineFilter(q url.Values) (usecase.SettlementLineFilter, error) {
	f := usecase.SettlementLineFilter{
		Provider: domain.Provider(q.Get("provider")), Status: domain.MatchStatus(q.Get("status")),
		BatchID: q.Get("batch_id"), Cursor: q.Get("cursor"),
	}
	if t := q.Get("type"); t != "" {
		f.Types = []domain.SettlementType{domain.SettlementType(t)}
	}
	var err error
	if f.SettledFrom, err = queryDate(q.Get("settled_from"), "settled_from"); err != nil {
		return f, err
	}
	if f.SettledTo, err = queryDate(q.Get("settled_to"), "settled_to"); err != nil {
		return f, err
	}
	f.Limit, err = queryInt(q, "limit")
	return f, err
}

// GET /v1/settlements/lines
func (h *handlers) listSettlementLines(w http.ResponseWriter, r *http.Request) {
	f, err := lineFilter(r.URL.Query())
	if err != nil {
		writeError(w, r, err)
		return
	}
	page, err := h.reconciliation.Lines(r.Context(), merchantFrom(r.Context()).ID, f)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, settlementLineListResponse{Lines: mapSlice(page.Lines, toLineResponse), NextCursor: page.NextCursor})
}

// GET /v1/settlements/lines/export
func (h *handlers) exportSettlementLines(w http.ResponseWriter, r *http.Request) {
	f, err := lineFilter(r.URL.Query())
	if err != nil {
		writeError(w, r, err)
		return
	}
	merchantID := merchantFrom(r.Context()).ID
	f.Limit = usecase.MaxPageSize
	// The first page is read before any output, so an error can still be
	// sent as JSON.
	page, err := h.reconciliation.Lines(r.Context(), merchantID, f)
	if err != nil {
		writeError(w, r, err)
		return
	}
	cw := startCSV(w, "settlement-lines.csv", []string{
		"id", "batch_id", "provider", "type", "reference", "provider_ref", "gross", "fee", "tax", "net", "settled_at", "payment_id", "status",
	})
	for {
		for _, l := range page.Lines {
			_ = cw.Write([]string{
				l.ID, l.BatchID, string(l.Provider), string(l.Type), cell(l.Reference), cell(l.ProviderRef),
				amount(l.Gross), amount(l.Fee), amount(l.Tax), amount(l.Net), csvTime(l.SettledAt),
				l.PaymentID, string(l.Status),
			})
		}
		if page.NextCursor == "" {
			break
		}
		f.Cursor = page.NextCursor
		if page, err = h.reconciliation.Lines(r.Context(), merchantID, f); err != nil {
			recordError(r.Context(), err, nil) // the CSV is cut short; the request log says why
			break
		}
	}
	cw.Flush()
}

// GET /v1/payments/export takes the filters of GET /v1/payments.
func (h *handlers) exportPayments(w http.ResponseWriter, r *http.Request) {
	f, err := paymentFilter(r.URL.Query())
	if err != nil {
		writeError(w, r, err)
		return
	}
	merchantID := merchantFrom(r.Context()).ID
	f.Limit = usecase.MaxPageSize
	page, err := h.payments.List(r.Context(), merchantID, f)
	if err != nil {
		writeError(w, r, err)
		return
	}
	cw := startCSV(w, "payments.csv", []string{
		"id", "order_id", "provider", "provider_ref", "method", "channel", "status", "failure_reason",
		"amount", "refunded_amount", "currency", "created_at", "paid_at",
	})
	for {
		for _, p := range page.Payments {
			paidAt := ""
			if p.PaidAt != nil {
				paidAt = csvTime(*p.PaidAt)
			}
			_ = cw.Write([]string{
				p.ID, cell(p.OrderID), string(p.Provider), cell(p.ProviderRef), string(p.Method), string(p.Channel),
				string(p.Status), p.FailureReason, amount(p.Amount), amount(p.RefundedAmount), p.Currency,
				csvTime(p.CreatedAt), paidAt,
			})
		}
		if page.NextCursor == "" {
			break
		}
		f.Cursor = page.NextCursor
		if page, err = h.payments.List(r.Context(), merchantID, f); err != nil {
			recordError(r.Context(), err, nil)
			break
		}
	}
	cw.Flush()
}

func startCSV(w http.ResponseWriter, filename string, header []string) *csv.Writer {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	return cw
}

// cell guards text that spreadsheets would run as a formula (CSV injection),
// since order ids and references come from merchants and providers.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func amount(v int64) string { return strconv.FormatInt(v, 10) }

// csvTime writes times in UTC, so exports don't depend on the server's zone.
func csvTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

type totalsResponse struct {
	Count int64 `json:"count"`
	Gross int64 `json:"gross"`
	Fee   int64 `json:"fee"`
	Tax   int64 `json:"tax"`
	Net   int64 `json:"net"`
}

type mismatchResponse struct {
	settlementLineResponse
	PaymentAmount int64 `json:"payment_amount"`
}

type reconciliationResponse struct {
	From            time.Time      `json:"from"`
	To              time.Time      `json:"to"`
	Provider        string         `json:"provider,omitempty"`
	UnsettledBefore time.Time      `json:"unsettled_before"`
	Paid            paidResponse   `json:"paid"`
	Settled         totalsResponse `json:"settled"`
	Refunds         totalsResponse `json:"refunds"`
	Other           totalsResponse `json:"other"`
	Unsettled       struct {
		Count    int64         `json:"count"`
		Payments []dto.Payment `json:"payments"`
	} `json:"unsettled"`
	Unmatched struct {
		Count int64                    `json:"count"`
		Lines []settlementLineResponse `json:"lines"`
	} `json:"unmatched"`
	Mismatched struct {
		Count int64              `json:"count"`
		Lines []mismatchResponse `json:"lines"`
	} `json:"mismatched"`
	FeeMismatched struct {
		Count int64                 `json:"count"`
		Lines []feeMismatchResponse `json:"lines"`
	} `json:"fee_mismatched"`
}

type feeMismatchResponse struct {
	settlementLineResponse
	ExpectedFee int64 `json:"expected_fee"`
}

type paidResponse struct {
	Count  int64 `json:"count"`
	Amount int64 `json:"amount"`
}

// GET /v1/reconciliation?from=&to=&provider=&grace_days=&limit=
func (h *handlers) reconciliationReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	in := usecase.ReportInput{Provider: domain.Provider(q.Get("provider"))}
	var err error
	if in.From, err = queryDate(q.Get("from"), "from"); err != nil {
		writeError(w, r, err)
		return
	}
	if in.To, err = queryDate(q.Get("to"), "to"); err != nil {
		writeError(w, r, err)
		return
	}
	in.Grace = usecase.DefaultSettlementGrace
	if q.Has("grace_days") {
		days, err := queryInt(q, "grace_days")
		if err != nil {
			writeError(w, r, err)
			return
		}
		in.Grace = time.Duration(days) * 24 * time.Hour
	}
	if in.Limit, err = queryInt(q, "limit"); err != nil {
		writeError(w, r, err)
		return
	}

	rep, err := h.reconciliation.Report(r.Context(), merchantFrom(r.Context()).ID, in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	out := reconciliationResponse{
		From: rep.From, To: rep.To, Provider: string(rep.Provider), UnsettledBefore: rep.UnsettledBefore,
		Paid:    paidResponse{Count: rep.PaidCount, Amount: rep.PaidAmount},
		Settled: totalsResponse(rep.Settled), Refunds: totalsResponse(rep.Refunds), Other: totalsResponse(rep.Other),
	}
	out.Unsettled.Count, out.Unsettled.Payments = rep.UnsettledCount, mapSlice(rep.Unsettled, h.paymentJSON)
	out.Unmatched.Count, out.Unmatched.Lines = rep.UnmatchedCount, mapSlice(rep.Unmatched, toLineResponse)
	out.Mismatched.Count = rep.MismatchedCount
	out.Mismatched.Lines = mapSlice(rep.Mismatched, func(m usecase.Mismatch) mismatchResponse {
		return mismatchResponse{settlementLineResponse: toLineResponse(m.Line), PaymentAmount: m.PaymentAmount}
	})
	out.FeeMismatched.Count = rep.FeeMismatchedCount
	out.FeeMismatched.Lines = mapSlice(rep.FeeMismatched, func(m usecase.FeeMismatch) feeMismatchResponse {
		return feeMismatchResponse{settlementLineResponse: toLineResponse(m.Line), ExpectedFee: m.Expected}
	})
	writeJSON(w, http.StatusOK, out)
}

// wib is how date-only parameters are read: Indonesian merchants' days.
var wib = time.FixedZone("WIB", 7*60*60)

// queryDate parses an optional date (2026-11-01, midnight WIB) or RFC 3339
// time.
func queryDate(value, field string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, value, wib); err == nil {
		return t, nil
	}
	t, err := queryTime(value, field)
	if err != nil {
		return time.Time{}, domain.Invalid(field, fmt.Sprintf("must be a date (2026-11-01) or an RFC 3339 time, got %q", value))
	}
	return t, nil
}
