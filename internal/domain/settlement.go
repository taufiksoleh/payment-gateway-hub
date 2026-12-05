package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// SettlementType says what a settlement line moved money for.
type SettlementType string

const (
	SettlementPayment    SettlementType = "payment"
	SettlementRefund     SettlementType = "refund"
	SettlementFee        SettlementType = "fee" // a charge not tied to one payment
	SettlementAdjustment SettlementType = "adjustment"
)

func (t SettlementType) Valid() bool {
	switch t {
	case SettlementPayment, SettlementRefund, SettlementFee, SettlementAdjustment:
		return true
	}
	return false
}

// MatchStatus is how a settlement line relates to the hub's payments.
type MatchStatus string

const (
	MatchMatched        MatchStatus = "matched"
	MatchUnmatched      MatchStatus = "unmatched"       // no payment with this reference
	MatchAmountMismatch MatchStatus = "amount_mismatch" // the payment exists but its amount differs
)

// SettlementLine is one row of a provider's settlement report: money the
// provider paid out (or took back) for a payment, refund or fee.
type SettlementLine struct {
	ID         string
	MerchantID string
	BatchID    string
	Provider   Provider
	Type       SettlementType

	// Reference is the order reference the provider was given, which for
	// payments made through the hub is the hub's payment id. ProviderRef is
	// the provider's own transaction id. Either is enough to match.
	Reference   string
	ProviderRef string

	Gross     int64 // negative for money taken back, such as refunds
	Fee       int64 // provider fee, as a positive amount
	Tax       int64 // tax on the fee, as a positive amount
	Net       int64 // what reached the merchant: Gross - Fee - Tax unless the report says otherwise
	SettledAt time.Time

	PaymentID string // set once matched
	Status    MatchStatus
}

// Key identifies the line across imports, so uploading the same report twice
// doesn't count its money twice.
func (l SettlementLine) Key() string {
	parts := []string{
		string(l.Provider), string(l.Type), l.Reference, l.ProviderRef,
		strconv.FormatInt(l.Gross, 10), strconv.FormatInt(l.Fee, 10),
		l.SettledAt.UTC().Format(time.RFC3339Nano),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// References reports whether the line names payment p.
func (l SettlementLine) References(p Payment) bool {
	return p.Provider == l.Provider &&
		((l.Reference != "" && l.Reference == p.ID) || (l.ProviderRef != "" && l.ProviderRef == p.ProviderRef))
}

// Match links the line to p, or marks it unmatched when p is nil. A payment
// line must carry the payment's full amount; refunds and other lines only
// need to name the payment.
func (l *SettlementLine) Match(p *Payment) {
	if p == nil {
		l.PaymentID, l.Status = "", MatchUnmatched
		return
	}
	l.PaymentID, l.Status = p.ID, MatchMatched
	if l.Type == SettlementPayment && l.Gross != p.Amount {
		l.Status = MatchAmountMismatch
	}
}

// SettlementBatch is one imported report.
type SettlementBatch struct {
	ID         string
	MerchantID string
	Provider   Provider
	Filename   string
	ImportedAt time.Time

	Lines      int // rows in the report
	Imported   int // rows not seen in an earlier import
	Matched    int // of the imported rows
	Unmatched  int
	Mismatched int
}

// Count fills the batch's counters from the lines actually imported.
func (b *SettlementBatch) Count(imported []SettlementLine) {
	b.Imported, b.Matched, b.Unmatched, b.Mismatched = len(imported), 0, 0, 0
	for _, l := range imported {
		switch l.Status {
		case MatchMatched:
			b.Matched++
		case MatchAmountMismatch:
			b.Mismatched++
		default:
			b.Unmatched++
		}
	}
}
