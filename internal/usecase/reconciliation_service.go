package usecase

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/id"
)

const (
	// MaxSettlementRows bounds one import; bigger reports must be split.
	MaxSettlementRows = 100_000

	// DefaultSettlementGrace is how long after payment a settlement may take
	// before the payment is reported as unsettled.
	DefaultSettlementGrace = 3 * 24 * time.Hour

	maxReportSpan  = 366 * 24 * time.Hour
	matchChunkSize = 500
)

// ReconciliationService imports providers' settlement reports, matches them
// to payments and reports what doesn't add up.
type ReconciliationService struct {
	payments    PaymentRepository
	settlements SettlementRepository
	gateways    GatewayResolver
	now         func() time.Time
}

type ReconciliationServiceDeps struct {
	Payments    PaymentRepository
	Settlements SettlementRepository
	Gateways    GatewayResolver
	Now         func() time.Time // optional
}

func NewReconciliationService(d ReconciliationServiceDeps) *ReconciliationService {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &ReconciliationService{payments: d.Payments, settlements: d.Settlements, gateways: d.Gateways, now: d.Now}
}

// ImportInput is a parsed settlement report.
type ImportInput struct {
	Provider domain.Provider
	Filename string
	Lines    []domain.SettlementLine
}

// Import matches the report's lines to payments and saves them. Rows seen in
// an earlier import, or twice in this one, are skipped, so re-uploading a
// report is harmless.
func (s *ReconciliationService) Import(ctx context.Context, merchantID string, in ImportInput) (*domain.SettlementBatch, error) {
	if _, err := s.gateways.Get(in.Provider); err != nil {
		return nil, domain.Invalid("provider", fmt.Sprintf("unknown provider %q", in.Provider))
	}
	if len(in.Lines) == 0 {
		return nil, domain.Invalid("csv", "has no data rows")
	}

	batch := &domain.SettlementBatch{
		ID: id.New("stb"), MerchantID: merchantID, Provider: in.Provider,
		Filename: in.Filename, ImportedAt: s.now(), Lines: len(in.Lines),
	}
	seen := map[string]bool{}
	lines := make([]domain.SettlementLine, 0, len(in.Lines))
	for _, l := range in.Lines {
		l.Provider = in.Provider
		if seen[l.Key()] {
			continue
		}
		seen[l.Key()] = true
		l.ID, l.MerchantID, l.BatchID = id.New("stl"), merchantID, batch.ID
		lines = append(lines, l)
	}

	for chunk := range slices.Chunk(lines, matchChunkSize) {
		if err := s.match(ctx, merchantID, in.Provider, chunk); err != nil {
			return nil, err
		}
	}
	if _, err := s.settlements.Import(ctx, batch, lines); err != nil {
		return nil, fmt.Errorf("save settlement lines: %w", err)
	}
	return batch, nil
}

// match links each line to the payment it names, loading the chunk's
// payments in one query.
func (s *ReconciliationService) match(ctx context.Context, merchantID string, provider domain.Provider, lines []domain.SettlementLine) error {
	var ids, refs []string
	for _, l := range lines {
		if l.Reference != "" {
			ids = append(ids, l.Reference)
		}
		if l.ProviderRef != "" {
			refs = append(refs, l.ProviderRef)
		}
	}
	payments, err := s.payments.FindByReferences(ctx, merchantID, provider, ids, refs)
	if err != nil {
		return fmt.Errorf("find payments: %w", err)
	}
	for i := range lines {
		var match *domain.Payment
		for j := range payments {
			if lines[i].References(payments[j]) {
				match = &payments[j]
				break
			}
		}
		lines[i].Match(match)
	}
	return nil
}

type SettlementLinePage struct {
	Lines      []domain.SettlementLine
	NextCursor string
}

func (s *ReconciliationService) Lines(ctx context.Context, merchantID string, f SettlementLineFilter) (*SettlementLinePage, error) {
	limit, err := pageSize(f.Limit)
	if err != nil {
		return nil, err
	}
	f.Limit = limit + 1
	lines, err := s.settlements.ListLines(ctx, merchantID, f)
	if err != nil {
		return nil, err
	}
	page, next := cutPage(lines, limit, func(l domain.SettlementLine) string { return l.ID })
	return &SettlementLinePage{Lines: page, NextCursor: next}, nil
}

