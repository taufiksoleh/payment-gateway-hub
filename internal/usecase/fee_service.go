package usecase

import (
	"context"
	"fmt"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// FeeService keeps merchants' fee schedules and reports what payments cost.
type FeeService struct {
	fees        FeeRepository
	settlements SettlementRepository
	gateways    GatewayResolver
	now         func() time.Time
}

type FeeServiceDeps struct {
	Fees        FeeRepository
	Settlements SettlementRepository
	Gateways    GatewayResolver
	Now         func() time.Time // optional
}

func NewFeeService(d FeeServiceDeps) *FeeService {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &FeeService{fees: d.Fees, settlements: d.Settlements, gateways: d.Gateways, now: d.Now}
}

func (s *FeeService) List(ctx context.Context, merchantID string) ([]domain.FeeSchedule, error) {
	return s.fees.List(ctx, merchantID)
}

// Save replaces the merchant's schedule for one provider.
func (s *FeeService) Save(ctx context.Context, merchantID string, sch domain.FeeSchedule) (*domain.FeeSchedule, error) {
	if _, err := s.gateways.Get(sch.Provider); err != nil {
		return nil, domain.Invalid("provider", fmt.Sprintf("unknown provider %q", sch.Provider))
	}
	if err := sch.Validate(); err != nil {
		return nil, err
	}
	sch.UpdatedAt = s.now()
	if err := s.fees.Save(ctx, merchantID, sch); err != nil {
		return nil, err
	}
	return &sch, nil
}

func (s *FeeService) Delete(ctx context.Context, merchantID string, p domain.Provider) error {
	return s.fees.Delete(ctx, merchantID, p)
}

// Report totals the fees of payments paid in [from, to): what the merchant's
// schedules estimated and what settlement reports charged.
func (s *FeeService) Report(ctx context.Context, merchantID string, from, to time.Time, provider domain.Provider) ([]FeeReportRow, error) {
	switch {
	case from.IsZero() || to.IsZero():
		return nil, domain.Invalid("from", "from and to are required")
	case !to.After(from):
		return nil, domain.Invalid("to", "must be after from")
	case to.Sub(from) > maxReportSpan:
		return nil, domain.Invalid("to", "the period can be at most 366 days")
	}
	return s.settlements.FeeReport(ctx, merchantID, ReconciliationFilter{Provider: provider, From: from, To: to})
}
