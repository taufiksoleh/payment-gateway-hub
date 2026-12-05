package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/id"
)

// LinkService manages payment links and takes payments through them.
type LinkService struct {
	links     LinkRepository
	fees      FeeRepository
	routing   RoutingRepository
	merchants MerchantRepository
	payments  *PaymentService
	gateways  GatewayResolver
	publicURL string
	now       func() time.Time
}

type LinkServiceDeps struct {
	Links     LinkRepository
	Fees      FeeRepository
	Routing   RoutingRepository
	Merchants MerchantRepository
	Payments  *PaymentService
	Gateways  GatewayResolver
	PublicURL string           // the links' base, e.g. https://pay.example.com
	Now       func() time.Time // optional
}

func NewLinkService(d LinkServiceDeps) *LinkService {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &LinkService{
		links: d.Links, fees: d.Fees, routing: d.Routing, merchants: d.Merchants, payments: d.Payments, gateways: d.Gateways,
		publicURL: strings.TrimRight(d.PublicURL, "/"), now: d.Now,
	}
}

type CreateLinkInput struct {
	Amount      int64 // zero: the customer enters it
	Description string
	Channels    []domain.PaymentChannel
	Provider    domain.Provider // empty: routing decides
	SingleUse   bool
	ExpiresAt   time.Time
	// SuggestCheapest marks the channel that costs the merchant least.
	SuggestCheapest bool
}

func (s *LinkService) Create(ctx context.Context, merchantID string, in CreateLinkInput) (*domain.PaymentLink, error) {
	l := &domain.PaymentLink{
		ID: id.New("plk"), MerchantID: merchantID, Amount: in.Amount, Description: strings.TrimSpace(in.Description),
		Channels: in.Channels, Provider: in.Provider, SingleUse: in.SingleUse, ExpiresAt: in.ExpiresAt, CreatedAt: s.now(),
		SuggestCheapest: in.SuggestCheapest,
	}
	if err := l.Validate(s.now()); err != nil {
		return nil, err
	}
	if l.Provider != "" {
		if _, err := s.gateways.Get(l.Provider); err != nil {
			return nil, domain.Invalid("provider", fmt.Sprintf("unknown provider %q", l.Provider))
		}
	}
	if err := s.links.Create(ctx, l); err != nil {
		return nil, fmt.Errorf("save link: %w", err)
	}
	return l, nil
}

// URL is the link's checkout page.
func (s *LinkService) URL(l *domain.PaymentLink) string {
	return s.publicURL + "/pay/" + l.ID
}

// Get hides other merchants' links behind domain.ErrNotFound.
func (s *LinkService) Get(ctx context.Context, merchantID, linkID string) (*domain.PaymentLink, error) {
	l, err := s.links.FindByID(ctx, linkID)
	if err != nil {
		return nil, err
	}
	if l.MerchantID != merchantID {
		return nil, domain.ErrNotFound
	}
	return l, nil
}

type LinkPage struct {
	Links      []domain.PaymentLink
	NextCursor string
}

func (s *LinkService) List(ctx context.Context, merchantID string, limit int, cursor string) (*LinkPage, error) {
	size, err := pageSize(limit)
	if err != nil {
		return nil, err
	}
	links, err := s.links.List(ctx, merchantID, size+1, cursor)
	if err != nil {
		return nil, err
	}
	page, next := cutPage(links, size, func(l domain.PaymentLink) string { return l.ID })
	return &LinkPage{Links: page, NextCursor: next}, nil
}

func (s *LinkService) Deactivate(ctx context.Context, merchantID, linkID string) (*domain.PaymentLink, error) {
	if err := s.links.Deactivate(ctx, merchantID, linkID, s.now()); err != nil {
		return nil, err
	}
	return s.Get(ctx, merchantID, linkID)
}

// Checkout is what a link's checkout page shows.
type Checkout struct {
	Link         *domain.PaymentLink
	MerchantName string
	BrandColor   string
	LogoURL      string
	Status       domain.LinkStatus
	// Pending is a single-use link's unpaid payment, whose instructions the
	// customer should follow instead of starting another one.
	Pending *domain.Payment
	// Suggested is the channel to mark as the merchant's cheapest, if any.
	Suggested *domain.PaymentChannel
}

