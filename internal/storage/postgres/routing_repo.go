package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type RoutingRepo struct {
	db *sql.DB
}

func NewRoutingRepo(db *sql.DB) *RoutingRepo {
	return &RoutingRepo{db: db}
}

// routingJSON is how domain.Routing is stored.
type routingJSON struct {
	Rules    []routingRuleJSON `json:"rules"`
	Default  []domain.Provider `json:"default"`
	Strategy string            `json:"strategy,omitempty"`
}

type routingRuleJSON struct {
	Method    domain.Method     `json:"method,omitempty"`
	Channel   domain.Channel    `json:"channel,omitempty"`
	MinAmount int64             `json:"min_amount,omitempty"`
	MaxAmount int64             `json:"max_amount,omitempty"`
	Providers []domain.Provider `json:"providers"`
}

func (r *RoutingRepo) Find(ctx context.Context, merchantID string) (domain.Routing, error) {
	var (
		raw       []byte
		updatedAt time.Time
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT rules, updated_at FROM routing_rules WHERE merchant_id = $1`, merchantID,
	).Scan(&raw, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Routing{}, nil
	}
	if err != nil {
		return domain.Routing{}, err
	}
	var stored routingJSON
	if err := json.Unmarshal(raw, &stored); err != nil {
		return domain.Routing{}, err
	}
	out := domain.Routing{Default: stored.Default, Strategy: stored.Strategy, UpdatedAt: updatedAt}
	for _, rule := range stored.Rules {
		out.Rules = append(out.Rules, domain.RoutingRule(rule))
	}
	return out, nil
}

func (r *RoutingRepo) Save(ctx context.Context, merchantID string, routing domain.Routing) error {
	stored := routingJSON{Rules: []routingRuleJSON{}, Default: routing.Default, Strategy: routing.Strategy}
	for _, rule := range routing.Rules {
		stored.Rules = append(stored.Rules, routingRuleJSON(rule))
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO routing_rules (merchant_id, rules, updated_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (merchant_id) DO UPDATE SET rules = EXCLUDED.rules, updated_at = EXCLUDED.updated_at`,
		merchantID, raw, routing.UpdatedAt)
	return mapError(err)
}
