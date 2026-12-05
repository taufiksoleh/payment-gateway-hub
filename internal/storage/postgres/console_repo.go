package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/secret"
)

// ConsoleRepo encrypts users' two-factor secrets at rest.
type ConsoleRepo struct {
	db     *sql.DB
	cipher *secret.Cipher
}

func NewConsoleRepo(db *sql.DB, cipher *secret.Cipher) *ConsoleRepo {
	return &ConsoleRepo{db: db, cipher: cipher}
}

const consoleUserColumns = `id, email, name, password_hash, totp_secret, operator, created_at`

func (r *ConsoleRepo) CreateUser(ctx context.Context, u *domain.ConsoleUser) error {
	totp, err := r.cipher.EncryptString(u.TOTPSecret)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO console_users (`+consoleUserColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		u.ID, u.Email, u.Name, u.PasswordHash, totp, u.Operator, u.CreatedAt)
	return mapError(err)
}

func (r *ConsoleRepo) UpdateUser(ctx context.Context, u *domain.ConsoleUser) error {
	totp, err := r.cipher.EncryptString(u.TOTPSecret)
	if err != nil {
		return err
	}
	res, err := r.db.ExecContext(ctx, `UPDATE console_users SET name = $2, password_hash = $3, totp_secret = $4, operator = $5 WHERE id = $1`,
		u.ID, u.Name, u.PasswordHash, totp, u.Operator)
	if err != nil {
		return mapError(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (r *ConsoleRepo) scanUser(row scanner) (*domain.ConsoleUser, error) {
	var u domain.ConsoleUser
	if err := row.Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.TOTPSecret, &u.Operator, &u.CreatedAt); err != nil {
		return nil, mapError(err)
	}
	var err error
	if u.TOTPSecret, err = r.cipher.DecryptString(u.TOTPSecret); err != nil {
		return nil, fmt.Errorf("decrypt two-factor secret of %s: %w", u.ID, err)
	}
	return &u, nil
}

func (r *ConsoleRepo) FindUser(ctx context.Context, id string) (*domain.ConsoleUser, error) {
	return r.scanUser(r.db.QueryRowContext(ctx, `SELECT `+consoleUserColumns+` FROM console_users WHERE id = $1`, id))
}

func (r *ConsoleRepo) FindUserByEmail(ctx context.Context, email string) (*domain.ConsoleUser, error) {
	return r.scanUser(r.db.QueryRowContext(ctx, `SELECT `+consoleUserColumns+` FROM console_users WHERE email = $1`, email))
}

func (r *ConsoleRepo) ListOperators(ctx context.Context) ([]domain.ConsoleUser, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+consoleUserColumns+` FROM console_users WHERE operator ORDER BY email`)
	if err != nil {
		return nil, err
	}
	return collect(rows, r.scanUser)
}

func (r *ConsoleRepo) SaveMembership(ctx context.Context, m domain.Membership) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO console_memberships (user_id, merchant_id, role, created_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (user_id, merchant_id) DO UPDATE SET role = EXCLUDED.role`,
		m.UserID, m.MerchantID, m.Role, m.CreatedAt)
	return mapError(err)
}

