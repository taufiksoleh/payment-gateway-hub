package storagetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// RunFeeContract checks fee schedules round-trip and the fee queries of the
// settlement repository: fee mismatches and the fee report. merchantID must
// exist with no payments, settlements or schedules; prefix keeps ids unique.
func RunFeeContract(t *testing.T, fees usecase.FeeRepository, payments usecase.PaymentRepository, settlements usecase.SettlementRepository, merchantID, prefix string) {
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond)

	sch := domain.FeeSchedule{
		Provider: domain.ProviderXendit, TaxBps: 1100, UpdatedAt: at,
		Rules: []domain.FeeRule{{Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, MinAmount: 1, MaxAmount: 9, Bps: 70, Flat: 1, MinFee: 2, MaxFee: 99}},
	}
	if err := fees.Save(ctx, merchantID, sch); err != nil {
		t.Fatal(err)
	}
	sch.Rules[0].Bps = 80 // a later save replaces the schedule
	if err := fees.Save(ctx, merchantID, sch); err != nil {
		t.Fatal(err)
	}
	got, err := fees.List(ctx, merchantID)
	if err != nil || len(got) != 1 || got[0].Rules[0] != sch.Rules[0] || got[0].TaxBps != 1100 || !got[0].UpdatedAt.Equal(at) {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	if err := fees.Delete(ctx, merchantID, domain.ProviderMidtrans); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleting a missing schedule: %v", err)
	}
	if err := fees.Delete(ctx, merchantID, domain.ProviderXendit); err != nil {
		t.Fatal(err)
	}

	base := at.Add(-10 * 24 * time.Hour)
	pay := func(id string, estimate *int64) {
		t.Helper()
		p, _ := domain.NewPayment(domain.NewPaymentParams{
			ID: prefix + id, MerchantID: merchantID, OrderID: prefix + id,
			Provider: domain.ProviderXendit, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 100000,
		}, base)
		p.EstimatedFee = estimate
		_, _ = p.TransitionTo(domain.StatusPaid, base)
		if err := payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	right, wrong := int64(770), int64(500)
	pay("right", &right)
	pay("wrong", &wrong)
	pay("none", nil)

	lines := []domain.SettlementLine{}
	for _, id := range []string{"right", "wrong", "none"} {
		lines = append(lines, domain.SettlementLine{
			ID: prefix + "l_" + id, MerchantID: merchantID, BatchID: prefix + "fb", Provider: domain.ProviderXendit,
			Type: domain.SettlementPayment, Reference: prefix + id, Gross: 100000, Fee: 700, Tax: 70, Net: 99230,
			SettledAt: base.Add(24 * time.Hour), PaymentID: prefix + id, Status: domain.MatchMatched,
		})
	}
	if _, err := settlements.Import(ctx, &domain.SettlementBatch{ID: prefix + "fb", MerchantID: merchantID, Provider: domain.ProviderXendit, ImportedAt: at, Lines: 3}, lines); err != nil {
		t.Fatal(err)
	}

	f := usecase.ReconciliationFilter{From: base.Add(-time.Hour), To: base.Add(48 * time.Hour), UnsettledBefore: base.Add(48 * time.Hour)}
	mism, err := settlements.ListFeeMismatches(ctx, merchantID, f, 10)
	if err != nil || len(mism) != 1 || mism[0].Line.Reference != prefix+"wrong" || mism[0].Expected != 500 {
		t.Fatalf("fee mismatches: %+v, %v", mism, err)
	}
	agg, err := settlements.Aggregate(ctx, merchantID, f)
	if err != nil || agg.FeeMismatched != 1 {
		t.Fatalf("aggregate fee mismatches: %d, %v", agg.FeeMismatched, err)
	}
	rows, err := settlements.FeeReport(ctx, merchantID, f)
	want := usecase.FeeReportRow{
		Provider: domain.ProviderXendit, Method: domain.MethodQRIS, Payments: 3, Amount: 300000,
		EstimatedFees: 1270, Unestimated: 1, SettledFees: 2310, SettledCount: 3,
	}
	if err != nil || len(rows) != 1 || rows[0] != want {
		t.Fatalf("fee report: %+v, %v; want %+v", rows, err, want)
	}
}
