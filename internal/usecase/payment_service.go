package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/id"
)

const (
	// maxUpdateAttempts bounds retries after losing the optimistic lock.
	maxUpdateAttempts = 3

	// orderClaimTTL outlasts the provider HTTP timeout, so a claim is only
	// taken over once its holder has certainly given up.
	orderClaimTTL = 2 * time.Minute
)

type PaymentService struct {
	payments  PaymentRepository
	claims    OrderClaims
	creds     CredentialRepository
	gateways  GatewayResolver
	routing   RoutingRepository
	health    ProviderHealth
	fees      FeeRepository
	saved     SavedMethodRepository
	publicURL string
	log       *slog.Logger
	now       func() time.Time
}

type PaymentServiceDeps struct {
	Payments     PaymentRepository
	Claims       OrderClaims
	Creds        CredentialRepository
	Gateways     GatewayResolver
	Routing      RoutingRepository
	Health       ProviderHealth
	Fees         FeeRepository
	SavedMethods SavedMethodRepository
	// PublicURL is the hub's address as customers reach it, such as
	// https://pay.example.com. Hosted and e-wallet flows return customers to
	// the payment's status page there unless the merchant sets return_url.
	PublicURL string           // optional
	Logger    *slog.Logger     // optional
	Now       func() time.Time // optional
}

func NewPaymentService(d PaymentServiceDeps) *PaymentService {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &PaymentService{
		payments:  d.Payments,
		claims:    d.Claims,
		creds:     d.Creds,
		gateways:  d.Gateways,
		routing:   d.Routing,
		health:    d.Health,
		fees:      d.Fees,
		saved:     d.SavedMethods,
		publicURL: strings.TrimRight(d.PublicURL, "/"),
		log:       d.Logger,
		now:       d.Now,
	}
}

type CreatePaymentInput struct {
	OrderID     string
	Provider    domain.Provider
	Method      domain.Method
	Channel     domain.Channel
	Amount      int64
	Currency    string
	Description string
	Customer    domain.Customer
	ExpiresAt   time.Time
	ReturnURL   string
	LinkID      string // set when created through a payment link

	// SaveMethod keeps the customer's e-wallet or card at the provider for
	// later charges (POST /v1/payment-methods/{id}/charges); CustomerRef is
	// the merchant's own id for the customer and is required with it.
	SaveMethod  bool
	CustomerRef string
}

