package console

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/settlementcsv"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/csvexport"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

const maxUploadBytes = 10 << 20

func asValidation(err error) (*domain.ValidationError, bool) {
	var v *domain.ValidationError
	ok := errors.As(err, &v)
	return v, ok
}

// --- reconciliation ---

type reconciliationData struct {
	From, To  string // YYYY-MM-DD
	Provider  string
	Report    *usecase.ReconciliationReport
	Batch     *domain.SettlementBatch // just imported
	Providers []domain.Provider
}

// reportRange reads from/to (default: the last 30 days); to is inclusive.
func reportRange(q url.Values) (from, to time.Time, err error) {
	if from, err = formDate(q.Get("from"), "from"); err != nil {
		return
	}
	if to, err = formDate(q.Get("to"), "to"); err != nil {
		return
	}
	today := time.Now().In(wib)
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, wib)
	if to.IsZero() {
		to = today
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, -30)
	}
	return from, to, nil
}

func (h *Handler) reconciliation(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderReconciliation(w, r, a, nil)
}

func (h *Handler) renderReconciliation(w http.ResponseWriter, r *http.Request, a *usecase.Actor, batch *domain.SettlementBatch) {
	q := r.URL.Query()
	from, to, err := reportRange(q)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	provider := domain.Provider(q.Get("provider"))
	report, err := h.d.Reconciliation.Report(r.Context(), a.Merchant.ID, usecase.ReportInput{
		From: from, To: to.AddDate(0, 0, 1), Provider: provider, Grace: usecase.DefaultSettlementGrace, Limit: 20,
	})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "reconciliation.html", view{
		Title: "Reconciliation", Actor: a, Active: "reconciliation",
		Data: reconciliationData{From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Provider: string(provider), Report: report, Batch: batch, Providers: h.d.Providers},
	})
}

