package storagetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// RunSavedMethodContract checks saved methods round-trip, list per customer
// newest first, and revoke per merchant, plus payments' saved method id.
// merchantID must exist; prefix keeps ids unique.
func RunSavedMethodContract(t *testing.T, saved usecase.SavedMethodRepository, payments usecase.PaymentRepository, merchantID, prefix string) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	src, _ := domain.NewPayment(domain.NewPaymentParams{
		ID: prefix + "src", MerchantID: merchantID, OrderID: prefix + "src", Provider: domain.ProviderXendit,
		Method: domain.MethodEWallet, Channel: domain.ChannelOVO, Amount: 1000,
	}, now)
	src.SavedMethodID = prefix + "m1"
	if err := payments.Create(ctx, src); err != nil {
		t.Fatal(err)
	}
	if got, _ := payments.FindByID(ctx, src.ID); got.SavedMethodID != prefix+"m1" {
		t.Fatalf("payment saved method id = %q", got.SavedMethodID)
	}

	mk := func(id, customer string, at time.Time) *domain.SavedMethod {
		return &domain.SavedMethod{
			ID: prefix + id, MerchantID: merchantID, CustomerRef: customer, Provider: domain.ProviderXendit,
			Method: domain.MethodEWallet, Channel: domain.ChannelOVO, Token: "tok-" + id, SourcePaymentID: src.ID, CreatedAt: at,
		}
	}
	for _, m := range []*domain.SavedMethod{mk("m1", "alice", now.Add(-time.Hour)), mk("m2", "alice", now), mk("m3", "bob", now)} {
		if err := saved.Create(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := saved.FindByID(ctx, prefix+"m1")
	if err != nil || got.Token != "tok-m1" || got.CustomerRef != "alice" || got.SourcePaymentID != src.ID || got.RevokedAt != nil {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	alice, _ := saved.List(ctx, merchantID, "alice", 10, "")
	if len(alice) != 2 || alice[0].ID != prefix+"m2" {
		t.Fatalf("alice: %+v", alice)
	}
	if page, _ := saved.List(ctx, merchantID, "alice", 10, prefix+"m2"); len(page) != 1 || page[0].ID != prefix+"m1" {
		t.Fatalf("second page: %+v", page)
	}
	if all, _ := saved.List(ctx, merchantID, "", 10, ""); len(all) != 3 {
		t.Fatalf("all customers: %d", len(all))
	}
	if err := saved.Revoke(ctx, "someone-else", prefix+"m1", now); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other merchant revoked: %v", err)
	}
	if err := saved.Revoke(ctx, merchantID, prefix+"m1", now); err != nil {
		t.Fatal(err)
	}
	if got, _ = saved.FindByID(ctx, prefix+"m1"); got.RevokedAt == nil || !got.RevokedAt.Equal(now) {
		t.Fatalf("revoked at: %v", got.RevokedAt)
	}
}