func (r *ConsoleRepo) DeleteMembership(ctx context.Context, userID, merchantID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM console_memberships WHERE user_id = $1 AND merchant_id = $2`, userID, merchantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// membershipQueries are the two ways memberships are looked up; the column
// is never taken from input.
var membershipQueries = map[string]string{
	"user_id":     `SELECT user_id, merchant_id, role, created_at FROM console_memberships WHERE user_id = $1 ORDER BY created_at`,
	"merchant_id": `SELECT user_id, merchant_id, role, created_at FROM console_memberships WHERE merchant_id = $1 ORDER BY created_at`,
}

func (r *ConsoleRepo) memberships(ctx context.Context, by string, arg string) ([]domain.Membership, error) {
	rows, err := r.db.QueryContext(ctx, membershipQueries[by], arg)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row scanner) (*domain.Membership, error) {
		var m domain.Membership
		err := row.Scan(&m.UserID, &m.MerchantID, &m.Role, &m.CreatedAt)
		return &m, err
	})
}

func (r *ConsoleRepo) Memberships(ctx context.Context, userID string) ([]domain.Membership, error) {
	return r.memberships(ctx, "user_id", userID)
}

func (r *ConsoleRepo) Members(ctx context.Context, merchantID string) ([]domain.Membership, error) {
	return r.memberships(ctx, "merchant_id", merchantID)
}

const sessionColumns = `token_hash, user_id, merchant_id, csrf, verified, expires_at, created_at`

func (r *ConsoleRepo) CreateSession(ctx context.Context, s *domain.Session) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO console_sessions (`+sessionColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		s.TokenHash, s.UserID, s.MerchantID, s.CSRF, s.Verified, s.ExpiresAt, s.CreatedAt)
	return mapError(err)
}

func (r *ConsoleRepo) FindSession(ctx context.Context, tokenHash string) (*domain.Session, error) {
	var s domain.Session
	err := r.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM console_sessions WHERE token_hash = $1`, tokenHash).
		Scan(&s.TokenHash, &s.UserID, &s.MerchantID, &s.CSRF, &s.Verified, &s.ExpiresAt, &s.CreatedAt)
	if err != nil {
		return nil, mapError(err)
	}
	return &s, nil
}

func (r *ConsoleRepo) UpdateSession(ctx context.Context, s *domain.Session) error {
	res, err := r.db.ExecContext(ctx, `UPDATE console_sessions SET merchant_id = $2, verified = $3, expires_at = $4 WHERE token_hash = $1`,
		s.TokenHash, s.MerchantID, s.Verified, s.ExpiresAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (r *ConsoleRepo) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM console_sessions WHERE token_hash = $1`, tokenHash)
	return err
}

func (r *ConsoleRepo) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM console_sessions WHERE user_id = $1`, userID)
	return err
}

func (r *ConsoleRepo) PurgeSessions(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM console_sessions WHERE expires_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const inviteColumns = `token_hash, merchant_id, email, role, invited_by, expires_at, accepted_at, created_at`

func (r *ConsoleRepo) CreateInvite(ctx context.Context, i *domain.Invite) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO console_invites (`+inviteColumns+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		i.TokenHash, i.MerchantID, i.Email, i.Role, i.InvitedBy, i.ExpiresAt, i.AcceptedAt, i.CreatedAt)
	return mapError(err)
}

func scanInvite(row scanner) (*domain.Invite, error) {
	var (
		i        domain.Invite
		accepted sql.NullTime
	)
	if err := row.Scan(&i.TokenHash, &i.MerchantID, &i.Email, &i.Role, &i.InvitedBy, &i.ExpiresAt, &accepted, &i.CreatedAt); err != nil {
		return nil, mapError(err)
	}
	i.AcceptedAt = timePtr(accepted)
	return &i, nil
}

func (r *ConsoleRepo) FindInvite(ctx context.Context, tokenHash string) (*domain.Invite, error) {
	return scanInvite(r.db.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM console_invites WHERE token_hash = $1`, tokenHash))
}

func (r *ConsoleRepo) AcceptInvite(ctx context.Context, tokenHash string, at time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE console_invites SET accepted_at = $2 WHERE token_hash = $1 AND accepted_at IS NULL`, tokenHash, at)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := r.FindInvite(ctx, tokenHash); err != nil {
			return err
		}
		return domain.ErrInvalidTransition
	}
	return nil
}

func (r *ConsoleRepo) Invites(ctx context.Context, merchantID string) ([]domain.Invite, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+inviteColumns+` FROM console_invites WHERE merchant_id = $1 ORDER BY created_at DESC`, merchantID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanInvite)
}
