package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// routed builds a fixture with two connected providers, alpha and beta, and
// routing that tries alpha first.
func routed(t *testing.T) (f *fixture, alpha, beta *gatewaytest.Fake) {
	t.Helper()
	alpha, beta = gatewaytest.New("alpha"), gatewaytest.New("beta")
	f = setup(t, alpha, beta)
	if _, err := f.merchants.SaveRouting(context.Background(), f.merchant.ID, domain.Routing{
		Default: []domain.Provider{"alpha", "beta"},
	}); err != nil {
		t.Fatal(err)
	}
	return f, alpha, beta
}

func routedInput(orderID string) usecase.CreatePaymentInput {
	in := createInput(orderID)
	in.Provider = ""
	return in
}

var (
	outage   = &gateway.ProviderError{Provider: "alpha", StatusCode: 503, Message: "service unavailable"}
	rejected = &gateway.ProviderError{Provider: "alpha", StatusCode: 401, Message: "access denied"}
)

func TestCreate_RoutesWhenProviderIsOmitted(t *testing.T) {
	f, alpha, beta := routed(t)
	p, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Provider != "alpha" || len(p.ProviderAttempts) != 0 || len(alpha.Creates) != 1 || len(beta.Creates) != 0 {
		t.Fatalf("provider=%s attempts=%v alpha=%d beta=%d", p.Provider, p.ProviderAttempts, len(alpha.Creates), len(beta.Creates))
	}
}

func TestCreate_FailsOverToTheNextProvider(t *testing.T) {
	for name, failure := range map[string]error{"outage": outage, "rejection": rejected} {
		t.Run(name, func(t *testing.T) {
			f, alpha, beta := routed(t)
			alpha.CreateErr = failure

			p, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1"))
			if err != nil {
				t.Fatal(err)
			}
			if p.Provider != "beta" || len(alpha.Creates) != 1 || len(beta.Creates) != 1 {
				t.Fatalf("provider=%s alpha=%d beta=%d", p.Provider, len(alpha.Creates), len(beta.Creates))
			}
			if len(p.ProviderAttempts) != 1 || p.ProviderAttempts[0].Provider != "alpha" || p.ProviderAttempts[0].Error == "" {
				t.Fatalf("attempts = %+v", p.ProviderAttempts)
			}
			// The same payment id goes to both providers, and the saved
			// payment belongs to the one that accepted it.
			if alpha.Creates[0].PaymentID != p.ID || beta.Creates[0].PaymentID != p.ID {
				t.Fatal("payment id changed between attempts")
			}
			saved, _ := f.payments.Get(context.Background(), f.merchant.ID, p.ID)
			if saved.Provider != "beta" || saved.ProviderRef != "fake-"+p.ID || len(saved.ProviderAttempts) != 1 {
				t.Fatalf("saved = %+v", saved)
			}
		})
	}
}

func TestCreate_LastProviderErrorIsReturned(t *testing.T) {
	f, alpha, beta := routed(t)
	alpha.CreateErr, beta.CreateErr = outage, rejected
	_, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1"))
	if !errors.Is(err, domain.ErrProvider) || len(alpha.Creates) != 1 || len(beta.Creates) != 1 {
		t.Fatalf("err=%v alpha=%d beta=%d", err, len(alpha.Creates), len(beta.Creates))
	}
}

func TestCreate_NoFailover(t *testing.T) {
	t.Run("explicit provider", func(t *testing.T) {
		f, alpha, beta := routed(t)
		alpha.CreateErr = outage
		in := routedInput("order-1")
		in.Provider = "alpha"
		if _, err := f.payments.Create(context.Background(), f.merchant.ID, in); !errors.Is(err, domain.ErrProvider) {
			t.Fatalf("got %v", err)
		}
		if len(beta.Creates) != 0 {
			t.Fatal("explicit provider failed over")
		}
	})
	t.Run("invalid input", func(t *testing.T) {
		f, alpha, beta := routed(t)
		alpha.CreateErr = domain.Invalid("customer.phone", "is required for OVO")
		if _, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1")); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("got %v", err)
		}
		if len(beta.Creates) != 0 {
			t.Fatal("failed over on the merchant's own input error")
		}
	})
}

