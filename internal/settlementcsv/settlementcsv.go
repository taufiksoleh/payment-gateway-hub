// Package settlementcsv reads providers' settlement reports exported as CSV.
// Providers name their columns differently and change them over time, so
// columns are found by common names and can be named explicitly instead.
package settlementcsv

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
)

// Columns names the CSV header for each field. Empty fields are found
// automatically from the names in candidates.
type Columns struct {
	Reference   string
	ProviderRef string
	Type        string
	Gross       string
	Fee         string
	Tax         string
	Net         string
	SettledAt   string
}

// candidates lists header names seen in provider exports, normalized
// (lowercase, underscores), most specific first.
var candidates = map[string][]string{
	"reference":    {"order_id", "reference_id", "external_id", "merchant_reference", "merchant_order_id", "invoice_number", "invoice", "reference"},
	"provider_ref": {"transaction_id", "payment_request_id", "provider_ref", "trx_id"},
	"type":         {"transaction_type", "type", "settlement_type"},
	"gross":        {"gross_amount", "transaction_amount", "gross", "amount"},
	"fee":          {"fee_amount", "merchant_fee", "total_fee", "mdr", "fee", "fees"},
	"tax":          {"tax_amount", "vat", "ppn", "tax"},
	"net":          {"net_amount", "nett_amount", "settlement_amount", "net"},
	"settled_at":   {"settlement_time", "settlement_date", "settled_at", "settlement_at", "date"},
}

// wib is used for times without an offset; Indonesian exports use local time.
var wib = time.FixedZone("WIB", 7*60*60)

// Parse reads every data row of a report into settlement lines for provider,
// refusing more than maxRows rows. Errors are domain validation errors that
// name the row.
func Parse(data []byte, provider domain.Provider, cols Columns, maxRows int) ([]domain.SettlementLine, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // Excel's UTF-8 byte order mark
	cr := csv.NewReader(bytes.NewReader(data))
	cr.Comma = sniffDelimiter(data)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true

	header, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, domain.Invalid("csv", "is empty")
	}
	if err != nil {
		return nil, domain.Invalid("csv", err.Error())
	}
	idx, err := locate(header, cols)
	if err != nil {
		return nil, err
	}

	var lines []domain.SettlementLine
	for row := 2; ; row++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, domain.Invalid("csv", fmt.Sprintf("row %d: %v", row, err))
		}
		if blank(rec) {
			continue
		}
		if len(lines) == maxRows {
			return nil, domain.Invalid("csv", fmt.Sprintf("more than %d rows; split the report", maxRows))
		}
		line, err := parseRow(rec, idx, provider)
		if err != nil {
			return nil, domain.Invalid("csv", fmt.Sprintf("row %d: %v", row, err))
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return nil, domain.Invalid("csv", "has no data rows")
	}
	return lines, nil
}

// sniffDelimiter picks ';' when the header line has more of them than
// commas, as in exports from Excel with Indonesian regional settings.
func sniffDelimiter(head []byte) rune {
	line, _, _ := bytes.Cut(head, []byte("\n"))
	if bytes.Count(line, []byte(";")) > bytes.Count(line, []byte(",")) {
		return ';'
	}
	return ','
}

// columnIndex holds each field's position in a row; -1 when absent.
type columnIndex map[string]int

func locate(header []string, cols Columns) (columnIndex, error) {
	pos := map[string]int{}
	for i, h := range header {
		pos[normalize(h)] = i
	}
	explicit := map[string]string{
		"reference": cols.Reference, "provider_ref": cols.ProviderRef, "type": cols.Type, "gross": cols.Gross,
		"fee": cols.Fee, "tax": cols.Tax, "net": cols.Net, "settled_at": cols.SettledAt,
	}
	idx := columnIndex{}
	used := map[int]bool{}
	for _, field := range []string{"reference", "provider_ref", "type", "gross", "fee", "tax", "net", "settled_at"} {
		idx[field] = -1
		if name := explicit[field]; name != "" {
			i, ok := pos[normalize(name)]
			if !ok {
				return nil, domain.Invalid(field+"_column", fmt.Sprintf("no column named %q in the header", name))
			}
			idx[field], used[i] = i, true
			continue
		}
		for _, c := range candidates[field] {
			if i, ok := pos[c]; ok && !used[i] {
				idx[field], used[i] = i, true
				break
			}
		}
	}
	switch {
	case idx["reference"] < 0 && idx["provider_ref"] < 0:
		return nil, domain.Invalid("reference_column", "no order reference or transaction id column found; name it with reference_column or provider_ref_column")
	case idx["gross"] < 0:
		return nil, domain.Invalid("gross_column", "no amount column found; name it with gross_column")
	case idx["settled_at"] < 0:
		return nil, domain.Invalid("settled_at_column", "no settlement date column found; name it with settled_at_column")
	}
	return idx, nil
}

