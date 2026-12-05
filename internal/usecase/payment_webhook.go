package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

// WebhookAck returns the answer provider expects for a handled
// notification, or nil when any 200 will do.
func (s *PaymentService) WebhookAck(provider domain.Provider, req gateway.WebhookRequest) any {
	gw, err := s.gateways.Get(provider)
	if err != nil {
		return nil
	}
	if a, ok := gw.(gateway.Acknowledger); ok {
		return a.Acknowledge(req)
	}
	return nil
}

// HandleWebhook processes a provider notification sent to
// /webhooks/{provider}/{merchantID}. The merchant id selects the credentials
// used to verify the signature.
func (s *PaymentService) HandleWebhook(ctx context.Context, provider domain.Provider, merchantID string, req gateway.WebhookRequest) error {
	gw, cred, err := s.gatewayFor(ctx, merchantID, provider)
	if errors.Is(err, domain.ErrInvalidInput) {
		// No credentials for this merchant: answer like a bad signature so
		// callers cannot probe which merchant ids exist.
		return domain.ErrInvalidSignature
	}
	if err != nil {
		return err
	}

	event, err := gw.ParseWebhook(ctx, *cred, req)
	if errors.Is(err, gateway.ErrEventIgnored) {
		return nil
	}
	if err != nil {
		return err
	}

	p, err := s.payments.FindByID(ctx, event.PaymentID)
	if err != nil {
		return fmt.Errorf("find payment %q: %w", event.PaymentID, err)
	}
	if p.MerchantID != merchantID || p.Provider != provider {
		return fmt.Errorf("%w: payment %s does not belong to this webhook", domain.ErrNotFound, p.ID)
	}
	return s.applyStatus(ctx, p, statusUpdate{
		Status:        event.Status,
		FailureReason: event.FailureReason,
		PaidAt:        event.PaidAt,
		ProviderRef:   event.ProviderRef,
	})
}
