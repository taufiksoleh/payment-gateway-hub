package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/totp"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

const pw = "a long enough password"

func consoleSetup(t *testing.T) (*usecase.ConsoleService, *domain.Merchant, *clock) {
	t.Helper()
	merchants := memory.NewMerchantRepo()
	m, _ := domain.NewMerchant("mch_1", "Toko", "", "whsec", time.Now())
	_ = merchants.Create(context.Background(), m)
	clk := &clock{t: time.Now()}
	return usecase.NewConsoleService(memory.NewConsoleRepo(), merchants, clk.now), m, clk
}

func TestConsole_SignInRolesAndTwoFactor(t *testing.T) {
	svc, m, clk := consoleSetup(t)
	ctx := context.Background()
	u, err := svc.CreateUser(ctx, " Owner@Toko.example ", "Owner", pw, false)
	if err != nil || u.Email != "owner@toko.example" {
		t.Fatalf("create: %+v %v", u, err)
	}
	if _, err := svc.CreateUser(ctx, "owner@toko.example", "Again", pw, false); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("duplicate email: %v", err)
	}
	if _, err := svc.CreateUser(ctx, "x@toko.example", "X", "short", false); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("short password: %v", err)
	}
	_ = svc.AddMember(ctx, u.ID, m.ID, domain.RoleOwner)

	for _, bad := range [][2]string{{"owner@toko.example", "wrong password!!"}, {"nobody@toko.example", pw}} {
		if _, _, err := svc.SignIn(ctx, bad[0], bad[1]); !errors.Is(err, usecase.ErrSignIn) {
			t.Fatalf("bad sign-in %v: %v", bad, err)
		}
	}
	token, sess, err := svc.SignIn(ctx, "OWNER@toko.example", pw)
	if err != nil || !sess.Verified || sess.MerchantID != m.ID {
		t.Fatalf("sign in: %+v %v", sess, err)
	}
	a, err := svc.Resolve(ctx, token)
	if err != nil || a.Role != domain.RoleOwner || !a.Can(domain.PermTeam) || a.Merchant.ID != m.ID {
		t.Fatalf("resolve: %+v %v", a, err)
	}

	// Two-factor: enabling needs a valid code, then sign-in waits for one.
	secret, _ := svc.NewTwoFactorSecret()
	if err := svc.EnableTwoFactor(ctx, u.ID, secret, "000000"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("enable with a wrong code: %v", err)
	}
	code, _ := totp.Code(secret, clk.now())
	if err := svc.EnableTwoFactor(ctx, u.ID, secret, code); err != nil {
		t.Fatal(err)
	}
	token, sess, _ = svc.SignIn(ctx, "owner@toko.example", pw)
	if sess.Verified {
		t.Fatal("two-factor user signed in without a code")
	}
	if err := svc.VerifyTwoFactor(ctx, token, "123456"); err == nil && code != "123456" {
		t.Fatal("wrong code accepted")
	}
	code, _ = totp.Code(secret, clk.now())
	if err := svc.VerifyTwoFactor(ctx, token, code); err != nil {
		t.Fatal(err)
	}
	if a, _ := svc.Resolve(ctx, token); !a.Session.Verified {
		t.Fatal("session not verified after the code")
	}

	clk.advance(usecase.SessionTTL + time.Minute)
	if _, err := svc.Resolve(ctx, token); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expired session: %v", err)
	}
}

func TestConsole_TeamInvitesAndLastOwner(t *testing.T) {
	svc, m, _ := consoleSetup(t)
	ctx := context.Background()
	owner, _ := svc.CreateUser(ctx, "owner@toko.example", "Owner", pw, false)
	_ = svc.AddMember(ctx, owner.ID, m.ID, domain.RoleOwner)
	token, _, _ := svc.SignIn(ctx, "owner@toko.example", pw)
	a, _ := svc.Resolve(ctx, token)

	inviteToken, err := svc.Invite(ctx, a, "finance@toko.example", domain.RoleFinance)
	if err != nil {
		t.Fatal(err)
	}
	session, err := svc.AcceptInvite(ctx, inviteToken, "Finance", pw)
	if err != nil {
		t.Fatal(err)
	}
	fin, _ := svc.Resolve(ctx, session)
	if fin.Role != domain.RoleFinance || !fin.Can(domain.PermRefund) || fin.Can(domain.PermDevelop) || fin.Can(domain.PermTeam) {
		t.Fatalf("finance member: role %s", fin.Role)
	}
	if _, err := svc.AcceptInvite(ctx, inviteToken, "Again", pw); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("invite reused: %v", err)
	}
	members, _, _ := svc.Members(ctx, m.ID)
	if len(members) != 2 {
		t.Fatalf("members: %d", len(members))
	}

	if err := svc.SetRole(ctx, m.ID, owner.ID, domain.RoleViewer); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("demoting the last owner: %v", err)
	}
	if err := svc.RemoveMember(ctx, m.ID, owner.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("removing the last owner: %v", err)
	}
	if err := svc.RemoveMember(ctx, m.ID, fin.User.ID); err != nil {
		t.Fatal(err)
	}
	if a, _ := svc.Resolve(ctx, session); a.Merchant != nil {
		t.Fatal("removed member still works on the merchant")
	}
}

func TestConsole_OperatorsSeeEveryMerchantAsViewers(t *testing.T) {
	svc, m, _ := consoleSetup(t)
	ctx := context.Background()
	_, _ = svc.CreateUser(ctx, "ops@hub.example", "Ops", pw, true)
	token, _, _ := svc.SignIn(ctx, "ops@hub.example", pw)
	if err := svc.SwitchMerchant(ctx, token, m.ID); err != nil {
		t.Fatal(err)
	}
	a, _ := svc.Resolve(ctx, token)
	if a.Role != domain.RoleViewer || a.Can(domain.PermRefund) || !a.Can(domain.PermView) {
		t.Fatalf("operator on a merchant: %s", a.Role)
	}

	_, _ = svc.CreateUser(ctx, "stranger@x.example", "S", pw, false)
	st, _, _ := svc.SignIn(ctx, "stranger@x.example", pw)
	if err := svc.SwitchMerchant(ctx, st, m.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("non-member switched to a merchant: %v", err)
	}
}
