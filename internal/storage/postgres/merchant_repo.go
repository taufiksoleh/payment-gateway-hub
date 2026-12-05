package postgres

import (
	"context"
	"database/sql"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type MerchantRepo struct {
	db *sql.DB
}

func NewMerchantRepo(db *sql.DB) *MerchantRepo {
	return &MerchantRepo{db: db}
}

const merchantColumns = `id, name, webhook_url, webhook_secret, require_idempotency_key, brand_color, logo_url, created_at, updated_at`

func (r *MerchantRepo) Create(ctx context.Context, m *domain.Merchant) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO merchants (`+merchantColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		m.ID, m.Name, m.WebhookURL, m.WebhookSecret, m.RequireIdempotencyKey, m.BrandColor, m.LogoURL, m.CreatedAt, m.UpdatedAt,
	)
	return mapError(err)
}

func (r *MerchantRepo) Update(ctx context.Context, m *domain.Merchant) error {
	res, err := r.db.ExecContext(ctx, `UPDATE merchants
		SET name = $2, webhook_url = $3, require_idempotency_key = $4, brand_color = $5, logo_url = $6, updated_at = $7
		WHERE id = $1`,
		m.ID, m.Name, m.WebhookURL, m.RequireIdempotencyKey, m.BrandColor, m.LogoURL, m.UpdatedAt,
	)
	if err != nil {
		return mapError(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (r *MerchantRepo) FindByID(ctx context.Context, id string) (*domain.Merchant, error) {
	return scanMerchant(r.db.QueryRowContext(ctx,
		`SELECT `+merchantColumns+` FROM merchants WHERE id = $1`, id))
}

func scanMerchant(row scanner) (*domain.Merchant, error) {
	var m domain.Merchant
	err := row.Scan(&m.ID, &m.Name, &m.WebhookURL, &m.WebhookSecret, &m.RequireIdempotencyKey, &m.BrandColor, &m.LogoURL, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, mapError(err)
	}
	return &m, nil
}

func (r *MerchantRepo) List(ctx context.Context, limit int, cursor string) ([]domain.Merchant, error) {
	q := newQuery(`SELECT ` + merchantColumns + ` FROM merchants WHERE true`)
	if cursor != "" {
		q.where("(created_at, id) < (SELECT created_at, id FROM merchants WHERE id = " + q.arg(cursor) + ")")
	}
	q.sql.WriteString(" ORDER BY created_at DESC, id DESC LIMIT " + q.arg(limit))
	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanMerchant)
}

func (r *MerchantRepo) UpdateSecret(ctx context.Context, m *domain.Merchant) error {
	res, err := r.db.ExecContext(ctx, `UPDATE merchants SET webhook_secret = $2, updated_at = $3 WHERE id = $1`, m.ID, m.WebhookSecret, m.UpdatedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}
