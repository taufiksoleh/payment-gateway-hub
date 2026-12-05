package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/secret"
)

// RotationResult counts rows rewritten under the current key, and rows no
// configured key can read: while Unreadable is above zero, a key those rows
// need is missing and no key may be retired.
type RotationResult struct {
	Credentials, Payments, SavedMethods int
	Unreadable                          int
}

const rotateBatch = 500

// RotateKeys re-encrypts everything still encrypted with a retired key (or
// stored before encryption) under the cipher's current key, and recomputes
// the customer lookup hashes. Rows no key can read are skipped and counted.
// Once Unreadable is zero, the retired keys can be dropped from
// ENCRYPTION_KEYS_RETIRED. It is safe to run again or while the hub is
// serving.
func RotateKeys(ctx context.Context, db *sql.DB, c *secret.Cipher) (RotationResult, error) {
	var res RotationResult
	var err error
	if res.Credentials, err = rotateCredentials(ctx, db, c, &res.Unreadable); err != nil {
		return res, fmt.Errorf("credentials: %w", err)
	}
	if res.Payments, err = rotatePayments(ctx, db, c, &res.Unreadable); err != nil {
		return res, fmt.Errorf("payments: %w", err)
	}
	if res.SavedMethods, err = rotateSavedMethods(ctx, db, c, &res.Unreadable); err != nil {
		return res, fmt.Errorf("saved methods: %w", err)
	}
	return res, nil
}

func rotateCredentials(ctx context.Context, db *sql.DB, c *secret.Cipher, unreadable *int) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT merchant_id, provider, secrets FROM gateway_credentials`)
	if err != nil {
		return 0, err
	}
	type cred struct {
		merchant, provider string
		secrets            []byte
	}
	var stale []cred
	for rows.Next() {
		var x cred
		if err := rows.Scan(&x.merchant, &x.provider, &x.secrets); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if !c.IsCurrent(x.secrets) {
			stale = append(stale, x)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, x := range stale {
		plain, err := c.Decrypt(x.secrets)
		if err != nil {
			*unreadable++
			continue
		}
		enc, err := c.Encrypt(plain)
		if err != nil {
			return 0, err
		}
		if _, err := db.ExecContext(ctx, `UPDATE gateway_credentials SET secrets = $3 WHERE merchant_id = $1 AND provider = $2 AND secrets = $4`,
			x.merchant, x.provider, enc, x.secrets); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func rotatePayments(ctx context.Context, db *sql.DB, c *secret.Cipher, unreadable *int) (int, error) {
	n, after := 0, ""
	for {
		rows, err := db.QueryContext(ctx, `SELECT id, customer_name, customer_email, customer_phone FROM payments
			WHERE id > $1 AND (customer_name <> '' OR customer_email <> '' OR customer_phone <> '')
			ORDER BY id LIMIT $2`, after, rotateBatch)
		if err != nil {
			return n, err
		}
		type row struct{ id, name, email, phone string }
		var batch []row
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.id, &x.name, &x.email, &x.phone); err != nil {
				_ = rows.Close()
				return n, err
			}
			batch = append(batch, x)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return n, err
		}
		for _, x := range batch {
			if c.StringIsCurrent(x.name) && c.StringIsCurrent(x.email) && c.StringIsCurrent(x.phone) {
				continue
			}
			var (
				cust     domain.Customer
				readable = true
			)
			for _, f := range []struct{ dst, src *string }{{&cust.Name, &x.name}, {&cust.Email, &x.email}, {&cust.Phone, &x.phone}} {
				if *f.dst, err = c.DecryptString(*f.src); err != nil {
					readable = false
				}
			}
			if !readable {
				*unreadable++
				continue
			}
			r := &PaymentRepo{cipher: c}
			name, email, phone, emailIdx, phoneIdx, err := r.customerColumns(cust)
			if err != nil {
				return n, err
			}
			if _, err := db.ExecContext(ctx, `UPDATE payments SET customer_name = $2, customer_email = $3, customer_phone = $4,
				customer_email_index = $5, customer_phone_index = $6 WHERE id = $1`, x.id, name, email, phone, emailIdx, phoneIdx); err != nil {
				return n, err
			}
			n++
		}
		if len(batch) < rotateBatch {
			return n, nil
		}
		after = batch[len(batch)-1].id
	}
}

func rotateSavedMethods(ctx context.Context, db *sql.DB, c *secret.Cipher, unreadable *int) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, token FROM saved_payment_methods`)
	if err != nil {
		return 0, err
	}
	stale := map[string]string{}
	for rows.Next() {
		var id, token string
		if err := rows.Scan(&id, &token); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if !c.StringIsCurrent(token) {
			stale[id] = token
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for id, token := range stale {
		plain, err := c.DecryptString(token)
		if err != nil {
			*unreadable++
			continue
		}
		enc, err := c.EncryptString(plain)
		if err != nil {
			return n, err
		}
		if _, err := db.ExecContext(ctx, `UPDATE saved_payment_methods SET token = $2 WHERE id = $1`, id, enc); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
