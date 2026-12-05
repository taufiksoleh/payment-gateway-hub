package storagetest

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// RunRoutingContract checks that routing rules round-trip, that a merchant
// without rules gets an empty Routing, and that saving replaces the rules.
// merchantID must exist and have no rules yet.
func RunRoutingContract(t *testing.T, repo usecase.RoutingRepository, merchantID string) {
	ctx := context.Background()
	got, err := repo.Find(ctx, merchantID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rules) != 0 || len(got.Default) != 0 {
		t.Fatalf("merchant without rules got %+v", got)
	}

	at := time.Now().UTC().Truncate(time.Microsecond)
	want := domain.Routing{
		Rules: []domain.RoutingRule{
			{Method: domain.MethodQRIS, Providers: []domain.Provider{domain.ProviderXendit, domain.ProviderMidtrans}},
			{Method: domain.MethodEWallet, Channel: domain.ChannelGoPay, MinAmount: 1000, MaxAmount: 5000, Providers: []domain.Provider{domain.ProviderMidtrans}},
		},
		Default:   []domain.Provider{domain.ProviderMidtrans},
		UpdatedAt: at,
	}
	if err := repo.Save(ctx, merchantID, want); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Find(ctx, merchantID)
	// Times compare with Equal: the database may return another time zone.
	if err != nil || !got.UpdatedAt.Equal(want.UpdatedAt) || !reflect.DeepEqual(got.Rules, want.Rules) || !reflect.DeepEqual(got.Default, want.Default) {
		t.Fatalf("round trip: got %+v, %v; want %+v", got, err, want)
	}

	replaced := domain.Routing{Default: []domain.Provider{domain.ProviderDOKU}, UpdatedAt: at.Add(time.Minute)}
	if err := repo.Save(ctx, merchantID, replaced); err != nil {
		t.Fatal(err)
	}
	if got, _ = repo.Find(ctx, merchantID); len(got.Rules) != 0 || !reflect.DeepEqual(got.Default, replaced.Default) || !got.UpdatedAt.Equal(replaced.UpdatedAt) {
		t.Fatalf("after replace: %+v", got)
	}
}
