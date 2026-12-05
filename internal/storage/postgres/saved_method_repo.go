package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type SavedMethodRepo struct {
	db *sql.DB
}

func NewSavedMethodRepo(db *sql.DB) *SavedMethodRepo {
	return &SavedMethodRepo{db: db}
}

const savedMethodColumns = `id, merchant_id, customer_ref, provider, method, channel, token, source_payment_id, revoked_at, created_at`

func (r *SavedMethodRepo) Create(ctx context.Context, m *domain.SavedMethod) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO saved_payment_methods (`+savedMethodColumns+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		m.ID, m.MerchantID, m.CustomerRef, m.Provider, m.Method, m.Channel, m.Token, m.SourcePaymentID, m.RevokedAt, m.CreatedAt)
	return mapError(err)
}

func (r *SavedMethodRepo) FindByID(ctx context.Context, id string) (*domain.SavedMethod, error) {
	return scanSavedMethod(r.db.QueryRowContext(ctx, `SELECT `+savedMethodColumns+` FROM saved_payment_methods WHERE id = $1`, id))
}

func (r *SavedMethodRepo) List(ctx context.Context, merchantID, customerRef string, limit int, cursor string) ([]domain.SavedMethod, error) {
	q := newQuery(`SELECT `+savedMethodColumns+` FROM saved_payment_methods WHERE merchant_id = $1`, merchantID)
	if customerRef != "" {
		q.where("customer_ref = " + q.arg(customerRef))
	}
	q.newestFirst("saved_payment_methods", "$1", cursor, limit)
	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSavedMethod)
}

func (r *SavedMethodRepo) Revoke(ctx context.Context, merchantID, id string, at time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE saved_payment_methods SET revoked_at = coalesce(revoked_at, $3)
		WHERE id = $1 AND merchant_id = $2`, id, merchantID, at)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func scanSavedMethod(row scanner) (*domain.SavedMethod, error) {
	var (
		m       domain.SavedMethod
		revoked sql.NullTime
	)
	err := row.Scan(&m.ID, &m.MerchantID, &m.CustomerRef, &m.Provider, &m.Method, &m.Channel, &m.Token, &m.SourcePaymentID, &revoked, &m.CreatedAt)
	if err != nil {
		return nil, mapError(err)
	}
	m.RevokedAt = timePtr(revoked)
	return &m, nil
}
