package postgres

import (
	"context"
	"database/sql"
	"strings"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

type SettlementRepo struct {
	db *sql.DB
}

func NewSettlementRepo(db *sql.DB) *SettlementRepo {
	return &SettlementRepo{db: db}
}

const settlementLineColumns = `id, merchant_id, batch_id, provider, type, reference, provider_ref,
	gross, fee, tax, net, settled_at, payment_id, status`

// insertChunk keeps one INSERT under PostgreSQL's 65535-parameter limit.
const insertChunk = 1000

func (r *SettlementRepo) Import(ctx context.Context, b *domain.SettlementBatch, lines []domain.SettlementLine) ([]domain.SettlementLine, error) {
	var inserted []domain.SettlementLine
	err := inTx(ctx, r.db, func(tx *sql.Tx) error {
		inserted = inserted[:0]
		if _, err := tx.ExecContext(ctx, `INSERT INTO settlement_batches
			(id, merchant_id, provider, filename, imported_at, line_count, imported, matched, unmatched, mismatched)
			VALUES ($1, $2, $3, $4, $5, $6, 0, 0, 0, 0)`,
			b.ID, b.MerchantID, b.Provider, b.Filename, b.ImportedAt, b.Lines,
		); err != nil {
			return mapError(err)
		}
		for start := 0; start < len(lines); start += insertChunk {
			chunk := lines[start:min(start+insertChunk, len(lines))]
			saved, err := insertLines(ctx, tx, chunk)
			if err != nil {
				return err
			}
			inserted = append(inserted, saved...)
		}
		b.Count(inserted)
		_, err := tx.ExecContext(ctx, `UPDATE settlement_batches
			SET imported = $2, matched = $3, unmatched = $4, mismatched = $5 WHERE id = $1`,
			b.ID, b.Imported, b.Matched, b.Unmatched, b.Mismatched)
		return err
	})
	return inserted, err
}

// insertLines skips lines imported before and returns the ones it saved.
func insertLines(ctx context.Context, tx *sql.Tx, lines []domain.SettlementLine) ([]domain.SettlementLine, error) {
	var sb strings.Builder
	sb.WriteString(`INSERT INTO settlement_lines (` + settlementLineColumns + `, line_key) VALUES `)
	q := newQuery("")
	for i, l := range lines {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString("(" + strings.Join([]string{
			q.arg(l.ID), q.arg(l.MerchantID), q.arg(l.BatchID), q.arg(l.Provider), q.arg(l.Type),
			q.arg(l.Reference), q.arg(l.ProviderRef), q.arg(l.Gross), q.arg(l.Fee), q.arg(l.Tax), q.arg(l.Net),
			q.arg(l.SettledAt), q.arg(nullString(l.PaymentID)), q.arg(l.Status), q.arg(l.Key()),
		}, ",") + ")")
	}
	sb.WriteString(` ON CONFLICT (merchant_id, line_key) DO NOTHING RETURNING id`)

	rows, err := tx.QueryContext(ctx, sb.String(), q.args...)
	if err != nil {
		return nil, mapError(err)
	}
	defer rows.Close()
	saved := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		saved[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []domain.SettlementLine
	for _, l := range lines {
		if saved[l.ID] {
			out = append(out, l)
		}
	}
	return out, nil
}

func (r *SettlementRepo) ListLines(ctx context.Context, merchantID string, f usecase.SettlementLineFilter) ([]domain.SettlementLine, error) {
	q := newQuery(`SELECT `+settlementLineColumns+` FROM settlement_lines WHERE merchant_id = $1`, merchantID)
	if f.Provider != "" {
		q.where("provider = " + q.arg(f.Provider))
	}
	if f.Status != "" {
		q.where("status = " + q.arg(f.Status))
	}
	if len(f.Types) > 0 {
		types := make([]string, len(f.Types))
		for i, t := range f.Types {
			types[i] = string(t)
		}
		q.where("type = ANY(" + q.arg(types) + ")")
	}
	if f.BatchID != "" {
		q.where("batch_id = " + q.arg(f.BatchID))
	}
	if !f.SettledFrom.IsZero() {
		q.where("settled_at >= " + q.arg(f.SettledFrom))
	}
	if !f.SettledTo.IsZero() {
		q.where("settled_at < " + q.arg(f.SettledTo))
	}
	q.newestFirstOn("settlement_lines", "settled_at", "$1", f.Cursor, f.Limit)

	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSettlementLine)
}

func scanSettlementLine(row scanner) (*domain.SettlementLine, error) {
	var (
		l         domain.SettlementLine
		paymentID sql.NullString
	)
	err := row.Scan(&l.ID, &l.MerchantID, &l.BatchID, &l.Provider, &l.Type, &l.Reference, &l.ProviderRef,
		&l.Gross, &l.Fee, &l.Tax, &l.Net, &l.SettledAt, &paymentID, &l.Status)
	if err != nil {
		return nil, mapError(err)
	}
	l.PaymentID = paymentID.String
	return &l, nil
}

// providerClause filters on provider when one is given; arg numbering
// continues from the arguments already bound.
func providerClause(q *query, column string, p domain.Provider) {
	if p != "" {
		q.where(column + " = " + q.arg(p))
	}
}

func (r *SettlementRepo) Aggregate(ctx context.Context, merchantID string, f usecase.ReconciliationFilter) (usecase.SettlementAggregate, error) {
	var agg usecase.SettlementAggregate

	paid := newQuery(`SELECT count(*), coalesce(sum(amount), 0) FROM payments
		WHERE merchant_id = $1 AND paid_at >= $2 AND paid_at < $3`, merchantID, f.From, f.To)
	providerClause(paid, "provider", f.Provider)
	if err := r.db.QueryRowContext(ctx, paid.String(), paid.args...).Scan(&agg.PaidCount, &agg.PaidAmount); err != nil {
		return agg, err
	}

	unsettled := unsettledQuery(`SELECT count(*)`, merchantID, f)
	if err := r.db.QueryRowContext(ctx, unsettled.String(), unsettled.args...).Scan(&agg.Unsettled); err != nil {
		return agg, err
	}

	groups := newQuery(`SELECT type, status, count(*), sum(gross), sum(fee), sum(tax), sum(net)
		FROM settlement_lines WHERE merchant_id = $1 AND settled_at >= $2 AND settled_at < $3`, merchantID, f.From, f.To)
	providerClause(groups, "provider", f.Provider)
	groups.sql.WriteString(" GROUP BY type, status ORDER BY type, status")
	rows, err := r.db.QueryContext(ctx, groups.String(), groups.args...)
	if err != nil {
		return agg, err
	}
	defer rows.Close()
	for rows.Next() {
		var g usecase.SettlementGroup
		if err := rows.Scan(&g.Type, &g.Status, &g.Totals.Count, &g.Totals.Gross, &g.Totals.Fee, &g.Totals.Tax, &g.Totals.Net); err != nil {
			return agg, err
		}
		agg.Groups = append(agg.Groups, g)
	}
	return agg, rows.Err()
}

func (r *SettlementRepo) ListUnsettled(ctx context.Context, merchantID string, f usecase.ReconciliationFilter, limit int) ([]domain.Payment, error) {
	q := unsettledQuery(`SELECT `+paymentColumns, merchantID, f)
	q.sql.WriteString(" ORDER BY paid_at, id LIMIT " + q.arg(limit))
	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPayment)
}

// unsettledQuery selects payments paid in [From, UnsettledBefore) that no
// payment line names.
func unsettledQuery(selectClause, merchantID string, f usecase.ReconciliationFilter) *query {
	q := newQuery(selectClause+` FROM payments p
		WHERE p.merchant_id = $1 AND p.paid_at >= $2 AND p.paid_at < $3
		AND NOT EXISTS (SELECT 1 FROM settlement_lines l WHERE l.payment_id = p.id AND l.type = 'payment')`,
		merchantID, f.From, f.UnsettledBefore)
	providerClause(q, "p.provider", f.Provider)
	return q
}
