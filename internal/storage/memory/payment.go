// Package memory implements the repositories in process memory, for tests
// and local development. Lookups scan linearly and nothing survives a
// restart; use the postgres package in production.
package memory

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// PaymentRepo writes a payment's events to the outbox under the same lock as
// the payment, matching the Postgres transaction.
type PaymentRepo struct {
	outbox *Outbox // nil drops events

	mu   sync.RWMutex
	byID map[string]domain.Payment
}

func NewPaymentRepo(ob *Outbox) *PaymentRepo {
	return &PaymentRepo{outbox: ob, byID: map[string]domain.Payment{}}
}

func (r *PaymentRepo) Create(ctx context.Context, p *domain.Payment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.byID {
		if existing.MerchantID == p.MerchantID && existing.OrderID == p.OrderID {
			return domain.ErrConflict
		}
	}
	return r.store(ctx, p)
}

func (r *PaymentRepo) Update(ctx context.Context, p *domain.Payment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok := r.byID[p.ID]
	if !ok {
		return domain.ErrNotFound
	}
	if current.Version != p.Version {
		return domain.ErrConcurrentModification
	}
	p.Version++
	if err := r.store(ctx, p); err != nil {
		p.Version--
		return err
	}
	return nil
}

// store saves p and its events. The caller holds r.mu.
func (r *PaymentRepo) store(ctx context.Context, p *domain.Payment) error {
	if r.outbox != nil && len(p.Events()) > 0 {
		msgs, err := outbox.FromEvents(r.outbox.encode, p.Events())
		if err != nil {
			return err
		}
		if err := r.outbox.Enqueue(ctx, msgs...); err != nil {
			return err
		}
	}
	p.ClearEvents()
	r.byID[p.ID] = *p
	return nil
}

func (r *PaymentRepo) FindByID(_ context.Context, id string) (*domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byID[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &p, nil
}

func (r *PaymentRepo) FindByOrderID(_ context.Context, merchantID, orderID string) (*domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.byID {
		if p.MerchantID == merchantID && p.OrderID == orderID {
			return &p, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *PaymentRepo) List(_ context.Context, merchantID string, f usecase.PaymentFilter) ([]domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var cursor *domain.Payment
	if f.Cursor != "" {
		c, ok := r.byID[f.Cursor]
		if !ok || c.MerchantID != merchantID {
			return nil, nil
		}
		cursor = &c
	}

	var matches []domain.Payment
	for _, p := range r.byID {
		if p.MerchantID == merchantID && matchesFilter(p, f) {
			matches = append(matches, p)
		}
	}
	return pageNewestFirst(matches, paymentKey, cursor, f.Limit), nil
}

func (r *PaymentRepo) FindByStatusToken(_ context.Context, token string) (*domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.byID {
		if token != "" && p.StatusToken == token {
			return &p, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *PaymentRepo) Stats(_ context.Context, merchantID string, from, to time.Time) ([]usecase.PaymentStats, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	groups := map[[2]string]*usecase.PaymentStats{}
	for _, p := range r.byID {
		if p.MerchantID != merchantID || p.CreatedAt.Before(from) || !p.CreatedAt.Before(to) {
			continue
		}
		k := [2]string{string(p.Provider), string(p.Status)}
		g := groups[k]
		if g == nil {
			g = &usecase.PaymentStats{Provider: p.Provider, Status: p.Status}
			groups[k] = g
		}
		g.Count++
		g.Amount += p.Amount
	}
	out := make([]usecase.PaymentStats, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b usecase.PaymentStats) int {
		return strings.Compare(string(a.Provider)+"/"+string(a.Status), string(b.Provider)+"/"+string(b.Status))
	})
	return out, nil
}

func (r *PaymentRepo) FindByCustomer(_ context.Context, merchantID, email, phone string) ([]domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.Payment
	for _, p := range r.byID {
		if p.MerchantID == merchantID && p.Customer.Matches(email, phone) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b domain.Payment) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

func (r *PaymentRepo) EraseCustomer(_ context.Context, merchantID string, ids []string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.erase(func(p domain.Payment) bool { return p.MerchantID == merchantID && slices.Contains(ids, p.ID) }), nil
}

func (r *PaymentRepo) EraseCustomerDataBefore(_ context.Context, before time.Time, limit int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	return r.erase(func(p domain.Payment) bool {
		if n < limit && p.CreatedAt.Before(before) && p.Status != domain.StatusPending && p.Customer != (domain.Customer{}) {
			n++
			return true
		}
		return false
	}), nil
}

// erase clears customer details of matching payments and their queued
// webhooks. The caller holds r.mu.
func (r *PaymentRepo) erase(match func(domain.Payment) bool) int {
	var ids []string
	for id, p := range r.byID {
		if match(p) {
			p.Customer = domain.Customer{}
			r.byID[id] = p
			ids = append(ids, id)
		}
	}
	if r.outbox != nil {
		r.outbox.scrubCustomer(ids)
	}
	return len(ids)
}

func (r *PaymentRepo) FindByReferences(_ context.Context, merchantID string, provider domain.Provider, ids, providerRefs []string) ([]domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.Payment
	for _, p := range r.byID {
		if p.MerchantID == merchantID && p.Provider == provider &&
			(slices.Contains(ids, p.ID) || (p.ProviderRef != "" && slices.Contains(providerRefs, p.ProviderRef))) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r *PaymentRepo) ListWithPendingRefunds(_ context.Context, updatedBefore time.Time, afterID string, limit int) ([]domain.Payment, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.Payment
	for _, p := range r.byID {
		if len(p.PendingRefunds) > 0 && p.UpdatedAt.Before(updatedBefore) && p.ID > afterID {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b domain.Payment) int { return strings.Compare(a.ID, b.ID) })
	return out[:min(len(out), limit)], nil
}

func paymentKey(p domain.Payment) (time.Time, string) { return p.CreatedAt, p.ID }

func matchesFilter(p domain.Payment, f usecase.PaymentFilter) bool {
	switch {
	case f.Status != "" && p.Status != f.Status,
		f.Provider != "" && p.Provider != f.Provider,
		f.Method != "" && p.Method != f.Method,
		f.OrderID != "" && p.OrderID != f.OrderID,
		f.LinkID != "" && p.LinkID != f.LinkID,
		!f.CreatedFrom.IsZero() && p.CreatedAt.Before(f.CreatedFrom),
		!f.CreatedTo.IsZero() && !p.CreatedAt.Before(f.CreatedTo):
		return false
	}
	return true
}
