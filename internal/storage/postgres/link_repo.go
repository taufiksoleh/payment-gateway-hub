package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type LinkRepo struct {
	db *sql.DB
}

func NewLinkRepo(db *sql.DB) *LinkRepo {
	return &LinkRepo{db: db}
}

type channelJSON struct {
	Method  domain.Method  `json:"method"`
	Channel domain.Channel `json:"channel"`
}

// linkColumns derives the payment count and first paid time from payments.
const linkColumns = `l.id, l.merchant_id, l.amount, l.description, l.channels, l.provider, l.single_use, l.suggest_cheapest,
	l.expires_at, l.deactivated_at, l.created_at,
	(SELECT count(*) FROM payments p WHERE p.link_id = l.id),
	(SELECT min(p.paid_at) FROM payments p WHERE p.link_id = l.id)`

func (r *LinkRepo) Create(ctx context.Context, l *domain.PaymentLink) error {
	channels := make([]channelJSON, len(l.Channels))
	for i, c := range l.Channels {
		channels[i] = channelJSON(c)
	}
	raw, err := json.Marshal(channels)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO payment_links
		(id, merchant_id, amount, description, channels, provider, single_use, suggest_cheapest, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		l.ID, l.MerchantID, l.Amount, l.Description, raw, l.Provider, l.SingleUse, l.SuggestCheapest, nullTime(l.ExpiresAt), l.CreatedAt)
	return mapError(err)
}

func (r *LinkRepo) FindByID(ctx context.Context, id string) (*domain.PaymentLink, error) {
	return scanLink(r.db.QueryRowContext(ctx, `SELECT `+linkColumns+` FROM payment_links l WHERE l.id = $1`, id))
}

func (r *LinkRepo) List(ctx context.Context, merchantID string, limit int, cursor string) ([]domain.PaymentLink, error) {
	q := newQuery(`SELECT `+linkColumns+` FROM payment_links l WHERE l.merchant_id = $1`, merchantID)
	if cursor != "" {
		q.where("(l.created_at, l.id) < (SELECT created_at, id FROM payment_links WHERE id = " + q.arg(cursor) + " AND merchant_id = $1)")
	}
	q.sql.WriteString(" ORDER BY l.created_at DESC, l.id DESC LIMIT " + q.arg(limit))
	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanLink)
}

func (r *LinkRepo) Deactivate(ctx context.Context, merchantID, id string, at time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE payment_links SET deactivated_at = coalesce(deactivated_at, $3)
		WHERE id = $1 AND merchant_id = $2`, id, merchantID, at)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func scanLink(row scanner) (*domain.PaymentLink, error) {
	var (
		l                          domain.PaymentLink
		raw                        []byte
		expires, deactivated, paid sql.NullTime
	)
	err := row.Scan(&l.ID, &l.MerchantID, &l.Amount, &l.Description, &raw, &l.Provider, &l.SingleUse, &l.SuggestCheapest,
		&expires, &deactivated, &l.CreatedAt, &l.Payments, &paid)
	if err != nil {
		return nil, mapError(err)
	}
	var channels []channelJSON
	if err := json.Unmarshal(raw, &channels); err != nil {
		return nil, err
	}
	for _, c := range channels {
		l.Channels = append(l.Channels, domain.PaymentChannel(c))
	}
	l.ExpiresAt = expires.Time
	l.DeactivatedAt = timePtr(deactivated)
	l.PaidAt = timePtr(paid)
	return &l, nil
}