func (h *Handler) importSettlements(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	file, header, err := r.FormFile("report")
	if err != nil {
		h.fail(w, r, a, domain.Invalid("report", "choose the provider's settlement CSV (at most 10 MB)"))
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil || len(data) > maxUploadBytes {
		h.fail(w, r, a, domain.Invalid("report", "must be at most 10 MB; split the report"))
		return
	}
	provider := domain.Provider(r.FormValue("provider"))
	if provider == "" {
		h.fail(w, r, a, domain.Invalid("provider", "is required"))
		return
	}
	lines, err := settlementcsv.Parse(data, provider, settlementcsv.Columns{}, usecase.MaxSettlementRows)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	batch, err := h.d.Reconciliation.Import(r.Context(), a.Merchant.ID, usecase.ImportInput{Provider: provider, Filename: header.Filename, Lines: lines})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.renderReconciliation(w, r, a, batch)
}

func startCSV(w http.ResponseWriter, filename string, header []string) *csv.Writer {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	return cw
}

func (h *Handler) exportPayments(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	f, err := paymentFilter(r.URL.Query())
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	f.Limit, f.Cursor = usecase.MaxPageSize, ""
	page, err := h.d.Payments.List(r.Context(), a.Merchant.ID, f)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	cw := startCSV(w, "payments.csv", csvexport.PaymentHeader)
	for {
		for _, p := range page.Payments {
			if !a.Can(domain.PermViewCustomers) {
				p.Customer = domain.Customer{Name: mask(p.Customer.Name), Email: mask(p.Customer.Email), Phone: mask(p.Customer.Phone)}
			}
			_ = cw.Write(csvexport.PaymentRow(p))
		}
		if page.NextCursor == "" {
			break
		}
		f.Cursor = page.NextCursor
		if page, err = h.d.Payments.List(r.Context(), a.Merchant.ID, f); err != nil {
			h.d.Logger.ErrorContext(r.Context(), "console payment export cut short", "error", err)
			break
		}
	}
	cw.Flush()
}

func (h *Handler) exportLines(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	q := r.URL.Query()
	from, to, err := reportRange(q)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	f := usecase.SettlementLineFilter{
		Provider: domain.Provider(q.Get("provider")), Status: domain.MatchStatus(q.Get("status")),
		SettledFrom: from, SettledTo: to.AddDate(0, 0, 1), Limit: usecase.MaxPageSize,
	}
	page, err := h.d.Reconciliation.Lines(r.Context(), a.Merchant.ID, f)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	cw := startCSV(w, "settlement-lines.csv", csvexport.LineHeader)
	for {
		for _, l := range page.Lines {
			_ = cw.Write(csvexport.LineRow(l))
		}
		if page.NextCursor == "" {
			break
		}
		f.Cursor = page.NextCursor
		if page, err = h.d.Reconciliation.Lines(r.Context(), a.Merchant.ID, f); err != nil {
			h.d.Logger.ErrorContext(r.Context(), "console settlement export cut short", "error", err)
			break
		}
	}
	cw.Flush()
}

// --- payment links ---

type linksData struct {
	Links []linkRow
	Next  string
	Now   time.Time
}

type linkRow struct {
	domain.PaymentLink
	URL    string
	Status domain.LinkStatus
}

func (h *Handler) links(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	page, err := h.d.Links.List(r.Context(), a.Merchant.ID, pageSize, r.URL.Query().Get("cursor"))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	d := linksData{Now: time.Now()}
	for i := range page.Links {
		l := page.Links[i]
		d.Links = append(d.Links, linkRow{PaymentLink: l, URL: h.d.Links.URL(&l), Status: l.Status(d.Now)})
	}
	if page.NextCursor != "" {
		d.Next = "/console/links?cursor=" + url.QueryEscape(page.NextCursor)
	}
	h.render(w, r, http.StatusOK, "links.html", view{Title: "Payment links", Actor: a, Active: "links", Data: d})
}

// parseChannels reads "method/channel" lines, e.g. "virtual_account/bca".
func parseChannels(text string) ([]domain.PaymentChannel, error) {
	var out []domain.PaymentChannel
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m, c, ok := strings.Cut(line, "/")
		if !ok {
			return nil, domain.Invalid("channels", "each line must be method/channel, e.g. virtual_account/bca")
		}
		out = append(out, domain.PaymentChannel{Method: domain.Method(strings.TrimSpace(m)), Channel: domain.Channel(strings.TrimSpace(c))})
	}
	return out, nil
}

func (h *Handler) createLink(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	amount, err := formInt(r.PostFormValue("amount"), "amount")
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	channels, err := parseChannels(r.PostFormValue("channels"))
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	expires, err := formDate(r.PostFormValue("expires_on"), "expires_on")
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	if !expires.IsZero() {
		expires = expires.AddDate(0, 0, 1) // through the end of that day
	}
	l, err := h.d.Links.Create(r.Context(), a.Merchant.ID, usecase.CreateLinkInput{
		Amount: amount, Description: strings.TrimSpace(r.PostFormValue("description")), Channels: channels,
		Provider: domain.Provider(r.PostFormValue("provider")), SingleUse: r.PostFormValue("single_use") == "on",
		ExpiresAt: expires, SuggestCheapest: r.PostFormValue("suggest_cheapest") == "on",
	})
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, http.StatusOK, "message.html", view{
		Title: "Payment link created", Actor: a, Active: "links",
		Data: "Share this link with your customer: " + h.d.Links.URL(l),
	})
}

