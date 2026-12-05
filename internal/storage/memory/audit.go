package memory

import (
	"context"
	"sync"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type AuditRepo struct {
	mu      sync.RWMutex
	entries map[string]domain.AuditEntry
}

func NewAuditRepo() *AuditRepo {
	return &AuditRepo{entries: map[string]domain.AuditEntry{}}
}

func (r *AuditRepo) Append(_ context.Context, e domain.AuditEntry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[e.ID] = e
	return nil
}

func (r *AuditRepo) List(_ context.Context, merchantID string, limit int, cursor string) ([]domain.AuditEntry, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var cur *domain.AuditEntry
	if cursor != "" {
		c, ok := r.entries[cursor]
		if !ok || c.MerchantID != merchantID {
			return nil, nil
		}
		cur = &c
	}
	var out []domain.AuditEntry
	for _, e := range r.entries {
		if e.MerchantID == merchantID {
			out = append(out, e)
		}
	}
	return pageNewestFirst(out, func(e domain.AuditEntry) (time.Time, string) { return e.CreatedAt, e.ID }, cur, limit), nil
}
