package postgres

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type FeeRepo struct {
	db *sql.DB
}

func NewFeeRepo(db *sql.DB) *FeeRepo {
	return &FeeRepo{db: db}
}

type feeRuleJSON struct {
	Method    domain.Method  `json:"method"`
	Channel   domain.Channel `json:"channel,omitempty"`
	MinAmount int64          `json:"min_amount,omitempty"`
	MaxAmount int64          `json:"max_amount,omitempty"`
	Bps       int64          `json:"bps,omitempty"`
	Flat      int64          `json:"flat,omitempty"`
	MinFee    int64          `json:"min_fee,omitempty"`
	MaxFee    int64          `json:"max_fee,omitempty"`
}

func (r *FeeRepo) List(ctx context.Context, merchantID string) ([]domain.FeeSchedule, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT provider, rules, tax_bps, updated_at FROM fee_schedules
		WHERE merchant_id = $1 ORDER BY provider`, merchantID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row scanner) (*domain.FeeSchedule, error) {
		var (
			s   domain.FeeSchedule
			raw []byte
		)
		if err := row.Scan(&s.Provider, &raw, &s.TaxBps, &s.UpdatedAt); err != nil {
			return nil, err
		}
		var rules []feeRuleJSON
		if err := json.Unmarshal(raw, &rules); err != nil {
			return nil, err
		}
		for _, rule := range rules {
			s.Rules = append(s.Rules, domain.FeeRule(rule))
		}
		return &s, nil
	})
}

func (r *FeeRepo) Save(ctx context.Context, merchantID string, s domain.FeeSchedule) error {
	rules := make([]feeRuleJSON, len(s.Rules))
	for i, rule := range s.Rules {
		rules[i] = feeRuleJSON(rule)
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO fee_schedules (merchant_id, provider, rules, tax_bps, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (merchant_id, provider) DO UPDATE
		SET rules = EXCLUDED.rules, tax_bps = EXCLUDED.tax_bps, updated_at = EXCLUDED.updated_at`,
		merchantID, s.Provider, raw, s.TaxBps, s.UpdatedAt)
	return mapError(err)
}

func (r *FeeRepo) Delete(ctx context.Context, merchantID string, p domain.Provider) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM fee_schedules WHERE merchant_id = $1 AND provider = $2`, merchantID, p)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}
