package usecase

import (
	"context"
	"fmt"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/id"
)

// SavedMethodView is a saved method with its status, which depends on the
// payment that saved it.
type SavedMethodView struct {
	Method domain.SavedMethod
	Status domain.SavedMethodStatus
}

type SavedMethodPage struct {
	Methods    []SavedMethodView
	NextCursor string
}

func (s *PaymentService) view(ctx context.Context, m domain.SavedMethod) (SavedMethodView, error) {
	src, err := s.payments.FindByID(ctx, m.SourcePaymentID)
	if err != nil {
		return SavedMethodView{}, fmt.Errorf("load payment %s: %w", m.SourcePaymentID, err)
	}
	return SavedMethodView{Method: m, Status: m.Status(src.Status)}, nil
}

// SavedMethods lists the merchant's saved methods, one customer's when
// customerRef is set.
func (s *PaymentService) SavedMethods(ctx context.Context, merchantID, customerRef string, limit int, cursor string) (*SavedMethodPage, error) {
	size, err := pageSize(limit)
	if err != nil {
		return nil, err
	}
	methods, err := s.saved.List(ctx, merchantID, customerRef, size+1, cursor)
	if err != nil {
		return nil, err
	}
	page, next := cutPage(methods, size, func(m domain.SavedMethod) string { return m.ID })
	out := &SavedMethodPage{NextCursor: next}
	for _, m := range page {
		v, err := s.view(ctx, m)
		if err != nil {
			return nil, err
		}
		out.Methods = append(out.Methods, v)
	}
	return out, nil
}

// SavedMethod hides other merchants' methods behind domain.ErrNotFound.
func (s *PaymentService) SavedMethod(ctx context.Context, merchantID, methodID string) (*SavedMethodView, error) {
	m, err := s.saved.FindByID(ctx, methodID)
	if err != nil {
		return nil, err
	}
	if m.MerchantID != merchantID {
		return nil, domain.ErrNotFound
	}
	v, err := s.view(ctx, *m)
	return &v, err
}

// RevokeSavedMethod stops the hub from charging the method again.
func (s *PaymentService) RevokeSavedMethod(ctx context.Context, merchantID, methodID string) error {
	return s.saved.Revoke(ctx, merchantID, methodID, s.now())
}

type ChargeInput struct {
	OrderID     string
	Amount      int64
	Description string
}

// Charge creates a payment on an active saved method, without the customer.
// A repeated order id returns the existing payment, as Create does.
func (s *PaymentService) Charge(ctx context.Context, merchantID, methodID string, in ChargeInput) (*domain.Payment, error) {
	v, err := s.SavedMethod(ctx, merchantID, methodID)
	if err != nil {
		return nil, err
	}
	switch v.Status {
	case domain.SavedMethodRevoked:
		return nil, fmt.Errorf("%w: the payment method was revoked", domain.ErrInvalidTransition)
	case domain.SavedMethodPending:
		return nil, fmt.Errorf("%w: the customer hasn't authorized the payment method yet (its first payment isn't paid)", domain.ErrInvalidTransition)
	}
	m := v.Method
	if existing, err := s.findOrder(ctx, merchantID, in.OrderID); existing != nil || err != nil {
		return existing, err
	}
	src, err := s.payments.FindByID(ctx, m.SourcePaymentID)
	if err != nil {
		return nil, err
	}

	p, err := domain.NewPayment(domain.NewPaymentParams{
		ID: id.New("pay"), StatusToken: id.Secret("pst"), MerchantID: merchantID, OrderID: in.OrderID,
		Provider: m.Provider, Method: m.Method, Channel: m.Channel, Amount: in.Amount,
		Description: in.Description, Customer: src.Customer,
	}, s.now())
	if err != nil {
		return nil, err
	}
	p.SavedMethodID = m.ID

	gw, cred, err := s.gatewayFor(ctx, merchantID, m.Provider)
	if err != nil {
		return nil, err
	}
	charger, ok := gw.(gateway.Charger)
	if !ok {
		return nil, fmt.Errorf("%w: %s can't charge saved payment methods", domain.ErrUnsupported, m.Provider)
	}

	release, err := s.claimOrder(ctx, merchantID, p.OrderID)
	if err != nil {
		return nil, err
	}
	defer release()
	if existing, err := s.findOrder(ctx, merchantID, p.OrderID); existing != nil || err != nil {
		return existing, err
	}

	res, err := charger.Charge(ctx, *cred, gateway.ChargeRequest{
		PaymentID: p.ID, MethodToken: m.Token, Amount: p.Amount, Currency: p.Currency, Description: p.Description,
	})
	s.recordHealth(ProviderKey{m.Provider, m.Method, m.Channel}, err)
	if err != nil {
		return nil, fmt.Errorf("charge at %s: %w", m.Provider, err)
	}
	if err := s.save(ctx, p, res); err != nil {
		return nil, err
	}
	return p, nil
}
