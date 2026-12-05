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
	// List returns matches ordered by (created_at, id) descending.
	List(ctx context.Context, merchantID string, f PaymentFilter) ([]domain.Payment, error)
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
	CreatedFrom time.Time // inclusive
	CreatedTo   time.Time // exclusive
	Limit       int
	Cursor      string // id of the last payment on the previous page
}

type MerchantRepository interface {
	Create(ctx context.Context, m *domain.Merchant) error
	Update(ctx context.Context, m *domain.Merchant) error
	FindByID(ctx context.Context, id string) (*domain.Merchant, error)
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
