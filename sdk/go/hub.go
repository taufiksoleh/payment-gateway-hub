// Package hub is the Go client for Payment Gateway Hub.
//
//	c := hub.New("https://pay.example.com", os.Getenv("HUB_API_KEY"))
//	p, err := c.CreatePayment(ctx, hub.CreatePayment{
//		OrderID: "INV-1", Method: "virtual_account", Channel: "bca", Amount: 75000,
//	}, hub.IdempotencyKey("INV-1"))
//
// It has no dependencies beyond the standard library.
package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client calls the hub's API with a merchant API key.
type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient replaces the default client (30 second timeout).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.http = h } }

// New returns a client for the hub at baseURL.
func New(baseURL, apiKey string, opts ...Option) *Client {
	c := &Client{baseURL: strings.TrimSuffix(baseURL, "/"), apiKey: apiKey, http: &http.Client{Timeout: 30 * time.Second}}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Error is the hub's error answer.
type Error struct {
	StatusCode int
	Code       string // invalid_input, not_found, conflict, provider_error, ...
	Message    string
	Field      string
	RequestID  string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("hub: %d %s: %s", e.StatusCode, e.Code, e.Message)
	if e.Field != "" {
		s += " (" + e.Field + ")"
	}
	return s
}

// RequestOption adjusts one request.
type RequestOption func(*http.Request)

// IdempotencyKey makes a create or refund safe to retry: the hub answers a
// repeat with the first result instead of acting twice.
func IdempotencyKey(key string) RequestOption {
	return func(r *http.Request) { r.Header.Set("Idempotency-Key", key) }
}

func (c *Client) do(ctx context.Context, method, path string, in, out any, opts ...RequestOption) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "payment-gateway-hub-go")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(req)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var e struct {
			Error struct {
				Code, Message, Field string
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &Error{
			StatusCode: resp.StatusCode, Code: e.Error.Code, Message: e.Error.Message, Field: e.Error.Field,
			RequestID: resp.Header.Get("X-Request-Id"),
		}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func esc(s string) string { return url.PathEscape(s) }

// query encodes non-empty values.
func query(kv ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			q.Set(kv[i], kv[i+1])
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func itoa(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}
