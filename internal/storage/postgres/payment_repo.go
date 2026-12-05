package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/secret"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// PaymentRepo writes a payment's recorded events to webhook_outbox in the
// same transaction as the payment row.
// Customer name, email and phone are encrypted in their columns, with keyed
// hashes of email and phone for lookups.
type PaymentRepo struct {
	db     *sql.DB
	encode outbox.Encoder
	cipher *secret.Cipher
}

func NewPaymentRepo(db *sql.DB, encode outbox.Encoder, cipher *secret.Cipher) *PaymentRepo {
	return &PaymentRepo{db: db, encode: encode, cipher: cipher}
}

// actionJSON is how domain.PaymentAction is stored.
type actionJSON struct {
	VirtualAccountNumber string `json:"virtual_account_number,omitempty"`
	BillerCode           string `json:"biller_code,omitempty"`
	QRString             string `json:"qr_string,omitempty"`
	QRImageURL           string `json:"qr_image_url,omitempty"`
	RedirectURL          string `json:"redirect_url,omitempty"`
	DeepLinkURL          string `json:"deep_link_url,omitempty"`
	PaymentCode          string `json:"payment_code,omitempty"`
}

// providerAttemptJSON is how domain.ProviderAttempt is stored.
type providerAttemptJSON struct {
	Provider domain.Provider `json:"provider"`
	Error    string          `json:"error"`
	At       time.Time       `json:"at"`
}

// pendingRefundJSON is how domain.PendingRefund is stored.
type pendingRefundJSON struct {
	ID        string    `json:"id"`
	Amount    int64     `json:"amount"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

const paymentColumns = `id, merchant_id, order_id, provider, provider_ref, method, channel,
	amount, currency, refunded_amount, status, failure_reason, description,
	customer_name, customer_email, customer_phone, action,
	expires_at, paid_at, created_at, updated_at, version, pending_refund_amount, pending_refunds,
	provider_attempts, link_id, status_token, estimated_fee, saved_method_id`

// paymentInsertColumns adds columns written but not read back.
const paymentInsertColumns = paymentColumns + `, customer_email_index, customer_phone_index`

// jsonColumns holds the payment fields stored as JSON, encoded.
type jsonColumns struct {
	action, refunds, attempts []byte
}

func encodeJSONColumns(p *domain.Payment) (c jsonColumns, err error) {
	if c.action, err = json.Marshal(actionJSON(p.Action)); err != nil {
		return c, err
	}
	pending := make([]pendingRefundJSON, len(p.PendingRefunds))
	for i, r := range p.PendingRefunds {
		pending[i] = pendingRefundJSON(r)
	}
	if c.refunds, err = json.Marshal(pending); err != nil {
		return c, err
	}
	attempts := make([]providerAttemptJSON, len(p.ProviderAttempts))
	for i, a := range p.ProviderAttempts {
		attempts[i] = providerAttemptJSON(a)
	}
	c.attempts, err = json.Marshal(attempts)
	return c, err
}

// customerColumns encrypts the customer's details and indexes email and phone.
func (r *PaymentRepo) customerColumns(c domain.Customer) (name, email, phone, emailIdx, phoneIdx string, err error) {
	if name, err = r.cipher.EncryptString(c.Name); err != nil {
		return
	}
	if email, err = r.cipher.EncryptString(c.Email); err != nil {
		return
	}
	if phone, err = r.cipher.EncryptString(c.Phone); err != nil {
		return
	}
	return name, email, phone, r.cipher.Index(domain.NormalizeEmail(c.Email)), r.cipher.Index(domain.NormalizePhone(c.Phone)), nil
}

func (r *PaymentRepo) Create(ctx context.Context, p *domain.Payment) error {
	cols, err := encodeJSONColumns(p)
	if err != nil {
		return err
	}
	name, email, phone, emailIdx, phoneIdx, err := r.customerColumns(p.Customer)
	if err != nil {
		return err
	}
	msgs, err := outbox.FromEvents(r.encode, p.Events())
	if err != nil {
		return err
	}
	err = inTx(ctx, r.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO payments (`+paymentInsertColumns+`)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31)`,
			p.ID, p.MerchantID, p.OrderID, p.Provider, p.ProviderRef, p.Method, p.Channel,
			p.Amount, p.Currency, p.RefundedAmount, p.Status, p.FailureReason, p.Description,
			name, email, phone, cols.action,
			nullTime(p.ExpiresAt), p.PaidAt, p.CreatedAt, p.UpdatedAt, p.Version, p.PendingRefundAmount, cols.refunds,
			cols.attempts, nullString(p.LinkID), p.StatusToken, p.EstimatedFee, p.SavedMethodID,
			emailIdx, phoneIdx,
		); err != nil {
			return mapError(err)
		}
		return insertOutbox(ctx, tx, msgs)
	})
	if err != nil {
		return err
	}
	p.ClearEvents()
	return nil
}

var errStale = errors.New("stale version")

