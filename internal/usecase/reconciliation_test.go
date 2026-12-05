package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type reconFixture struct {
	svc         *usecase.ReconciliationService
	payments    *memory.PaymentRepo
	settlements *memory.SettlementRepo
	now         time.Time
}

func newReconFixture(t *testing.T) *reconFixture {
	t.Helper()
	payments := memory.NewPaymentRepo(nil)
	settlements := memory.NewSettlementRepo(payments)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	return &reconFixture{
		settlements: settlements,
		svc: usecase.NewReconciliationService(usecase.ReconciliationServiceDeps{
			Payments:    payments,
			Settlements: settlements,
			Gateways:    gateway.NewRegistry(gatewaytest.New("fake")),
			Now:         func() time.Time { return now },
		}),
		payments: payments,
		now:      now,
	}
}

func (f *reconFixture) paid(t *testing.T, id string, amount int64, paidAt time.Time) {
	t.Helper()
	p, _ := domain.NewPayment(domain.NewPaymentParams{
		ID: id, MerchantID: "mch", OrderID: id, Provider: "fake",
		Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: amount,
	}, paidAt)
	p.ProviderRef = "trx-" + id
	_, _ = p.TransitionTo(domain.StatusPaid, paidAt)
	if err := f.payments.Create(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func row(ref, providerRef string, typ domain.SettlementType, gross int64, at time.Time) domain.SettlementLine {
	return domain.SettlementLine{Type: typ, Reference: ref, ProviderRef: providerRef, Gross: gross, Fee: 700, Net: gross - 700, SettledAt: at}
}

func TestReconciliation_ImportMatchesAndSkipsRepeats(t *testing.T) {
	f := newReconFixture(t)
	ctx := context.Background()
	day := f.now.Add(-10 * 24 * time.Hour)
	f.paid(t, "pay_1", 100000, day)
	f.paid(t, "pay_2", 50000, day)

	rows := []domain.SettlementLine{
		row("pay_1", "", domain.SettlementPayment, 100000, day.Add(24*time.Hour)),
		row("", "trx-pay_2", domain.SettlementPayment, 45000, day.Add(24*time.Hour)), // by transaction id, wrong amount
		row("not-ours", "", domain.SettlementPayment, 9000, day.Add(24*time.Hour)),
	}
	rows = append(rows, rows[0]) // the same row twice in one report

	b, err := f.svc.Import(ctx, "mch", usecase.ImportInput{Provider: "fake", Filename: "nov.csv", Lines: rows})
	if err != nil {
		t.Fatal(err)
	}
	if b.Lines != 4 || b.Imported != 3 || b.Matched != 1 || b.Mismatched != 1 || b.Unmatched != 1 || b.Filename != "nov.csv" {
		t.Fatalf("batch = %+v", b)
	}
	again, err := f.svc.Import(ctx, "mch", usecase.ImportInput{Provider: "fake", Lines: rows})
	if err != nil || again.Imported != 0 || again.ID == b.ID {
		t.Fatalf("re-import: %+v, %v", again, err)
	}

	page, err := f.svc.Lines(ctx, "mch", usecase.SettlementLineFilter{BatchID: b.ID})
	if err != nil || len(page.Lines) != 3 {
		t.Fatalf("lines: %+v, %v", page, err)
	}
	for _, l := range page.Lines {
		if l.Provider != "fake" || l.MerchantID != "mch" || l.ID == "" {
			t.Fatalf("line not stamped: %+v", l)
		}
	}

	if _, err := f.svc.Import(ctx, "mch", usecase.ImportInput{Provider: "paypal", Lines: rows}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("unknown provider: %v", err)
	}
}

func TestReconciliation_Report(t *testing.T) {
	f := newReconFixture(t)
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	f.paid(t, "pay_ok", 100000, nov.Add(24*time.Hour))
	f.paid(t, "pay_short", 50000, nov.Add(48*time.Hour))
	f.paid(t, "pay_missing", 30000, nov.Add(72*time.Hour))
	f.paid(t, "pay_recent", 20000, f.now.Add(-24*time.Hour)) // inside the grace period: not yet unsettled
	f.paid(t, "pay_december", 10000, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))

	_, err := f.svc.Import(ctx, "mch", usecase.ImportInput{Provider: "fake", Lines: []domain.SettlementLine{
		row("pay_ok", "", domain.SettlementPayment, 100000, nov.Add(3*24*time.Hour)),
		row("pay_short", "", domain.SettlementPayment, 49000, nov.Add(4*24*time.Hour)),
		row("pay_ok", "", domain.SettlementRefund, -25000, nov.Add(5*24*time.Hour)),
		row("mystery", "", domain.SettlementPayment, 7000, nov.Add(6*24*time.Hour)),
		row("monthly", "", domain.SettlementFee, -5000, nov.Add(7*24*time.Hour)),
	}})
	if err != nil {
		t.Fatal(err)
	}

	r, err := f.svc.Report(ctx, "mch", usecase.ReportInput{From: nov, To: nov.AddDate(0, 1, 0), Grace: usecase.DefaultSettlementGrace})
	if err != nil {
		t.Fatal(err)
	}
	if r.PaidCount != 3 || r.PaidAmount != 180000 {
		t.Errorf("paid = %d / %d, want 3 / 180000", r.PaidCount, r.PaidAmount)
	}
	if r.Settled != (usecase.SettlementTotals{Count: 1, Gross: 100000, Fee: 700, Net: 99300}) {
		t.Errorf("settled = %+v", r.Settled)
	}
	if r.Refunds.Count != 1 || r.Refunds.Gross != -25000 || r.Other.Count != 1 || r.Other.Gross != -5000 {
		t.Errorf("refunds = %+v, other = %+v", r.Refunds, r.Other)
	}
	if r.UnsettledCount != 1 || len(r.Unsettled) != 1 || r.Unsettled[0].ID != "pay_missing" {
		t.Errorf("unsettled = %d %+v", r.UnsettledCount, r.Unsettled)
	}
	if r.UnmatchedCount != 1 || r.Unmatched[0].Reference != "mystery" {
		t.Errorf("unmatched = %d %+v (fee lines must not be listed)", r.UnmatchedCount, r.Unmatched)
	}
	if r.MismatchedCount != 1 || r.Mismatched[0].Line.Gross != 49000 || r.Mismatched[0].PaymentAmount != 50000 {
		t.Errorf("mismatched = %d %+v", r.MismatchedCount, r.Mismatched)
	}

	// December: the recent payment is still inside the 3-day grace period.
	dec, _ := f.svc.Report(ctx, "mch", usecase.ReportInput{From: nov.AddDate(0, 1, 0), To: nov.AddDate(0, 2, 0), Grace: usecase.DefaultSettlementGrace})
	if dec.PaidCount != 2 || dec.UnsettledCount != 1 || dec.Unsettled[0].ID != "pay_december" {
		t.Errorf("december: paid %d unsettled %d %+v", dec.PaidCount, dec.UnsettledCount, dec.Unsettled)
	}
	// With no grace period, yesterday's payment is unsettled too.
	dec, _ = f.svc.Report(ctx, "mch", usecase.ReportInput{From: nov.AddDate(0, 1, 0), To: nov.AddDate(0, 2, 0)})
	if dec.UnsettledCount != 2 {
		t.Errorf("zero grace: unsettled %d, want 2", dec.UnsettledCount)
	}
}

func TestReconciliation_ReportValidation(t *testing.T) {
	f := newReconFixture(t)
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for name, in := range map[string]usecase.ReportInput{
		"missing":     {},
		"backwards":   {From: nov, To: nov},
		"too long":    {From: nov, To: nov.AddDate(2, 0, 0)},
		"neg grace":   {From: nov, To: nov.AddDate(0, 1, 0), Grace: -time.Hour},
		"limit range": {From: nov, To: nov.AddDate(0, 1, 0), Limit: 1000},
	} {
		if _, err := f.svc.Report(context.Background(), "mch", in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