// Checkout loads a link for its public checkout page.
func (s *LinkService) Checkout(ctx context.Context, linkID string) (*Checkout, error) {
	l, err := s.links.FindByID(ctx, linkID)
	if err != nil {
		return nil, err
	}
	m, err := s.merchants.FindByID(ctx, l.MerchantID)
	if err != nil {
		return nil, err
	}
	c := &Checkout{Link: l, MerchantName: m.Name, BrandColor: m.BrandColor, LogoURL: m.LogoURL, Status: l.Status(s.now())}
	if l.SuggestCheapest && l.Amount > 0 {
		if c.Suggested, err = s.cheapestChannel(ctx, l); err != nil {
			return nil, err
		}
	}
	if l.SingleUse && c.Status == domain.LinkActive && l.Payments > 0 {
		page, err := s.payments.List(ctx, l.MerchantID, PaymentFilter{LinkID: l.ID, Status: domain.StatusPending, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(page.Payments) > 0 {
			c.Pending = &page.Payments[0]
		}
	}
	return c, nil
}

// PayInput is what a customer submits on the checkout page.
type PayInput struct {
	Method   domain.Method
	Channel  domain.Channel
	Amount   int64 // only for open-amount links
	Customer domain.Customer
}

// Pay creates a payment through an active link.
func (s *LinkService) Pay(ctx context.Context, linkID string, in PayInput) (*domain.Payment, error) {
	l, err := s.links.FindByID(ctx, linkID)
	if err != nil {
		return nil, err
	}
	if status := l.Status(s.now()); status != domain.LinkActive {
		return nil, fmt.Errorf("%w: this payment link is %s", domain.ErrInvalidTransition, status)
	}
	if !l.Offers(in.Method, in.Channel) {
		return nil, domain.Invalid("channel", "is not offered on this payment link")
	}
	amount, err := l.AmountFor(in.Amount)
	if err != nil {
		return nil, err
	}
	return s.payments.Create(ctx, l.MerchantID, CreatePaymentInput{
		// One order id per attempt, as a customer may retry with another
		// channel: the link id plus 48 random bits stays within 50 characters.
		OrderID:     l.ID + "-" + strings.TrimPrefix(id.New("x"), "x_")[:12],
		LinkID:      l.ID,
		Provider:    l.Provider,
		Method:      in.Method,
		Channel:     in.Channel,
		Amount:      amount,
		Description: l.Description,
		Customer:    in.Customer,
	})
}

// cheapestChannel returns the link's channel with the strictly lowest
// estimated fee, considering the providers it would be routed to. It
// returns nil when fewer than two channels have an estimate or the lowest is
// shared.
func (s *LinkService) cheapestChannel(ctx context.Context, l *domain.PaymentLink) (*domain.PaymentChannel, error) {
	schedules, err := s.fees.List(ctx, l.MerchantID)
	if err != nil {
		return nil, err
	}
	routing, err := s.routing.Find(ctx, l.MerchantID)
	if err != nil {
		return nil, err
	}
	var (
		best            *domain.PaymentChannel
		bestFee         int64
		estimated, ties int
	)
	for i, c := range l.Channels {
		providers := []domain.Provider{l.Provider}
		if l.Provider == "" {
			providers = routing.ProvidersFor(c.Method, c.Channel, l.Amount)
		}
		fee, ok := lowestFee(schedules, providers, c, l.Amount)
		if !ok {
			continue
		}
		estimated++
		switch {
		case best == nil || fee < bestFee:
			best, bestFee, ties = &l.Channels[i], fee, 0
		case fee == bestFee:
			ties++
		}
	}
	if estimated < 2 || ties > 0 {
		return nil, nil
	}
	return best, nil
}

func lowestFee(schedules []domain.FeeSchedule, providers []domain.Provider, c domain.PaymentChannel, amount int64) (int64, bool) {
	var (
		lowest int64
		found  bool
	)
	for _, p := range providers {
		for _, sch := range schedules {
			if sch.Provider != p {
				continue
			}
			if f, ok := sch.Fee(c.Method, c.Channel, amount); ok && (!found || f < lowest) {
				lowest, found = f, true
			}
		}
	}
	return lowest, found
}
