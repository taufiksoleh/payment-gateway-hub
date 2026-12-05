package memory

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

type ConsoleRepo struct {
	mu          sync.RWMutex
	users       map[string]domain.ConsoleUser
	memberships map[[2]string]domain.Membership // (user, merchant)
	sessions    map[string]domain.Session
	invites     map[string]domain.Invite
}

func NewConsoleRepo() *ConsoleRepo {
	return &ConsoleRepo{
		users:       map[string]domain.ConsoleUser{},
		memberships: map[[2]string]domain.Membership{},
		sessions:    map[string]domain.Session{},
		invites:     map[string]domain.Invite{},
	}
}

func (r *ConsoleRepo) CreateUser(_ context.Context, u *domain.ConsoleUser) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, x := range r.users {
		if x.Email == u.Email || x.ID == u.ID {
			return domain.ErrConflict
		}
	}
	r.users[u.ID] = *u
	return nil
}

func (r *ConsoleRepo) UpdateUser(_ context.Context, u *domain.ConsoleUser) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.users[u.ID]; !ok {
		return domain.ErrNotFound
	}
	r.users[u.ID] = *u
	return nil
}

func (r *ConsoleRepo) FindUser(_ context.Context, id string) (*domain.ConsoleUser, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	u, ok := r.users[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &u, nil
}

func (r *ConsoleRepo) FindUserByEmail(_ context.Context, email string) (*domain.ConsoleUser, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, u := range r.users {
		if u.Email == email {
			return &u, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *ConsoleRepo) ListOperators(_ context.Context) ([]domain.ConsoleUser, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.ConsoleUser
	for _, u := range r.users {
		if u.Operator {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b domain.ConsoleUser) int { return strings.Compare(a.Email, b.Email) })
	return out, nil
}

func (r *ConsoleRepo) SaveMembership(_ context.Context, m domain.Membership) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := [2]string{m.UserID, m.MerchantID}
	if old, ok := r.memberships[k]; ok {
		m.CreatedAt = old.CreatedAt
	}
	r.memberships[k] = m
	return nil
}

func (r *ConsoleRepo) DeleteMembership(_ context.Context, userID, merchantID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := [2]string{userID, merchantID}
	if _, ok := r.memberships[k]; !ok {
		return domain.ErrNotFound
	}
	delete(r.memberships, k)
	return nil
}

func (r *ConsoleRepo) filterMemberships(match func(domain.Membership) bool) []domain.Membership {
	var out []domain.Membership
	for _, m := range r.memberships {
		if match(m) {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b domain.Membership) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

func (r *ConsoleRepo) Memberships(_ context.Context, userID string) ([]domain.Membership, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.filterMemberships(func(m domain.Membership) bool { return m.UserID == userID }), nil
}

func (r *ConsoleRepo) Members(_ context.Context, merchantID string) ([]domain.Membership, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.filterMemberships(func(m domain.Membership) bool { return m.MerchantID == merchantID }), nil
}

func (r *ConsoleRepo) CreateSession(_ context.Context, s *domain.Session) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[s.TokenHash] = *s
	return nil
}

func (r *ConsoleRepo) FindSession(_ context.Context, tokenHash string) (*domain.Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.sessions[tokenHash]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &s, nil
}

func (r *ConsoleRepo) UpdateSession(_ context.Context, s *domain.Session) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.sessions[s.TokenHash]; !ok {
		return domain.ErrNotFound
	}
	r.sessions[s.TokenHash] = *s
	return nil
}

func (r *ConsoleRepo) DeleteSession(_ context.Context, tokenHash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sessions, tokenHash)
	return nil
}

func (r *ConsoleRepo) DeleteUserSessions(_ context.Context, userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, s := range r.sessions {
		if s.UserID == userID {
			delete(r.sessions, k)
		}
	}
	return nil
}

func (r *ConsoleRepo) PurgeSessions(_ context.Context, before time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for k, s := range r.sessions {
		if s.ExpiresAt.Before(before) {
			delete(r.sessions, k)
			n++
		}
	}
	return n, nil
}

func (r *ConsoleRepo) CreateInvite(_ context.Context, i *domain.Invite) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.invites[i.TokenHash] = *i
	return nil
}

func (r *ConsoleRepo) FindInvite(_ context.Context, tokenHash string) (*domain.Invite, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	i, ok := r.invites[tokenHash]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &i, nil
}

func (r *ConsoleRepo) AcceptInvite(_ context.Context, tokenHash string, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, ok := r.invites[tokenHash]
	if !ok {
		return domain.ErrNotFound
	}
	if i.AcceptedAt != nil {
		return domain.ErrInvalidTransition
	}
	i.AcceptedAt = &at
	r.invites[tokenHash] = i
	return nil
}

func (r *ConsoleRepo) Invites(_ context.Context, merchantID string) ([]domain.Invite, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []domain.Invite
	for _, i := range r.invites {
		if i.MerchantID == merchantID {
			out = append(out, i)
		}
	}
	slices.SortFunc(out, func(a, b domain.Invite) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}