// Create opens a payment at a provider. A repeated order id returns the
// existing payment instead of charging again, and a concurrent create for the
// same order is refused with domain.ErrConflict before reaching a provider.
//
// With in.Provider set, only that provider is used. Without it, the
// merchant's routing rules give an ordered list of providers, and if one
// fails the next is tried (failover).
func (s *PaymentService) Create(ctx context.Context, merchantID string, in CreatePaymentInput) (*domain.Payment, error) {
	if existing, err := s.findOrder(ctx, merchantID, in.OrderID); existing != nil || err != nil {
		return existing, err
	}
	if in.SaveMethod {
		switch {
		case !domain.CanSaveMethod(in.Method):
			return nil, domain.Invalid("save_payment_method", "only e-wallets and cards can be saved for later charges")
		case strings.TrimSpace(in.CustomerRef) == "" || len(in.CustomerRef) > 100:
			return nil, domain.Invalid("customer_ref", "is required (at most 100 characters) to save a payment method")
		}
	}

	candidates, err := s.candidates(ctx, merchantID, in)
	if err != nil {
		return nil, err
	}

	p, err := domain.NewPayment(domain.NewPaymentParams{
		ID:          id.New("pay"),
		StatusToken: id.Secret("pst"),
		LinkID:      in.LinkID,
		MerchantID:  merchantID,
		OrderID:     in.OrderID,
		Provider:    candidates[0].provider,
		Method:      in.Method,
		Channel:     in.Channel,
		Amount:      in.Amount,
		Currency:    in.Currency,
		Description: in.Description,
		Customer:    in.Customer,
		ExpiresAt:   in.ExpiresAt,
	}, s.now())
	if err != nil {
		return nil, err
	}

	release, err := s.claimOrder(ctx, merchantID, p.OrderID)
	if err != nil {
		return nil, err
	}
	defer release()
	// The previous holder may have finished between the lookup and the claim.
	if existing, err := s.findOrder(ctx, merchantID, p.OrderID); existing != nil || err != nil {
		return existing, err
	}

	// Providers are called before saving, so a failed create leaves nothing
	// behind and the merchant can retry with the same order id.
	returnURL := in.ReturnURL
	if returnURL == "" {
		returnURL = s.StatusURL(p)
	}
	res, err := s.openAtProvider(ctx, p, candidates, in.Provider != "", gateway.CreatePaymentRequest{
		ReturnURL: returnURL, SaveMethod: in.SaveMethod, CustomerRef: in.CustomerRef,
	})
	if err != nil {
		return nil, err
	}

	var saved *domain.SavedMethod
	if in.SaveMethod {
		if res.MethodToken == "" {
			s.log.WarnContext(ctx, "provider did not save the payment method", "payment_id", p.ID, "provider", p.Provider)
		} else {
			saved = &domain.SavedMethod{
				ID: id.New("spm"), MerchantID: merchantID, CustomerRef: in.CustomerRef, Provider: p.Provider,
				Method: p.Method, Channel: p.Channel, Token: res.MethodToken, SourcePaymentID: p.ID, CreatedAt: s.now(),
			}
			p.SavedMethodID = saved.ID
		}
	}
	if err := s.save(ctx, p, res); err != nil {
		return nil, err
	}
	if saved != nil {
		if err := s.saved.Create(ctx, saved); err != nil {
			// The payment stands; only later charges are lost.
			s.log.ErrorContext(ctx, "save payment method", "payment_id", p.ID, "error", err)
		}
	}
	return p, nil
}

// save applies the provider's answer to a new payment and stores it.
func (s *PaymentService) save(ctx context.Context, p *domain.Payment, res *gateway.CreatePaymentResult) error {
	p.ProviderRef = res.ProviderRef
	p.Action = res.Action
	var err error
	if p.EstimatedFee, err = s.estimateFee(ctx, p.MerchantID, p.Provider, p.Method, p.Channel, p.Amount); err != nil {
		s.log.WarnContext(ctx, "estimate fee", "payment_id", p.ID, "error", err)
	}
	if !res.ExpiresAt.IsZero() {
		p.ExpiresAt = res.ExpiresAt
	}
	if res.Status != "" && res.Status != domain.StatusPending {
		if _, err := p.TransitionWithReason(res.Status, res.FailureReason, s.now()); err != nil {
			s.log.WarnContext(ctx, "ignoring provider status on create", "payment_id", p.ID, "error", err)
		}
	}
	if err := s.payments.Create(ctx, p); err != nil {
		return fmt.Errorf("save payment: %w", err)
	}
	return nil
}

// claimOrder stops a concurrent create for the same order; call release
// when done.
func (s *PaymentService) claimOrder(ctx context.Context, merchantID, orderID string) (release func(), err error) {
	now := s.now()
	claimed, err := s.claims.Claim(ctx, merchantID, orderID, now, now.Add(orderClaimTTL))
	if err != nil {
		return nil, fmt.Errorf("claim order: %w", err)
	}
	if !claimed {
		return nil, fmt.Errorf("%w: a payment for order %q is being created, retry shortly", domain.ErrConflict, orderID)
	}
	return func() {
		if err := s.claims.Release(context.WithoutCancel(ctx), merchantID, orderID); err != nil {
			s.log.WarnContext(ctx, "release order claim", "order_id", orderID, "error", err)
		}
	}, nil
}

