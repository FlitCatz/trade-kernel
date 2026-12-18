package broker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

const validCostProfileJSON = `{
  "effective_from": "2026-04-04",
  "KRX": {
    "currency": "KRW",
    "rounding": "FLOOR_INT",
    "broker_fee_rate": "0.00015",
    "sell_tax_rates": {
      "KOSPI": "0.0020",
      "KOSDAQ": "0.0020",
      "ETF": "0.0000"
    }
  },
  "US": {
    "currency": "USD",
    "rounding": "CEIL_CENT",
    "broker_fee_rate": "0.0007",
    "min_broker_fee": "0.00",
    "sec_fee_per_million": "20.60",
    "taf_per_share": "0.000195",
    "taf_cap_per_trade": "9.79",
    "fx_spread_rate": "0.0010"
  }
}`

func TestParseCostProfile_Valid(t *testing.T) {
	got, err := ParseCostProfile([]byte(validCostProfileJSON))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	checks := []struct {
		name string
		got  decimal.Decimal
		want string
	}{
		{"KRXFeeRate", got.KRXFeeRate, "0.00015"},
		{"KRXTax.KOSPI", got.KRXSellTaxRates[AssetKOSPI], "0.0020"},
		{"KRXTax.KOSDAQ", got.KRXSellTaxRates[AssetKOSDAQ], "0.0020"},
		{"KRXTax.ETF", got.KRXSellTaxRates[AssetETF], "0"},
		{"USFeeRate", got.USFeeRate, "0.0007"},
		{"USMinFee", got.USMinFee, "0"},
		{"USSecPerMillion", got.USSecPerMillion, "20.60"},
		{"USTafPerShare", got.USTafPerShare, "0.000195"},
		{"USTafCap", got.USTafCap, "9.79"},
	}

	for _, c := range checks {
		want := decimal.RequireFromString(c.want)
		if !c.got.Equal(want) {
			t.Errorf("%s mismatch: got %s, want %s", c.name, c.got.String(), want.String())
		}
	}
}

func TestParseCostProfile_ValidationErrors(t *testing.T) {
	tests := []struct {
		name          string
		mutate        func(string) string
		wantErrSubstr string
	}{
		{
			name: "미정의_필드_오타_차단",
			mutate: func(s string) string {
				return strings.Replace(s, `"rounding": "FLOOR_INT",`, `"rounding": "FLOOR_INT", "unknown_key": "123",`, 1)
			},
			wantErrSubstr: "unknown field",
		},
		{
			name: "후행_중복_JSON_데이터_차단",
			mutate: func(s string) string {
				return s + "\n{}"
			},
			wantErrSubstr: "trailing data",
		},
		{
			name: "잘못된_effective_from_날짜형식",
			mutate: func(s string) string {
				return strings.Replace(s, "2026-04-04", "2026/04/04", 1)
			},
			wantErrSubstr: "invalid effective_from",
		},
		{
			name: "KRX_통화코드_불일치",
			mutate: func(s string) string {
				return strings.Replace(s, `"currency": "KRW"`, `"currency": "USD"`, 1)
			},
			wantErrSubstr: "KRX.currency must be KRW",
		},
		{
			name: "KRX_위탁수수료_상한_5%_초과_차단",
			mutate: func(s string) string {
				return strings.Replace(s, `"broker_fee_rate": "0.00015"`, `"broker_fee_rate": "0.05"`, 1)
			},
			wantErrSubstr: "exceeds sanity cap",
		},
		{
			name: "US_환전스프레드_상한_10%_초과_차단",
			mutate: func(s string) string {
				return strings.Replace(s, `"fx_spread_rate": "0.0010"`, `"fx_spread_rate": "0.10"`, 1)
			},
			wantErrSubstr: "exceeds sanity cap",
		},
		{
			name: "음수_최소수수료_차단",
			mutate: func(s string) string {
				return strings.Replace(s, `"min_broker_fee": "0.00"`, `"min_broker_fee": "-0.01"`, 1)
			},
			wantErrSubstr: "must be >= 0",
		},
		{
			name: "필수_KRX_세율_ETF_누락_차단",
			mutate: func(s string) string {
				return strings.Replace(s, `"KOSDAQ": "0.0020",`+"\n"+`      "ETF": "0.0000"`, `"KOSDAQ": "0.0020"`, 1)
			},
			wantErrSubstr: "missing required KRX.sell_tax_rates.ETF",
		},
		{
			name: "미지원_KRX_자산군_차단",
			mutate: func(s string) string {
				return strings.Replace(s, `"ETF": "0.0000"`, `"ETF": "0.0000", "KONEX": "0.0010"`, 1)
			},
			wantErrSubstr: "unsupported KRX.sell_tax_rates asset type",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.mutate(validCostProfileJSON)
			_, err := ParseCostProfile([]byte(input))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErrSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantErrSubstr) {
				t.Errorf("error mismatch: got %q, want substring %q", err.Error(), tc.wantErrSubstr)
			}
		})
	}
}

func TestLoadCostProfile_File(t *testing.T) {
	t.Run("파일_정상_로드", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "cost_profiles.json")
		if err := os.WriteFile(p, []byte(validCostProfileJSON), 0o600); err != nil {
			t.Fatalf("write temp file: %v", err)
		}
		got, err := LoadCostProfile(p)
		if err != nil {
			t.Fatalf("unexpected load error: %v", err)
		}
		if !got.USFeeRate.Equal(decimal.RequireFromString("0.0007")) {
			t.Errorf("unexpected USFeeRate: %s", got.USFeeRate)
		}
	})

	t.Run("존재하지_않는_파일_오류", func(t *testing.T) {
		if _, err := LoadCostProfile(filepath.Join(t.TempDir(), "missing.json")); err == nil {
			t.Fatalf("expected error for missing file, got nil")
		}
	})
}
