// Package faspay adapts Faspay Debit's JSON API
// (https://docs.faspay.co.id/merchant-integration/api-reference-1/debit-transaction).
// Virtual accounts return the account number (Faspay's trx_id); every
// payment also has Faspay's page as the redirect URL, where QRIS, e-wallets
// and retail outlets are paid. Faspay Debit has no refund API, so there is no
// Refunder.
//
// Secrets: merchant_id, merchant_name, user_id and password, from Faspay's
// integration team. Faspay sends notifications to the URL registered for the
// merchant on its side: https://<hub>/webhooks/faspay/<merchant_id>.
//
// Amounts are sent with two implied decimals (Rp10,000 is "1000000"), as
// Faspay requires.
package faspay

import (
	"bytes"
	"context"
	"crypto/md5"  //nolint:gosec // Faspay's signature scheme, not our choice
	"crypto/sha1" //nolint:gosec // Faspay's signature scheme, not our choice
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

const (
	SecretMerchantID   = "merchant_id"
	SecretMerchantName = "merchant_name"
	SecretUserID       = "user_id"
	SecretPassword     = "password"

	postPath    = "/cvr/300011/10"
	inquiryPath = "/cvr/100004/10"

	timeLayout = "2006-01-02 15:04:05" // Faspay's times, in WIB
	maxExpiry  = 30 * 24 * time.Hour
)

// The production host isn't in Faspay's public docs; it is the one Faspay's
// own libraries use. Override it with Options.Endpoints.
var defaultEndpoints = gateway.Endpoints{
	Sandbox:    "https://debit-sandbox.faspay.co.id",
	Production: "https://web.faspay.co.id",
}

var channels = map[domain.Method]map[domain.Channel]string{
	domain.MethodVirtualAccount: {
		domain.ChannelBCA:     "702",
		domain.ChannelBNI:     "801",
		domain.ChannelBRI:     "800",
		domain.ChannelMandiri: "802",
		domain.ChannelPermata: "402",
		domain.ChannelCIMB:    "825",
		domain.ChannelBSI:     "723",
	},
	domain.MethodQRIS: {domain.ChannelQRIS: "711"}, // ShopeePay QRIS
	domain.MethodEWallet: {
		domain.ChannelOVO:       "812",
		domain.ChannelDANA:      "819",
		domain.ChannelShopeePay: "713",
		domain.ChannelLinkAja:   "716",
	},
	domain.MethodRetailOutlet: {
		domain.ChannelIndomaret: "706",
		domain.ChannelAlfamart:  "707",
	},
}

type Options struct {
	HTTPClient *http.Client
	Endpoints  gateway.Endpoints // overrides, for tests or a production host Faspay gives you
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

var (
	_ gateway.Gateway      = (*Gateway)(nil)
	_ gateway.Acknowledger = (*Gateway)(nil)
)

func (g *Gateway) Provider() domain.Provider { return domain.ProviderFaspay }

func (g *Gateway) ValidateCredentials(cred domain.GatewayCredential) error {
	return gateway.RequireSecrets(cred, SecretMerchantID, SecretMerchantName, SecretUserID, SecretPassword)
}

type item struct {
	Product     string `json:"product"`
	Qty         string `json:"qty"`
	Amount      string `json:"amount"`
	PaymentPlan string `json:"payment_plan"`
	MerchantID  string `json:"merchant_id"`
	Tenor       string `json:"tenor"`
}

type postRequest struct {
	Request        string `json:"request"`
	MerchantID     string `json:"merchant_id"`
	Merchant       string `json:"merchant"`
	BillNo         string `json:"bill_no"`
	BillReff       string `json:"bill_reff"`
	BillDate       string `json:"bill_date"`
	BillExpired    string `json:"bill_expired"`
	BillDesc       string `json:"bill_desc"`
	BillCurrency   string `json:"bill_currency"`
	BillGross      string `json:"bill_gross"`
	BillMiscfee    string `json:"bill_miscfee"`
	BillTotal      string `json:"bill_total"`
	CustNo         string `json:"cust_no"`
	CustName       string `json:"cust_name"`
	PaymentChannel string `json:"payment_channel"`
	PayType        string `json:"pay_type"`
	Msisdn         string `json:"msisdn"`
	Email          string `json:"email"`
	Terminal       string `json:"terminal"`
	Item           []item `json:"item"`
	Reserve1       string `json:"reserve1"`
	Reserve2       string `json:"reserve2"`
	Signature      string `json:"signature"`
}

type postResponse struct {
	TrxID        string `json:"trx_id"`
	BillNo       string `json:"bill_no"`
	ResponseCode string `json:"response_code"`
	ResponseDesc string `json:"response_desc"`
	RedirectURL  string `json:"redirect_url"`
}

func (g *Gateway) CreatePayment(ctx context.Context, cred domain.GatewayCredential, req gateway.CreatePaymentRequest) (*gateway.CreatePaymentResult, error) {
	code, ok := channels[req.Method][req.Channel]
	if !ok {
		return nil, gateway.UnsupportedChannel(domain.ProviderFaspay, req.Method, req.Channel)
	}
	msisdn := digitsOnly(req.Customer.Phone)
	switch {
	case req.Currency != "" && req.Currency != "IDR":
		return nil, domain.Invalid("currency", "faspay accepts IDR only")
	case req.Customer.Email == "":
		return nil, domain.Invalid("customer.email", "is required by faspay")
	case msisdn == "":
		return nil, domain.Invalid("customer.phone", "is required by faspay")
	}
	now := g.now()
	expires := req.ExpiresAt
	if expires.IsZero() {
		expires = now.Add(24 * time.Hour)
	}
	if expires.Sub(now) > maxExpiry {
		expires = now.Add(maxExpiry)
	}
	desc := req.Description
	if desc == "" {
		desc = "Payment " + req.PaymentID
	}
	name := req.Customer.Name
	if name == "" {
		name = req.Customer.Email
	}
	custNo := req.CustomerRef
	if custNo == "" {
		custNo = req.PaymentID
	}
	merchantID := cred.Secret(SecretMerchantID)
	total := amount(req.Amount)
	body := postRequest{
		Request:        "Post Data Transaction",
		MerchantID:     merchantID,
		Merchant:       truncate(cred.Secret(SecretMerchantName), 32),
		BillNo:         req.PaymentID,
		BillReff:       req.PaymentID,
		BillDate:       now.In(gateway.WIB).Format(timeLayout),
		BillExpired:    expires.In(gateway.WIB).Format(timeLayout),
		BillDesc:       truncate(desc, 128),
		BillCurrency:   "IDR",
		BillGross:      total,
		BillMiscfee:    "0",
		BillTotal:      total,
		CustNo:         truncate(custNo, 32),
		CustName:       truncate(name, 128),
		PaymentChannel: code,
		PayType:        "1",
		Msisdn:         msisdn,
		Email:          req.Customer.Email,
		Terminal:       "10",
		Item: []item{{
			Product: truncate(desc, 50), Qty: "1", Amount: total, PaymentPlan: "01", MerchantID: merchantID, Tenor: "00",
		}},
		Signature: signature(cred, req.PaymentID),
	}
	var res postResponse
	if err := g.call(ctx, cred, postPath, body, &res); err != nil {
		return nil, err
	}
	if res.ResponseCode != "00" {
		return nil, refused(res.ResponseCode, res.ResponseDesc)
	}
	trxID := strings.TrimSpace(res.TrxID)
	result := &gateway.CreatePaymentResult{
		ProviderRef: trxID,
		Status:      domain.StatusPending,
		ExpiresAt:   expires.Truncate(time.Second),
		Action:      domain.PaymentAction{RedirectURL: res.RedirectURL},
	}
	if req.Method == domain.MethodVirtualAccount {
		result.Action.VirtualAccountNumber = trxID // Faspay's VA number is its trx_id
	}
	return result, nil
}

type inquiryResponse struct {
	TrxID             string `json:"trx_id"`
	PaymentDate       string `json:"payment_date"`
	PaymentStatusCode string `json:"payment_status_code"`
	ResponseCode      string `json:"response_code"`
	ResponseDesc      string `json:"response_desc"`
}

func (g *Gateway) GetStatus(ctx context.Context, cred domain.GatewayCredential, ref gateway.PaymentRef) (*gateway.StatusResult, error) {
	if ref.ProviderRef == "" {
		return nil, domain.Invalid("provider_ref", "faspay looks payments up by its trx_id")
	}
	var res inquiryResponse
	err := g.call(ctx, cred, inquiryPath, map[string]string{
		"request":     "Inquiry Payment Status",
		"trx_id":      ref.ProviderRef,
		"merchant_id": cred.Secret(SecretMerchantID),
		"bill_no":     ref.PaymentID,
		"signature":   signature(cred, ref.PaymentID),
	}, &res)
	if err != nil {
		return nil, err
	}
	if res.ResponseCode != "00" {
		return nil, refused(res.ResponseCode, res.ResponseDesc)
	}
	st := &gateway.StatusResult{ProviderRef: ref.ProviderRef, Status: mapStatus(res.PaymentStatusCode)}
	if st.Status == domain.StatusPaid {
		st.PaidAt = gateway.ParseTime(timeLayout, res.PaymentDate, gateway.WIB)
	}
	return st, nil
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
		return &gateway.ProviderError{Provider: domain.ProviderFaspay, StatusCode: resp.StatusCode, Message: string(bytes.TrimSpace(resp.Body))}
	}
	// Faspay answers a complete request from an unknown merchant, or with a
	// wrong signature, with an empty 200 (seen on its sandbox). Report it as
	// rejected credentials, not as an unknown outcome: that would blame
	// Faspay's health for one merchant's wrong keys.
	if len(bytes.TrimSpace(resp.Body)) == 0 {
		return &gateway.ProviderError{
			Provider: domain.ProviderFaspay, StatusCode: http.StatusUnauthorized,
			Message: "empty response: Faspay answers this way when merchant_id, user_id or password is wrong",
		}
	}
	return gateway.DecodeJSON(domain.ProviderFaspay, resp.Body, out)
}

// refused reports a Faspay response_code other than 00. 66 (internal error)
// and 96 (system malfunction) leave the outcome unknown.
func refused(code, desc string) error {
	status := http.StatusUnprocessableEntity
	if code == "66" || code == "96" {
		status = http.StatusBadGateway
	}
	return &gateway.ProviderError{Provider: domain.ProviderFaspay, StatusCode: status, Message: code + " " + desc}
}

// signature is sha1(md5(user_id + password + parts...)), both as hex.
func signature(cred domain.GatewayCredential, parts ...string) string {
	m := md5.Sum([]byte(cred.Secret(SecretUserID) + cred.Secret(SecretPassword) + strings.Join(parts, ""))) //nolint:gosec // Faspay's scheme
	s := sha1.Sum([]byte(hex.EncodeToString(m[:])))                                                         //nolint:gosec // Faspay's scheme
	return hex.EncodeToString(s[:])
}

// mapStatus reads payment_status_code. Reversals (4) need a person: they are
// reported as pending and ignored in notifications.
func mapStatus(code string) domain.Status {
	switch code {
	case "2":
		return domain.StatusPaid
	case "3":
		return domain.StatusFailed
	case "7":
		return domain.StatusExpired
	case "8":
		return domain.StatusCancelled
	default: // 0 unprocessed, 1 in process, 4 reversal, 5 no bills found, 9 unknown
		return domain.StatusPending
	}
}

// amount writes rupiah with Faspay's two implied decimals.
func amount(rupiah int64) string { return strconv.FormatInt(rupiah*100, 10) }

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