type ReportInput struct {
	From, To time.Time
	Provider domain.Provider // optional
	Grace    time.Duration   // how long a settlement may take; see DefaultSettlementGrace
	Limit    int             // issues listed per kind; zero: DefaultPageSize
}

// Mismatch is a payment line whose amount differs from its payment's.
type Mismatch struct {
	Line          domain.SettlementLine
	PaymentAmount int64
}

type ReconciliationReport struct {
	From, To        time.Time
	Provider        domain.Provider
	UnsettledBefore time.Time

	PaidCount  int64
	PaidAmount int64
	Settled    SettlementTotals // payment lines matched to payments
	Refunds    SettlementTotals // refund lines matched to payments
	Other      SettlementTotals // fee and adjustment lines

	Unsettled       []domain.Payment
	UnsettledCount  int64
	Unmatched       []domain.SettlementLine // payment and refund lines naming no payment
	UnmatchedCount  int64
	Mismatched      []Mismatch
	MismatchedCount int64
	// FeeMismatched lists payment lines charged differently than the
	// merchant's fee schedule estimated.
	FeeMismatched      []FeeMismatch
	FeeMismatchedCount int64
}

// Report reconciles one period: what was paid, what settled, and the three
// kinds of problem a merchant has to chase.
func (s *ReconciliationService) Report(ctx context.Context, merchantID string, in ReportInput) (*ReconciliationReport, error) {
	switch {
	case in.From.IsZero() || in.To.IsZero():
		return nil, domain.Invalid("from", "from and to are required")
	case !in.To.After(in.From):
		return nil, domain.Invalid("to", "must be after from")
	case in.To.Sub(in.From) > maxReportSpan:
		return nil, domain.Invalid("to", "the period can be at most 366 days")
	case in.Grace < 0:
		return nil, domain.Invalid("grace_days", "must not be negative")
	}
	limit, err := pageSize(in.Limit)
	if err != nil {
		return nil, err
	}

	f := ReconciliationFilter{Provider: in.Provider, From: in.From, To: in.To, UnsettledBefore: in.To}
	if cutoff := s.now().Add(-in.Grace); cutoff.Before(f.UnsettledBefore) {
		f.UnsettledBefore = cutoff
	}
	agg, err := s.settlements.Aggregate(ctx, merchantID, f)
	if err != nil {
		return nil, err
	}

	r := &ReconciliationReport{
		From: in.From, To: in.To, Provider: in.Provider, UnsettledBefore: f.UnsettledBefore,
		PaidCount: agg.PaidCount, PaidAmount: agg.PaidAmount, UnsettledCount: agg.Unsettled,
		FeeMismatchedCount: agg.FeeMismatched,
	}
	for _, g := range agg.Groups {
		switch {
		case g.Type == domain.SettlementFee || g.Type == domain.SettlementAdjustment:
			r.Other.add(g.Totals)
		case g.Status == domain.MatchUnmatched:
			r.UnmatchedCount += g.Totals.Count
		case g.Status == domain.MatchAmountMismatch:
			r.MismatchedCount += g.Totals.Count
		case g.Type == domain.SettlementRefund:
			r.Refunds.add(g.Totals)
		default:
			r.Settled.add(g.Totals)
		}
	}

	if r.Unsettled, err = s.settlements.ListUnsettled(ctx, merchantID, f, limit); err != nil {
		return nil, err
	}
	if r.FeeMismatched, err = s.settlements.ListFeeMismatches(ctx, merchantID, f, limit); err != nil {
		return nil, err
	}
	lineFilter := func(status domain.MatchStatus) SettlementLineFilter {
		return SettlementLineFilter{
			Provider: in.Provider, Status: status, SettledFrom: in.From, SettledTo: in.To, Limit: limit,
			Types: []domain.SettlementType{domain.SettlementPayment, domain.SettlementRefund},
		}
	}
	if r.Unmatched, err = s.settlements.ListLines(ctx, merchantID, lineFilter(domain.MatchUnmatched)); err != nil {
		return nil, err
	}
	mismatched, err := s.settlements.ListLines(ctx, merchantID, lineFilter(domain.MatchAmountMismatch))
	if err != nil {
		return nil, err
	}
	for _, l := range mismatched {
		m := Mismatch{Line: l}
		if p, err := s.payments.FindByID(ctx, l.PaymentID); err == nil {
			m.PaymentAmount = p.Amount
		}
		r.Mismatched = append(r.Mismatched, m)
	}
	return r, nil
}
