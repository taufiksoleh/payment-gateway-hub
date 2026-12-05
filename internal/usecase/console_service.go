package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/id"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/password"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/totp"
)

const (
	SessionTTL = 12 * time.Hour
	inviteTTL  = 7 * 24 * time.Hour
)

// ErrSignIn is the one error a failed sign-in gives, whatever failed, so it
// doesn't reveal which emails have accounts.
var ErrSignIn = fmt.Errorf("%w: wrong email or password", domain.ErrUnauthorized)

// dummyHash is checked when an email has no account, so that sign-in takes
// as long either way.
var dummyHash, _ = password.Hash("not-a-real-password-0000")

// ConsoleService signs people in to the web console and manages teams.
type ConsoleService struct {
	repo      ConsoleRepository
	merchants MerchantRepository
	now       func() time.Time
}

func NewConsoleService(repo ConsoleRepository, merchants MerchantRepository, now func() time.Time) *ConsoleService {
	if now == nil {
		now = time.Now
	}
	return &ConsoleService{repo: repo, merchants: merchants, now: now}
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func normalizeEmail(email string) (string, error) {
	e := domain.NormalizeEmail(email)
	if !strings.Contains(e, "@") || len(e) > 254 {
		return "", domain.Invalid("email", "must be an email address")
	}
	return e, nil
}

// CreateUser adds a person. Operators run the hub; others need a membership.
func (s *ConsoleService) CreateUser(ctx context.Context, email, name, pw string, operator bool) (*domain.ConsoleUser, error) {
	e, err := normalizeEmail(email)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, domain.Invalid("name", "is required")
	}
	hash, err := password.Hash(pw)
	if err != nil {
		return nil, domain.Invalid("password", err.Error())
	}
	u := &domain.ConsoleUser{ID: id.New("usr"), Email: e, Name: strings.TrimSpace(name), PasswordHash: hash, Operator: operator, CreatedAt: s.now()}
	if err := s.repo.CreateUser(ctx, u); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return nil, domain.Invalid("email", "already has an account")
		}
		return nil, err
	}
	return u, nil
}

// AddMember gives a user a role at a merchant.
func (s *ConsoleService) AddMember(ctx context.Context, userID, merchantID string, role domain.Role) error {
	if !role.Valid() {
		return domain.Invalid("role", "must be owner, developer, finance or viewer")
	}
	if _, err := s.merchants.FindByID(ctx, merchantID); err != nil {
		return err
	}
	return s.repo.SaveMembership(ctx, domain.Membership{UserID: userID, MerchantID: merchantID, Role: role, CreatedAt: s.now()})
}

// SignIn checks email and password and opens a session. The session is
// verified at once unless the user has two-factor sign-in, which then needs
// VerifyTwoFactor. It returns the cookie token.
func (s *ConsoleService) SignIn(ctx context.Context, email, pw string) (string, *domain.Session, error) {
	u, err := s.repo.FindUserByEmail(ctx, domain.NormalizeEmail(email))
	if err != nil {
		_, _ = password.Verify(dummyHash, pw)
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil, ErrSignIn
		}
		return "", nil, err
	}
	if ok, err := password.Verify(u.PasswordHash, pw); err != nil || !ok {
		return "", nil, ErrSignIn
	}
	token := id.Secret("cs")
	sess := &domain.Session{
		TokenHash: hashToken(token), UserID: u.ID, CSRF: id.Secret("csrf"), Verified: u.TOTPSecret == "",
		ExpiresAt: s.now().Add(SessionTTL), CreatedAt: s.now(),
	}
	if ms, err := s.repo.Memberships(ctx, u.ID); err == nil && len(ms) > 0 {
		sess.MerchantID = ms[0].MerchantID
	}
	if err := s.repo.CreateSession(ctx, sess); err != nil {
		return "", nil, err
	}
	return token, sess, nil
}

// VerifyTwoFactor completes sign-in with an authenticator code.
func (s *ConsoleService) VerifyTwoFactor(ctx context.Context, token, code string) error {
	sess, u, err := s.load(ctx, token)
	if err != nil {
		return err
	}
	if !totp.Verify(u.TOTPSecret, code, s.now()) {
		return domain.Invalid("code", "is not the current code from your authenticator app")
	}
	sess.Verified = true
	return s.repo.UpdateSession(ctx, sess)
}

// Actor is a signed-in person and what they may do for the merchant they
// are working on.
type Actor struct {
	Session     *domain.Session
	User        *domain.ConsoleUser
	Merchant    *domain.Merchant // nil when not working on a merchant
	Role        domain.Role      // at Merchant; operators without a membership see it as viewers
	Memberships []domain.Membership
	// Teams are the merchants of Memberships, loaded when there is more
	// than one to switch between.
	Teams []domain.Merchant
}

// Can reports whether the actor may do p for the current merchant.
func (a *Actor) Can(p domain.Permission) bool {
	return a.Merchant != nil && a.Role.Can(p)
}

