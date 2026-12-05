package memory

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type FeeRepo struct {
	mu        sync.RWMutex
	schedules map[[2]string]domain.FeeSchedule // (merchant, provider)
}

func NewFeeRepo() *FeeRepo {
	return &FeeRepo{schedules: map[[2]string]domain.FeeSchedule{}}
}

func (r *FeeRepo) List(_ context.Context, merchantID string) ([]domain.FeeSchedule, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.FeeSchedule
	for k, s := range r.schedules {
		if k[0] == merchantID {
			s.Rules = slices.Clone(s.Rules)
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b domain.FeeSchedule) int { return strings.Compare(string(a.Provider), string(b.Provider)) })
	return out, nil
}

func (r *FeeRepo) Save(_ context.Context, merchantID string, s domain.FeeSchedule) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.Rules = slices.Clone(s.Rules)
	r.schedules[[2]string{merchantID, string(s.Provider)}] = s
	return nil
}

func (r *FeeRepo) Delete(_ context.Context, merchantID string, p domain.Provider) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := [2]string{merchantID, string(p)}
	if _, ok := r.schedules[k]; !ok {
		return domain.ErrNotFound
	}
	delete(r.schedules, k)
	return nil
}
