package console

import (
	"bytes"
	"encoding/base64"
	"html/template"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

var wib = time.FixedZone("WIB", 7*60*60)

var funcs = template.FuncMap{
	"idr":      idr,
	"when":     when,
	"whenp":    func(t *time.Time) string { return whenPtr(t) },
	"mask":     mask,
	"provider": func(p domain.Provider) string { return string(p) },
	"add64":    func(a, b int64) int64 { return a + b },
	"deref":    func(v *int64) int64 { return deref(v) },
	"list":     func(v ...string) []string { return v },
}

// idr formats rupiah with dots between thousands.
func idr(v int64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	s := strconv.FormatInt(v, 10)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString("Rp ")
	for i, d := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(d)
	}
	return b.String()
}

func when(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.In(wib).Format("2 Jan 2006 15:04 WIB")
}

func whenPtr(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return when(*t)
}

func deref(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// mask hides all but the first and last characters of personal data.
func mask(s string) string {
	r := []rune(s)
	switch {
	case len(r) == 0:
		return ""
	case len(r) <= 4:
		return strings.Repeat("•", len(r))
	}
	return string(r[0]) + strings.Repeat("•", len(r)-2) + string(r[len(r)-1])
}

// qrDataURI renders text as a PNG data URI, so the page needs no second
// request carrying the secret in its URL.
func qrDataURI(text string) (template.URL, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	code.Scale = 6
	var b bytes.Buffer
	b.WriteString("data:image/png;base64,")
	b.WriteString(base64.StdEncoding.EncodeToString(code.PNG()))
	return template.URL(b.String()), nil //nolint:gosec // a data URI we built from our own PNG
}
