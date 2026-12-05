package testgw_test

import (
	"context"
	"errors"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/testgw"
)

func TestGateway(t *testing.T) {
	g := testgw.New()
	ctx := context.Background()
	sandbox := domain.GatewayCredential{Environment: domain.EnvironmentSandbox}

	if err := g.ValidateCredentials(domain.GatewayCredential{Environment: domain.EnvironmentProduction}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("production accepted: %v", err)
	}
	if err := g.ValidateCredentials(sandbox); err != nil {
		t.Fatal(err)
	}

	req := gateway.CreatePaymentRequest{PaymentID: "pay_1", Amount: 50000, Method: domain.MethodVirtualAccount, Channel: "bca"}
	a, err := g.CreatePayment(ctx, sandbox, req)
	if err != nil || a.Status != domain.StatusPending || len(a.Action.VirtualAccountNumber) != 16 || a.ExpiresAt.IsZero() {
		t.Fatalf("create: %+v %v", a, err)
	}
	b, _ := g.CreatePayment(ctx, sandbox, req)
	if a.ProviderRef != b.ProviderRef || a.Action != b.Action {
		t.Fatal("not deterministic per payment id")
	}

	req.Amount = 12999
	if _, err := g.CreatePayment(ctx, sandbox, req); !errors.Is(err, domain.ErrProvider) || !gateway.OutcomeUnknown(err) {
		t.Fatalf("magic outage: %v", err)
	}
	req.Amount = 12998
	if res, _ := g.CreatePayment(ctx, sandbox, req); res.Status != domain.StatusFailed || res.FailureReason != domain.FailureDeclined {
		t.Fatalf("magic decline: %+v", res)
	}

	saved, _ := g.CreatePayment(ctx, sandbox, gateway.CreatePaymentRequest{
		PaymentID: "pay_2", Amount: 10000, Method: domain.MethodEWallet, Channel: "ovo", SaveMethod: true, CustomerRef: "cus_1",
	})
	if saved.MethodToken == "" {
		t.Fatal("no method token")
	}
	if res, err := g.Charge(ctx, sandbox, gateway.ChargeRequest{PaymentID: "pay_3", MethodToken: saved.MethodToken, Amount: 10000}); err != nil || res.Status != domain.StatusPaid {
		t.Fatalf("charge: %+v %v", res, err)
	}
	if res, _ := g.Charge(ctx, sandbox, gateway.ChargeRequest{PaymentID: "pay_4", MethodToken: saved.MethodToken, Amount: 10998}); res.Status != domain.StatusFailed {
		t.Fatalf("declined charge: %+v", res)
	}

	if st, err := g.GetStatus(ctx, sandbox, gateway.PaymentRef{ProviderRef: a.ProviderRef}); err != nil || st.Status != domain.StatusPending {
		t.Fatalf("status: %+v %v", st, err)
	}
	if _, err := g.ParseWebhook(ctx, sandbox, gateway.WebhookRequest{}); !errors.Is(err, domain.ErrInvalidSignature) {
		t.Fatalf("webhook: %v", err)
	}
	if res, err := g.Refund(ctx, sandbox, gateway.RefundRequest{RefundID: "rf_1", Amount: 1000}); err != nil || res.ProviderRef == "" {
		t.Fatalf("refund: %+v %v", res, err)
	}
}
