// Package usecase holds the application logic. It depends on the domain and
// on the interfaces in this file; storage and gateways are injected.
package usecase

import (
	"context"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
)

type PaymentRepository interface {
	// Create returns domain.ErrConflict if the merchant already has a payment
	// with the same order id.
	Create(ctx context.Context, p *domain.Payment) error
	// Update returns domain.ErrConcurrentModification if p.Version is stale.
	Update(ctx context.Context, p *domain.Payment) error
	FindByID(ctx context.Context, id string) (*domain.Payment, error)
	FindByOrderID(ctx context.Context, merchantID, orderID string) (*domain.Payment, error)
	FindByStatusToken(ctx context.Context, token string) (*domain.Payment, error)
	// List returns matches ordered by (created_at, id) descending.
	List(ctx context.Context, merchantID string, f PaymentFilter) ([]domain.Payment, error)
	// Stats counts the merchant's payments created in [from, to) by provider
	// and status.
	Stats(ctx context.Context, merchantID string, from, to time.Time) ([]PaymentStats, error)
	// FindByCustomer returns the merchant's payments whose customer has this
	// email or phone (normalized; an empty value matches nothing).
	FindByCustomer(ctx context.Context, merchantID, email, phone string) ([]domain.Payment, error)
	// EraseCustomer removes customer details from the merchant's payments with
	// these ids, including copies in queued webhooks, and returns how many
	// payments it changed.
	EraseCustomer(ctx context.Context, merchantID string, ids []string) (int, error)
	// EraseCustomerDataBefore erases customer details of up to limit finished
	// payments created before the given time, for retention, and returns how
	// many it changed.
	EraseCustomerDataBefore(ctx context.Context, before time.Time, limit int) (int, error)
	// FindByReferences returns the merchant's payments at provider whose id is
	// in ids or whose provider ref is in providerRefs.
	FindByReferences(ctx context.Context, merchantID string, provider domain.Provider, ids, providerRefs []string) ([]domain.Payment, error)
	// ListWithPendingRefunds returns up to limit payments with pending refunds
	// that were last updated before the given time, ordered by id and starting
	// after afterID, so callers can page through all of them.
	ListWithPendingRefunds(ctx context.Context, updatedBefore time.Time, afterID string, limit int) ([]domain.Payment, error)
}

// OrderClaims stops two requests from creating a payment for the same order
// at the same time. A claim lapses at until, so a crashed request can't block
// the order for good.
type OrderClaims interface {
	// Claim returns false if another unexpired claim holds the order.
	Claim(ctx context.Context, merchantID, orderID string, now, until time.Time) (bool, error)
	Release(ctx context.Context, merchantID, orderID string) error
}

// PaymentFilter fields are optional; zero values match everything.
type PaymentFilter struct {
	Status      domain.Status
	Provider    domain.Provider
	Method      domain.Method
	OrderID     string
	LinkID      string
	CreatedFrom time.Time // inclusive
	CreatedTo   time.Time // exclusive
	Limit       int
	Cursor      string // id of the last payment on the previous page
}

type MerchantRepository interface {
	Create(ctx context.Context, m *domain.Merchant) error
	Update(ctx context.Context, m *domain.Merchant) error
	// UpdateSecret stores a new webhook secret.
	UpdateSecret(ctx context.Context, m *domain.Merchant) error
	FindByID(ctx context.Context, id string) (*domain.Merchant, error)
	// List returns merchants ordered by (created_at, id) descending.
	List(ctx context.Context, limit int, cursor string) ([]domain.Merchant, error)
}

// ConsoleRepository stores console users, their memberships, sessions and
// invites.
type ConsoleRepository interface {
	CreateUser(ctx context.Context, u *domain.ConsoleUser) error // ErrConflict for a taken email
	UpdateUser(ctx context.Context, u *domain.ConsoleUser) error
	FindUser(ctx context.Context, id string) (*domain.ConsoleUser, error)
	FindUserByEmail(ctx context.Context, email string) (*domain.ConsoleUser, error)
	ListOperators(ctx context.Context) ([]domain.ConsoleUser, error)

	SaveMembership(ctx context.Context, m domain.Membership) error // inserts or changes the role
	DeleteMembership(ctx context.Context, userID, merchantID string) error
	Memberships(ctx context.Context, userID string) ([]domain.Membership, error)
	Members(ctx context.Context, merchantID string) ([]domain.Membership, error)

	CreateSession(ctx context.Context, s *domain.Session) error
	FindSession(ctx context.Context, tokenHash string) (*domain.Session, error)
	UpdateSession(ctx context.Context, s *domain.Session) error
	DeleteSession(ctx context.Context, tokenHash string) error
	DeleteUserSessions(ctx context.Context, userID string) error
	PurgeSessions(ctx context.Context, before time.Time) (int64, error)

	CreateInvite(ctx context.Context, i *domain.Invite) error
	FindInvite(ctx context.Context, tokenHash string) (*domain.Invite, error)
	AcceptInvite(ctx context.Context, tokenHash string, at time.Time) error // ErrInvalidTransition if used
	Invites(ctx context.Context, merchantID string) ([]domain.Invite, error)
}

