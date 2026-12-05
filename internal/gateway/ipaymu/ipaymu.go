// Package ipaymu adapts iPaymu's API v2 direct payments
// (https://ipaymu.com/en/api-documentation/). Virtual accounts and retail
// outlets return a payment number, QRIS a QR string. iPaymu has no refund
// API, so there is no Refunder.
//
// Secrets: va (the merchant's iPaymu account number) and api_key, from the
// dashboard's Integration menu; sandbox and production have different ones.
// Each payment carries its own notify URL, https://<hub>/webhooks/ipaymu/<merchant_id>.
// In production iPaymu only accepts notify URLs on domains registered and
// activated in its dashboard, and calls from registered IP addresses.
package ipaymu

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

const (
	SecretVA     = "va"
	SecretAPIKey = "api_key"

	directPath = "/api/v2/payment/direct"
	statusPath = "/api/v2/transaction"

	timeLayout = "2006-01-02 15:04:05" // iPaymu's times, in WIB
)

var defaultEndpoints = gateway.Endpoints{
	Sandbox:    "https://sandbox.ipaymu.com",
	Production: "https://my.ipaymu.com",
}

// channel is iPaymu's paymentMethod and paymentChannel, and the longest
// expiry in hours it accepts: -1 when the expiry can't be set at all.
type channel struct {
	method, code string
	maxHours     int64
}

var channels = map[domain.Method]map[domain.Channel]channel{
	domain.MethodVirtualAccount: {
		domain.ChannelBCA:     {method: "va", code: "bca", maxHours: -1},
		domain.ChannelBNI:     {method: "va", code: "bni"},
		domain.ChannelBRI:     {method: "va", code: "bri", maxHours: 2},
		domain.ChannelMandiri: {method: "va", code: "mandiri"},
		domain.ChannelPermata: {method: "va", code: "permata"},
		domain.ChannelCIMB:    {method: "va", code: "cimb"},
		domain.ChannelBSI:     {method: "va", code: "bsi", maxHours: 3},
	},
	domain.MethodQRIS: {domain.ChannelQRIS: {method: "qris", code: "mpm", maxHours: -1}},
	domain.MethodRetailOutlet: {
		domain.ChannelAlfamart:  {method: "cstore", code: "alfamart", maxHours: -1},
		domain.ChannelIndomaret: {method: "cstore", code: "indomaret"},
	},
}

type Options struct {
	HTTPClient *http.Client
	Endpoints  gateway.Endpoints // overrides for tests
	Now        func() time.Time
}

type Gateway struct {
	client    *http.Client
	endpoints gateway.Endpoints
	now       func() time.Time
}

func New(opts Options) *Gateway {
	g := &Gateway{client: opts.HTTPClient, endpoints: opts.Endpoints.Or(defaultEndpoints), now: opts.Now}
	if g.client == nil {
		g.client = gateway.DefaultHTTPClient()
	}
	if g.now == nil {
		g.now = time.Now
	}
	return g
}

var _ gateway.Gateway = (*Gateway)(nil)

func (g *Gateway) Provider() domain.Provider { return domain.ProviderIPaymu }

func (g *Gateway) ValidateCredentials(cred domain.GatewayCredential) error {
	return gateway.RequireSecrets(cred, SecretVA, SecretAPIKey)
}

type directRequest struct {
	Name           string `json:"name"`
	Phone          string `json:"phone"`
	Email          string `json:"email"`
	Amount         int64  `json:"amount"`
	NotifyURL      string `json:"notifyUrl"`
	ReferenceID    string `json:"referenceId"`
	PaymentMethod  string `json:"paymentMethod"`
	PaymentChannel string `json:"paymentChannel"`
	Expired        int64  `json:"expired,omitempty"`
	Comments       string `json:"comments,omitempty"`
	FeeDirection   string `json:"feeDirection"`
}

type directData struct {
	TransactionID json.Number `json:"TransactionId"`
	PaymentNo     string      `json:"PaymentNo"`
	QRString      string      `json:"QrString"`
	QRImage       string      `json:"QrImage"`
	Expired       string      `json:"Expired"`
}

type envelope struct {
	Status  int             `json:"Status"`
	Message string          `json:"Message"`
	Data    json.RawMessage `json:"Data"`
}

