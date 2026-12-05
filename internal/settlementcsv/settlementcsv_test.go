package settlementcsv_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/settlementcsv"
)

func TestParse_DetectsColumnsAndDerivesNet(t *testing.T) {
	csv := "\xef\xbb\xbfOrder ID,Transaction ID,Gross Amount,Fee,Settlement Time\n" +
		"pay_1,trx-1,150000,-4000,2026-11-03 10:00:00\n" +
		"\n" +
		"pay_2,trx-2,\"(50,000)\",0,2026-11-04\n"
	lines, err := settlementcsv.Parse([]byte(csv), domain.ProviderMidtrans, settlementcsv.Columns{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("got %d lines", len(lines))
	}
	first := lines[0]
	want := time.Date(2026, 11, 3, 3, 0, 0, 0, time.UTC)
	if first.Reference != "pay_1" || first.ProviderRef != "trx-1" || first.Gross != 150000 || first.Fee != 4000 ||
		first.Net != 146000 || first.Type != domain.SettlementPayment || !first.SettledAt.Equal(want) || first.Provider != domain.ProviderMidtrans {
		t.Fatalf("first = %+v", first)
	}
	if lines[1].Gross != -50000 || lines[1].Type != domain.SettlementRefund {
		t.Fatalf("negative gross should be a refund: %+v", lines[1])
	}
}

func TestParse_SemicolonsExplicitColumnsAndType(t *testing.T) {
	csv := "Ref;Jumlah;Potongan;PPN;Bersih;Tanggal;Jenis\n" +
		"pay_9;Rp 1.250.000;12.500;1.375;1.236.125;03/11/2026 14:30;Refund\n"
	cols := settlementcsv.Columns{Reference: "Ref", Gross: "Jumlah", Fee: "Potongan", Tax: "PPN", Net: "Bersih", SettledAt: "Tanggal", Type: "Jenis"}
	lines, err := settlementcsv.Parse([]byte(csv), domain.ProviderDOKU, cols, 10)
	if err != nil {
		t.Fatal(err)
	}
	l := lines[0]
	if l.Gross != 1250000 || l.Fee != 12500 || l.Tax != 1375 || l.Net != 1236125 || l.Type != domain.SettlementRefund ||
		l.SettledAt.Day() != 3 || l.SettledAt.Month() != time.November {
		t.Fatalf("line = %+v", l)
	}
}

func TestParse_Errors(t *testing.T) {
	for name, tc := range map[string]struct {
		csv   string
		cols  settlementcsv.Columns
		field string
		want  string
	}{
		"no reference column": {"amount,date\n1,2026-11-01\n", settlementcsv.Columns{}, "reference_column", ""},
		"no amount column":    {"order_id,date\npay_1,2026-11-01\n", settlementcsv.Columns{}, "gross_column", ""},
		"unknown explicit":    {"order_id,amount,date\n", settlementcsv.Columns{Gross: "total"}, "gross_column", ""},
		"bad amount":          {"order_id,amount,date\npay_1,abc,2026-11-01\n", settlementcsv.Columns{}, "csv", "row 2"},
		"fraction of rupiah":  {"order_id,amount,date\npay_1,100.50,2026-11-01\n", settlementcsv.Columns{}, "csv", "fraction"},
		"bad date":            {"order_id,amount,date\npay_1,100,yesterday\n", settlementcsv.Columns{}, "csv", "row 2"},
		"no rows":             {"order_id,amount,date\n", settlementcsv.Columns{}, "csv", "no data rows"},
		"too many rows":       {"order_id,amount,date\npay_1,1,2026-11-01\npay_2,1,2026-11-01\n", settlementcsv.Columns{}, "csv", "more than 1"},
	} {
		max := 10
		if name == "too many rows" {
			max = 1
		}
		_, err := settlementcsv.Parse([]byte(tc.csv), domain.ProviderXendit, tc.cols, max)
		var verr *domain.ValidationError
		if !errors.As(err, &verr) || verr.Field != tc.field || !strings.Contains(verr.Message, tc.want) {
			t.Errorf("%s: got %v, want %s error containing %q", name, err, tc.field, tc.want)
		}
	}
}

func TestAmount(t *testing.T) {
	for in, want := range map[string]int64{
		"150000": 150000, "150,000": 150000, "150.000": 150000, "1.250.000": 1250000, "150000.00": 150000,
		"150,000.00": 150000, "150.000,00": 150000, "Rp 150.000": 150000, "IDR150000": 150000,
		"-4000": -4000, "(4,000)": -4000, "0": 0, "999": 999,
	} {
		if got, err := settlementcsv.Amount(in); err != nil || got != want {
			t.Errorf("Amount(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "12.5", "1,000.50"} {
		if _, err := settlementcsv.Amount(in); err == nil {
			t.Errorf("Amount(%q) should fail", in)
		}
	}
}
