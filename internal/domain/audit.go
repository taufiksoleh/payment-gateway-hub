package domain

import "time"

// AuditEntry records one change: who made it, what it was and when. It holds
// no request bodies, so no secrets or customer data.
type AuditEntry struct {
	ID         string
	MerchantID string // empty for operator actions not tied to one merchant
	Actor      string // "api_key:key_…", "admin", "console:<user id>"
	Action     string // the route, e.g. "POST /v1/payments/{id}/refunds"
	Target     string // the path acted on
	Status     int
	RequestID  string
	CreatedAt  time.Time
}
