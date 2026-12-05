package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/idempotency/idempotencytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/notify"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox/outboxtest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/secret"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/postgres"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/storagetest"
	"github.com/taufiksoleh/payment-gateway-hub/migrations"
)

// Integration test. Runs only when TEST_DATABASE_URL points at a disposable
// database, e.g.:
//
//	make db-up
//	TEST_DATABASE_URL=postgres://hub:hub@localhost:5432/hub?sslmode=disable go test ./internal/storage/postgres/
func TestRepositories(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()

	db, err := postgres.Open(ctx, url, postgres.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, db, migrations.FS); err != nil {
		t.Fatalf("migrate must be re-runnable: %v", err)
	}

	cipher, _ := secret.NewCipher(bytes.Repeat([]byte{1}, 32))
	merchants := postgres.NewMerchantRepo(db)
	creds := postgres.NewCredentialRepo(db, cipher)
	payments := postgres.NewPaymentRepo(db, notify.EncodeEvent, cipher)

	now := time.Now().UTC().Truncate(time.Microsecond)
	suffix := now.Format("150405.000000")

	m, _ := domain.NewMerchant("mch_test_"+suffix, "Toko", "", "whsec", now)
	if err := merchants.Create(ctx, m); err != nil {
		t.Fatal(err)
	}

	t.Run("idempotency store contract", func(t *testing.T) {
		idempotencytest.RunStoreContract(t, postgres.NewIdempotencyStore(db), m.ID)
	})
	if got, err := merchants.FindByID(ctx, m.ID); err != nil || got.Name != "Toko" {
		t.Fatalf("find merchant: %v", err)
	}

	cred := domain.GatewayCredential{
		MerchantID: m.ID, Provider: domain.ProviderMidtrans, Environment: domain.EnvironmentSandbox,
		Secrets: map[string]string{"server_key": "abc"}, CreatedAt: now, UpdatedAt: now,
	}
	if err := creds.Save(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if got, err := creds.Find(ctx, m.ID, domain.ProviderMidtrans); err != nil || got.Secret("server_key") != "abc" {
		t.Fatalf("find credential: %+v %v", got, err)
	}

	p, _ := domain.NewPayment(domain.NewPaymentParams{
		ID: "pay_test_" + suffix, MerchantID: m.ID, OrderID: "order-1",
		Provider: domain.ProviderMidtrans, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 1000,
	}, now)
	p.Action.QRString = "000201..."
	if err := payments.Create(ctx, p); err != nil {
		t.Fatal(err)
	}

	dup := *p
	dup.ID = "pay_dup_" + suffix
	if err := payments.Create(ctx, &dup); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate order id: got %v, want ErrConflict", err)
	}

	stale, _ := payments.FindByID(ctx, p.ID)
	outboxRows := func() []string {
		t.Helper()
		rows, err := db.QueryContext(ctx, `SELECT type FROM webhook_outbox WHERE payment_id = $1 ORDER BY created_at, type`, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var types []string
		for rows.Next() {
			var typ string
			_ = rows.Scan(&typ)
			types = append(types, typ)
		}
		return types
	}

	_, _ = p.TransitionTo(domain.StatusPaid, now)
	_ = p.ReserveRefund(domain.PendingRefund{ID: "rfd_1", Amount: 300, CreatedAt: now.Truncate(time.Microsecond)}, now)
	if err := payments.Update(ctx, p); err != nil {
		t.Fatal(err)
	}
	if p.Version != 2 {
		t.Fatalf("version = %d, want 2", p.Version)
	}

	if got := outboxRows(); len(got) != 1 || got[0] != "payment.paid" {
		t.Fatalf("outbox after update = %v, want [payment.paid] in the same transaction", got)
	}
	if len(p.Events()) != 0 {
		t.Fatal("events not cleared after a successful save")
	}

	// A writer holding the old version must not overwrite "paid", and its
	// event must not be written either (the whole transaction rolls back).
	_, _ = stale.TransitionTo(domain.StatusExpired, now)
	if err := payments.Update(ctx, stale); !errors.Is(err, domain.ErrConcurrentModification) {
		t.Fatalf("stale update: got %v, want ErrConcurrentModification", err)
	}
	if got := outboxRows(); len(got) != 1 {
		t.Fatalf("outbox after stale update = %v, the losing event leaked", got)
	}
	ghost := *p
	ghost.ID = "pay_missing_" + suffix
	if err := payments.Update(ctx, &ghost); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing row: got %v, want ErrNotFound", err)
	}
	got, err := payments.FindByOrderID(ctx, m.ID, "order-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.StatusPaid || got.PaidAt == nil || got.Action.QRString != "000201..." || got.Version != 2 || got.PendingRefundAmount != 300 ||
		len(got.PendingRefunds) != 1 || got.PendingRefunds[0].ID != "rfd_1" {
		t.Fatalf("round trip mismatch: %+v", got)
	}

	t.Run("outbox store contract", func(t *testing.T) {
		outboxtest.RunStoreContract(t, postgres.NewOutboxStore(db), m.ID, p.ID)
	})

	t.Run("outbox backlog contract", func(t *testing.T) {
		outboxtest.RunBacklogContract(t, postgres.NewOutboxStore(db), m.ID, p.ID)
	})

	t.Run("webhook repository contract", func(t *testing.T) {
		// Two fresh merchants with one payment each and no webhooks yet.
		account := func(name string) outboxtest.Account {
			t.Helper()
			mm, _ := domain.NewMerchant("mch_"+name+"_"+suffix, name, "", "whsec", now)
			if err := merchants.Create(ctx, mm); err != nil {
				t.Fatal(err)
			}
			pp, _ := domain.NewPayment(domain.NewPaymentParams{
				ID: "pay_" + name + "_" + suffix, MerchantID: mm.ID, OrderID: "o",
				Provider: domain.ProviderXendit, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 1,
			}, now)
			if err := payments.Create(ctx, pp); err != nil {
				t.Fatal(err)
			}
			return outboxtest.Account{MerchantID: mm.ID, PaymentID: pp.ID}
		}
		outboxtest.RunWebhookRepositoryContract(t, postgres.NewOutboxStore(db), account("a"), account("b"))
	})

	t.Run("payment list contract", func(t *testing.T) {
		fresh := func(name string) string {
			t.Helper()
			mm, _ := domain.NewMerchant("mch_list_"+name+"_"+suffix, name, "", "whsec", now)
			if err := merchants.Create(ctx, mm); err != nil {
				t.Fatal(err)
			}
			return mm.ID
		}
		storagetest.RunPaymentListContract(t, payments, fresh("a"), fresh("b"), "pay_list_"+suffix+"_")
	})

	t.Run("pending refunds contract", func(t *testing.T) {
		storagetest.RunPendingRefundsContract(t, payments, m.ID, "pay_rfd_"+suffix+"_")
	})

	t.Run("customer data contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_cd_"+suffix, "Customers", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunCustomerDataContract(t, payments, postgres.NewOutboxStore(db), mm.ID, "cd_"+strings.ReplaceAll(suffix, ".", "")+"_")
	})

	t.Run("customer data is encrypted in the database", func(t *testing.T) {
		var raw string
		err := db.QueryRowContext(ctx, `SELECT customer_email FROM payments WHERE merchant_id = $1 AND customer_email <> '' LIMIT 1`, "mch_cd_"+suffix).Scan(&raw)
		if err != nil || !strings.HasPrefix(raw, "enc:") || strings.Contains(raw, "@") {
			t.Fatalf("customer_email stored as %q (%v)", raw, err)
		}
	})

	t.Run("console contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_con_"+suffix, "Console", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunConsoleContract(t, postgres.NewConsoleRepo(db, cipher), mm.ID, "con_"+strings.ReplaceAll(suffix, ".", "")+"_")
		if page, err := merchants.List(ctx, 1, ""); err != nil || len(page) != 1 {
			t.Fatalf("merchant list: %d %v", len(page), err)
		}
	})

	t.Run("audit contract", func(t *testing.T) {
		storagetest.RunAuditContract(t, postgres.NewAuditRepo(db), "mch_aud_"+suffix, "aud_"+strings.ReplaceAll(suffix, ".", "")+"_")
	})

	t.Run("saved method contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_spm_"+suffix, "Saved", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunSavedMethodContract(t, postgres.NewSavedMethodRepo(db, cipher), payments, mm.ID, "spm_"+strings.ReplaceAll(suffix, ".", "")+"_")
	})

	t.Run("fee contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_fee_"+suffix, "Fees", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunFeeContract(t, postgres.NewFeeRepo(db), payments, postgres.NewSettlementRepo(db, payments), mm.ID, "fee_"+strings.ReplaceAll(suffix, ".", "")+"_")
	})

	t.Run("link contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_lnk_"+suffix, "Links", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunLinkContract(t, postgres.NewLinkRepo(db), payments, mm.ID, "lnk_"+strings.ReplaceAll(suffix, ".", "")+"_")
	})

	t.Run("settlement contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_stl_"+suffix, "Settle", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunSettlementContract(t, payments, postgres.NewSettlementRepo(db, payments), mm.ID, "stl_"+strings.ReplaceAll(suffix, ".", "")+"_")
	})

	t.Run("routing contract", func(t *testing.T) {
		storagetest.RunRoutingContract(t, postgres.NewRoutingRepo(db), m.ID)
	})

	t.Run("provider attempts round trip", func(t *testing.T) {
		p, _ := domain.NewPayment(domain.NewPaymentParams{
			ID: "pay_attempts_" + suffix, MerchantID: m.ID, OrderID: "attempts-" + suffix,
			Provider: domain.ProviderXendit, Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 1000,
		}, now)
		p.ProviderAttempts = []domain.ProviderAttempt{{Provider: domain.ProviderMidtrans, Error: "http 503", At: now}}
		if err := payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		got, err := payments.FindByID(ctx, p.ID)
		if err != nil || len(got.ProviderAttempts) != 1 || got.ProviderAttempts[0] != p.ProviderAttempts[0] {
			t.Fatalf("got %+v, %v", got.ProviderAttempts, err)
		}
	})

	t.Run("order claims contract", func(t *testing.T) {
		storagetest.RunOrderClaimsContract(t, postgres.NewOrderClaims(db), m.ID, "order-claim-"+suffix)
	})

	t.Run("merchant update", func(t *testing.T) {
		mm := *m
		mm.RequireIdempotencyKey = true
		mm.BrandColor, mm.LogoURL = "#0f62fe", "https://toko.example/logo.png"
		mm.UpdatedAt = now.Add(time.Minute)
		if err := merchants.Update(ctx, &mm); err != nil {
			t.Fatal(err)
		}
		got, err := merchants.FindByID(ctx, m.ID)
		if err != nil || !got.RequireIdempotencyKey || !got.UpdatedAt.Equal(mm.UpdatedAt) || got.BrandColor != "#0f62fe" || got.LogoURL != mm.LogoURL {
			t.Fatalf("got %+v, %v", got, err)
		}
		ghost := mm
		ghost.ID = "mch_missing_" + suffix
		if err := merchants.Update(ctx, &ghost); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("missing merchant: %v", err)
		}
	})

	t.Run("api key contract", func(t *testing.T) {
		mm, _ := domain.NewMerchant("mch_keys_"+suffix, "Keys", "", "whsec", now)
		if err := merchants.Create(ctx, mm); err != nil {
			t.Fatal(err)
		}
		storagetest.RunAPIKeyContract(t, postgres.NewAPIKeyRepo(db), mm.ID, strings.ReplaceAll(suffix, ".", ""))
	})
}

