package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

func saveFees(t *testing.T, f *fixture, provider domain.Provider, flat int64) {
	t.Helper()
	if _, err := f.fees.Save(context.Background(), f.merchant.ID, domain.FeeSchedule{
		Provider: provider, Rules: []domain.FeeRule{{Method: domain.MethodVirtualAccount, Flat: flat}},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCreate_EstimatesFee(t *testing.T) {
	f, _, _ := routed(t)
	saveFees(t, f, "alpha", 4000)
	p, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1"))
	if err != nil || p.EstimatedFee == nil || *p.EstimatedFee != 4000 {
		t.Fatalf("estimate: %+v, %v", p.EstimatedFee, err)
	}
	saved, _ := f.payments.Get(context.Background(), f.merchant.ID, p.ID)
	if saved.EstimatedFee == nil || *saved.EstimatedFee != 4000 {
		t.Fatal("estimate not saved")
	}
	q, _ := f.payments.Create(context.Background(), f.merchant.ID, func() usecase.CreatePaymentInput {
		in := routedInput("order-2")
		in.Method, in.Channel = domain.MethodQRIS, domain.ChannelQRIS
		return in
	}())
	if q.EstimatedFee != nil {
		t.Fatalf("no rule covers QRIS, got estimate %d", *q.EstimatedFee)
	}
}

func TestCreate_CheapestStrategyPicksLowestFee(t *testing.T) {
	f, alpha, beta := routed(t)
	ctx := context.Background()
	saveFees(t, f, "alpha", 5000)
	saveFees(t, f, "beta", 3000)
	if _, err := f.merchants.SaveRouting(ctx, f.merchant.ID, domain.Routing{
		Default: []domain.Provider{"alpha", "beta"}, Strategy: domain.RoutingCheapest,
	}); err != nil {
		t.Fatal(err)
	}
	p, err := f.payments.Create(ctx, f.merchant.ID, routedInput("order-1"))
	if err != nil || p.Provider != "beta" || len(alpha.Creates) != 0 || len(beta.Creates) != 1 || *p.EstimatedFee != 3000 {
		t.Fatalf("provider=%s err=%v alpha=%d beta=%d", p.Provider, err, len(alpha.Creates), len(beta.Creates))
	}

	// The cheaper provider failing still fails over to the dearer one.
	beta.CreateErr = outage
	p, err = f.payments.Create(ctx, f.merchant.ID, routedInput("order-2"))
	if err != nil || p.Provider != "alpha" || *p.EstimatedFee != 5000 {
		t.Fatalf("failover: provider=%s err=%v", p.Provider, err)
	}
}

func TestSaveRouting_RejectsUnknownStrategy(t *testing.T) {
	f, _, _ := routed(t)
	_, err := f.merchants.SaveRouting(context.Background(), f.merchant.ID, domain.Routing{Default: []domain.Provider{"alpha"}, Strategy: "random"})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("got %v", err)
	}
}

func TestReconciliation_ReportsFeeMismatches(t *testing.T) {
	f := newReconFixture(t)
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for id, fee := range map[string]int64{"pay_right": 700, "pay_wrong": 500} {
		p, _ := domain.NewPayment(domain.NewPaymentParams{
			ID: id, MerchantID: "mch", OrderID: id, Provider: "fake", Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 100000,
		}, nov)
		_, _ = p.TransitionTo(domain.StatusPaid, nov.Add(time.Hour))
		p.EstimatedFee = &fee
		if err := f.payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	_, err := f.svc.Import(ctx, "mch", usecase.ImportInput{Provider: "fake", Lines: []domain.SettlementLine{
		row("pay_right", "", domain.SettlementPayment, 100000, nov.Add(24*time.Hour)), // fee 700 in row()
		row("pay_wrong", "", domain.SettlementPayment, 100000, nov.Add(24*time.Hour)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.svc.Report(ctx, "mch", usecase.ReportInput{From: nov, To: nov.AddDate(0, 1, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if r.FeeMismatchedCount != 1 || len(r.FeeMismatched) != 1 || r.FeeMismatched[0].Line.Reference != "pay_wrong" || r.FeeMismatched[0].Expected != 500 {
		t.Fatalf("fee mismatches: %d %+v", r.FeeMismatchedCount, r.FeeMismatched)
	}

	fees := usecase.NewFeeService(usecase.FeeServiceDeps{Fees: memory.NewFeeRepo(), Settlements: f.settlements})
	rows, err := fees.Report(ctx, "mch", nov, nov.AddDate(0, 1, 0), "")
	if err != nil || len(rows) != 1 || rows[0].Payments != 2 || rows[0].EstimatedFees != 1200 || rows[0].SettledFees != 1400 || rows[0].SettledCount != 2 {
		t.Fatalf("fee report: %+v, %v", rows, err)
	}
}
