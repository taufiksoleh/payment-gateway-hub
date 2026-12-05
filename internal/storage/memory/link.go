package memory

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// LinkRepo derives each link's payment count and paid time from the
// PaymentRepo it is given, as the Postgres version does with a subquery.
type LinkRepo struct {
	payments *PaymentRepo

	mu   sync.RWMutex
	byID map[string]domain.PaymentLink
}

func NewLinkRepo(payments *PaymentRepo) *LinkRepo {
	return &LinkRepo{payments: payments, byID: map[string]domain.PaymentLink{}}
}

func (r *LinkRepo) Create(_ context.Context, l *domain.PaymentLink) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[l.ID]; ok {
		return domain.ErrConflict
	}
	stored := *l
	stored.Channels = slices.Clone(l.Channels)
	r.byID[l.ID] = stored
	return nil
}

func (r *LinkRepo) FindByID(_ context.Context, id string) (*domain.PaymentLink, error) {
	r.mu.RLock()
	l, ok := r.byID[id]
	r.mu.RUnlock()
	if !ok {
		return nil, domain.ErrNotFound
	}
	r.derive(&l)
	return &l, nil
}

func (r *LinkRepo) List(_ context.Context, merchantID string, limit int, cursor string) ([]domain.PaymentLink, error) {
	r.mu.RLock()
	var (
		out []domain.PaymentLink
		at  *domain.PaymentLink
	)
	for _, l := range r.byID {
		if l.MerchantID == merchantID {
			out = append(out, l)
		}
	}
	if c, ok := r.byID[cursor]; ok && c.MerchantID == merchantID {
		at = &c
	} else if cursor != "" {
		r.mu.RUnlock()
		return nil, nil
	}
	r.mu.RUnlock()
	page := pageNewestFirst(out, func(l domain.PaymentLink) (time.Time, string) { return l.CreatedAt, l.ID }, at, limit)
	for i := range page {
		r.derive(&page[i])
	}
	return page, nil
}

func (r *LinkRepo) Deactivate(_ context.Context, merchantID, id string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.byID[id]
	if !ok || l.MerchantID != merchantID {
		return domain.ErrNotFound
	}
	if l.DeactivatedAt == nil {
		l.DeactivatedAt = &at
		r.byID[id] = l
	}
	return nil
}

func (r *LinkRepo) derive(l *domain.PaymentLink) {
	r.payments.mu.RLock()
	defer r.payments.mu.RUnlock()
	l.Payments, l.PaidAt = 0, nil
	for _, p := range r.payments.byID {
		if p.LinkID != l.ID {
			continue
		}
		l.Payments++
		if p.PaidAt != nil && (l.PaidAt == nil || p.PaidAt.Before(*l.PaidAt)) {
			t := *p.PaidAt
			l.PaidAt = &t
		}
	}
}
