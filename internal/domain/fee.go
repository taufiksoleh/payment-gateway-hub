package domain

import (
	"fmt"
	"time"
)

// MaxFeeRules bounds one provider's fee schedule.
const MaxFeeRules = 50

// FeeRule is one line of a merchant's contract with a provider: what a
// payment costs for a method, optionally a channel and an amount range.
// Percentages are basis points (70 = 0.7%) so fees are computed exactly.
type FeeRule struct {
	Method    Method
	Channel   Channel // empty: every channel of the method
	MinAmount int64   // inclusive; 0: no lower bound
	MaxAmount int64   // inclusive; 0: no upper bound
	Bps       int64   // percentage in basis points
	Flat      int64   // fixed amount per payment
	MinFee    int64   // 0: none
	MaxFee    int64   // 0: none (a cap)
}

func (r FeeRule) matches(method Method, channel Channel, amount int64) bool {
	switch {
	case r.Method != method,
		r.Channel != "" && r.Channel != channel,
		r.MinAmount > 0 && amount < r.MinAmount,
		r.MaxAmount > 0 && amount > r.MaxAmount:
		return false
	}
	return true
}

// fee computes the rule's fee, rounding the percentage up as providers do.
func (r FeeRule) fee(amount int64) int64 {
	f := (amount*r.Bps+9_999)/10_000 + r.Flat
	if r.MinFee > 0 && f < r.MinFee {
		f = r.MinFee
	}
	if r.MaxFee > 0 && f > r.MaxFee {
		f = r.MaxFee
	}
	return f
}

// FeeSchedule is a merchant's fees at one provider, as agreed in its own
// contract. Rules are checked in order and the first match applies.
type FeeSchedule struct {
	Provider  Provider
	Rules     []FeeRule
	TaxBps    int64 // tax charged on the fee, e.g. 1100 for 11% PPN
	UpdatedAt time.Time
}

// Fee estimates what a payment costs, tax included. ok is false when no
// rule covers the payment.
func (s FeeSchedule) Fee(method Method, channel Channel, amount int64) (fee int64, ok bool) {
	for _, r := range s.Rules {
		if r.matches(method, channel, amount) {
			f := r.fee(amount)
			return f + (f*s.TaxBps+9_999)/10_000, true
		}
	}
	return 0, false
}

func (s FeeSchedule) Validate() error {
	switch {
	case len(s.Rules) > MaxFeeRules:
		return Invalid("rules", fmt.Sprintf("at most %d rules", MaxFeeRules))
	case s.TaxBps < 0 || s.TaxBps > 10_000:
		return Invalid("tax_bps", "must be between 0 and 10000")
	}
	for i, r := range s.Rules {
		field := fmt.Sprintf("rules[%d]", i)
		switch {
		case !r.Method.Valid():
			return Invalid(field+".method", "is not a supported method")
		case r.Bps < 0 || r.Bps > 10_000:
			return Invalid(field+".bps", "must be between 0 and 10000 (100%)")
		case r.Flat < 0 || r.MinFee < 0 || r.MaxFee < 0 || r.MinAmount < 0 || r.MaxAmount < 0:
			return Invalid(field, "amounts must not be negative")
		case r.MaxAmount > 0 && r.MinAmount > r.MaxAmount:
			return Invalid(field, "min_amount must not exceed max_amount")
		case r.MaxFee > 0 && r.MinFee > r.MaxFee:
			return Invalid(field, "min_fee must not exceed max_fee")
		}
	}
	return nil
}
