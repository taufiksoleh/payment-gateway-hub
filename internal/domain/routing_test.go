package domain_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

func TestRouting_ProvidersFor(t *testing.T) {
	r := domain.Routing{
		Rules: []domain.RoutingRule{
			{MinAmount: 10_000_000, Providers: []domain.Provider{domain.ProviderDOKU}},
			{Method: domain.MethodQRIS, Providers: []domain.Provider{domain.ProviderXendit, domain.ProviderMidtrans}},
			{Method: domain.MethodEWallet, Channel: domain.ChannelGoPay, MaxAmount: 2_000_000, Providers: []domain.Provider{domain.ProviderMidtrans}},
		},
		Default: []domain.Provider{domain.ProviderMidtrans, domain.ProviderXendit},
	}
	for _, tc := range []struct {
		name    string
		method  domain.Method
		channel domain.Channel
		amount  int64
		want    []domain.Provider
	}{
		{"large amount wins first", domain.MethodQRIS, domain.ChannelQRIS, 15_000_000, []domain.Provider{domain.ProviderDOKU}},
		{"method rule", domain.MethodQRIS, domain.ChannelQRIS, 50_000, []domain.Provider{domain.ProviderXendit, domain.ProviderMidtrans}},
		{"channel and max amount", domain.MethodEWallet, domain.ChannelGoPay, 2_000_000, []domain.Provider{domain.ProviderMidtrans}},
		{"over max falls to default", domain.MethodEWallet, domain.ChannelGoPay, 2_000_001, []domain.Provider{domain.ProviderMidtrans, domain.ProviderXendit}},
		{"other channel falls to default", domain.MethodEWallet, domain.ChannelOVO, 1000, []domain.Provider{domain.ProviderMidtrans, domain.ProviderXendit}},
	} {
		if got := r.ProvidersFor(tc.method, tc.channel, tc.amount); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if got := (domain.Routing{}).ProvidersFor(domain.MethodQRIS, domain.ChannelQRIS, 1); got != nil {
		t.Errorf("empty routing: got %v", got)
	}
}

func TestRouting_Validate(t *testing.T) {
	known := func(p domain.Provider) bool { return p == domain.ProviderMidtrans || p == domain.ProviderXendit }
	ok := []domain.Provider{domain.ProviderMidtrans}
	for _, tc := range []struct {
		name  string
		r     domain.Routing
		field string
	}{
		{"valid", domain.Routing{Rules: []domain.RoutingRule{{Method: domain.MethodQRIS, Providers: ok}}, Default: ok}, ""},
		{"bad method", domain.Routing{Rules: []domain.RoutingRule{{Method: "cash", Providers: ok}}}, "rules[0].method"},
		{"no providers", domain.Routing{Rules: []domain.RoutingRule{{Method: domain.MethodQRIS}}}, "rules[0].providers"},
		{"unknown provider", domain.Routing{Rules: []domain.RoutingRule{{Providers: []domain.Provider{"paypal"}}}}, "rules[0].providers"},
		{"duplicate provider", domain.Routing{Default: []domain.Provider{domain.ProviderXendit, domain.ProviderXendit}}, "default"},
		{"min over max", domain.Routing{Rules: []domain.RoutingRule{{MinAmount: 10, MaxAmount: 5, Providers: ok}}}, "rules[0]"},
		{"negative", domain.Routing{Rules: []domain.RoutingRule{{MinAmount: -1, Providers: ok}}}, "rules[0]"},
		{"too many", domain.Routing{Rules: make([]domain.RoutingRule, domain.MaxRoutingRules+1)}, "rules"},
	} {
		err := tc.r.Validate(known)
		var verr *domain.ValidationError
		switch {
		case tc.field == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.field != "" && (!errors.As(err, &verr) || verr.Field != tc.field):
			t.Errorf("%s: got %v, want error on %s", tc.name, err, tc.field)
		}
	}
}
