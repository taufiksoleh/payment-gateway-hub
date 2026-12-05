// Package duitku adapts Duitku's v2 inquiry API
// (https://docs.duitku.com/api/en/). Virtual accounts and retail outlets
// return a payment number, QRIS a QR string, and e-wallets and cards a
// redirect to Duitku's payment page. Duitku has no refund API, so there is no
// Refunder.
//
// Secrets: merchant_code and api_key (the project's codes in the merchant
// portal). Each payment carries its own callback URL,
// https://<hub>/webhooks/duitku/<merchant_id>. Signatures are HMAC-SHA256,
// version 2; Duitku retired MD5 and plain SHA-256 signatures in April 2026.
package duitku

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
	"unicode/utf8"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

const (
	SecretMerchantCode = "merchant_code"
	SecretAPIKey       = "api_key"

	inquiryPath = "/v2/inquiry"
	statusPath  = "/transactionStatus"
)

var defaultEndpoints = gateway.Endpoints{
	Sandbox:    "https://sandbox.duitku.com/webapi/api/merchant",
	Production: "https://passport.duitku.com/webapi/api/merchant",
}

// channel is Duitku's payment method code, and the longest expiry it
// accepts in minutes (0: no limit the hub needs to apply).
type channel struct {
	code       string
	maxMinutes int64
}

var channels = map[domain.Method]map[domain.Channel]channel{
	domain.MethodVirtualAccount: {
		domain.ChannelBCA:     {code: "BC"},
		domain.ChannelMandiri: {code: "M2"},
		domain.ChannelBNI:     {code: "I1"},
		domain.ChannelBRI:     {code: "BR"},
		domain.ChannelCIMB:    {code: "B1"},
		domain.ChannelPermata: {code: "BT"},
		domain.ChannelBSI:     {code: "BV"},
	},
	domain.MethodQRIS: {domain.ChannelQRIS: {code: "SP", maxMinutes: 60}}, // QRIS by ShopeePay
	domain.MethodEWallet: {
		domain.ChannelOVO:       {code: "OV", maxMinutes: 1440},
		domain.ChannelShopeePay: {code: "SA", maxMinutes: 60},
		domain.ChannelDANA:      {code: "DA", maxMinutes: 1440},
		domain.ChannelLinkAja:   {code: "LA", maxMinutes: 1440},
	},
	domain.MethodRetailOutlet: {
		domain.ChannelAlfamart:  {code: "FT"},
		domain.ChannelIndomaret: {code: "IR"},
	},
	domain.MethodCard: {domain.ChannelCard: {code: "VC"}},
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

func (g *Gateway) Provider() domain.Provider { return domain.ProviderDuitku }

func (g *Gateway) ValidateCredentials(cred domain.GatewayCredential) error {
	return gateway.RequireSecrets(cred, SecretMerchantCode, SecretAPIKey)
}

type itemDetail struct {
	Name     string `json:"name"`
	Price    int64  `json:"price"`
	Quantity int    `json:"quantity"`
}

type customerDetail struct {
	FirstName   string `json:"firstName,omitempty"`
	Email       string `json:"email,omitempty"`
	PhoneNumber string `json:"phoneNumber,omitempty"`
}

type inquiryRequest struct {
	MerchantCode     string          `json:"merchantCode"`
	PaymentAmount    int64           `json:"paymentAmount"`
	PaymentMethod    string          `json:"paymentMethod"`
	MerchantOrderID  string          `json:"merchantOrderId"`
	ProductDetails   string          `json:"productDetails"`
	Email            string          `json:"email"`
	PhoneNumber      string          `json:"phoneNumber,omitempty"`
	CustomerVaName   string          `json:"customerVaName"`
	ItemDetails      []itemDetail    `json:"itemDetails"`
	CustomerDetail   *customerDetail `json:"customerDetail,omitempty"`
	CallbackURL      string          `json:"callbackUrl"`
	ReturnURL        string          `json:"returnUrl"`
	ExpiryPeriod     int64           `json:"expiryPeriod,omitempty"`
	SignatureVersion string          `json:"signatureVersion"`
	Signature        string          `json:"signature"`
}

type inquiryResponse struct {
	Reference     string `json:"reference"`
	PaymentURL    string `json:"paymentUrl"`
	VANumber      string `json:"vaNumber"`
	QRString      string `json:"qrString"`
	AppURL        string `json:"AppUrl"`
	StatusCode    string `json:"statusCode"`
	StatusMessage string `json:"statusMessage"`
}

func (g *Gateway) CreatePayment(ctx context.Context, cred domain.GatewayCredential, req gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	ch, ok := channels[req.Method][req.Channel]
	if !ok {
		return nil, gateway.UnsupportedChannel(domain.ProviderDuitku, req.Method, req.Channel)
	}
	if req.Currency != "" && req.Currency != "IDR" {
		return nil, domain.Invalid("currency", "duitku accepts IDR only")
	}
	if req.Customer.Email == "" {
		return nil, domain.Invalid("customer.email", "is required by duitku")
	}
	if req.NotifyURL == "" || req.ReturnURL == "" {
		return nil, domain.Invalid("return_url", "duitku needs a callback and a return URL: set PUBLIC_URL")
	}
	product := req.Description
	if product == "" {
		product = "Payment " + req.PaymentID
	}
	vaName := req.Customer.Name
	if vaName == "" {
		vaName = "Customer"
	}
	merchantCode := cred.Secret(SecretMerchantCode)
	body := inquiryRequest{
		MerchantCode:    merchantCode,
		PaymentAmount:   req.Amount,
		PaymentMethod:   ch.code,
		MerchantOrderID: req.PaymentID,
		ProductDetails:  truncate(product, 255),
		Email:           req.Customer.Email,
		PhoneNumber:     req.Customer.Phone,
		CustomerVaName:  truncate(vaName, 20),
		ItemDetails:     []itemDetail{{Name: truncate(product, 255), Price: req.Amount, Quantity: 1}},
		CustomerDetail: &customerDetail{
			FirstName: req.Customer.Name, Email: req.Customer.Email, PhoneNumber: req.Customer.Phone,
		},
		CallbackURL:      req.NotifyURL,
		ReturnURL:        req.ReturnURL,
		ExpiryPeriod:     expiryMinutes(req.ExpiresAt, g.now(), ch.maxMinutes),
		SignatureVersion: "2",
		Signature: sign(cred.Secret(SecretAPIKey),
			merchantCode+req.PaymentID+strconv.FormatInt(req.Amount, 10)+req.Customer.Email+ch.code),
	}

	var res inquiryResponse
	if err := g.call(ctx, cred, inquiryPath, body, &res); err != nil {
		return nil, err
	}
	if res.StatusCode != "00" {
		return nil, &gateway.ProviderError{Provider: domain.ProviderDuitku, StatusCode: http.StatusUnprocessableEntity, Message: res.StatusMessage}
	}
	result := &gateway.CreatePaymentResult{
		ProviderRef: res.Reference,
		Status:      domain.StatusPending,
		Action:      domain.PaymentAction{RedirectURL: res.PaymentURL, DeepLinkURL: res.AppURL},
	}
	if body.ExpiryPeriod > 0 {
		result.ExpiresAt = g.now().Add(time.Duration(body.ExpiryPeriod) * time.Minute)
	}
	switch req.Method {
	case domain.MethodVirtualAccount:
		result.Action.VirtualAccountNumber = res.VANumber
	case domain.MethodRetailOutlet:
		result.Action.PaymentCode = res.VANumber
	case domain.MethodQRIS:
		result.Action.QRString = res.QRString
	}
	return result, nil
}

type statusRequest struct {
	MerchantCode    string `json:"merchantCode"`
	MerchantOrderID string `json:"merchantOrderId"`
	Signature       string `json:"signature"`
}

type statusResponse struct {
	MerchantOrderID string `json:"merchantOrderId"`
	Reference       string `json:"reference"`
	StatusCode      string `json:"statusCode"`
	StatusMessage   string `json:"statusMessage"`
}

// GetStatus asks Duitku for the payment by the hub's id. Duitku rate limits
// this endpoint and blocks heavy callers for an hour; the hub calls it only
// on POST /v1/payments/{id}/sync.
func (g *Gateway) GetStatus(ctx context.Context, cred domain.GatewayCredential, ref gateway.PaymentRef) (*gateway.StatusResult, error) {
	merchantCode := cred.Secret(SecretMerchantCode)
	var res statusResponse
	err := g.call(ctx, cred, statusPath, statusRequest{
		MerchantCode:    merchantCode,
		MerchantOrderID: ref.PaymentID,
		Signature:       sign(cred.Secret(SecretAPIKey), merchantCode+ref.PaymentID),
	}, &res)
	if err != nil {
		return nil, err
	}
	providerRef := res.Reference
	if providerRef == "" {
		providerRef = ref.ProviderRef
	}
	return &gateway.StatusResult{ProviderRef: providerRef, Status: mapStatus(res.StatusCode)}, nil
}

func (g *Gateway) call(ctx context.Context, cred domain.GatewayCredential, path string, in, out any) error {
	raw, err := gateway.EncodeJSON(in)
	if err != nil {
		return err
	}
	resp, err := gateway.Do(ctx, g.client, gateway.HTTPRequest{
		Method: http.MethodPost,
		URL:    g.endpoints.For(cred.Environment) + path,
		Body:   raw,
	})
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &gateway.ProviderError{Provider: domain.ProviderDuitku, StatusCode: resp.StatusCode, Message: errorMessage(resp.Body)}
	}
	return gateway.DecodeJSON(domain.ProviderDuitku, resp.Body, out)
}