// candidate is a provider the merchant can use, ready to call.
type candidate struct {
	provider domain.Provider
	gw       gateway.Gateway
	cred     *domain.GatewayCredential
}

// candidates returns the providers to try for a new payment, in order. An
// explicit provider is the only candidate. Otherwise routing decides, keeping
// providers the merchant has credentials for and moving those whose circuit
// is open to the end: they are tried only if every other one fails.
func (s *PaymentService) candidates(ctx context.Context, merchantID string, in CreatePaymentInput) ([]candidate, error) {
	if in.Provider != "" {
		gw, cred, err := s.gatewayFor(ctx, merchantID, in.Provider)
		if err != nil {
			return nil, err
		}
		if _, ok := gw.(gateway.Charger); in.SaveMethod && !ok {
			return nil, fmt.Errorf("%w: %s can't save payment methods for later charges", domain.ErrUnsupported, in.Provider)
		}
		return []candidate{{in.Provider, gw, cred}}, nil
	}

	routing, err := s.routing.Find(ctx, merchantID)
	if err != nil {
		return nil, fmt.Errorf("load routing: %w", err)
	}
	now := s.now()
	var healthy, down []candidate
	for _, name := range routing.ProvidersFor(in.Method, in.Channel, in.Amount) {
		gw, cred, err := s.gatewayFor(ctx, merchantID, name)
		if errors.Is(err, domain.ErrInvalidInput) || errors.Is(err, domain.ErrUnsupported) {
			continue // not connected, or no longer offered by this hub
		}
		if err != nil {
			return nil, err
		}
		if _, ok := gw.(gateway.Charger); in.SaveMethod && !ok {
			continue // can't save the method
		}
		c := candidate{name, gw, cred}
		if s.health.Allow(ProviderKey{name, in.Method, in.Channel}, now) {
			healthy = append(healthy, c)
		} else {
			down = append(down, c)
		}
	}
	if routing.Strategy == domain.RoutingCheapest {
		if err := s.cheapestFirst(ctx, merchantID, healthy, in); err != nil {
			return nil, err
		}
	}
	if len(healthy)+len(down) == 0 {
		return nil, domain.Invalid("provider", "is required: no routing rule or default provider you have credentials for matches this payment (set them with PUT /v1/routing)")
	}
	return append(healthy, down...), nil
}

// cheapestFirst orders candidates by estimated fee, cheapest first, keeping
// the rule's order among equal fees and putting providers without a fee
// rule last.
func (s *PaymentService) cheapestFirst(ctx context.Context, merchantID string, cs []candidate, in CreatePaymentInput) error {
	schedules, err := s.fees.List(ctx, merchantID)
	if err != nil {
		return fmt.Errorf("load fee schedules: %w", err)
	}
	fee := func(p domain.Provider) int64 {
		for _, sch := range schedules {
			if sch.Provider == p {
				if f, ok := sch.Fee(in.Method, in.Channel, in.Amount); ok {
					return f
				}
			}
		}
		return math.MaxInt64
	}
	slices.SortStableFunc(cs, func(a, b candidate) int { return cmp.Compare(fee(a.provider), fee(b.provider)) })
	return nil
}

// estimateFee returns the payment's fee under the merchant's schedule for
// provider, or nil without a matching rule.
func (s *PaymentService) estimateFee(ctx context.Context, merchantID string, provider domain.Provider, method domain.Method, channel domain.Channel, amount int64) (*int64, error) {
	schedules, err := s.fees.List(ctx, merchantID)
	if err != nil {
		return nil, err
	}
	for _, sch := range schedules {
		if sch.Provider == provider {
			if f, ok := sch.Fee(method, channel, amount); ok {
				return &f, nil
			}
		}
	}
	return nil, nil
}