func (s *ConsoleService) load(ctx context.Context, token string) (*domain.Session, *domain.ConsoleUser, error) {
	if token == "" {
		return nil, nil, domain.ErrUnauthorized
	}
	sess, err := s.repo.FindSession(ctx, hashToken(token))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil, domain.ErrUnauthorized
	}
	if err != nil {
		return nil, nil, err
	}
	if !s.now().Before(sess.ExpiresAt) {
		_ = s.repo.DeleteSession(ctx, sess.TokenHash)
		return nil, nil, domain.ErrUnauthorized
	}
	u, err := s.repo.FindUser(ctx, sess.UserID)
	if err != nil {
		return nil, nil, domain.ErrUnauthorized
	}
	return sess, u, nil
}

// Resolve returns the actor behind a session token. A session still waiting
// for its two-factor code resolves with Session.Verified false.
func (s *ConsoleService) Resolve(ctx context.Context, token string) (*Actor, error) {
	sess, u, err := s.load(ctx, token)
	if err != nil {
		return nil, err
	}
	a := &Actor{Session: sess, User: u}
	if a.Memberships, err = s.repo.Memberships(ctx, u.ID); err != nil {
		return nil, err
	}
	if len(a.Memberships) > 1 {
		for _, m := range a.Memberships {
			if mer, err := s.merchants.FindByID(ctx, m.MerchantID); err == nil {
				a.Teams = append(a.Teams, *mer)
			}
		}
	}
	if sess.MerchantID == "" {
		return a, nil
	}
	for _, m := range a.Memberships {
		if m.MerchantID == sess.MerchantID {
			a.Role = m.Role
		}
	}
	if a.Role == "" && u.Operator {
		a.Role = domain.RoleViewer
	}
	if a.Role != "" {
		if a.Merchant, err = s.merchants.FindByID(ctx, sess.MerchantID); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// SwitchMerchant changes the merchant a session works on; operators may pick
// any merchant.
func (s *ConsoleService) SwitchMerchant(ctx context.Context, token, merchantID string) error {
	sess, u, err := s.load(ctx, token)
	if err != nil {
		return err
	}
	allowed := u.Operator
	ms, err := s.repo.Memberships(ctx, u.ID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		allowed = allowed || m.MerchantID == merchantID
	}
	if !allowed {
		return domain.ErrNotFound
	}
	if _, err := s.merchants.FindByID(ctx, merchantID); err != nil {
		return err
	}
	sess.MerchantID = merchantID
	return s.repo.UpdateSession(ctx, sess)
}

func (s *ConsoleService) SignOut(ctx context.Context, token string) error {
	return s.repo.DeleteSession(ctx, hashToken(token))
}

// Member is a membership with its user.
type Member struct {
	User domain.ConsoleUser
	Role domain.Role
}

func (s *ConsoleService) Members(ctx context.Context, merchantID string) ([]Member, []domain.Invite, error) {
	ms, err := s.repo.Members(ctx, merchantID)
	if err != nil {
		return nil, nil, err
	}
	var out []Member
	for _, m := range ms {
		u, err := s.repo.FindUser(ctx, m.UserID)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, Member{User: *u, Role: m.Role})
	}
	invites, err := s.repo.Invites(ctx, merchantID)
	return out, invites, err
}

// Invite creates a link that lets the invitee join with role. It returns the
// token for the link; there is no email delivery, so the inviter shares it.
func (s *ConsoleService) Invite(ctx context.Context, by *Actor, email string, role domain.Role) (string, error) {
	return s.InviteTo(ctx, by.Merchant.ID, by.User.ID, email, role)
}

// InviteTo invites someone to merchantID's team; invitedBy is a user id, or
// empty when the admin API invites.
func (s *ConsoleService) InviteTo(ctx context.Context, merchantID, invitedBy, email string, role domain.Role) (string, error) {
	if _, err := s.merchants.FindByID(ctx, merchantID); err != nil {
		return "", err
	}
	e, err := normalizeEmail(email)
	if err != nil {
		return "", err
	}
	if !role.Valid() {
		return "", domain.Invalid("role", "must be owner, developer, finance or viewer")
	}
	token := id.Secret("inv")
	err = s.repo.CreateInvite(ctx, &domain.Invite{
		TokenHash: hashToken(token), MerchantID: merchantID, Email: e, Role: role, InvitedBy: invitedBy,
		ExpiresAt: s.now().Add(inviteTTL), CreatedAt: s.now(),
	})
	return token, err
}

// FindInvite returns an open invite, for the accept page.
func (s *ConsoleService) FindInvite(ctx context.Context, token string) (*domain.Invite, *domain.Merchant, error) {
	inv, err := s.repo.FindInvite(ctx, hashToken(token))
	if err != nil {
		return nil, nil, err
	}
	if inv.AcceptedAt != nil || !s.now().Before(inv.ExpiresAt) {
		return nil, nil, fmt.Errorf("%w: the invite was used or has expired", domain.ErrInvalidTransition)
	}
	m, err := s.merchants.FindByID(ctx, inv.MerchantID)
	return inv, m, err
}

// AcceptInvite joins the invitee to the team: as a new user with name and
// password, or, if the email has an account, after checking its password.
// It signs the user in and returns the session token.
func (s *ConsoleService) AcceptInvite(ctx context.Context, token, name, pw string) (string, error) {
	inv, _, err := s.FindInvite(ctx, token)
	if err != nil {
		return "", err
	}
	u, err := s.repo.FindUserByEmail(ctx, inv.Email)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		if u, err = s.CreateUser(ctx, inv.Email, name, pw, false); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	default:
		if ok, _ := password.Verify(u.PasswordHash, pw); !ok {
			return "", domain.Invalid("password", "is not this account's password")
		}
	}
	if err := s.repo.AcceptInvite(ctx, inv.TokenHash, s.now()); err != nil {
		return "", err
	}
	if err := s.AddMember(ctx, u.ID, inv.MerchantID, inv.Role); err != nil {
		return "", err
	}
	tok, _, err := s.SignIn(ctx, inv.Email, pw)
	if err != nil {
		return "", err
	}
	if err := s.SwitchMerchant(ctx, tok, inv.MerchantID); err != nil {
		return "", err
	}
	return tok, nil
}

