package storagetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// RunConsoleContract checks console users, memberships, sessions and
// invites. merchantID must exist; prefix keeps ids and emails unique.
func RunConsoleContract(t *testing.T, repo usecase.ConsoleRepository, merchantID, prefix string) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	u := &domain.ConsoleUser{ID: prefix + "u1", Email: prefix + "a@x.example", Name: "A", PasswordHash: "h", TOTPSecret: "JBSWY3DPEHPK3PXP", CreatedAt: now}
	if err := repo.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	dup := *u
	dup.ID = prefix + "u2"
	if err := repo.CreateUser(ctx, &dup); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate email: %v", err)
	}
	got, err := repo.FindUserByEmail(ctx, u.Email)
	if err != nil || got.TOTPSecret != "JBSWY3DPEHPK3PXP" || got.ID != u.ID {
		t.Fatalf("by email: %+v %v", got, err)
	}
	got.Operator, got.Name = true, "B"
	if err := repo.UpdateUser(ctx, got); err != nil {
		t.Fatal(err)
	}
	if ops, _ := repo.ListOperators(ctx); !containsUser(ops, u.ID) {
		t.Fatal("operator not listed")
	}

	if err := repo.SaveMembership(ctx, domain.Membership{UserID: u.ID, MerchantID: merchantID, Role: domain.RoleViewer, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	_ = repo.SaveMembership(ctx, domain.Membership{UserID: u.ID, MerchantID: merchantID, Role: domain.RoleOwner, CreatedAt: now})
	if ms, _ := repo.Memberships(ctx, u.ID); len(ms) != 1 || ms[0].Role != domain.RoleOwner {
		t.Fatalf("memberships: %+v", ms)
	}
	if ms, _ := repo.Members(ctx, merchantID); len(ms) < 1 {
		t.Fatal("members empty")
	}

	s := &domain.Session{TokenHash: prefix + "tok", UserID: u.ID, CSRF: "c", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err := repo.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Verified, s.MerchantID = true, merchantID
	if err := repo.UpdateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.FindSession(ctx, s.TokenHash); err != nil || !got.Verified || got.MerchantID != merchantID || got.CSRF != "c" {
		t.Fatalf("session: %+v %v", got, err)
	}
	old := &domain.Session{TokenHash: prefix + "old", UserID: u.ID, CSRF: "c", ExpiresAt: now.Add(-time.Hour), CreatedAt: now}
	_ = repo.CreateSession(ctx, old)
	if n, _ := repo.PurgeSessions(ctx, now); n < 1 {
		t.Fatal("expired session not purged")
	}
	if err := repo.DeleteUserSessions(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.FindSession(ctx, s.TokenHash); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("session after sign-out everywhere: %v", err)
	}

	inv := &domain.Invite{TokenHash: prefix + "inv", MerchantID: merchantID, Email: "b@x.example", Role: domain.RoleFinance, InvitedBy: u.ID, ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	if err := repo.CreateInvite(ctx, inv); err != nil {
		t.Fatal(err)
	}
	if err := repo.AcceptInvite(ctx, inv.TokenHash, now); err != nil {
		t.Fatal(err)
	}
	if err := repo.AcceptInvite(ctx, inv.TokenHash, now); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("second accept: %v", err)
	}
	if got, _ := repo.FindInvite(ctx, inv.TokenHash); got.AcceptedAt == nil || got.Role != domain.RoleFinance {
		t.Fatalf("invite: %+v", got)
	}
	if err := repo.DeleteMembership(ctx, u.ID, merchantID); err != nil {
		t.Fatal(err)
	}
}

func containsUser(us []domain.ConsoleUser, id string) bool {
	for _, u := range us {
		if u.ID == id {
			return true
		}
	}
	return false
}