// APIKeyRepository must serialize Rotate and Revoke per merchant.
type APIKeyRepository interface {
	Create(ctx context.Context, k *domain.APIKey) error
	FindByHash(ctx context.Context, hash string) (*domain.APIKey, error)
	List(ctx context.Context, merchantID string) ([]domain.APIKey, error)
	// Rotate stores newKey and caps the expiry of the merchant's other usable
	// keys at othersExpireAt.
	Rotate(ctx context.Context, newKey *domain.APIKey, othersExpireAt time.Time) error
	// Revoke returns ErrLastAPIKey for the merchant's last usable key.
	Revoke(ctx context.Context, merchantID, keyID string, at time.Time) error
	RevokeAllExcept(ctx context.Context, merchantID, keepID string, at time.Time) (int, error)
	TouchLastUsed(ctx context.Context, keyID string, at time.Time) error
}

// CredentialRepository implementations encrypt secrets at rest.
type CredentialRepository interface {
	// Save inserts or replaces the credential for (merchant, provider).
	Save(ctx context.Context, c domain.GatewayCredential) error
	Find(ctx context.Context, merchantID string, p domain.Provider) (*domain.GatewayCredential, error)
	List(ctx context.Context, merchantID string) ([]domain.GatewayCredential, error)
	Delete(ctx context.Context, merchantID string, p domain.Provider) error
}

// SettlementRepository stores imported settlement reports and answers the
// questions reconciliation asks of them.
type SettlementRepository interface {
	// Import saves the batch and those lines whose Key wasn't imported
	// before, in one transaction, fills the batch's counters and returns the
	// lines it saved.
	Import(ctx context.Context, b *domain.SettlementBatch, lines []domain.SettlementLine) ([]domain.SettlementLine, error)
	// ListLines returns matches ordered by (settled_at, id) descending.
	ListLines(ctx context.Context, merchantID string, f SettlementLineFilter) ([]domain.SettlementLine, error)
	Aggregate(ctx context.Context, merchantID string, f ReconciliationFilter) (SettlementAggregate, error)
	// ListUnsettled returns up to limit unsettled payments, oldest first.
	ListUnsettled(ctx context.Context, merchantID string, f ReconciliationFilter, limit int) ([]domain.Payment, error)
	// ListFeeMismatches returns up to limit matched payment lines settled in
	// the period whose fee plus tax differs from the payment's estimate.
	ListFeeMismatches(ctx context.Context, merchantID string, f ReconciliationFilter, limit int) ([]FeeMismatch, error)
	// FeeReport totals payments paid in the period by provider and method.
	FeeReport(ctx context.Context, merchantID string, f ReconciliationFilter) ([]FeeReportRow, error)
}

// PaymentStats counts one provider's payments in one status.
type PaymentStats struct {
	Provider domain.Provider
	Status   domain.Status
	Count    int64
	Amount   int64
}

// FeeMismatch is a settlement line charged differently than the merchant's
// fee schedule predicted.
type FeeMismatch struct {
	Line     domain.SettlementLine
	Expected int64
}

// FeeReportRow totals one provider and method.
type FeeReportRow struct {
	Provider      domain.Provider
	Method        domain.Method
	Payments      int64
	Amount        int64
	EstimatedFees int64 // payments with an estimate
	Unestimated   int64 // payments without one
	SettledFees   int64 // fee plus tax on matched payment lines
	SettledCount  int64
}

// SettlementLineFilter fields are optional; zero values match everything.
type SettlementLineFilter struct {
	Provider    domain.Provider
	Status      domain.MatchStatus
	Types       []domain.SettlementType
	BatchID     string
	SettledFrom time.Time // inclusive
	SettledTo   time.Time // exclusive
	Limit       int
	Cursor      string // id of the last line on the previous page
}

