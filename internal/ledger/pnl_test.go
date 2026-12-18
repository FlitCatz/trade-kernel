package ledger

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestCalcRealizedPnL_US_FXDecomposition(t *testing.T) {
	got := CalcRealizedPnL(
		decimal.NewFromInt(10),
		decimal.NewFromInt(100),
		decimal.NewFromInt(1300),
		decimal.NewFromInt(110),
		decimal.NewFromInt(1400),
		decimal.NewFromInt(2),
	)

	assertDec(t, "TradingPnLNative", got.TradingPnLNative, "100")
	assertDec(t, "TradingPnLKRW", got.TradingPnLKRW, "140000")
	assertDec(t, "FXPnLKRW", got.FXPnLKRW, "100000")
	assertDec(t, "TotalCostsKRW", got.TotalCostsKRW, "2800")
	assertDec(t, "NetPnLKRW", got.NetPnLKRW, "237200")
}

func TestCalcRealizedPnL_KRX_ZeroFX(t *testing.T) {
	got := CalcRealizedPnL(
		decimal.NewFromInt(10),
		decimal.NewFromInt(50000),
		decimal.NewFromInt(1),
		decimal.NewFromInt(55000),
		decimal.NewFromInt(1),
		decimal.NewFromInt(1200),
	)

	assertDec(t, "TradingPnLKRW", got.TradingPnLKRW, "50000")
	assertDec(t, "FXPnLKRW", got.FXPnLKRW, "0")
	assertDec(t, "NetPnLKRW", got.NetPnLKRW, "48800")
}

func TestWeightedAverages_ScaleIn(t *testing.T) {
	oldQty, oldAvg, oldFX := decimal.NewFromInt(10), decimal.NewFromInt(100), decimal.NewFromInt(1300)
	newQty, fillPrice, fillFX := decimal.NewFromInt(10), decimal.NewFromInt(200), decimal.NewFromInt(1450)

	avgPrice := CalcWeightedAvgPrice(oldQty, oldAvg, newQty, fillPrice)
	avgFX := CalcWeightedAvgFX(oldQty, oldAvg, oldFX, newQty, fillPrice, fillFX)

	assertDec(t, "WeightedAvgPrice", avgPrice, "150")
	assertDec(t, "WeightedAvgFX", avgFX, "1400")
}

func assertDec(t *testing.T, name string, got decimal.Decimal, wantStr string) {
	t.Helper()
	want := decimal.RequireFromString(wantStr)
	if !got.Equal(want) {
		t.Errorf("%s mismatch: got %s, want %s", name, got.String(), want.String())
	}
}
