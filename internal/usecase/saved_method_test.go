package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

func walletInput(orderID string) usecase.CreatePaymentInput {
	return usecase.CreatePaymentInput{
		OrderID: orderID, Provider: fakeProvider, Method: domain.MethodEWallet, Channel: domain.ChannelOVO,
		Amount: 99000, SaveMethod: true, CustomerRef: "cust-42", Customer: domain.Customer{Name: "Sari", Phone: "0812"},
	}
}

func TestSavedMethod_SaveAuthorizeChargeRevoke(t *testing.T) {
	f := setup(t)
	ctx := context.Background()

	first, err := f.payments.Create(ctx, f.merchant.ID, walletInput("sub-0"))
	if err != nil || first.SavedMethodID == "" {
		t.Fatalf("create with save: %+v, %v", first, err)
	}
	if req := f.fake.Creates[0]; !req.SaveMethod || req.CustomerRef != "cust-42" {
		t.Fatalf("provider not asked to save: %+v", req)
	}
	page, err := f.payments.SavedMethods(ctx, f.merchant.ID, "cust-42", 0, "")
	if err != nil || len(page.Methods) != 1 || page.Methods[0].Status != domain.SavedMethodPending {
		t.Fatalf("pending method: %+v, %v", page, err)
	}
	methodID := page.Methods[0].Method.ID

	// Not authorized until the first payment is paid.
	if _, err := f.payments.Charge(ctx, f.merchant.ID, methodID, usecase.ChargeInput{OrderID: "sub-1", Amount: 99000}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("charge before authorization: %v", err)
	}
	paidWebhook(t, f, first.ID)

	p, err := f.payments.Charge(ctx, f.merchant.ID, methodID, usecase.ChargeInput{OrderID: "sub-1", Amount: 99000, Description: "December"})
	if err != nil || p.Status != domain.StatusPaid || p.SavedMethodID != methodID || p.Customer.Name != "Sari" {
		t.Fatalf("charge: %+v, %v", p, err)
	}
	if c := f.fake.Charges[0]; c.MethodToken != "fake-pm-"+first.ID || c.Amount != 99000 || c.PaymentID != p.ID {
		t.Fatalf("provider charge: %+v", c)
	}
	again, err := f.payments.Charge(ctx, f.merchant.ID, methodID, usecase.ChargeInput{OrderID: "sub-1", Amount: 99000})
	if err != nil || again.ID != p.ID || len(f.fake.Charges) != 1 {
		t.Fatalf("repeated order id charged again: %v, charges %d", err, len(f.fake.Charges))
	}

	if err := f.payments.RevokeSavedMethod(ctx, f.merchant.ID, methodID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.payments.Charge(ctx, f.merchant.ID, methodID, usecase.ChargeInput{OrderID: "sub-2", Amount: 99000}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("charge after revoke: %v", err)
	}
	if _, err := f.payments.SavedMethod(ctx, "someone-else", methodID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("other merchant: %v", err)
	}
}

func TestSavedMethod_Validation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	in := walletInput("o-1")
	in.Method, in.Channel = domain.MethodVirtualAccount, domain.ChannelBCA
	if _, err := f.payments.Create(ctx, f.merchant.ID, in); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("saving a VA: %v", err)
	}
	in = walletInput("o-2")
	in.CustomerRef = ""
	if _, err := f.payments.Create(ctx, f.merchant.ID, in); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("no customer_ref: %v", err)
	}

	g := setup(t, gatewaytest.NoRefund{Gateway: gatewaytest.New(fakeProvider)})
	if _, err := g.payments.Create(ctx, g.merchant.ID, walletInput("o-3")); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("provider without Charger: %v", err)
	}
}
