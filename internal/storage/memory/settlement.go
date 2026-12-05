package memory

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// SettlementRepo reads payments from the PaymentRepo it is given, as the
// Postgres version joins them.
type SettlementRepo struct {
	payments *PaymentRepo

	mu      sync.RWMutex
	batches map[string]domain.SettlementBatch
	lines   map[string]domain.SettlementLine // by id
	keys    map[[2]string]bool               // (merchant, line key) already imported
}

func NewSettlementRepo(payments *PaymentRepo) *SettlementRepo {
	return &SettlementRepo{
		payments: payments,
		batches:  map[string]domain.SettlementBatch{},
		lines:    map[string]domain.SettlementLine{},
		keys:     map[[2]string]bool{},
	}
}

func (r *SettlementRepo) Import(_ context.Context, b *domain.SettlementBatch, lines []domain.SettlementLine) ([]domain.SettlementLine, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var inserted []domain.SettlementLine
	for _, l := range lines {
		k := [2]string{l.MerchantID, l.Key()}
		if r.keys[k] {
			continue
		}
		r.keys[k] = true
		r.lines[l.ID] = l
		inserted = append(inserted, l)
	}
	b.Count(inserted)
	r.batches[b.ID] = *b
	return inserted, nil
}

func (r *SettlementRepo) ListLines(_ context.Context, merchantID string, f usecase.SettlementLineFilter) ([]domain.SettlementLine, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var cursor *domain.SettlementLine
	if f.Cursor != "" {
		c, ok := r.lines[f.Cursor]
		if !ok || c.MerchantID != merchantID {
			return nil, nil
		}
		cursor = &c
	}
	var out []domain.SettlementLine
	for _, l := range r.lines {
		if l.MerchantID == merchantID && lineMatches(l, f) {
			out = append(out, l)
		}
	}
	return pageNewestFirst(out, func(l domain.SettlementLine) (time.Time, string) { return l.SettledAt, l.ID }, cursor, f.Limit), nil
}

func lineMatches(l domain.SettlementLine, f usecase.SettlementLineFilter) bool {
	switch {
	case f.Provider != "" && l.Provider != f.Provider,
		f.Status != "" && l.Status != f.Status,
		len(f.Types) > 0 && !slices.Contains(f.Types, l.Type),
		f.BatchID != "" && l.BatchID != f.BatchID,
		!f.SettledFrom.IsZero() && l.SettledAt.Before(f.SettledFrom),
		!f.SettledTo.IsZero() && !l.SettledAt.Before(f.SettledTo):
		return false
	}
	return true
}

func (r *SettlementRepo) Aggregate(_ context.Context, merchantID string, f usecase.ReconciliationFilter) (usecase.SettlementAggregate, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var agg usecase.SettlementAggregate
	groups := map[[2]string]*usecase.SettlementGroup{}
	for _, l := range r.lines {
		if l.MerchantID != merchantID || (f.Provider != "" && l.Provider != f.Provider) ||
			l.SettledAt.Before(f.From) || !l.SettledAt.Before(f.To) {
			continue
		}
		k := [2]string{string(l.Type), string(l.Status)}
		g := groups[k]
		if g == nil {
			g = &usecase.SettlementGroup{Type: l.Type, Status: l.Status}
			groups[k] = g
		}
		g.Totals.Count++
		g.Totals.Gross += l.Gross
		g.Totals.Fee += l.Fee
		g.Totals.Tax += l.Tax
		g.Totals.Net += l.Net
	}
	for _, g := range groups {
		agg.Groups = append(agg.Groups, *g)
	}
	slices.SortFunc(agg.Groups, func(a, b usecase.SettlementGroup) int {
		return strings.Compare(string(a.Type)+string(a.Status), string(b.Type)+string(b.Status))
	})

	agg.FeeMismatched = int64(len(r.feeMismatches(merchantID, f)))
	settled := r.settledPaymentIDs()
	for _, p := range r.paymentsOf(merchantID, f.Provider) {
		if p.PaidAt == nil {
			continue
		}
		if !p.PaidAt.Before(f.From) && p.PaidAt.Before(f.To) {
			agg.PaidCount++
			agg.PaidAmount += p.Amount
		}
		if unsettled(p, f, settled) {
			agg.Unsettled++
		}
	}
	return agg, nil
}

