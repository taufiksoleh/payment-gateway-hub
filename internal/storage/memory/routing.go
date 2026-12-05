package memory

import (
	"context"
	"slices"
	"sync"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type RoutingRepo struct {
	mu   sync.RWMutex
	byID map[string]domain.Routing
}

func NewRoutingRepo() *RoutingRepo {
	return &RoutingRepo{byID: map[string]domain.Routing{}}
}

func (r *RoutingRepo) Find(_ context.Context, merchantID string) (domain.Routing, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byID[merchantID], nil
}

func (r *RoutingRepo) Save(_ context.Context, merchantID string, routing domain.Routing) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Copy the slices, so the caller can't change what is stored.
	routing.Default = slices.Clone(routing.Default)
	rules := make([]domain.RoutingRule, len(routing.Rules))
	for i, rule := range routing.Rules {
		rule.Providers = slices.Clone(rule.Providers)
		rules[i] = rule
	}
	routing.Rules = rules
	r.byID[merchantID] = routing
	return nil
}