// openAtProvider creates the payment at the first candidate that accepts it.
// A provider error or unsupported channel moves on to the next candidate,
// recording the failure on p, unless the provider was chosen explicitly.
//
// Failing over after a timeout can leave an unpaid payment at the provider
// that timed out. The customer never sees its payment instructions, so it
// can't be paid and simply expires.
// extra carries the request fields that don't come from p.
func (s *PaymentService) openAtProvider(ctx context.Context, p *domain.Payment, candidates []candidate, explicit bool, extra gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	for i, c := range candidates {
		p.Provider = c.provider
		req := extra
		req.PaymentID, req.Amount, req.Currency = p.ID, p.Amount, p.Currency
		req.Method, req.Channel, req.Description = p.Method, p.Channel, p.Description
		req.Customer, req.ExpiresAt = p.Customer, p.ExpiresAt
		if s.publicURL != "" {
			req.NotifyURL = s.publicURL + gateway.WebhookPath(c.provider, p.MerchantID)
		}
		res, err := c.gw.CreatePayment(ctx, *c.cred, req)
		s.recordHealth(ProviderKey{c.provider, p.Method, p.Channel}, err)
		if err == nil {
			return res, nil
		}

		err = fmt.Errorf("create payment at %s: %w", c.provider, err)
		last := i == len(candidates)-1
		if explicit || last || !canFailOver(err) {
			return nil, err
		}
		p.ProviderAttempts = append(p.ProviderAttempts, domain.ProviderAttempt{Provider: c.provider, Error: err.Error(), At: s.now()})
		s.log.WarnContext(ctx, "provider failed, trying the next one",
			"payment_id", p.ID, "provider", c.provider, "next", candidates[i+1].provider, "error", err)
	}
	panic("unreachable: candidates is never empty")
}

// canFailOver reports whether another provider may succeed where this one
// failed: the provider erred or doesn't offer the channel. A validation error
// is about the merchant's input and would fail everywhere.
func canFailOver(err error) bool {
	return errors.Is(err, domain.ErrProvider) || errors.Is(err, domain.ErrUnsupported)
}

// recordHealth counts only failures that point at the provider itself
// (timeouts, 5xx). A rejected request, such as one merchant's wrong key,
// says nothing about the provider's health.
func (s *PaymentService) recordHealth(key ProviderKey, err error) {
	switch {
	case err == nil:
		s.health.Record(key, true, s.now())
	case gateway.OutcomeUnknown(err):
		s.health.Record(key, false, s.now())
	}
}

// ProviderHealth lists provider channels with recent failures.
func (s *PaymentService) ProviderHealth() []circuit.Status[ProviderKey] {
	return s.health.Snapshot(s.now())
}

// Stats counts the merchant's payments created in [from, to) by provider and
// status.
func (s *PaymentService) Stats(ctx context.Context, merchantID string, from, to time.Time) ([]PaymentStats, error) {
	switch {
	case from.IsZero() || to.IsZero():
		return nil, domain.Invalid("from", "from and to are required")
	case !to.After(from):
		return nil, domain.Invalid("to", "must be after from")
	case to.Sub(from) > maxReportSpan:
		return nil, domain.Invalid("to", "the period can be at most 366 days")
	}
	return s.payments.Stats(ctx, merchantID, from, to)
}

// TestConnection makes a harmless authenticated call to the provider with
// the merchant's credentials: a status check for a payment that doesn't
// exist. It reports whether the provider accepted the credentials.
func (s *PaymentService) TestConnection(ctx context.Context, merchantID string, provider domain.Provider) (ConnectionResult, error) {
	gw, cred, err := s.gatewayFor(ctx, merchantID, provider)
	if err != nil {
		return ConnectionResult{}, err
	}
	_, err = gw.GetStatus(ctx, *cred, gateway.PaymentRef{PaymentID: "hub-connection-test", ProviderRef: "hub-connection-test"})
	var pe *gateway.ProviderError
	switch {
	case err == nil:
		return ConnectionResult{OK: true, Message: "connected"}, nil
	case errors.As(err, &pe) && (pe.StatusCode == 401 || pe.StatusCode == 403):
		return ConnectionResult{Message: "the provider rejected the credentials: " + pe.Message}, nil
	case errors.As(err, &pe) && pe.StatusCode > 0 && pe.StatusCode < 500:
		// The provider answered for an unknown payment: the keys work.
		return ConnectionResult{OK: true, Message: "connected"}, nil
	default:
		return ConnectionResult{Message: "could not reach the provider: " + err.Error()}, nil
	}
}