// Several instances starting at once must not race on migrations.
func TestMigrate_ConcurrentInstances(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	admin, err := postgres.Open(ctx, url, postgres.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()

	name := "hub_migrate_" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = admin.ExecContext(ctx, "DROP DATABASE "+name+" WITH (FORCE)") }()

	fresh := strings.Replace(url, "/hub?", "/"+name+"?", 1)
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			db, err := postgres.Open(ctx, fresh, postgres.PoolConfig{})
			if err != nil {
				errs <- err
				return
			}
			defer db.Close()
			errs <- postgres.Migrate(ctx, db, migrations.FS)
		}()
	}
	for i := 0; i < 4; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("instance %d: %v", i, err)
		}
	}
}

// TestRotateKeys rewrites data under a new key and keeps it readable.
func TestRotateKeys(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	db, err := postgres.Open(ctx, url, postgres.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}

	oldKey, newKey := bytes.Repeat([]byte{21}, 32), bytes.Repeat([]byte{22}, 32)
	before, _ := secret.NewCipher(oldKey)
	now := time.Now().UTC().Truncate(time.Microsecond)
	suffix := now.Format("150405.000000")
	m, _ := domain.NewMerchant("mch_rot_"+suffix, "Rotate", "", "whsec", now)
	if err := postgres.NewMerchantRepo(db).Create(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := postgres.NewCredentialRepo(db, before).Save(ctx, domain.GatewayCredential{
		MerchantID: m.ID, Provider: domain.ProviderXendit, Environment: domain.EnvironmentSandbox,
		Secrets: map[string]string{"secret_key": "xnd_x"}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	p, _ := domain.NewPayment(domain.NewPaymentParams{
		ID: "pay_rot_" + suffix, MerchantID: m.ID, OrderID: "rot-" + suffix, Provider: domain.ProviderXendit,
		Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 1000,
		Customer: domain.Customer{Name: "Budi", Email: "Budi@Example.com", Phone: "0812-1111"},
	}, now)
	if err := postgres.NewPaymentRepo(db, notify.EncodeEvent, before).Create(ctx, p); err != nil {
		t.Fatal(err)
	}

	after, _ := secret.NewCipher(newKey, oldKey)
	res, err := postgres.RotateKeys(ctx, db, after)
	if err != nil || res.Credentials < 1 || res.Payments < 1 {
		t.Fatalf("rotate: %+v, %v", res, err)
	}

	onlyNew, _ := secret.NewCipher(newKey) // the old key retired
	payments := postgres.NewPaymentRepo(db, notify.EncodeEvent, onlyNew)
	got, err := payments.FindByID(ctx, p.ID)
	if err != nil || got.Customer != p.Customer {
		t.Fatalf("payment after rotation: %+v, %v", got, err)
	}
	if found, _ := payments.FindByCustomer(ctx, m.ID, "budi@example.com", ""); len(found) != 1 {
		t.Fatalf("lookup hash not recomputed: %d", len(found))
	}
	if c, err := postgres.NewCredentialRepo(db, onlyNew).Find(ctx, m.ID, domain.ProviderXendit); err != nil || c.Secret("secret_key") != "xnd_x" {
		t.Fatalf("credential after rotation: %v", err)
	}
	if res, _ := postgres.RotateKeys(ctx, db, onlyNew); res.Payments != 0 || res.Credentials != 0 {
		t.Fatalf("second rotation rewrote data again: %+v", res)
	}
}
