// Package tripay adapts Tripay closed payments (https://tripay.co.id/developer).
// Virtual accounts and retail outlets return a pay code, QRIS a QR string,
// and e-wallets a redirect to Tripay's checkout. Tripay has no refund API, so
// there is no Refunder.
//
// Secrets: api_key, private_key and merchant_code (Merchant → API & Callback).
// Each payment carries its own callback URL, https://<hub>/webhooks/tripay/<merchant_id>,
// so the dashboard's default callback URL is not used.
package tripay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

const (
	SecretAPIKey       = "api_key"
	SecretPrivateKey   = "private_key"
	SecretMerchantCode = "merchant_code"

	createPath = "/transaction/create"
	detailPath = "/transaction/detail"

	// SignatureHeader carries the callback's HMAC-SHA256 of the raw body.
	SignatureHeader = "X-Callback-Signature"
	eventHeader     = "X-Callback-Event"
)

var defaultEndpoints = gateway.Endpoints{
	Sandbox:    "https://tripay.co.id/api-sandbox",
	Production: "https://tripay.co.id/api",
}

// channels maps the hub's method and channel to Tripay's channel code.
var channels = map[domain.Method]map[domain.Channel]string{
	domain.MethodVirtualAccount: {
		domain.ChannelBCA:     "BCAVA",
		domain.ChannelBNI:     "BNIVA",
		domain.ChannelBRI:     "BRIVA",
		domain.ChannelMandiri: "MANDIRIVA",
		domain.ChannelPermata: "PERMATAVA",
		domain.ChannelCIMB:    "CIMBVA",
		domain.ChannelBSI:     "BSIVA",
	},
	domain.MethodQRIS: {domain.ChannelQRIS: "QRIS"},
	domain.MethodEWallet: {
		domain.ChannelOVO:       "OVO",
		domain.ChannelDANA:      "DANA",
		domain.ChannelShopeePay: "SHOPEEPAY",
	},
	domain.MethodRetailOutlet: {
		domain.ChannelAlfamart:  "ALFAMART",
		domain.ChannelIndomaret: "INDOMARET",
	},
}

type Options struct {
	HTTPClient *http.Client
	Endpoints  gateway.Endpoints // overrides for tests
}

type Gateway struct {
	client    *http.Client
	endpoints gateway.Endpoints
}

func New(opts Options) *Gateway {
	g := &Gateway{client: opts.HTTPClient, endpoints: opts.Endpoints.Or(defaultEndpoints)}
	if g.client == nil {
		g.client = gateway.DefaultHTTPClient()
	}
	return g
}

var _ gateway.Gateway = (*Gateway)(nil)

func (g *Gateway) Provider() domain.Provider { return domain.ProviderTripay }

func (g *Gateway) ValidateCredentials(cred domain.GatewayCredential) error {
	return gateway.RequireSecrets(cred, SecretAPIKey, SecretPrivateKey, SecretMerchantCode)
}

type orderItem struct {
	SKU      string `json:"sku,omitempty"`
	Name     string `json:"name"`
	Price    int64  `json:"price"`
	Quantity int    `json:"quantity"`
}

type createRequest struct {
	Method        string      `json:"method"`
	MerchantRef   string      `json:"merchant_ref"`
	Amount        int64       `json:"amount"`
	CustomerName  string      `json:"customer_name"`
	CustomerEmail string      `json:"customer_email"`
	CustomerPhone string      `json:"customer_phone,omitempty"`
	OrderItems    []orderItem `json:"order_items"`
	CallbackURL   string      `json:"callback_url,omitempty"`
	ReturnURL     string      `json:"return_url,omitempty"`
	ExpiredTime   int64       `json:"expired_time,omitempty"`
	Signature     string      `json:"signature"`
}

// transaction is the data of create and detail answers.
type transaction struct {
	Reference   string  `json:"reference"`
	MerchantRef string  `json:"merchant_ref"`
	Status      string  `json:"status"`
	PayCode     string  `json:"pay_code"`
	PayURL      string  `json:"pay_url"`
	CheckoutURL string  `json:"checkout_url"`
	QRString    string  `json:"qr_string"`
	QRURL       string  `json:"qr_url"`
	ExpiredTime flexInt `json:"expired_time"`
	PaidAt      flexInt `json:"paid_at"`
	Amount      flexInt `json:"amount"`
}

type envelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (g *Gateway) CreatePayment(ctx context.Context, cred domain.GatewayCredential, req gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	code, ok := channels[req.Method][req.Channel]
	if !ok {
		return nil, gateway.UnsupportedChannel(domain.ProviderTripay, req.Method, req.Channel)
	}
	if req.Currency != "" && req.Currency != "IDR" {
		return nil, domain.Invalid("currency", "tripay accepts IDR only")
	}
	if req.Customer.Email == "" {
		return nil, domain.Invalid("customer.email", "is required by tripay")
	}
	name := req.Customer.Name
	if name == "" {
		name = req.Customer.Email
	}
	item := req.Description
	if item == "" {
		item = "Payment " + req.PaymentID
	}
	body := createRequest{
		Method:        code,
		MerchantRef:   req.PaymentID,
		Amount:        req.Amount,
		CustomerName:  name,
		CustomerEmail: req.Customer.Email,
		CustomerPhone: req.Customer.Phone,
		OrderItems:    []orderItem{{Name: item, Price: req.Amount, Quantity: 1}},
		CallbackURL:   req.NotifyURL,
		ReturnURL:     req.ReturnURL,
		Signature:     createSignature(cred, req.PaymentID, req.Amount),
	}
	if !req.ExpiresAt.IsZero() {
		body.ExpiredTime = req.ExpiresAt.Unix()
	}

	var tx transaction
	if err := g.call(ctx, cred, http.MethodPost, createPath, body, &tx); err != nil {
		return nil, err
	}
	res := &gateway.CreatePaymentResult{ProviderRef: tx.Reference, Status: mapStatus(tx.Status)}
	if tx.ExpiredTime > 0 {
		res.ExpiresAt = time.Unix(int64(tx.ExpiredTime), 0).UTC()
	}
	switch req.Method {
	case domain.MethodVirtualAccount:
		res.Action.VirtualAccountNumber = tx.PayCode
	case domain.MethodRetailOutlet:
		res.Action.PaymentCode = tx.PayCode
	case domain.MethodQRIS:
		res.Action.QRString, res.Action.QRImageURL = tx.QRString, tx.QRURL
	}
	res.Action.RedirectURL = tx.PayURL
	if res.Action.RedirectURL == "" {
		res.Action.RedirectURL = tx.CheckoutURL
	}
	return res, nil
}

func (g *Gateway) GetStatus(ctx context.Context, cred domain.GatewayCredential, ref gateway.PaymentRef) (*gateway.StatusResult, error) {
	if ref.ProviderRef == "" {
		return nil, domain.Invalid("provider_ref", "tripay looks payments up by its reference")
	}
	var tx transaction
	path := detailPath + "?reference=" + url.QueryEscape(ref.ProviderRef)
	if err := g.call(ctx, cred, http.MethodGet, path, nil, &tx); err != nil {
		return nil, err
	}
	status := mapStatus(tx.Status)
	res := &gateway.StatusResult{ProviderRef: tx.Reference, Status: status}
	if status == domain.StatusPaid {
		res.PaidAt = tx.PaidAt.time()
	}
	return res, nil
}

// call sends a request with the merchant's API key and unwraps Tripay's
// {success, message, data} envelope into out.
func (g *Gateway) call(ctx context.Context, cred domain.GatewayCredential, method, path string, in, out any) error {
	raw, err := gateway.EncodeJSON(in)
	if err != nil {
		return err
	}
	resp, err := gateway.Do(ctx, g.client, gateway.HTTPRequest{
		Method:  method,
		URL:     g.endpoints.For(cred.Environment) + path,
		Headers: map[string]string{"Authorization": "Bearer " + cred.Secret(SecretAPIKey)},
		Body:    raw,
	})
	if err != nil {
		return err
	}
	var env envelope
	decodeErr := json.Unmarshal(resp.Body, &env)
	if resp.StatusCode >= 300 || decodeErr != nil || !env.Success {
		status := resp.StatusCode
		if status < 300 && decodeErr == nil {
			// A clear refusal inside a 200 answer.
			status = http.StatusUnprocessableEntity
		}
		msg := env.Message
		if msg == "" {
			msg = string(bytes.TrimSpace(resp.Body))
		}
		return &gateway.ProviderError{Provider: domain.ProviderTripay, StatusCode: status, Message: msg}
	}
	return gateway.DecodeJSON(domain.ProviderTripay, env.Data, out)
}

// createSignature is HMAC-SHA256(private_key, merchant_code + merchant_ref + amount).
func createSignature(cred domain.GatewayCredential, merchantRef string, amount int64) string {
	return hmacHex(cred.Secret(SecretPrivateKey), cred.Secret(SecretMerchantCode)+merchantRef+strconv.FormatInt(amount, 10))
}

func hmacHex(key, msg string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

func mapStatus(s string) domain.Status {
	switch s {
	case "PAID":
		return domain.StatusPaid
	case "FAILED":
		return domain.StatusFailed
	case "EXPIRED":
		return domain.StatusExpired
	case "REFUND":
		return domain.StatusRefunded
	default: // UNPAID
		return domain.StatusPending
	}
}

// flexInt decodes a Unix time or amount that Tripay sends as a number in
// some answers and as a string in others.
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(b, `"`)
	if len(b) == 0 || string(b) == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		*f = 0 // unreadable: treat as absent rather than fail the payment
		return nil
	}
	*f = flexInt(n)
	return nil
}

func (f flexInt) time() *time.Time {
	if f <= 0 {
		return nil
	}
	t := time.Unix(int64(f), 0).UTC()
	return &t
}
