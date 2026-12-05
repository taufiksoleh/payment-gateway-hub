package domain_test

import (
	"errors"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

func TestFeeSchedule_Fee(t *testing.T) {
	s := domain.FeeSchedule{
		Provider: domain.ProviderXendit,
		TaxBps:   1100,
		Rules: []domain.FeeRule{
			// QRIS free up to Rp500.000 (zero-MDR), 0.7% above.
			{Method: domain.MethodQRIS, MaxAmount: 500_000},
			{Method: domain.MethodQRIS, Bps: 70},
			{Method: domain.MethodVirtualAccount, Channel: domain.ChannelBCA, Flat: 4_000},
			{Method: domain.MethodVirtualAccount, Flat: 4_500},
			{Method: domain.MethodEWallet, Bps: 150, MinFee: 1_000, MaxFee: 20_000},
		},
	}
	for _, tc := range []struct {
		name    string
		method  domain.Method
		channel domain.Channel
		amount  int64
		want    int64
		ok      bool
	}{
		{"qris zero mdr", domain.MethodQRIS, domain.ChannelQRIS, 500_000, 0, true},
		{"qris above threshold, rounded up, plus 11% tax", domain.MethodQRIS, domain.ChannelQRIS, 600_001, 4_201 + 463, true},
		{"channel rule before method rule", domain.MethodVirtualAccount, domain.ChannelBCA, 1_000_000, 4_440, true},
		{"method rule", domain.MethodVirtualAccount, domain.ChannelBNI, 1_000_000, 4_995, true},
		{"minimum fee", domain.MethodEWallet, domain.ChannelOVO, 10_000, 1_110, true},
		{"cap", domain.MethodEWallet, domain.ChannelOVO, 10_000_000, 22_200, true},
		{"no rule", domain.MethodRetailOutlet, domain.ChannelAlfamart, 10_000, 0, false},
	} {
		got, ok := s.Fee(tc.method, tc.channel, tc.amount)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: fee %d ok %v, want %d %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestFeeSchedule_Validate(t *testing.T) {
	ok := domain.FeeSchedule{Rules: []domain.FeeRule{{Method: domain.MethodQRIS, Bps: 70}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]domain.FeeSchedule{
		"bad method":   {Rules: []domain.FeeRule{{Method: "cash"}}},
		"bps too high": {Rules: []domain.FeeRule{{Method: domain.MethodQRIS, Bps: 10_001}}},
		"negative":     {Rules: []domain.FeeRule{{Method: domain.MethodQRIS, Flat: -1}}},
		"min over max": {Rules: []domain.FeeRule{{Method: domain.MethodQRIS, MinFee: 10, MaxFee: 5}}},
		"bad tax":      {TaxBps: -1},
	} {
		if err := s.Validate(); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