func TestCreate_UnsupportedChannelTriesTheNextProvider(t *testing.T) {
	f, alpha, beta := routed(t)
	alpha.CreateErr = gateway.UnsupportedChannel("alpha", domain.MethodVirtualAccount, domain.ChannelBCA)
	p, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1"))
	if err != nil || p.Provider != "beta" || len(beta.Creates) != 1 {
		t.Fatalf("p=%+v err=%v", p, err)
	}
}

// After repeated outages a provider channel goes to the back of the list, so
// payments stop waiting on it; once the cooldown passes it is tried first
// again.
func TestCreate_OpenCircuitMovesProviderLast(t *testing.T) {
	f, alpha, _ := routed(t)
	ctx := context.Background()
	alpha.CreateErr = outage
	for i := range failureThreshold {
		if _, err := f.payments.Create(ctx, f.merchant.ID, routedInput("trip-"+string(rune('a'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	tripped := len(alpha.Creates)

	p, err := f.payments.Create(ctx, f.merchant.ID, routedInput("order-1"))
	if err != nil || p.Provider != "beta" || len(p.ProviderAttempts) != 0 || len(alpha.Creates) != tripped {
		t.Fatalf("provider=%s attempts=%v alpha calls %d→%d, err=%v", p.Provider, p.ProviderAttempts, tripped, len(alpha.Creates), err)
	}
	health := f.payments.ProviderHealth()
	if len(health) != 1 || health[0].Key.Provider != "alpha" || health[0].State != "open" {
		t.Fatalf("health = %+v", health)
	}

	alpha.CreateErr = nil
	f.clock.advance(2 * time.Minute) // past the cooldown
	p, err = f.payments.Create(ctx, f.merchant.ID, routedInput("order-2"))
	if err != nil || p.Provider != "alpha" || len(f.payments.ProviderHealth()) != 0 {
		t.Fatalf("after cooldown: provider=%s err=%v health=%+v", p.Provider, err, f.payments.ProviderHealth())
	}
}

// A rejection is about the request (a merchant's wrong key, say), not the
// provider, so it must not take the provider out of routing.
func TestCreate_RejectionsDoNotTripTheCircuit(t *testing.T) {
	f, alpha, _ := routed(t)
	alpha.CreateErr = rejected
	for i := range failureThreshold + 1 {
		_, _ = f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-"+string(rune('a'+i))))
	}
	if h := f.payments.ProviderHealth(); len(h) != 0 {
		t.Fatalf("rejections counted as outages: %+v", h)
	}
}

func TestCreate_RoutingSkipsProvidersWithoutCredentials(t *testing.T) {
	alpha, beta := gatewaytest.New("alpha"), gatewaytest.New("beta")
	f := setup(t, alpha, beta)
	ctx := context.Background()
	if err := f.merchants.DeleteCredential(ctx, f.merchant.ID, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.merchants.SaveRouting(ctx, f.merchant.ID, domain.Routing{Default: []domain.Provider{"alpha", "beta"}}); err != nil {
		t.Fatal(err)
	}
	p, err := f.payments.Create(ctx, f.merchant.ID, routedInput("order-1"))
	if err != nil || p.Provider != "beta" || len(alpha.Creates) != 0 {
		t.Fatalf("p=%+v err=%v", p, err)
	}
}

func TestCreate_WithoutProviderOrRoutingIsInvalid(t *testing.T) {
	f := setup(t)
	_, err := f.payments.Create(context.Background(), f.merchant.ID, routedInput("order-1"))
	var verr *domain.ValidationError
	if !errors.As(err, &verr) || verr.Field != "provider" {
		t.Fatalf("got %v, want invalid provider", err)
	}
}

func TestSaveRouting_RejectsUnknownProviders(t *testing.T) {
	f, _, _ := routed(t)
	_, err := f.merchants.SaveRouting(context.Background(), f.merchant.ID, domain.Routing{Default: []domain.Provider{"paypal"}})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("got %v", err)
	}
	got, _ := f.merchants.Routing(context.Background(), f.merchant.ID)
	if len(got.Default) != 2 {
		t.Fatalf("a rejected save changed the routing: %+v", got)
	}
}
