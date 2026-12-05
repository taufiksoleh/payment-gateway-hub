package domain_test

import (
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

func TestSettlementLine_Match(t *testing.T) {
	p := domain.Payment{ID: "pay_1", Provider: domain.ProviderXendit, ProviderRef: "pr-1", Amount: 150000}
	for _, tc := range []struct {
		name string
		line domain.SettlementLine
		refs bool
		want domain.MatchStatus
	}{
		{"by payment id", domain.SettlementLine{Provider: domain.ProviderXendit, Type: domain.SettlementPayment, Reference: "pay_1", Gross: 150000}, true, domain.MatchMatched},
		{"by provider ref", domain.SettlementLine{Provider: domain.ProviderXendit, Type: domain.SettlementPayment, ProviderRef: "pr-1", Gross: 150000}, true, domain.MatchMatched},
		{"amount differs", domain.SettlementLine{Provider: domain.ProviderXendit, Type: domain.SettlementPayment, Reference: "pay_1", Gross: 140000}, true, domain.MatchAmountMismatch},
		{"refund of any amount", domain.SettlementLine{Provider: domain.ProviderXendit, Type: domain.SettlementRefund, Reference: "pay_1", Gross: -50000}, true, domain.MatchMatched},
		{"other provider", domain.SettlementLine{Provider: domain.ProviderMidtrans, Type: domain.SettlementPayment, Reference: "pay_1", Gross: 150000}, false, ""},
		{"empty refs never match", domain.SettlementLine{Provider: domain.ProviderXendit, Type: domain.SettlementPayment, Gross: 150000}, false, ""},
	} {
		if got := tc.line.References(p); got != tc.refs {
			t.Errorf("%s: References = %v, want %v", tc.name, got, tc.refs)
		}
		if tc.refs {
			l := tc.line
			l.Match(&p)
			if l.Status != tc.want || l.PaymentID != "pay_1" {
				t.Errorf("%s: status %s payment %q, want %s", tc.name, l.Status, l.PaymentID, tc.want)
			}
		}
	}
	var l domain.SettlementLine
	l.Match(nil)
	if l.Status != domain.MatchUnmatched {
		t.Errorf("no payment: %s", l.Status)
	}
}

func TestSettlementLine_KeyIgnoresIDsAndTimeZone(t *testing.T) {
	at := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	a := domain.SettlementLine{ID: "sl_1", BatchID: "b1", Provider: domain.ProviderXendit, Type: domain.SettlementPayment, Reference: "pay_1", Gross: 1000, SettledAt: at}
	b := a
	b.ID, b.BatchID, b.SettledAt = "sl_2", "b2", at.In(time.FixedZone("WIB", 7*3600))
	if a.Key() != b.Key() {
		t.Fatal("the same row from two imports got different keys")
	}
	b.Gross = 1001
	if a.Key() == b.Key() {
		t.Fatal("different rows share a key")
	}
}