// sign is Duitku's lowercase hex HMAC-SHA256 keyed with the API key.
func sign(apiKey, msg string) string {
	m := hmac.New(sha256.New, []byte(apiKey))
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

// mapStatus reads a transactionStatus statusCode. Duitku's "02" covers both
// failed and expired payments, so it maps to failed.
func mapStatus(code string) domain.Status {
	switch code {
	case "00":
		return domain.StatusPaid
	case "02":
		return domain.StatusFailed
	default: // 01: in process
		return domain.StatusPending
	}
}

// expiryMinutes converts an expiry time to Duitku's expiryPeriod, capped at
// the channel's maximum. Zero leaves Duitku's default.
func expiryMinutes(expires, now time.Time, maxMinutes int64) int64 {
	if expires.IsZero() {
		return 0
	}
	m := int64(expires.Sub(now).Round(time.Minute) / time.Minute)
	if m < 1 {
		m = 1
	}
	if maxMinutes > 0 && m > maxMinutes {
		m = maxMinutes
	}
	return m
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func errorMessage(body []byte) string {
	var e struct {
		Message       string `json:"Message"`
		StatusMessage string `json:"statusMessage"`
	}
	if json.Unmarshal(body, &e) == nil {
		if e.Message != "" {
			return e.Message
		}
		if e.StatusMessage != "" {
			return e.StatusMessage
		}
	}
	return string(bytes.TrimSpace(body))
}
