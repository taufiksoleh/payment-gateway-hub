package storagetest

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// RunSettlementContract checks payment lookup by reference, import with
// de-duplication, line listing and the reconciliation aggregates.
// merchantID must exist and have no payments or settlements; prefix keeps ids
// unique across runs against the same database.
func RunSettlementContract(t *testing.T, payments usecase.PaymentRepository, settlements usecase.SettlementRepository, merchantID, prefix string) {
	ctx := context.Background()
	base := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Microsecond)

	pay := func(id string, provider domain.Provider, paidAt time.Time) *domain.Payment {
		t.Helper()
		p, err := domain.NewPayment(domain.NewPaymentParams{
			ID: prefix + id, MerchantID: merchantID, OrderID: prefix + id,
			Provider: provider, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 1000,
		}, base)
		if err != nil {
			t.Fatal(err)
		}
		p.ProviderRef = "ref-" + prefix + id
		_, _ = p.TransitionTo(domain.StatusPaid, paidAt)
		if err := payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	settledP := pay("settled", domain.ProviderXendit, base)
	unsettledP := pay("unsettled", domain.ProviderXendit, base.Add(time.Hour))
	pay("other_provider", domain.ProviderMidtrans, base)

	t.Run("find by references", func(t *testing.T) {
		got, err := payments.FindByReferences(ctx, merchantID, domain.ProviderXendit,
			[]string{settledP.ID, prefix + "other_provider"}, []string{unsettledP.ProviderRef})
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, p := range got {
			ids = append(ids, p.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, []string{settledP.ID, unsettledP.ID}) {
			t.Fatalf("got %v", ids)
		}
	})

	line := func(id string, typ domain.SettlementType, ref string, gross int64, status domain.MatchStatus, paymentID string, at time.Time) domain.SettlementLine {
		return domain.SettlementLine{
			ID: prefix + id, MerchantID: merchantID, Provider: domain.ProviderXendit, Type: typ,
			Reference: ref, Gross: gross, Fee: 30, Net: gross - 30, SettledAt: at, Status: status, PaymentID: paymentID,
		}
	}
	lines := func(batchID string) []domain.SettlementLine {
		ls := []domain.SettlementLine{
			line("pay", domain.SettlementPayment, settledP.ID, 1000, domain.MatchMatched, settledP.ID, base.Add(48*time.Hour)),
			line("ghost", domain.SettlementPayment, "unknown-order", 500, domain.MatchUnmatched, "", base.Add(49*time.Hour)),
			line("refund", domain.SettlementRefund, settledP.ID, -400, domain.MatchMatched, settledP.ID, base.Add(50*time.Hour)),
			line("fee", domain.SettlementFee, "monthly-fee", -100, domain.MatchUnmatched, "", base.Add(51*time.Hour)),
		}
		for i := range ls {
			ls[i].ID = batchID + "_" + ls[i].ID
			ls[i].BatchID = batchID
		}
		return ls
	}

	batch := &domain.SettlementBatch{ID: prefix + "b1", MerchantID: merchantID, Provider: domain.ProviderXendit, ImportedAt: base, Lines: 4}
	inserted, err := settlements.Import(ctx, batch, lines(batch.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(inserted) != 4 || batch.Imported != 4 || batch.Matched != 2 || batch.Unmatched != 2 || batch.Mismatched != 0 {
		t.Fatalf("first import: %d inserted, batch %+v", len(inserted), batch)
	}
	again := &domain.SettlementBatch{ID: prefix + "b2", MerchantID: merchantID, Provider: domain.ProviderXendit, ImportedAt: base, Lines: 4}
	if inserted, err = settlements.Import(ctx, again, lines(again.ID)); err != nil || len(inserted) != 0 || again.Imported != 0 {
		t.Fatalf("re-import: %d inserted, %v, batch %+v", len(inserted), err, again)
	}

	t.Run("list lines", func(t *testing.T) {
		got, err := settlements.ListLines(ctx, merchantID, usecase.SettlementLineFilter{
			Status: domain.MatchUnmatched, Types: []domain.SettlementType{domain.SettlementPayment, domain.SettlementRefund}, Limit: 10,
		})
		if err != nil || len(got) != 1 || got[0].ID != batch.ID+"_"+prefix+"ghost" {
			t.Fatalf("unmatched payment lines: %+v, %v", got, err)
		}
		page, _ := settlements.ListLines(ctx, merchantID, usecase.SettlementLineFilter{Limit: 2})
		if len(page) != 2 || page[0].ID != batch.ID+"_"+prefix+"fee" {
			t.Fatalf("newest first: %+v", page)
		}
		next, _ := settlements.ListLines(ctx, merchantID, usecase.SettlementLineFilter{Limit: 10, Cursor: page[1].ID})
		if len(next) != 2 || next[0].ID != batch.ID+"_"+prefix+"ghost" {
			t.Fatalf("second page: %+v", next)
		}
		if got[0].PaymentID != "" || page[1].PaymentID != settledP.ID {
			t.Fatalf("payment ids lost: %q %q", got[0].PaymentID, page[1].PaymentID)
		}
	})

	t.Run("aggregate and unsettled", func(t *testing.T) {
		f := usecase.ReconciliationFilter{
			Provider: domain.ProviderXendit, From: base.Add(-time.Hour), To: base.Add(72 * time.Hour), UnsettledBefore: base.Add(72 * time.Hour),
		}
		agg, err := settlements.Aggregate(ctx, merchantID, f)
		if err != nil {
			t.Fatal(err)
		}
		if agg.PaidCount != 2 || agg.PaidAmount != 2000 || agg.Unsettled != 1 {
			t.Fatalf("paid/unsettled: %+v", agg)
		}
		want := []usecase.SettlementGroup{
			{Type: domain.SettlementFee, Status: domain.MatchUnmatched, Totals: usecase.SettlementTotals{Count: 1, Gross: -100, Fee: 30, Net: -130}},
			{Type: domain.SettlementPayment, Status: domain.MatchMatched, Totals: usecase.SettlementTotals{Count: 1, Gross: 1000, Fee: 30, Net: 970}},
			{Type: domain.SettlementPayment, Status: domain.MatchUnmatched, Totals: usecase.SettlementTotals{Count: 1, Gross: 500, Fee: 30, Net: 470}},
			{Type: domain.SettlementRefund, Status: domain.MatchMatched, Totals: usecase.SettlementTotals{Count: 1, Gross: -400, Fee: 30, Net: -430}},
		}
		if !slices.Equal(agg.Groups, want) {
			t.Fatalf("groups = %+v\nwant     %+v", agg.Groups, want)
		}

		got, err := settlements.ListUnsettled(ctx, merchantID, f, 10)
		if err != nil || len(got) != 1 || got[0].ID != unsettledP.ID {
			t.Fatalf("unsettled: %+v, %v", got, err)
		}
		f.UnsettledBefore = base.Add(30 * time.Minute) // still within the grace period
		if got, _ := settlements.ListUnsettled(ctx, merchantID, f, 10); len(got) != 0 {
			t.Fatalf("payment inside the grace period listed: %+v", got)
		}
	})
}
