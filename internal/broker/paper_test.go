package broker

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func testCostProfile() CostProfile {
	return CostProfile{
		KRXFeeRate: decimal.RequireFromString("0.00015"),
		KRXSellTaxRates: map[AssetType]decimal.Decimal{
			AssetKOSPI:  decimal.RequireFromString("0.0020"),
			AssetKOSDAQ: decimal.RequireFromString("0.0020"),
			AssetETF:    decimal.Zero,
		},
		USFeeRate:       decimal.RequireFromString("0.0007"),
		USMinFee:        decimal.Zero,
		USSecPerMillion: decimal.RequireFromString("20.60"),
		USTafPerShare:   decimal.RequireFromString("0.000195"),
		USTafCap:        decimal.RequireFromString("9.79"),
	}
}

func TestPaperBroker_SubmitOrder(t *testing.T) {
	pb := NewPaperBroker(testCostProfile())
	now := time.Now().UTC()

	tests := []struct {
		name       string
		req        OrderRequest
		quote      Quote
		wantPrice  string
		wantFee    string
		wantTax    string
		wantRegFee string
		wantFX     string
		wantErr    bool
	}{
		{
			name: "KRX_KOSPI_시장가_매수_슬리피지_올림호가보정",
			req: OrderRequest{
				Market: MarketKRX, AssetType: AssetKOSPI, Ticker: "005930",
				Side: SideBuy, OrderType: OrderMarket,
				Qty: decimal.NewFromInt(10), SlippageBps: 30,
			},
			quote:      Quote{Market: MarketKRX, Ticker: "005930", BestAsk: decimal.NewFromInt(70000), AsOf: now},
			wantPrice:  "70300",
			wantFee:    "105",
			wantTax:    "0",
			wantRegFee: "0",
			wantFX:     "1",
		},
		{
			name: "KRX_KOSPI_시장가_매도_내림호가보정_거래세0.20%",
			req: OrderRequest{
				Market: MarketKRX, AssetType: AssetKOSPI, Ticker: "005930",
				Side: SideSell, OrderType: OrderMarket,
				Qty: decimal.NewFromInt(10), SlippageBps: 30,
			},
			quote:      Quote{Market: MarketKRX, Ticker: "005930", BestBid: decimal.NewFromInt(70000), AsOf: now},
			wantPrice:  "69700",
			wantFee:    "104",
			wantTax:    "1394",
			wantRegFee: "0",
			wantFX:     "1",
		},
		{
			name: "KRX_ETF_매도_거래세면제",
			req: OrderRequest{
				Market: MarketKRX, AssetType: AssetETF, Ticker: "069500",
				Side: SideSell, OrderType: OrderMarket,
				Qty: decimal.NewFromInt(100), SlippageBps: 0,
			},
			quote:      Quote{Market: MarketKRX, Ticker: "069500", BestBid: decimal.NewFromInt(10000), AsOf: now},
			wantPrice:  "10000",
			wantFee:    "150",
			wantTax:    "0",
			wantRegFee: "0",
			wantFX:     "1",
		},
		{
			name: "US_소량매도_SEC올림_TAF최소1센트",
			req: OrderRequest{
				Market: MarketUS, AssetType: AssetUSStock, Ticker: "AAPL",
				Side: SideSell, OrderType: OrderMarket,
				Qty: decimal.NewFromInt(10), SlippageBps: 0,
			},
			quote: Quote{
				Market: MarketUS, Ticker: "AAPL",
				BestBid: decimal.RequireFromString("100.00"),
				FXRate:  decimal.NewFromInt(1400), AsOf: now,
			},
			wantPrice:  "100.00",
			wantFee:    "0.70",
			wantTax:    "0",
			wantRegFee: "0.04",
			wantFX:     "1400",
		},
		{
			name: "US_1달러미만_대량매도_0.0001호가_TAF상한9.79적용",
			req: OrderRequest{
				Market: MarketUS, AssetType: AssetUSStock, Ticker: "PENNY",
				Side: SideSell, OrderType: OrderMarket,
				Qty: decimal.NewFromInt(100000), SlippageBps: 10,
			},
			quote: Quote{
				Market: MarketUS, Ticker: "PENNY",
				BestBid: decimal.RequireFromString("0.5000"),
				FXRate:  decimal.NewFromInt(1380), AsOf: now,
			},
			wantPrice:  "0.4995",
			wantFee:    "34.97",
			wantTax:    "0",
			wantRegFee: "10.82",
			wantFX:     "1380",
		},
		{
			name: "지정가_매수_미도달_거부",
			req: OrderRequest{
				Market: MarketUS, AssetType: AssetUSStock, Ticker: "NVDA",
				Side: SideBuy, OrderType: OrderLimit,
				Qty: decimal.NewFromInt(5), LimitPrice: decimal.NewFromInt(100),
			},
			quote:   Quote{Market: MarketUS, Ticker: "NVDA", BestAsk: decimal.NewFromInt(105), AsOf: now},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pb.SubmitOrder(context.Background(), tc.req, tc.quote)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			assertDecEqual(t, "FilledPrice", got.FilledPrice, tc.wantPrice)
			assertDecEqual(t, "Fee", got.Fee, tc.wantFee)
			assertDecEqual(t, "Tax", got.Tax, tc.wantTax)
			assertDecEqual(t, "RegFee", got.RegFee, tc.wantRegFee)
			assertDecEqual(t, "FXRate", got.FXRate, tc.wantFX)
		})
	}
}

func assertDecEqual(t *testing.T, field string, got decimal.Decimal, wantStr string) {
	t.Helper()
	want := decimal.RequireFromString(wantStr)
	if !got.Equal(want) {
		t.Errorf("%s mismatch: got %s, want %s", field, got.String(), want.String())
	}
}
