package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/id"
)

// ComplianceService answers personal data requests (UU PDP) and keeps the
// audit log.
type ComplianceService struct {
	payments PaymentRepository
	audit    AuditRepository
	now      func() time.Time
}

type ComplianceServiceDeps struct {
	Payments PaymentRepository
	Audit    AuditRepository
	Now      func() time.Time // optional
}

func NewComplianceService(d ComplianceServiceDeps) *ComplianceService {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &ComplianceService{payments: d.Payments, audit: d.Audit, now: d.Now}
}

func customerQuery(email, phone string) error {
	if strings.TrimSpace(email) == "" && strings.TrimSpace(phone) == "" {
		return domain.Invalid("email", "an email or a phone number is required")
	}
	return nil
}

// CustomerPayments returns everything the merchant holds about a customer,
// for a data access request.
func (s *ComplianceService) CustomerPayments(ctx context.Context, merchantID, email, phone string) ([]domain.Payment, error) {
	if err := customerQuery(email, phone); err != nil {
		return nil, err
	}
	return s.payments.FindByCustomer(ctx, merchantID, email, phone)
}

// EraseCustomer removes a customer's details from the merchant's payments
// and queued webhooks, for an erasure request. Amounts, statuses and order
// ids stay: they are the merchant's financial records.
func (s *ComplianceService) EraseCustomer(ctx context.Context, merchantID, email, phone string) (int, error) {
	payments, err := s.CustomerPayments(ctx, merchantID, email, phone)
	if err != nil {
		return 0, err
	}
	ids := make([]string, len(payments))
	for i, p := range payments {
		ids[i] = p.ID
	}
	return s.payments.EraseCustomer(ctx, merchantID, ids)
}

// EraseExpiredCustomerData erases customer details of finished payments
// older than retention, in batches, and returns how many it erased.
func (s *ComplianceService) EraseExpiredCustomerData(ctx context.Context, retention time.Duration) (int, error) {
	const batch = 1000
	before := s.now().Add(-retention)
	total := 0
	for {
		n, err := s.payments.EraseCustomerDataBefore(ctx, before, batch)
		total += n
		if err != nil || n < batch {
			return total, err
		}
	}
}

// Record appends an audit entry.
func (s *ComplianceService) Record(ctx context.Context, e domain.AuditEntry) error {
	e.ID, e.CreatedAt = id.New("aud"), s.now()
	return s.audit.Append(ctx, e)
}

type AuditPage struct {
	Entries    []domain.AuditEntry
	NextCursor string
}

func (s *ComplianceService) AuditLog(ctx context.Context, merchantID string, limit int, cursor string) (*AuditPage, error) {
	size, err := pageSize(limit)
	if err != nil {
		return nil, err
	}
	entries, err := s.audit.List(ctx, merchantID, size+1, cursor)
	if err != nil {
		return nil, err
	}
	page, next := cutPage(entries, size, func(e domain.AuditEntry) string { return e.ID })
	return &AuditPage{Entries: page, NextCursor: next}, nil
}
