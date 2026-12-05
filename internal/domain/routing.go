package domain

import (
	"fmt"
	"slices"
	"time"
)

// MaxRoutingRules bounds a merchant's rule list; rules are scanned on every
// payment.
const MaxRoutingRules = 50

// RoutingRule sends matching payments to providers in order: the first is
// tried first, the rest are failovers. Empty match fields match anything.
type RoutingRule struct {
	Method    Method
	Channel   Channel
	MinAmount int64 // inclusive; 0 means no lower bound
	MaxAmount int64 // inclusive; 0 means no upper bound
	Providers []Provider
}

func (r RoutingRule) matches(method Method, channel Channel, amount int64) bool {
	switch {
	case r.Method != "" && r.Method != method,
		r.Channel != "" && r.Channel != channel,
		r.MinAmount > 0 && amount < r.MinAmount,
		r.MaxAmount > 0 && amount > r.MaxAmount:
		return false
	}
	return true
}

// Routing strategies: the order providers are tried in.
const (
	RoutingOrdered  = "ordered"  // as listed in the rule
	RoutingCheapest = "cheapest" // lowest estimated fee first; providers without a fee rule last
)

// Routing chooses providers for payments created without one.
type Routing struct {
	Rules     []RoutingRule
	Default   []Provider // used when no rule matches
	Strategy  string     // RoutingOrdered (the default) or RoutingCheapest
	UpdatedAt time.Time
}

// ProvidersFor returns the providers to try, in order: those of the first
// matching rule, otherwise the defaults.
func (r Routing) ProvidersFor(method Method, channel Channel, amount int64) []Provider {
	for _, rule := range r.Rules {
		if rule.matches(method, channel, amount) {
			return rule.Providers
		}
	}
	return r.Default
}

// Validate checks every rule; known reports whether a provider exists.
func (r Routing) Validate(known func(Provider) bool) error {
	if r.Strategy != "" && r.Strategy != RoutingOrdered && r.Strategy != RoutingCheapest {
		return Invalid("strategy", "must be ordered or cheapest")
	}
	if len(r.Rules) > MaxRoutingRules {
		return Invalid("rules", fmt.Sprintf("at most %d rules", MaxRoutingRules))
	}
	for i, rule := range r.Rules {
		field := fmt.Sprintf("rules[%d]", i)
		switch {
		case rule.Method != "" && !rule.Method.Valid():
			return Invalid(field+".method", "is not a supported method")
		case rule.MinAmount < 0 || rule.MaxAmount < 0:
			return Invalid(field, "amounts must not be negative")
		case rule.MaxAmount > 0 && rule.MinAmount > rule.MaxAmount:
			return Invalid(field, "min_amount must not exceed max_amount")
		case len(rule.Providers) == 0:
			return Invalid(field+".providers", "must name at least one provider")
		}
		if err := validProviders(field+".providers", rule.Providers, known); err != nil {
			return err
		}
	}
	return validProviders("default", r.Default, known)
}

func validProviders(field string, providers []Provider, known func(Provider) bool) error {
	for i, p := range providers {
		if !known(p) {
			return Invalid(field, fmt.Sprintf("unknown provider %q", p))
		}
		if slices.Contains(providers[:i], p) {
			return Invalid(field, fmt.Sprintf("provider %q is listed twice", p))
		}
	}
	return nil
}