// Update checks the version in the UPDATE statement itself, so only one of
// two concurrent updates wins; the loser's events are rolled back with it.
func (r *PaymentRepo) Update(ctx context.Context, p *domain.Payment) error {
	cols, err := encodeJSONColumns(p)
	if err != nil {
		return err
	}
	msgs, err := outbox.FromEvents(r.encode, p.Events())
	if err != nil {
		return err
	}
	err = inTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE payments SET
				provider_ref = $3, refunded_amount = $4, status = $5, failure_reason = $6,
				action = $7, expires_at = $8, paid_at = $9, updated_at = $10,
				pending_refund_amount = $11, pending_refunds = $12, version = version + 1
			WHERE id = $1 AND version = $2`,
			p.ID, p.Version, p.ProviderRef, p.RefundedAmount, p.Status, p.FailureReason,
			cols.action, nullTime(p.ExpiresAt), p.PaidAt, p.UpdatedAt, p.PendingRefundAmount, cols.refunds,
		)
		if err != nil {
			return mapError(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errStale
		}
		return insertOutbox(ctx, tx, msgs)
	})
	if errors.Is(err, errStale) {
		var exists bool
		if err := r.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM payments WHERE id = $1)`, p.ID,
		).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return domain.ErrNotFound
		}
		return domain.ErrConcurrentModification
	}
	if err != nil {
		return err
	}
	p.Version++
	p.ClearEvents()
	return nil
}

func (r *PaymentRepo) FindByID(ctx context.Context, id string) (*domain.Payment, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+paymentColumns+` FROM payments WHERE id = $1`, id)
	return r.scan(row)
}

func (r *PaymentRepo) FindByOrderID(ctx context.Context, merchantID, orderID string) (*domain.Payment, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+paymentColumns+` FROM payments WHERE merchant_id = $1 AND order_id = $2`,
		merchantID, orderID)
	return r.scan(row)
}

func (r *PaymentRepo) List(ctx context.Context, merchantID string, f usecase.PaymentFilter) ([]domain.Payment, error) {
	q := newQuery(`SELECT `+paymentColumns+` FROM payments WHERE merchant_id = $1`, merchantID)
	if f.Status != "" {
		q.where("status = " + q.arg(f.Status))
	}
	if f.Provider != "" {
		q.where("provider = " + q.arg(f.Provider))
	}
	if f.Method != "" {
		q.where("method = " + q.arg(f.Method))
	}
	if f.OrderID != "" {
		q.where("order_id = " + q.arg(f.OrderID))
	}
	if f.LinkID != "" {
		q.where("link_id = " + q.arg(f.LinkID))
	}
	if !f.CreatedFrom.IsZero() {
		q.where("created_at >= " + q.arg(f.CreatedFrom))
	}
	if !f.CreatedTo.IsZero() {
		q.where("created_at < " + q.arg(f.CreatedTo))
	}
	q.newestFirst("payments", "$1", f.Cursor, f.Limit)

	rows, err := r.db.QueryContext(ctx, q.String(), q.args...)
	if err != nil {
		return nil, err
	}
	return collect(rows, r.scan)
}

func (r *PaymentRepo) FindByStatusToken(ctx context.Context, token string) (*domain.Payment, error) {
	if token == "" {
		return nil, domain.ErrNotFound
	}
	return r.scan(r.db.QueryRowContext(ctx, `SELECT `+paymentColumns+` FROM payments WHERE status_token = $1`, token))
}

