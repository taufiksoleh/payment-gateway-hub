package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

func TestPaymentLink_StatusAndAmount(t *testing.T) {
	now := time.Now()
	paid := now
	qris := []domain.PaymentChannel{{Method: domain.MethodQRIS, Channel: domain.ChannelQRIS}}
	for _, tc := range []struct {
		name string
		link domain.PaymentLink
		want domain.LinkStatus
	}{
		{"active", domain.PaymentLink{}, domain.LinkActive},
		{"expired", domain.PaymentLink{ExpiresAt: now}, domain.LinkExpired},
		{"paid single use", domain.PaymentLink{SingleUse: true, PaidAt: &paid}, domain.LinkCompleted},
		{"paid multi use stays open", domain.PaymentLink{PaidAt: &paid}, domain.LinkActive},
		{"deactivated wins", domain.PaymentLink{SingleUse: true, PaidAt: &paid, DeactivatedAt: &paid}, domain.LinkDeactivated},
	} {
		if got := tc.link.Status(now); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}

	fixed := domain.PaymentLink{Amount: 50000, Channels: qris}
	if a, err := fixed.AmountFor(1); err != nil || a != 50000 {
		t.Errorf("fixed amount: %d %v", a, err)
	}
	open := domain.PaymentLink{Channels: qris}
	if _, err := open.AmountFor(999); !errors.Is(err, domain.ErrInvalidInput) {
		t.Errorf("open amount below minimum accepted: %v", err)
	}
	if a, _ := open.AmountFor(25000); a != 25000 {
		t.Errorf("open amount = %d", a)
	}
	if !fixed.Offers(domain.MethodQRIS, domain.ChannelQRIS) || fixed.Offers(domain.MethodEWallet, domain.ChannelOVO) {
		t.Error("Offers is wrong")
	}
}

func TestPaymentLink_Validate(t *testing.T) {
	now := time.Now()
	ok := domain.PaymentLink{Description: "Kaos", Channels: []domain.PaymentChannel{{Method: domain.MethodQRIS, Channel: domain.ChannelQRIS}}}
	if err := ok.Validate(now); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*domain.PaymentLink){
		"negative amount":   func(l *domain.PaymentLink) { l.Amount = -1 },
		"tiny amount":       func(l *domain.PaymentLink) { l.Amount = 10 },
		"no description":    func(l *domain.PaymentLink) { l.Description = " " },
		"no channels":       func(l *domain.PaymentLink) { l.Channels = nil },
		"bad method":        func(l *domain.PaymentLink) { l.Channels = []domain.PaymentChannel{{Method: "cash", Channel: "x"}} },
		"expired on create": func(l *domain.PaymentLink) { l.ExpiresAt = now.Add(-time.Minute) },
	} {
		l := ok
		mutate(&l)
		if err := l.Validate(now); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
