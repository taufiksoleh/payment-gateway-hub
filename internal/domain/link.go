package domain

import (
	"fmt"
	"strings"
	"time"
)

// Bounds for payment links.
const (
	MaxLinkChannels    = 20
	MaxLinkDescription = 255
	// Customers enter the amount of an open-amount link within these bounds.
	MinOpenAmount = 1_000
	MaxOpenAmount = 100_000_000
)

// PaymentChannel is a way to pay offered on a payment link.
type PaymentChannel struct {
	Method  Method
	Channel Channel
}

// PaymentLink is a shareable URL that opens the hub's checkout page, for
// merchants without a checkout of their own (selling over WhatsApp, say).
type PaymentLink struct {
	ID          string // also the URL slug: random and unguessable
	MerchantID  string
	Amount      int64 // zero: the customer enters it
	Description string
	Channels    []PaymentChannel
	Provider    Provider // empty: routing decides
	SingleUse   bool     // closes once a payment through it is paid
	ExpiresAt   time.Time
	// SuggestCheapest marks, on the checkout page, the channel that costs the
	// merchant least under its fee schedules (such as zero-MDR QRIS).
	SuggestCheapest bool

	Payments      int        // payments started through the link
	PaidAt        *time.Time // set when a single-use link is paid
	DeactivatedAt *time.Time
	CreatedAt     time.Time
}

type LinkStatus string

const (
	LinkActive      LinkStatus = "active"
	LinkCompleted   LinkStatus = "completed" // a single-use link was paid
	LinkExpired     LinkStatus = "expired"
	LinkDeactivated LinkStatus = "deactivated"
)

func (l PaymentLink) Status(now time.Time) LinkStatus {
	switch {
	case l.DeactivatedAt != nil:
		return LinkDeactivated
	case l.SingleUse && l.PaidAt != nil:
		return LinkCompleted
	case !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt):
		return LinkExpired
	default:
		return LinkActive
	}
}

// Offers reports whether customers may pay with this method and channel.
func (l PaymentLink) Offers(method Method, channel Channel) bool {
	for _, c := range l.Channels {
		if c.Method == method && c.Channel == channel {
			return true
		}
	}
	return false
}

// AmountFor returns what a customer pays: the link's fixed amount, or the
// one they entered for an open-amount link.
func (l PaymentLink) AmountFor(entered int64) (int64, error) {
	if l.Amount > 0 {
		return l.Amount, nil
	}
	if entered < MinOpenAmount || entered > MaxOpenAmount {
		return 0, Invalid("amount", fmt.Sprintf("must be between %d and %d", MinOpenAmount, MaxOpenAmount))
	}
	return entered, nil
}

// Validate checks a new link.
func (l PaymentLink) Validate(now time.Time) error {
	switch {
	case l.Amount < 0:
		return Invalid("amount", "must not be negative; omit it to let the customer enter one")
	case l.Amount > 0 && l.Amount < MinOpenAmount:
		return Invalid("amount", fmt.Sprintf("must be at least %d", MinOpenAmount))
	case strings.TrimSpace(l.Description) == "":
		return Invalid("description", "is required; customers see it on the checkout page")
	case len(l.Description) > MaxLinkDescription:
		return Invalid("description", fmt.Sprintf("must be at most %d characters", MaxLinkDescription))
	case len(l.Channels) == 0:
		return Invalid("channels", "must offer at least one way to pay")
	case len(l.Channels) > MaxLinkChannels:
		return Invalid("channels", fmt.Sprintf("at most %d", MaxLinkChannels))
	case !l.ExpiresAt.IsZero() && !l.ExpiresAt.After(now):
		return Invalid("expires_at", "must be in the future")
	}
	for i, c := range l.Channels {
		if !c.Method.Valid() || c.Channel == "" {
			return Invalid(fmt.Sprintf("channels[%d]", i), "needs a supported method and a channel")
		}
	}
	return nil
}