// ConnectionResult is the outcome of TestConnection.
type ConnectionResult struct {
	OK      bool
	Message string
}

// StatusURL is the customer's status page for p, or "" without a public URL
// or status token.
func (s *PaymentService) StatusURL(p *domain.Payment) string {
	if s.publicURL == "" || p.StatusToken == "" {
		return ""
	}
	return s.publicURL + "/status/" + p.StatusToken
}

// ByStatusToken finds the payment a customer status page shows.
func (s *PaymentService) ByStatusToken(ctx context.Context, token string) (*domain.Payment, error) {
	return s.payments.FindByStatusToken(ctx, token)
}

// findOrder returns the merchant's payment for orderID, or nil if none exists.
func (s *PaymentService) findOrder(ctx context.Context, merchantID, orderID string) (*domain.Payment, error) {
	p, err := s.payments.FindByOrderID(ctx, merchantID, orderID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return p, err
}

// Get hides payments of other merchants behind domain.ErrNotFound.
func (s *PaymentService) Get(ctx context.Context, merchantID, paymentID string) (*domain.Payment, error) {
	p, err := s.payments.FindByID(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if p.MerchantID != merchantID {
		return nil, domain.ErrNotFound
	}
	return p, nil
}

// Sync pulls the provider's status for a pending payment, for when a webhook
// was missed.
func (s *PaymentService) Sync(ctx context.Context, merchantID, paymentID string) (*domain.Payment, error) {
	p, err := s.Get(ctx, merchantID, paymentID)
	if err != nil {
		return nil, err
	}
	if p.Status != domain.StatusPending {
		return p, nil
	}

	gw, cred, err := s.gatewayFor(ctx, merchantID, p.Provider)
	if err != nil {
		return nil, err
	}
	res, err := gw.GetStatus(ctx, *cred, gateway.PaymentRef{PaymentID: p.ID, ProviderRef: p.ProviderRef})
	if err != nil {
		return nil, fmt.Errorf("get status from %s: %w", p.Provider, err)
	}
	if err := s.applyStatus(ctx, p, statusUpdate{Status: res.Status, FailureReason: res.FailureReason, PaidAt: res.PaidAt}); err != nil {
		return nil, err
	}
	return p, nil
}

type RefundInput struct {
	Amount int64 // zero: the full refundable amount
	Reason string
}

// Refund reserves the amount on the payment before calling the provider. A
// concurrent refund then loses the optimistic lock, reloads, sees the
// reservation and fails validation without reaching the provider.
//
// If the provider's answer is lost (timeout, 5xx), the reservation is kept
// and ReconcileRefunds retries the same refund later; the provider dedupes
// it by refund id.
func (s *PaymentService) Refund(ctx context.Context, merchantID, paymentID string, in RefundInput) (*domain.Payment, error) {
	p, err := s.Get(ctx, merchantID, paymentID)
	if err != nil {
		return nil, err
	}
	if in.Amount == 0 {
		in.Amount = p.RefundableAmount()
	}
	if err := p.ValidateRefund(in.Amount); err != nil {
		return nil, err
	}

	refunder, cred, err := s.refunderFor(ctx, p)
	if err != nil {
		return nil, err
	}

	refund := domain.PendingRefund{ID: id.New("rfd"), Amount: in.Amount, Reason: in.Reason, CreatedAt: s.now()}
	if err := s.update(ctx, p, func(p *domain.Payment) (bool, error) {
		return true, p.ReserveRefund(refund, s.now())
	}); err != nil {
		return nil, err
	}

	// The reservation must be settled even if the client disconnects.
	ctx = context.WithoutCancel(ctx)

	if err := s.sendRefund(ctx, refunder, *cred, p, refund); err != nil {
		if gateway.OutcomeUnknown(err) {
			s.log.WarnContext(ctx, "refund outcome unknown, will retry", "payment_id", p.ID, "refund_id", refund.ID, "error", err)
			return nil, fmt.Errorf("refund at %s: outcome unknown, it will be retried automatically: %w", p.Provider, err)
		}
		if rerr := s.update(ctx, p, func(p *domain.Payment) (bool, error) {
			return true, p.ReleaseRefund(refund.ID, s.now())
		}); rerr != nil {
			s.log.ErrorContext(ctx, "refund failed and reservation could not be released",
				"payment_id", p.ID, "refund_id", refund.ID, "error", rerr)
		}
		return nil, fmt.Errorf("refund at %s: %w", p.Provider, err)
	}

	if err := s.completeRefund(ctx, p, refund.ID); err != nil {
		// The money went back but stays reserved, so it can't be refunded
		// twice. ReconcileRefunds records it on its next run.
		s.log.ErrorContext(ctx, "refund accepted by provider but not recorded",
			"payment_id", p.ID, "refund_id", refund.ID, "error", err)
		return nil, err
	}
	return p, nil
}

// ReconcileRefunds settles refund reservations older than olderThan, left
// behind when the provider's answer was lost or the hub stopped mid-refund.
// Each refund is resent with its original id, which the provider dedupes,
// and recorded once the provider accepts it. A refund the provider rejects is
// left reserved and logged for manual review, since the rejection may mean
// the first attempt already went through. It returns how many refunds it
// recorded.
func (s *PaymentService) ReconcileRefunds(ctx context.Context, olderThan time.Duration) (int, error) {
	const pageSize = 100
	cutoff := s.now().Add(-olderThan)
	recorded := 0
	// Page through all of them: refunds that can't be resolved stay listed,
	// and must not crowd out the ones that can.
	for after := ""; ; {
		payments, err := s.payments.ListWithPendingRefunds(ctx, cutoff, after, pageSize)
		if err != nil {
			return recorded, err
		}
		for i := range payments {
			recorded += s.reconcilePayment(ctx, &payments[i], cutoff)
		}
		if len(payments) < pageSize || ctx.Err() != nil {
			return recorded, ctx.Err()
		}
		after = payments[len(payments)-1].ID
	}
}

// reconcilePayment resends p's refunds created before cutoff and returns
// how many it recorded.
func (s *PaymentService) reconcilePayment(ctx context.Context, p *domain.Payment, cutoff time.Time) int {
	refunder, cred, err := s.refunderFor(ctx, p)
	if err != nil {
		s.log.ErrorContext(ctx, "cannot reconcile refunds", "payment_id", p.ID, "error", err)
		return 0
	}
	recorded := 0
	for _, r := range p.PendingRefunds {
		if r.CreatedAt.After(cutoff) {
			continue
		}
		log := s.log.With("payment_id", p.ID, "refund_id", r.ID, "amount", r.Amount)
		if err := s.sendRefund(ctx, refunder, *cred, p, r); err != nil {
			if gateway.OutcomeUnknown(err) {
				log.WarnContext(ctx, "refund still unresolved, will retry", "error", err)
			} else {
				log.ErrorContext(ctx, "refund retry rejected, check the provider dashboard", "error", err)
			}
			continue
		}
		if err := s.completeRefund(ctx, p, r.ID); err != nil {
			log.ErrorContext(ctx, "refund accepted by provider but not recorded", "error", err)
			continue
		}
		log.InfoContext(ctx, "refund reconciled")
		recorded++
	}
	return recorded
}

func (s *PaymentService) refunderFor(ctx context.Context, p *domain.Payment) (gateway.Refunder, *domain.GatewayCredential, error) {
	gw, cred, err := s.gatewayFor(ctx, p.MerchantID, p.Provider)
	if err != nil {
		return nil, nil, err
	}
	refunder, ok := gw.(gateway.Refunder)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s refunds must be done in the provider dashboard", domain.ErrUnsupported, p.Provider)
	}
	return refunder, cred, nil
}

func (s *PaymentService) sendRefund(ctx context.Context, refunder gateway.Refunder, cred domain.GatewayCredential, p *domain.Payment, r domain.PendingRefund) error {
	_, err := refunder.Refund(ctx, cred, gateway.RefundRequest{
		RefundID: r.ID,
		Ref:      gateway.PaymentRef{PaymentID: p.ID, ProviderRef: p.ProviderRef},
		Amount:   r.Amount,
		Reason:   r.Reason,
	})
	return err
}

// completeRefund records an accepted refund. A refund already recorded by a
// concurrent request or reconciler run is not an error.
func (s *PaymentService) completeRefund(ctx context.Context, p *domain.Payment, refundID string) error {
	return s.update(ctx, p, func(p *domain.Payment) (bool, error) {
		if _, ok := p.PendingRefund(refundID); !ok {
			return false, nil
		}
		return true, p.CompleteRefund(refundID, s.now())
	})
}

func (s *PaymentService) gatewayFor(ctx context.Context, merchantID string, provider domain.Provider) (gateway.Gateway, *domain.GatewayCredential, error) {
	gw, err := s.gateways.Get(provider)
	if err != nil {
		return nil, nil, err
	}
	cred, err := s.creds.Find(ctx, merchantID, provider)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil, domain.Invalid("provider", fmt.Sprintf("no %s credentials configured, add them with PUT /v1/gateways/%s", provider, provider))
	}
	if err != nil {
		return nil, nil, err
	}
	return gw, cred, nil
}