// ReconciliationFilter selects a period: payments paid and lines settled in
// [From, To). A payment counts as unsettled when it was paid in
// [From, UnsettledBefore) and no payment line names it.
type ReconciliationFilter struct {
	Provider        domain.Provider // optional
	From, To        time.Time
	UnsettledBefore time.Time
}

type SettlementTotals struct {
	Count, Gross, Fee, Tax, Net int64
}

func (t *SettlementTotals) add(o SettlementTotals) {
	t.Count += o.Count
	t.Gross += o.Gross
	t.Fee += o.Fee
	t.Tax += o.Tax
	t.Net += o.Net
}

// SettlementGroup totals the lines of one type and match status.
type SettlementGroup struct {
	Type   domain.SettlementType
	Status domain.MatchStatus
	Totals SettlementTotals
}

type SettlementAggregate struct {
	PaidCount     int64
	PaidAmount    int64
	Unsettled     int64
	FeeMismatched int64
	Groups        []SettlementGroup
}

// LinkRepository stores payment links. Payments and PaidAt are derived from
// the link's payments when a link is read.
type LinkRepository interface {
	Create(ctx context.Context, l *domain.PaymentLink) error
	FindByID(ctx context.Context, id string) (*domain.PaymentLink, error)
	// List returns links ordered by (created_at, id) descending.
	List(ctx context.Context, merchantID string, limit int, cursor string) ([]domain.PaymentLink, error)
	// Deactivate returns domain.ErrNotFound for another merchant's link.
	Deactivate(ctx context.Context, merchantID, id string, at time.Time) error
}

// FeeRepository stores each merchant's fee schedules, one per provider.
type FeeRepository interface {
	List(ctx context.Context, merchantID string) ([]domain.FeeSchedule, error)
	Save(ctx context.Context, merchantID string, s domain.FeeSchedule) error
	// Delete returns domain.ErrNotFound when there is no schedule.
	Delete(ctx context.Context, merchantID string, p domain.Provider) error
}

// SavedMethodRepository stores customers' saved payment methods.
type SavedMethodRepository interface {
	Create(ctx context.Context, m *domain.SavedMethod) error
	FindByID(ctx context.Context, id string) (*domain.SavedMethod, error)
	// List returns methods ordered by (created_at, id) descending, all
	// customers' when customerRef is empty.
	List(ctx context.Context, merchantID, customerRef string, limit int, cursor string) ([]domain.SavedMethod, error)
	// Revoke returns domain.ErrNotFound for another merchant's method.
	Revoke(ctx context.Context, merchantID, id string, at time.Time) error
}

// AuditRepository appends to and reads the audit log.
type AuditRepository interface {
	Append(ctx context.Context, e domain.AuditEntry) error
	// List returns a merchant's entries ordered by (created_at, id) descending.
	List(ctx context.Context, merchantID string, limit int, cursor string) ([]domain.AuditEntry, error)
}

// RoutingRepository stores each merchant's routing rules.
type RoutingRepository interface {
	// Find returns an empty Routing when the merchant has saved none.
	Find(ctx context.Context, merchantID string) (domain.Routing, error)
	Save(ctx context.Context, merchantID string, r domain.Routing) error
}

// ProviderKey identifies one provider channel for health tracking: an outage
// often hits one channel (QRIS) and not the others.
type ProviderKey struct {
	Provider domain.Provider
	Method   domain.Method
	Channel  domain.Channel
}

// ProviderHealth is a circuit breaker per provider channel.
type ProviderHealth interface {
	// Allow is false while the channel's circuit is open.
	Allow(key ProviderKey, now time.Time) bool
	Record(key ProviderKey, ok bool, now time.Time)
	Snapshot(now time.Time) []circuit.Status[ProviderKey]
}

type GatewayResolver interface {
	Get(p domain.Provider) (gateway.Gateway, error)
}

// WebhookRepository is the merchant-facing view of the outbox. Another
// merchant's message is reported as domain.ErrNotFound.
type WebhookRepository interface {
	List(ctx context.Context, merchantID string, f outbox.ListFilter) ([]outbox.Delivery, error)
	Find(ctx context.Context, merchantID, id string) (*outbox.Delivery, error)
	// Replay returns domain.ErrInvalidTransition if the message is not dead.
	Replay(ctx context.Context, merchantID, id string, at time.Time) error
	ReplayAllDead(ctx context.Context, merchantID string, at time.Time) (int64, error)
}
