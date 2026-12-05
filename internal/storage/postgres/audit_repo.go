package postgres

import (
	"context"
	"database/sql"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type AuditRepo struct {
	db *sql.DB
}

func NewAuditRepo(db *sql.DB) *AuditRepo {
	return &AuditRepo{db: db}
}

const auditColumns = `id, merchant_id, actor, action, target, status, request_id, created_at`

func (r *AuditRepo) Append(ctx context.Context, e domain.AuditEntry) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO audit_log (`+auditColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		e.ID, e.MerchantID, e.Actor, e.Action, e.Target, e.Status, e.RequestID, e.CreatedAt)
	return mapError(err)
}

func (r *AuditRepo) List(ctx context.Context, merchantID string, limit int, cursor string) ([]domain.AuditEntry, error) {
	q := newQuery(`SELECT `+auditColumns+` FROM audit_log WHERE merchant_id = $1`, merchantID)
	q.newestFirst("audit_log", "$1", cursor, limit)
	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row scanner) (*domain.AuditEntry, error) {
		var e domain.AuditEntry
		err := row.Scan(&e.ID, &e.MerchantID, &e.Actor, &e.Action, &e.Target, &e.Status, &e.RequestID, &e.CreatedAt)
		return &e, err
	})
}
