package memory

import (
	"context"
	"sync"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type SavedMethodRepo struct {
	mu   sync.RWMutex
	byID map[string]domain.SavedMethod
}

func NewSavedMethodRepo() *SavedMethodRepo {
	return &SavedMethodRepo{byID: map[string]domain.SavedMethod{}}
}

func (r *SavedMethodRepo) Create(_ context.Context, m *domain.SavedMethod) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[m.ID]; ok {
		return domain.ErrConflict
	}
	r.byID[m.ID] = *m
	return nil
}

func (r *SavedMethodRepo) FindByID(_ context.Context, id string) (*domain.SavedMethod, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.byID[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &m, nil
}

func (r *SavedMethodRepo) List(_ context.Context, merchantID, customerRef string, limit int, cursor string) ([]domain.SavedMethod, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var cur *domain.SavedMethod
	if cursor != "" {
		c, ok := r.byID[cursor]
		if !ok || c.MerchantID != merchantID {
			return nil, nil
		}
		cur = &c
	}
	var out []domain.SavedMethod
	for _, m := range r.byID {
		if m.MerchantID == merchantID && (customerRef == "" || m.CustomerRef == customerRef) {
			out = append(out, m)
		}
	}
	return pageNewestFirst(out, func(m domain.SavedMethod) (time.Time, string) { return m.CreatedAt, m.ID }, cur, limit), nil
}

func (r *SavedMethodRepo) Revoke(_ context.Context, merchantID, id string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.byID[id]
	if !ok || m.MerchantID != merchantID {
		return domain.ErrNotFound
	}
	if m.RevokedAt == nil {
		m.RevokedAt = &at
		r.byID[id] = m
	}
	return nil
}