func normalize(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	return strings.NewReplacer(" ", "_", "-", "_", ".", "_").Replace(h)
}

func blank(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

func parseRow(rec []string, idx columnIndex, provider domain.Provider) (domain.SettlementLine, error) {
	get := func(field string) string {
		if i := idx[field]; i >= 0 && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	l := domain.SettlementLine{Provider: provider, Reference: get("reference"), ProviderRef: get("provider_ref")}
	if l.Reference == "" && l.ProviderRef == "" {
		return l, errors.New("no order reference or transaction id")
	}

	var err error
	if l.Gross, err = Amount(get("gross")); err != nil {
		return l, fmt.Errorf("gross: %w", err)
	}
	if l.Fee, err = optionalAmount(get("fee")); err != nil {
		return l, fmt.Errorf("fee: %w", err)
	}
	if l.Tax, err = optionalAmount(get("tax")); err != nil {
		return l, fmt.Errorf("tax: %w", err)
	}
	// Exports show fees both as positive costs and as negative deductions.
	l.Fee, l.Tax = abs(l.Fee), abs(l.Tax)
	l.Net = l.Gross - l.Fee - l.Tax
	if s := get("net"); s != "" {
		if l.Net, err = Amount(s); err != nil {
			return l, fmt.Errorf("net: %w", err)
		}
	}
	if l.SettledAt, err = Time(get("settled_at")); err != nil {
		return l, fmt.Errorf("settled_at: %w", err)
	}
	l.Type = settlementType(get("type"), l.Gross)
	return l, nil
}

func settlementType(s string, gross int64) domain.SettlementType {
	s = strings.ToLower(s)
	switch {
	case strings.Contains(s, "refund"), s == "" && gross < 0:
		return domain.SettlementRefund
	case strings.Contains(s, "adjust"):
		return domain.SettlementAdjustment
	case strings.Contains(s, "fee"), strings.Contains(s, "charge"):
		return domain.SettlementFee
	default:
		return domain.SettlementPayment
	}
}

// Amount parses an IDR amount as exports write it: "150000", "150,000",
// "150.000" (Indonesian thousands), "150000.00", "Rp 150.000",
// "-150000" or "(150,000)". IDR has no minor unit, so a decimal part must
// be zero.
func Amount(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("is empty")
	}
	negative := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		negative, s = true, s[1:len(s)-1]
	}
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "Rp"), "IDR"))
	if strings.HasPrefix(s, "-") {
		negative, s = !negative, strings.TrimSpace(s[1:])
	}
	// A separator followed by exactly two digits at the end is a decimal
	// point; every other separator groups thousands.
	if n := len(s); n > 3 && (s[n-3] == '.' || s[n-3] == ',') && !strings.ContainsAny(s[n-2:], ".,") {
		if s[n-2:] != "00" {
			return 0, fmt.Errorf("%q has a fraction of a rupiah", s)
		}
		s = s[:n-3]
	}
	s = strings.ReplaceAll(s, " ", "")
	groups := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '.' })
	for _, g := range groups[min(1, len(groups)):] {
		if len(g) != 3 { // "12.5" is a fraction, not twelve thousand five
			return 0, fmt.Errorf("%q is not an amount", s)
		}
	}
	digits := strings.Join(groups, "")
	v, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || digits == "" {
		return 0, fmt.Errorf("%q is not an amount", s)
	}
	if negative {
		v = -v
	}
	return v, nil
}

func optionalAmount(s string) (int64, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	return Amount(s)
}

var layouts = []string{
	time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02",
	"02/01/2006 15:04:05", "02/01/2006 15:04", "02/01/2006", "02-01-2006 15:04:05", "02-01-2006",
	"2 Jan 2006 15:04", "2 Jan 2006",
}

// Time parses a settlement time. Day-first slashed dates (02/01/2006) are
// read the Indonesian way; times without an offset are WIB.
func Time(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range layouts {
		if t, err := time.ParseInLocation(layout, s, wib); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date this importer reads (use e.g. 2026-11-03 or 03/11/2026)", s)
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