func (r *SettlementRepo) ListUnsettled(_ context.Context, merchantID string, f usecase.ReconciliationFilter, limit int) ([]domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	settled := r.settledPaymentIDs()
	var out []domain.Payment
	for _, p := range r.paymentsOf(merchantID, f.Provider) {
		if unsettled(p, f, settled) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b domain.Payment) int {
		if c := a.PaidAt.Compare(*b.PaidAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out[:min(len(out), limit)], nil
}

// settledPaymentIDs returns payments named by a payment line. The caller
// holds r.mu.
func (r *SettlementRepo) settledPaymentIDs() map[string]bool {
	ids := map[string]bool{}
	for _, l := range r.lines {
		if l.Type == domain.SettlementPayment && l.PaymentID != "" {
			ids[l.PaymentID] = true
		}
	}
	return ids
}

func (r *SettlementRepo) paymentsOf(merchantID string, provider domain.Provider) []domain.Payment {
	r.payments.mu.RLock()
	defer r.payments.mu.RUnlock()
	var out []domain.Payment
	for _, p := range r.payments.byID {
		if p.MerchantID == merchantID && (provider == "" || p.Provider == provider) {
			out = append(out, p)
		}
	}
	return out
}

func unsettled(p domain.Payment, f usecase.ReconciliationFilter, settled map[string]bool) bool {
	return p.PaidAt != nil && !p.PaidAt.Before(f.From) && p.PaidAt.Before(f.UnsettledBefore) && !settled[p.ID]
}

// feeMismatches mirrors the Postgres query. The caller holds r.mu.
func (r *SettlementRepo) feeMismatches(merchantID string, f usecase.ReconciliationFilter) []usecase.FeeMismatch {
	payments := map[string]domain.Payment{}
	for _, p := range r.paymentsOf(merchantID, f.Provider) {
		payments[p.ID] = p
	}
	var out []usecase.FeeMismatch
	for _, l := range r.lines {
		p, ok := payments[l.PaymentID]
		if !ok || l.MerchantID != merchantID || l.Type != domain.SettlementPayment || l.Status != domain.MatchMatched ||
			l.SettledAt.Before(f.From) || !l.SettledAt.Before(f.To) || p.EstimatedFee == nil || l.Fee+l.Tax == *p.EstimatedFee {
			continue
		}
		out = append(out, usecase.FeeMismatch{Line: l, Expected: *p.EstimatedFee})
	}
	slices.SortFunc(out, func(a, b usecase.FeeMismatch) int {
		if c := b.Line.SettledAt.Compare(a.Line.SettledAt); c != 0 {
			return c
		}
		return strings.Compare(b.Line.ID, a.Line.ID)
	})
	return out
}

func (r *SettlementRepo) ListFeeMismatches(_ context.Context, merchantID string, f usecase.ReconciliationFilter, limit int) ([]usecase.FeeMismatch, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := r.feeMismatches(merchantID, f)
	return out[:min(len(out), limit)], nil
}

func (r *SettlementRepo) FeeReport(_ context.Context, merchantID string, f usecase.ReconciliationFilter) ([]usecase.FeeReportRow, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	settledFee := map[string]int64{}
	for _, l := range r.lines {
		if l.MerchantID == merchantID && l.Type == domain.SettlementPayment && l.PaymentID != "" {
			settledFee[l.PaymentID] += l.Fee + l.Tax
		}
	}
	rows := map[[2]string]*usecase.FeeReportRow{}
	for _, p := range r.paymentsOf(merchantID, f.Provider) {
		if p.PaidAt == nil || p.PaidAt.Before(f.From) || !p.PaidAt.Before(f.To) {
			continue
		}
		k := [2]string{string(p.Provider), string(p.Method)}
		row := rows[k]
		if row == nil {
			row = &usecase.FeeReportRow{Provider: p.Provider, Method: p.Method}
			rows[k] = row
		}
		row.Payments++
		row.Amount += p.Amount
		if p.EstimatedFee != nil {
			row.EstimatedFees += *p.EstimatedFee
		} else {
			row.Unestimated++
		}
		if fee, ok := settledFee[p.ID]; ok {
			row.SettledFees += fee
			row.SettledCount++
		}
	}
	out := make([]usecase.FeeReportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b usecase.FeeReportRow) int {
		return strings.Compare(string(a.Provider)+"/"+string(a.Method), string(b.Provider)+"/"+string(b.Method))
	})
	return out, nil
}
