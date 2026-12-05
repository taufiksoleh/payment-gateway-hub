// Package csvexport writes payments and settlement lines as CSV, the same
// way for the API and the console.
package csvexport

import (
	"strconv"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

var PaymentHeader = []string{
	"id", "order_id", "provider", "provider_ref", "method", "channel", "status", "failure_reason",
	"amount", "refunded_amount", "currency", "created_at", "paid_at",
}

func PaymentRow(p domain.Payment) []string {
	paidAt := ""
	if p.PaidAt != nil {
		paidAt = Time(*p.PaidAt)
	}
	return []string{
		p.ID, Cell(p.OrderID), string(p.Provider), Cell(p.ProviderRef), string(p.Method), string(p.Channel),
		string(p.Status), p.FailureReason, Amount(p.Amount), Amount(p.RefundedAmount), p.Currency,
		Time(p.CreatedAt), paidAt,
	}
}

var LineHeader = []string{
	"id", "batch_id", "provider", "type", "reference", "provider_ref", "gross", "fee", "tax", "net", "settled_at", "payment_id", "status",
}

func LineRow(l domain.SettlementLine) []string {
	return []string{
		l.ID, l.BatchID, string(l.Provider), string(l.Type), Cell(l.Reference), Cell(l.ProviderRef),
		Amount(l.Gross), Amount(l.Fee), Amount(l.Tax), Amount(l.Net), Time(l.SettledAt), l.PaymentID, string(l.Status),
	}
}

// Cell guards text that spreadsheets would run as a formula (CSV injection),
// since order ids and references come from merchants and providers.
func Cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func Amount(v int64) string { return strconv.FormatInt(v, 10) }

// Time writes times in UTC, so exports don't depend on the server's zone.
func Time(t time.Time) string { return t.UTC().Format(time.RFC3339) }
