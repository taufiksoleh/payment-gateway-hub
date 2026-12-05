package storagetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// RunLinkContract checks links round-trip, derive their payment count and
// paid time from payments, page newest first, and deactivate per merchant.
// It also checks payments' link id, status token and the LinkID filter.
// merchantID must exist and have no links; prefix keeps ids unique.
func RunLinkContract(t *testing.T, links usecase.LinkRepository, payments usecase.PaymentRepository, merchantID, prefix string) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	channels := []domain.PaymentChannel{{Method: domain.MethodQRIS, Channel: domain.ChannelQRIS}}

	older := &domain.PaymentLink{ID: prefix + "older", MerchantID: merchantID, Description: "Old", Channels: channels, CreatedAt: now.Add(-time.Hour)}
	link := &domain.PaymentLink{
		ID: prefix + "link", MerchantID: merchantID, Amount: 50000, Description: "Kaos", Channels: channels,
		Provider: domain.ProviderXendit, SingleUse: true, ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now,
	}
	for _, l := range []*domain.PaymentLink{older, link} {
		if err := links.Create(ctx, l); err != nil {
			t.Fatal(err)
		}
	}

	got, err := links.FindByID(ctx, link.ID)
	if err != nil || got.Amount != 50000 || got.Description != "Kaos" || len(got.Channels) != 1 || got.Channels[0] != channels[0] ||
		got.Provider != domain.ProviderXendit || !got.SingleUse || !got.ExpiresAt.Equal(link.ExpiresAt) || got.Payments != 0 || got.PaidAt != nil {
		t.Fatalf("round trip: %+v, %v", got, err)
	}

	pay := func(id string, paid bool) *domain.Payment {
		t.Helper()
		p, _ := domain.NewPayment(domain.NewPaymentParams{
			ID: prefix + id, StatusToken: "st_" + prefix + id, LinkID: link.ID, MerchantID: merchantID, OrderID: prefix + id,
			Provider: domain.ProviderXendit, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 50000,
		}, now)
		if paid {
			_, _ = p.TransitionTo(domain.StatusPaid, now.Add(time.Minute))
		}
		if err := payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pay("pending", false)
	paid := pay("paid", true)

	got, _ = links.FindByID(ctx, link.ID)
	if got.Payments != 2 || got.PaidAt == nil || !got.PaidAt.Equal(*paid.PaidAt) || got.Status(now) != domain.LinkCompleted {
		t.Fatalf("derived fields: payments=%d paidAt=%v status=%s", got.Payments, got.PaidAt, got.Status(now))
	}

	byToken, err := payments.FindByStatusToken(ctx, paid.StatusToken)
	if err != nil || byToken.ID != paid.ID || byToken.LinkID != link.ID {
		t.Fatalf("by status token: %+v, %v", byToken, err)
	}
	if _, err := payments.FindByStatusToken(ctx, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("empty token: %v", err)
	}
	list, _ := payments.List(ctx, merchantID, usecase.PaymentFilter{LinkID: link.ID, Limit: 10})
	if len(list) != 2 {
		t.Fatalf("payments of the link: %d", len(list))
	}

	page, err := links.List(ctx, merchantID, 1, "")
	if err != nil || len(page) != 1 || page[0].ID != link.ID || page[0].Payments != 2 {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	if page, _ = links.List(ctx, merchantID, 10, link.ID); len(page) != 1 || page[0].ID != older.ID {
		t.Fatalf("second page: %+v", page)
	}

	if err := links.Deactivate(ctx, "someone-else", link.ID, now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("another merchant deactivated the link: %v", err)
	}
	if err := links.Deactivate(ctx, merchantID, older.ID, now); err != nil {
		t.Fatal(err)
	}
	_ = links.Deactivate(ctx, merchantID, older.ID, now.Add(time.Hour)) // keeps the first time
	if got, _ = links.FindByID(ctx, older.ID); got.DeactivatedAt == nil || !got.DeactivatedAt.Equal(now) {
		t.Fatalf("deactivated at: %v", got.DeactivatedAt)
	}
}
