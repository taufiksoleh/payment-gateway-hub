package usecase

import (
	"context"
	"fmt"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// TestProvider is the built-in test provider (internal/gateway/testgw).
const TestProvider domain.Provider = "test"

// Simulate moves a test-provider payment to status as if the provider had
// reported it: the payment changes, events are written and the merchant's
// webhooks fire exactly as for a real payment. Other payments are refused.
func (s *PaymentService) Simulate(ctx context.Context, merchantID, paymentID string, status domain.Status, failureReason string) (*domain.Payment, error) {
	p, err := s.Get(ctx, merchantID, paymentID)
	if err != nil {
		return nil, err
	}
	if p.Provider != TestProvider {
		return nil, fmt.Errorf("%w: only payments with the test provider can be simulated", domain.ErrUnsupported)
	}
	switch status {
	case domain.StatusPaid, domain.StatusFailed, domain.StatusExpired, domain.StatusCancelled:
	default:
		return nil, domain.Invalid("status", "must be paid, failed, expired or cancelled")
	}
	switch failureReason {
	case "":
	case domain.FailureExpired, domain.FailureCancelled, domain.FailureDeclined,
		domain.FailureInsufficientBalance, domain.FailureFraudSuspected, domain.FailureProviderError:
		if status == domain.StatusPaid {
			return nil, domain.Invalid("failure_reason", "applies only to failed, expired and cancelled")
		}
	default:
		return nil, domain.Invalid("failure_reason", "is not a known failure reason")
	}
	if p.Status != domain.StatusPending {
		return nil, fmt.Errorf("%w: the payment is already %s", domain.ErrInvalidTransition, p.Status)
	}
	u := statusUpdate{Status: status, FailureReason: failureReason}
	if status == domain.StatusPaid {
		now := s.now()
		u.PaidAt = &now
	}
	if err := s.applyStatus(ctx, p, u); err != nil {
		return nil, err
	}
	return p, nil
}