func (r *PaymentRepo) Stats(ctx context.Context, merchantID string, from, to time.Time) ([]usecase.PaymentStats, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT provider, status, count(*), coalesce(sum(amount), 0) FROM payments
		WHERE merchant_id = $1 AND created_at >= $2 AND created_at < $3
		GROUP BY provider, status ORDER BY provider, status`, merchantID, from, to)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row scanner) (*usecase.PaymentStats, error) {
		var s usecase.PaymentStats
		err := row.Scan(&s.Provider, &s.Status, &s.Count, &s.Amount)
		return &s, err
	})
}

func (r *PaymentRepo) FindByCustomer(ctx context.Context, merchantID, email, phone string) ([]domain.Payment, error) {
	emailIdx, phoneIdx := r.cipher.Index(domain.NormalizeEmail(email)), r.cipher.Index(domain.NormalizePhone(phone))
	if emailIdx == "" && phoneIdx == "" {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+paymentColumns+` FROM payments WHERE merchant_id = $1
		AND (($2 <> '' AND customer_email_index = $2) OR ($3 <> '' AND customer_phone_index = $3))
		ORDER BY created_at DESC, id DESC`, merchantID, emailIdx, phoneIdx)
	if err != nil {
		return nil, err
	}
	return collect(rows, r.scan)
}

// eraseSQL clears customer details and their copies in queued webhooks.
const eraseCustomerSQL = `UPDATE payments SET customer_name = '', customer_email = '', customer_phone = '',
	customer_email_index = '', customer_phone_index = '' WHERE id = ANY($1)`

const scrubOutboxSQL = `UPDATE webhook_outbox
	SET payload = convert_to((convert_from(payload, 'UTF8')::jsonb #- '{data,customer}')::text, 'UTF8')
	WHERE payment_id = ANY($1)`

func (r *PaymentRepo) erase(ctx context.Context, ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var n int64
	err := inTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, eraseCustomerSQL, ids)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		_, err = tx.ExecContext(ctx, scrubOutboxSQL, ids)
		return err
	})
	return int(n), err
}

func (r *PaymentRepo) EraseCustomer(ctx context.Context, merchantID string, ids []string) (int, error) {
	// Keep only ids that are the merchant's.
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM payments WHERE merchant_id = $1 AND id = ANY($2)`, merchantID, nonNil(ids))
	if err != nil {
		return 0, err
	}
	owned, err := collectIDs(rows)
	if err != nil {
		return 0, err
	}
	return r.erase(ctx, owned)
}

func (r *PaymentRepo) EraseCustomerDataBefore(ctx context.Context, before time.Time, limit int) (int, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM payments
		WHERE created_at < $1 AND status <> 'pending'
		AND (customer_name <> '' OR customer_email <> '' OR customer_phone <> '')
		ORDER BY created_at LIMIT $2`, before, limit)
	if err != nil {
		return 0, err
	}
	ids, err := collectIDs(rows)
	if err != nil {
		return 0, err
	}
	return r.erase(ctx, ids)
}

func collectIDs(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *PaymentRepo) FindByReferences(ctx context.Context, merchantID string, provider domain.Provider, ids, providerRefs []string) ([]domain.Payment, error) {
	if len(ids) == 0 && len(providerRefs) == 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE merchant_id = $1 AND provider = $2
			AND (id = ANY($3) OR (provider_ref <> '' AND provider_ref = ANY($4)))`,
		merchantID, provider, nonNil(ids), nonNil(providerRefs))
	if err != nil {
		return nil, err
	}
	return collect(rows, r.scan)
}

// nonNil turns a nil slice into an empty one, which binds as an empty array.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (r *PaymentRepo) ListWithPendingRefunds(ctx context.Context, updatedBefore time.Time, afterID string, limit int) ([]domain.Payment, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+paymentColumns+` FROM payments
		WHERE pending_refund_amount > 0 AND pending_refunds <> '[]'::jsonb
			AND updated_at < $1 AND id > $2
		ORDER BY id LIMIT $3`, updatedBefore, afterID, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, r.scan)
}

// scan reads a payment and decrypts its customer details.
func (r *PaymentRepo) scan(row scanner) (*domain.Payment, error) {
	p, err := scanPayment(row)
	if err != nil {
		return nil, err
	}
	for _, f := range []*string{&p.Customer.Name, &p.Customer.Email, &p.Customer.Phone} {
		if *f, err = r.cipher.DecryptString(*f); err != nil {
			return nil, fmt.Errorf("decrypt customer of %s: %w", p.ID, err)
		}
	}
	return p, nil
}

func scanPayment(row scanner) (*domain.Payment, error) {
	var (
		p         domain.Payment
		action    []byte
		refunds   []byte
		attempts  []byte
		linkID    sql.NullString
		fee       sql.NullInt64
		expiresAt sql.NullTime
		paidAt    sql.NullTime
	)
	err := row.Scan(
		&p.ID, &p.MerchantID, &p.OrderID, &p.Provider, &p.ProviderRef, &p.Method, &p.Channel,
		&p.Amount, &p.Currency, &p.RefundedAmount, &p.Status, &p.FailureReason, &p.Description,
		&p.Customer.Name, &p.Customer.Email, &p.Customer.Phone, &action,
		&expiresAt, &paidAt, &p.CreatedAt, &p.UpdatedAt, &p.Version, &p.PendingRefundAmount, &refunds,
		&attempts, &linkID, &p.StatusToken, &fee, &p.SavedMethodID,
	)
	if err != nil {
		return nil, mapError(err)
	}

	var a actionJSON
	if err := json.Unmarshal(action, &a); err != nil {
		return nil, err
	}
	p.Action = domain.PaymentAction(a)
	p.LinkID = linkID.String
	if fee.Valid {
		p.EstimatedFee = &fee.Int64
	}
	var pending []pendingRefundJSON
	if err := json.Unmarshal(refunds, &pending); err != nil {
		return nil, err
	}
	for _, r := range pending {
		p.PendingRefunds = append(p.PendingRefunds, domain.PendingRefund(r))
	}
	var tried []providerAttemptJSON
	if err := json.Unmarshal(attempts, &tried); err != nil {
		return nil, err
	}
	for _, a := range tried {
		p.ProviderAttempts = append(p.ProviderAttempts, domain.ProviderAttempt(a))
	}
	p.ExpiresAt = expiresAt.Time // zero when NULL
	p.PaidAt = timePtr(paidAt)
	return &p, nil
}
