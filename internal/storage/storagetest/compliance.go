package storagetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// MessageReader lists queued webhooks, to check erasure scrubs them.
type MessageReader interface {
	Find(ctx context.Context, merchantID, id string) (*outbox.Delivery, error)
}

// RunCustomerDataContract checks lookup by normalized email or phone,
// erasure (including queued webhook copies) and retention erasure.
// payments must write events to webhooks' outbox. merchantID must exist and
// have no payments; prefix keeps ids unique.
func RunCustomerDataContract(t *testing.T, payments usecase.PaymentRepository, webhooks MessageReader, merchantID, prefix string) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	mk := func(id string, c domain.Customer, created time.Time, paid bool) *domain.Payment {
		t.Helper()
		p, _ := domain.NewPayment(domain.NewPaymentParams{
			ID: prefix + id, MerchantID: merchantID, OrderID: prefix + id, Provider: domain.ProviderXendit,
			Method: domain.MethodQRIS, Channel: domain.ChannelQRIS, Amount: 1000, Customer: c,
		}, created)
		if paid {
			_, _ = p.TransitionTo(domain.StatusPaid, created) // records an event, queued as a webhook
		}
		if err := payments.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	budi := domain.Customer{Name: "Budi", Email: "Budi@Example.com", Phone: "0812-3456-7890"}
	a := mk("a", budi, now, true)
	mk("b", domain.Customer{Name: "Budi", Phone: "+62 812 3456 7890"}, now, false)
	mk("c", domain.Customer{Name: "Sari", Email: "sari@example.com"}, now, false)
	old := mk("old", domain.Customer{Name: "Lama", Email: "lama@example.com"}, now.Add(-400*24*time.Hour), true)
	oldPending := mk("old_pending", domain.Customer{Name: "Tunggu"}, now.Add(-400*24*time.Hour), false)

	byEmail, err := payments.FindByCustomer(ctx, merchantID, " budi@example.COM ", "")
	if err != nil || len(byEmail) != 1 || byEmail[0].Customer != budi {
		t.Fatalf("by email: %+v, %v", byEmail, err)
	}
	if byPhone, _ := payments.FindByCustomer(ctx, merchantID, "", "6281234567890"); len(byPhone) != 2 {
		t.Fatalf("by phone (two spellings): %d", len(byPhone))
	}
	if none, _ := payments.FindByCustomer(ctx, merchantID, "", ""); len(none) != 0 {
		t.Fatal("empty query matched")
	}
	if other, _ := payments.FindByCustomer(ctx, "someone-else", "budi@example.com", ""); len(other) != 0 {
		t.Fatal("another merchant's payments matched")
	}

	n, err := payments.EraseCustomer(ctx, merchantID, []string{a.ID, prefix + "b", "not-mine"})
	if err != nil || n != 2 {
		t.Fatalf("erase: %d, %v", n, err)
	}
	if got, _ := payments.FindByID(ctx, a.ID); got.Customer != (domain.Customer{}) || got.Amount != 1000 {
		t.Fatalf("customer not erased (or financial data lost): %+v", got)
	}
	if found, _ := payments.FindByCustomer(ctx, merchantID, "budi@example.com", "0812-3456-7890"); len(found) != 0 {
		t.Fatalf("erased customer still found: %d", len(found))
	}
	if webhooks != nil {
		d := findWebhook(t, ctx, webhooks, merchantID, a.ID)
		if strings.Contains(string(d.Payload), "Budi") || strings.Contains(string(d.Payload), "\"customer\"") {
			t.Fatalf("queued webhook still holds customer data: %s", d.Payload)
		}
	}

	n, err = payments.EraseCustomerDataBefore(ctx, now.Add(-365*24*time.Hour), 100)
	if err != nil || n < 1 {
		t.Fatalf("retention: %d, %v", n, err)
	}
	if got, _ := payments.FindByID(ctx, old.ID); got.Customer != (domain.Customer{}) {
		t.Fatal("expired customer data kept")
	}
	if got, _ := payments.FindByID(ctx, oldPending.ID); got.Customer.Name != "Tunggu" {
		t.Fatal("a pending payment's customer was erased")
	}
	if got, _ := payments.FindByID(ctx, prefix+"c"); got.Customer.Email != "sari@example.com" {
		t.Fatal("a recent payment's customer was erased")
	}
}

// findWebhook returns the queued webhook of a payment.
func findWebhook(t *testing.T, ctx context.Context, webhooks MessageReader, merchantID, paymentID string) *outbox.Delivery {
	t.Helper()
	lister, ok := webhooks.(interface {
		List(ctx context.Context, merchantID string, f outbox.ListFilter) ([]outbox.Delivery, error)
	})
	if !ok {
		t.Fatal("webhook store can't list")
	}
	list, err := lister.List(ctx, merchantID, outbox.ListFilter{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		if d.PaymentID == paymentID {
			full, err := webhooks.Find(ctx, merchantID, d.ID)
			if err != nil {
				t.Fatal(err)
			}
			return full
		}
	}
	t.Fatalf("no webhook queued for %s", paymentID)
	return nil
}

// RunAuditContract checks entries are listed per merchant, newest first.
func RunAuditContract(t *testing.T, audit usecase.AuditRepository, merchantID, prefix string) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for i, id := range []string{"a", "b", "c"} {
		if err := audit.Append(ctx, domain.AuditEntry{
			ID: prefix + id, MerchantID: merchantID, Actor: "api_key:k", Action: "POST /v1/payments",
			Target: "/v1/payments", Status: 201, RequestID: "req_" + id, CreatedAt: now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	_ = audit.Append(ctx, domain.AuditEntry{ID: prefix + "other", MerchantID: "other-" + prefix, Actor: "admin", Action: "x", Target: "/", Status: 200, CreatedAt: now})
	page, err := audit.List(ctx, merchantID, 2, "")
	if err != nil || len(page) != 2 || page[0].ID != prefix+"c" || page[0].RequestID != "req_c" || page[0].Status != 201 {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	if next, _ := audit.List(ctx, merchantID, 10, page[1].ID); len(next) != 1 || next[0].ID != prefix+"a" {
		t.Fatalf("second page: %+v", next)
	}
}
