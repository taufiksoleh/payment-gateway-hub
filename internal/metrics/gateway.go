package metrics

import (
	"context"
	"errors"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

// Gateway wraps an adapter to record provider calls and webhooks. The result
// implements gateway.Refunder and gateway.Charger exactly when g does, so the
// use cases' support checks are unaffected.
func (m *Metrics) Gateway(g gateway.Gateway) gateway.Gateway {
	ig := &instrumentedGateway{next: g, m: m}
	r, refunds := g.(gateway.Refunder)
	c, charges := g.(gateway.Charger)
	switch {
	case refunds && charges:
		return &struct {
			*instrumentedGateway
			*refundOp
			*chargeOp
		}{ig, &refundOp{ig, r}, &chargeOp{ig, c}}
	case refunds:
		return &struct {
			*instrumentedGateway
			*refundOp
		}{ig, &refundOp{ig, r}}
	case charges:
		return &struct {
			*instrumentedGateway
			*chargeOp
		}{ig, &chargeOp{ig, c}}
	default:
		return ig
	}
}

type instrumentedGateway struct {
	next gateway.Gateway
	m    *Metrics
}

func (g *instrumentedGateway) Provider() domain.Provider { return g.next.Provider() }

func (g *instrumentedGateway) ValidateCredentials(cred domain.GatewayCredential) error {
	return g.next.ValidateCredentials(cred)
}

func (g *instrumentedGateway) CreatePayment(ctx context.Context, cred domain.GatewayCredential, req gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	defer g.observe("create_payment", time.Now())
	res, err := g.next.CreatePayment(ctx, cred, req)
	g.count("create_payment", err)
	return res, err
}

func (g *instrumentedGateway) GetStatus(ctx context.Context, cred domain.GatewayCredential, ref gateway.PaymentRef) (*gateway.StatusResult, error) {
	defer g.observe("get_status", time.Now())
	res, err := g.next.GetStatus(ctx, cred, ref)
	g.count("get_status", err)
	return res, err
}

func (g *instrumentedGateway) ParseWebhook(ctx context.Context, cred domain.GatewayCredential, req gateway.WebhookRequest) (*gateway.WebhookEvent, error) {
	ev, err := g.next.ParseWebhook(ctx, cred, req)
	g.m.providerWebhooks.WithLabelValues(string(g.next.Provider()), outcome(err)).Inc()
	return ev, err
}

func (g *instrumentedGateway) count(op string, err error) {
	g.m.providerRequests.WithLabelValues(string(g.next.Provider()), op, outcome(err)).Inc()
}

func (g *instrumentedGateway) observe(op string, start time.Time) {
	g.m.providerDuration.WithLabelValues(string(g.next.Provider()), op).Observe(time.Since(start).Seconds())
}

// refundOp and chargeOp record the optional operations; embedding them
// adds the method to the wrapper only when the adapter has it.
type refundOp struct {
	g        *instrumentedGateway
	refunder gateway.Refunder
}

func (o *refundOp) Refund(ctx context.Context, cred domain.GatewayCredential, req gateway.RefundRequest) (*gateway.RefundResult, error) {
	defer o.g.observe("refund", time.Now())
	res, err := o.refunder.Refund(ctx, cred, req)
	o.g.count("refund", err)
	return res, err
}

type chargeOp struct {
	g       *instrumentedGateway
	charger gateway.Charger
}

func (o *chargeOp) Charge(ctx context.Context, cred domain.GatewayCredential, req gateway.ChargeRequest) (*gateway.CreatePaymentResult, error) {
	defer o.g.observe("charge", time.Now())
	res, err := o.charger.Charge(ctx, cred, req)
	o.g.count("charge", err)
	return res, err
}

// outcome classifies an error for the outcome label. "rejected" means the
// hub refused the request before calling the provider.
func outcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, gateway.ErrEventIgnored):
		return "ignored"
	case errors.Is(err, domain.ErrInvalidSignature):
		return "invalid_signature"
	case errors.Is(err, domain.ErrProvider):
		return "provider_error"
	case errors.Is(err, domain.ErrInvalidInput), errors.Is(err, domain.ErrUnsupported):
		return "rejected"
	default:
		return "error"
	}
}