// statusUpdate is a status reported by a provider webhook or sync.
type statusUpdate struct {
	Status        domain.Status
	FailureReason string
	PaidAt        *time.Time
	ProviderRef   string
}

// applyStatus saves the reported status. Transitions the state machine
// rejects (such as a late "pending" after "paid") are logged and ignored.
func (s *PaymentService) applyStatus(ctx context.Context, p *domain.Payment, u statusUpdate) error {
	err := s.update(ctx, p, func(p *domain.Payment) (bool, error) {
		if p.ProviderRef == "" && u.ProviderRef != "" {
			p.ProviderRef = u.ProviderRef
		}
		if u.Status == domain.StatusPaid && u.PaidAt != nil && p.Status.CanTransitionTo(domain.StatusPaid) {
			p.PaidAt = u.PaidAt // set before the transition so the event carries it
		}
		return p.TransitionWithReason(u.Status, u.FailureReason, s.now())
	})
	if errors.Is(err, domain.ErrInvalidTransition) {
		s.log.InfoContext(ctx, "ignoring status update", "payment_id", p.ID, "error", err)
		return nil
	}
	return err
}

// update applies mutate and saves p. If another request saved the payment
// first, it reloads the latest version and applies mutate again, so no
// change is lost or applied to stale data. mutate returns false when there
// is nothing to save.
func (s *PaymentService) update(ctx context.Context, p *domain.Payment, mutate func(*domain.Payment) (bool, error)) error {
	for attempt := 1; ; attempt++ {
		changed, err := mutate(p)
		if err != nil || !changed {
			return err
		}

		err = s.payments.Update(ctx, p)
		if err == nil {
			return nil
		}
		if !errors.Is(err, domain.ErrConcurrentModification) || attempt == maxUpdateAttempts {
			return fmt.Errorf("save payment %s: %w", p.ID, err)
		}

		fresh, err := s.payments.FindByID(ctx, p.ID)
		if err != nil {
			return fmt.Errorf("reload payment %s: %w", p.ID, err)
		}
		*p = *fresh
	}
}