func (h *Handler) deactivateLink(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	if _, err := h.d.Links.Deactivate(r.Context(), a.Merchant.ID, r.PathValue("id")); err != nil {
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/links", "link_off")
}

// --- fees ---

// feeJSON is the fee editor's format, the same as the API's.
type feeJSON struct {
	Rules []struct {
		Method    domain.Method  `json:"method"`
		Channel   domain.Channel `json:"channel,omitempty"`
		MinAmount int64          `json:"min_amount,omitempty"`
		MaxAmount int64          `json:"max_amount,omitempty"`
		Bps       int64          `json:"bps"`
		Flat      int64          `json:"flat"`
		MinFee    int64          `json:"min_fee,omitempty"`
		MaxFee    int64          `json:"max_fee,omitempty"`
	} `json:"rules"`
	TaxBps int64 `json:"tax_bps"`
}

type feeEditor struct {
	Provider  domain.Provider
	JSON      string
	UpdatedAt time.Time
}

type feesData struct {
	Schedules []feeEditor
	Report    []usecase.FeeReportRow
	From, To  string
}

func toFeeJSON(s domain.FeeSchedule) string {
	var out feeJSON
	out.TaxBps = s.TaxBps
	for _, r := range s.Rules {
		out.Rules = append(out.Rules, struct {
			Method    domain.Method  `json:"method"`
			Channel   domain.Channel `json:"channel,omitempty"`
			MinAmount int64          `json:"min_amount,omitempty"`
			MaxAmount int64          `json:"max_amount,omitempty"`
			Bps       int64          `json:"bps"`
			Flat      int64          `json:"flat"`
			MinFee    int64          `json:"min_fee,omitempty"`
			MaxFee    int64          `json:"max_fee,omitempty"`
		}(r))
	}
	if out.Rules == nil {
		out.Rules = out.Rules[:0]
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}

func (h *Handler) fees(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	h.renderFees(w, r, a, http.StatusOK, "", nil)
}

func (h *Handler) renderFees(w http.ResponseWriter, r *http.Request, a *usecase.Actor, status int, msg string, edited *feeEditor) {
	from, to, err := reportRange(r.URL.Query())
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	schedules, err := h.d.Fees.List(r.Context(), a.Merchant.ID)
	if err != nil {
		h.fail(w, r, a, err)
		return
	}
	byProvider := map[domain.Provider]domain.FeeSchedule{}
	for _, s := range schedules {
		byProvider[s.Provider] = s
	}
	d := feesData{From: from.Format("2006-01-02"), To: to.Format("2006-01-02")}
	for _, p := range h.d.Providers {
		s := byProvider[p]
		e := feeEditor{Provider: p, JSON: toFeeJSON(s), UpdatedAt: s.UpdatedAt}
		if edited != nil && edited.Provider == p {
			e.JSON = edited.JSON
		}
		d.Schedules = append(d.Schedules, e)
	}
	if d.Report, err = h.d.Fees.Report(r.Context(), a.Merchant.ID, from, to.AddDate(0, 0, 1), ""); err != nil {
		h.fail(w, r, a, err)
		return
	}
	h.render(w, r, status, "fees.html", view{Title: "Fees", Actor: a, Active: "fees", Error: msg, Data: d})
}

func (h *Handler) saveFees(w http.ResponseWriter, r *http.Request, a *usecase.Actor) {
	provider := domain.Provider(r.PostFormValue("provider"))
	text := r.PostFormValue("schedule")
	edited := &feeEditor{Provider: provider, JSON: text}
	var in feeJSON
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		h.renderFees(w, r, a, http.StatusUnprocessableEntity, string(provider)+": not valid JSON: "+err.Error(), edited)
		return
	}
	if len(in.Rules) == 0 {
		if err := h.d.Fees.Delete(r.Context(), a.Merchant.ID, provider); err != nil && !errors.Is(err, domain.ErrNotFound) {
			h.fail(w, r, a, err)
			return
		}
		redirect(w, r, "/console/fees", "fees_saved")
		return
	}
	sch := domain.FeeSchedule{Provider: provider, TaxBps: in.TaxBps}
	for _, rule := range in.Rules {
		sch.Rules = append(sch.Rules, domain.FeeRule(rule))
	}
	if _, err := h.d.Fees.Save(r.Context(), a.Merchant.ID, sch); err != nil {
		if v, ok := asValidation(err); ok {
			h.renderFees(w, r, a, http.StatusUnprocessableEntity, string(provider)+": "+v.Error(), edited)
			return
		}
		h.fail(w, r, a, err)
		return
	}
	redirect(w, r, "/console/fees", "fees_saved")
}
