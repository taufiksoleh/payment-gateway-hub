package domain

import "time"

// SavedMethod is a customer's payment method kept at the provider for later
// charges without the customer: subscriptions, instalments, top-ups. It
// becomes usable once the payment that saved it is paid, which is when the
// customer authorized it.
type SavedMethod struct {
	ID              string
	MerchantID      string
	CustomerRef     string // the merchant's own id for the customer
	Provider        Provider
	Method          Method
	Channel         Channel
	Token           string // the provider's id; never shown to merchants
	SourcePaymentID string // the payment that saved it
	RevokedAt       *time.Time
	CreatedAt       time.Time
}

type SavedMethodStatus string

const (
	SavedMethodPending SavedMethodStatus = "pending" // the saving payment isn't paid yet
	SavedMethodActive  SavedMethodStatus = "active"
	SavedMethodRevoked SavedMethodStatus = "revoked"
)

// Status needs the saving payment's status.
func (m SavedMethod) Status(source Status) SavedMethodStatus {
	switch {
	case m.RevokedAt != nil:
		return SavedMethodRevoked
	case source == StatusPaid || source == StatusPartiallyRefunded || source == StatusRefunded:
		return SavedMethodActive
	default:
		return SavedMethodPending
	}
}

// CanSaveMethod reports whether a payment method can be kept for later
// charges: wallets and cards can; transfers, QR codes and counters are paid
// by the customer each time.
func CanSaveMethod(m Method) bool {
	return m == MethodEWallet || m == MethodCard
}