func (g *Gateway) CreatePayment(ctx context.Context, cred domain.GatewayCredential, req gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	ch, ok := channels[req.Method][req.Channel]
	if !ok {
		return nil, gateway.UnsupportedChannel(domain.ProviderIPaymu, req.Method, req.Channel)
	}
	switch {
	case req.Currency != "" && req.Currency != "IDR":
		return nil, domain.Invalid("currency", "ipaymu accepts IDR only")
	case req.Customer.Email == "":
		return nil, domain.Invalid("customer.email", "is required by ipaymu")
	case req.Customer.Phone == "":
		return nil, domain.Invalid("customer.phone", "is required by ipaymu")
	case req.NotifyURL == "":
		return nil, domain.Invalid("notify_url", "ipaymu needs a notify URL: set PUBLIC_URL")
	}
	name := req.Customer.Name
	if name == "" {
		name = req.Customer.Email
	}
	body := directRequest{
		Name: name, Phone: req.Customer.Phone, Email: req.Customer.Email,
		Amount: req.Amount, NotifyURL: req.NotifyURL, ReferenceID: req.PaymentID,
		PaymentMethod: ch.method, PaymentChannel: ch.code,
		Expired:      expiryHours(req.ExpiresAt, g.now(), ch.maxHours),
		Comments:     req.Description,
		FeeDirection: "MERCHANT", // the merchant's price is what the customer pays
	}
	var data directData
	if err := g.call(ctx, cred, directPath, body, &data); err != nil {
		return nil, err
	}
	res := &gateway.CreatePaymentResult{ProviderRef: data.TransactionID.String(), Status: domain.StatusPending}
	if t := gateway.ParseTime(timeLayout, data.Expired, gateway.WIB); t != nil {
		res.ExpiresAt = *t
	}
	switch req.Method {
	case domain.MethodVirtualAccount:
		res.Action.VirtualAccountNumber = data.PaymentNo
	case domain.MethodRetailOutlet:
		res.Action.PaymentCode = data.PaymentNo
	case domain.MethodQRIS:
		res.Action.QRString, res.Action.QRImageURL = data.QRString, data.QRImage
		if res.Action.QRString == "" {
			res.Action.QRString = data.PaymentNo
		}
	}
	return res, nil
}

type statusData struct {
	TransactionID json.Number `json:"TransactionId"`
	Status        int         `json:"Status"`
	SuccessDate   string      `json:"SuccessDate"`
}

func (g *Gateway) GetStatus(ctx context.Context, cred domain.GatewayCredential, ref gateway.PaymentRef) (*gateway.StatusResult, error) {
	id, err := strconv.ParseInt(ref.ProviderRef, 10, 64)
	if err != nil {
		return nil, domain.Invalid("provider_ref", "ipaymu looks payments up by its numeric transaction id")
	}
	var data statusData
	if err := g.call(ctx, cred, statusPath, map[string]any{"transactionId": id, "account": cred.Secret(SecretVA)}, &data); err != nil {
		return nil, err
	}
	res := &gateway.StatusResult{ProviderRef: ref.ProviderRef, Status: mapStatus(data.Status)}
	if res.Status == domain.StatusPaid {
		res.PaidAt = gateway.ParseTime(timeLayout, data.SuccessDate, gateway.WIB)
	}
	return res, nil
}

// call signs and posts a JSON request and unwraps iPaymu's {Status, Message,
// Data} envelope into out.
func (g *Gateway) call(ctx context.Context, cred domain.GatewayCredential, path string, in, out any) error {
	raw, err := encode(in)
	if err != nil {
		return err
	}
	va, key := cred.Secret(SecretVA), cred.Secret(SecretAPIKey)
	resp, err := gateway.Do(ctx, g.client, gateway.HTTPRequest{
		Method: http.MethodPost,
		URL:    g.endpoints.For(cred.Environment) + path,
		Headers: map[string]string{
			"va":        va,
			"signature": requestSignature(http.MethodPost, va, key, raw),
			"timestamp": g.now().In(gateway.WIB).Format("20060102150405"),
		},
		Body: raw,
	})
	if err != nil {
		return err
	}
	var env envelope
	decodeErr := json.Unmarshal(resp.Body, &env)
	status := resp.StatusCode
	if status < 300 && decodeErr == nil && env.Status >= 300 {
		status = env.Status // errors inside a 200 answer
	}
	if status >= 300 || decodeErr != nil {
		msg := env.Message
		if msg == "" {
			msg = string(bytes.TrimSpace(resp.Body))
		}
		return &gateway.ProviderError{Provider: domain.ProviderIPaymu, StatusCode: status, Message: msg}
	}
	return gateway.DecodeJSON(domain.ProviderIPaymu, env.Data, out)
}

// encode marshals like JavaScript's JSON.stringify, which iPaymu's examples
// sign: compact, with no HTML escaping.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// requestSignature is HMAC-SHA256(api_key, METHOD:va:sha256hex(body):api_key).
func requestSignature(method, va, apiKey string, body []byte) string {
	sum := sha256.Sum256(body)
	return hmacHex(apiKey, method+":"+va+":"+hex.EncodeToString(sum[:])+":"+apiKey)
}

func hmacHex(key, msg string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

// mapStatus reads a transaction's Status. iPaymu documents 1, 6 and 7 as
// paid, 0 as pending and -2 as expired; anything else stays pending.
func mapStatus(s int) domain.Status {
	switch s {
	case 1, 6, 7:
		return domain.StatusPaid
	case -2:
		return domain.StatusExpired
	default:
		return domain.StatusPending
	}
}

// expiryHours converts an expiry time to iPaymu's "expired" in whole hours,
// rounded up and capped per channel. Zero leaves iPaymu's default.
func expiryHours(expires, now time.Time, maxHours int64) int64 {
	if expires.IsZero() || maxHours < 0 {
		return 0
	}
	d := expires.Sub(now)
	h := int64((d + time.Hour - 1) / time.Hour)
	if h < 1 {
		h = 1
	}
	if maxHours > 0 && h > maxHours {
		h = maxHours
	}
	return h
}
