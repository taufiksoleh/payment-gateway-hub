package ipaymu

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

// ParseWebhook verifies an iPaymu callback, sent as a form or as JSON
// depending on the dashboard setting. The signature, in the signature field
// or the X-Signature header, is HMAC-SHA256 keyed with the merchant's VA over
// the callback's other fields sorted by name and encoded as PHP's
// json_encode does.
func (g *Gateway) ParseWebhook(_ context.Context, cred domain.GatewayCredential, req gateway.WebhookRequest) (*gateway.WebhookEvent, error) {
	fields, err := parseCallback(req.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: ipaymu callback: %w", domain.ErrInvalidInput, err)
	}
	got := req.Headers.Get("X-Signature")
	if raw, ok := fields["signature"]; ok {
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			got = s
		}
		delete(fields, "signature")
	}
	va := cred.Secret(SecretVA)
	signed, err := phpSortedJSON(fields)
	if err != nil {
		return nil, fmt.Errorf("%w: ipaymu callback: %w", domain.ErrInvalidInput, err)
	}
	want := hmacHex(va, string(signed))
	got = strings.ToLower(strings.TrimSpace(got))
	if got == "" || va == "" || !hmac.Equal([]byte(got), []byte(want)) {
		return nil, domain.ErrInvalidSignature
	}

	ev := &gateway.WebhookEvent{PaymentID: str(fields["reference_id"]), ProviderRef: str(fields["trx_id"])}
	switch str(fields["status_code"]) {
	case "1":
		ev.Status = domain.StatusPaid
		ev.PaidAt = gateway.ParseTime(timeLayout, str(fields["paid_at"]), gateway.WIB)
	case "-2":
		ev.Status = domain.StatusExpired
	default: // 0: pending
		return nil, gateway.ErrEventIgnored
	}
	if ev.PaymentID == "" {
		return nil, gateway.ErrEventIgnored
	}
	return ev, nil
}

// parseCallback reads a JSON object or a form into raw JSON values; form
// values become JSON strings, as PHP's $_POST holds them.
func parseCallback(body []byte) (map[string]json.RawMessage, error) {
	fields := map[string]json.RawMessage{}
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '{' {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&fields); err != nil {
			return nil, err
		}
		return fields, nil
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	for k, v := range form {
		if len(v) == 0 {
			continue
		}
		raw, _ := json.Marshal(v[len(v)-1])
		fields[k] = raw
	}
	return fields, nil
}

// str reads a field as text, whether it was a JSON string or number.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

// phpSortedJSON encodes fields with keys sorted, the way PHP's ksort and
// json_encode with default flags would: slashes escaped, non-ASCII as
// \uXXXX, nested objects and numbers kept as sent.
func phpSortedJSON(fields map[string]json.RawMessage) ([]byte, error) {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		phpString(&buf, k)
		buf.WriteByte(':')
		dec := json.NewDecoder(bytes.NewReader(fields[k]))
		dec.UseNumber()
		if err := phpValue(dec, &buf); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// phpValue copies one JSON value from dec to buf, re-escaping strings.
func phpValue(dec *json.Decoder, buf *bytes.Buffer) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch t := tok.(type) {
	case json.Delim:
		closing := json.Delim('}')
		if t == '[' {
			closing = ']'
		}
		buf.WriteByte(byte(t))
		for first := true; ; first = false {
			if !dec.More() {
				if _, err := dec.Token(); err != nil { // the closing delimiter
					return err
				}
				buf.WriteByte(byte(closing))
				return nil
			}
			if !first {
				buf.WriteByte(',')
			}
			if t == '{' {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				phpString(buf, key.(string))
				buf.WriteByte(':')
			}
			if err := phpValue(dec, buf); err != nil {
				return err
			}
		}
	case string:
		phpString(buf, t)
	case json.Number:
		buf.WriteString(t.String())
	case bool:
		buf.WriteString(strconv.FormatBool(t))
	case nil:
		buf.WriteString("null")
	default:
		return io.ErrUnexpectedEOF
	}
	return nil
}

// phpString writes s as PHP's json_encode does by default.
func phpString(buf *bytes.Buffer, s string) {
	const hexDigits = "0123456789abcdef"
	u := func(r rune) {
		buf.WriteString(`\u`)
		buf.WriteByte(hexDigits[r>>12&0xf])
		buf.WriteByte(hexDigits[r>>8&0xf])
		buf.WriteByte(hexDigits[r>>4&0xf])
		buf.WriteByte(hexDigits[r&0xf])
	}
	buf.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			buf.WriteString(`\"`)
		case r == '\\':
			buf.WriteString(`\\`)
		case r == '/':
			buf.WriteString(`\/`)
		case r == '\b':
			buf.WriteString(`\b`)
		case r == '\f':
			buf.WriteString(`\f`)
		case r == '\n':
			buf.WriteString(`\n`)
		case r == '\r':
			buf.WriteString(`\r`)
		case r == '\t':
			buf.WriteString(`\t`)
		case r < 0x20:
			u(r)
		case r < 0x80:
			buf.WriteRune(r)
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			u(hi)
			u(lo)
		default:
			u(r)
		}
	}
	buf.WriteByte('"')
}