// SetRole changes a member's role, keeping at least one owner.
func (s *ConsoleService) SetRole(ctx context.Context, merchantID, userID string, role domain.Role) error {
	if !role.Valid() {
		return domain.Invalid("role", "must be owner, developer, finance or viewer")
	}
	if role != domain.RoleOwner {
		if err := s.keepAnOwner(ctx, merchantID, userID); err != nil {
			return err
		}
	}
	return s.repo.SaveMembership(ctx, domain.Membership{UserID: userID, MerchantID: merchantID, Role: role, CreatedAt: s.now()})
}

// RemoveMember takes a user off the team, keeping at least one owner.
func (s *ConsoleService) RemoveMember(ctx context.Context, merchantID, userID string) error {
	if err := s.keepAnOwner(ctx, merchantID, userID); err != nil {
		return err
	}
	return s.repo.DeleteMembership(ctx, userID, merchantID)
}

func (s *ConsoleService) keepAnOwner(ctx context.Context, merchantID, leaving string) error {
	ms, err := s.repo.Members(ctx, merchantID)
	if err != nil {
		return err
	}
	owners := 0
	for _, m := range ms {
		if m.Role == domain.RoleOwner && m.UserID != leaving {
			owners++
		}
	}
	if owners == 0 {
		return fmt.Errorf("%w: a team needs at least one owner", domain.ErrConflict)
	}
	return nil
}

// NewTwoFactorSecret starts two-factor setup; nothing is stored until
// EnableTwoFactor confirms a code.
func (s *ConsoleService) NewTwoFactorSecret() (string, error) { return totp.NewSecret() }

// EnableTwoFactor stores the secret once the user proves their app has it.
func (s *ConsoleService) EnableTwoFactor(ctx context.Context, userID, secret, code string) error {
	if !totp.Verify(secret, code, s.now()) {
		return domain.Invalid("code", "doesn't match: scan the code again and enter the current 6 digits")
	}
	u, err := s.repo.FindUser(ctx, userID)
	if err != nil {
		return err
	}
	u.TOTPSecret = secret
	return s.repo.UpdateUser(ctx, u)
}

// DisableTwoFactor needs a current code.
func (s *ConsoleService) DisableTwoFactor(ctx context.Context, userID, code string) error {
	u, err := s.repo.FindUser(ctx, userID)
	if err != nil {
		return err
	}
	if u.TOTPSecret == "" || !totp.Verify(u.TOTPSecret, code, s.now()) {
		return domain.Invalid("code", "is not the current code from your authenticator app")
	}
	u.TOTPSecret = ""
	return s.repo.UpdateUser(ctx, u)
}

// ChangePassword signs the user out everywhere else.
func (s *ConsoleService) ChangePassword(ctx context.Context, a *Actor, current, next string) error {
	if ok, _ := password.Verify(a.User.PasswordHash, current); !ok {
		return domain.Invalid("current_password", "is wrong")
	}
	hash, err := password.Hash(next)
	if err != nil {
		return domain.Invalid("new_password", err.Error())
	}
	u := *a.User
	u.PasswordHash = hash
	if err := s.repo.UpdateUser(ctx, &u); err != nil {
		return err
	}
	if err := s.repo.DeleteUserSessions(ctx, u.ID); err != nil {
		return err
	}
	return s.repo.CreateSession(ctx, a.Session) // keep this browser signed in
}

func (s *ConsoleService) Operators(ctx context.Context) ([]domain.ConsoleUser, error) {
	return s.repo.ListOperators(ctx)
}

func (s *ConsoleService) Merchants(ctx context.Context, limit int, cursor string) ([]domain.Merchant, string, error) {
	size, err := pageSize(limit)
	if err != nil {
		return nil, "", err
	}
	ms, err := s.merchants.List(ctx, size+1, cursor)
	if err != nil {
		return nil, "", err
	}
	page, next := cutPage(ms, size, func(m domain.Merchant) string { return m.ID })
	return page, next, nil
}

// PurgeSessions deletes expired sessions.
func (s *ConsoleService) PurgeSessions(ctx context.Context) (int64, error) {
	return s.repo.PurgeSessions(ctx, s.now())
}
