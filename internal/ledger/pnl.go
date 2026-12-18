package ledger

import "github.com/shopspring/decimal"

type RealizedPnL struct {
	TradingPnLNative decimal.Decimal
	TradingPnLKRW    decimal.Decimal
	FXPnLKRW         decimal.Decimal
	TotalCostsKRW    decimal.Decimal
	NetPnLKRW        decimal.Decimal
}

func CalcRealizedPnL(
	qty, avgPrice, avgFXRate, sellPrice, sellFXRate, totalCostsNative decimal.Decimal,
) RealizedPnL {
	tradingNative := sellPrice.Sub(avgPrice).Mul(qty)
	tradingKRW := tradingNative.Mul(sellFXRate)

	fxKRW := avgPrice.Mul(qty).Mul(sellFXRate.Sub(avgFXRate))
	costsKRW := totalCostsNative.Mul(sellFXRate)
	netKRW := tradingKRW.Add(fxKRW).Sub(costsKRW)

	return RealizedPnL{
		TradingPnLNative: tradingNative,
		TradingPnLKRW:    tradingKRW,
		FXPnLKRW:         fxKRW,
		TotalCostsKRW:    costsKRW,
		NetPnLKRW:        netKRW,
	}
}

func CalcWeightedAvgPrice(oldQty, oldAvg, newQty, fillPrice decimal.Decimal) decimal.Decimal {
	totalQty := oldQty.Add(newQty)
	if !totalQty.IsPositive() {
		return decimal.Zero
	}
	return oldQty.Mul(oldAvg).Add(newQty.Mul(fillPrice)).Div(totalQty)
}

func CalcWeightedAvgFX(
	oldQty, oldAvg, oldFX, newQty, fillPrice, fillFX decimal.Decimal,
) decimal.Decimal {
	oldCost := oldQty.Mul(oldAvg)
	newCost := newQty.Mul(fillPrice)
	totalCost := oldCost.Add(newCost)
	if !totalCost.IsPositive() {
		return fillFX
	}
	return oldCost.Mul(oldFX).Add(newCost.Mul(fillFX)).Div(totalCost)
}
