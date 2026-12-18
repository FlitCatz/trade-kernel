package watcher

import "github.com/shopspring/decimal"

type ExitReason string

const (
	ExitNone         ExitReason = ""
	ExitStopLoss     ExitReason = "STOP_LOSS"
	ExitTrailingStop ExitReason = "TRAILING_STOP"
)

type WatchedPosition struct {
	PositionID       string
	VirtualAccountID string
	Mode             string
	Market           string
	AssetType        string
	Ticker           string
	Qty              decimal.Decimal
	StopLossPrice    *decimal.Decimal
	TrailingStopPct  *decimal.Decimal
	HighWatermark    decimal.Decimal
}

type EvalOutcome struct {
	ShouldExit       bool
	Reason           ExitReason
	TriggerPrice     decimal.Decimal
	NewHighWatermark *decimal.Decimal
}

func EvaluateExit(pos WatchedPosition, currentPrice decimal.Decimal) EvalOutcome {
	if !currentPrice.IsPositive() || !pos.Qty.IsPositive() {
		return EvalOutcome{}
	}

	var out EvalOutcome
	hwm := pos.HighWatermark
	if currentPrice.GreaterThan(hwm) {
		hwm = currentPrice
		out.NewHighWatermark = &hwm
	}

	if pos.StopLossPrice != nil && pos.StopLossPrice.IsPositive() {
		if currentPrice.LessThanOrEqual(*pos.StopLossPrice) {
			out.ShouldExit = true
			out.Reason = ExitStopLoss
			out.TriggerPrice = *pos.StopLossPrice
			return out
		}
	}

	if pos.TrailingStopPct != nil && pos.TrailingStopPct.IsPositive() && hwm.IsPositive() {
		hundred := decimal.NewFromInt(100)
		dropRatio := decimal.NewFromInt(1).Sub(pos.TrailingStopPct.Div(hundred))
		trailingPrice := hwm.Mul(dropRatio)

		if currentPrice.LessThanOrEqual(trailingPrice) {
			out.ShouldExit = true
			out.Reason = ExitTrailingStop
			out.TriggerPrice = trailingPrice
			return out
		}
	}

	return out
}
