package broker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

type CostProfile struct {
	KRXFeeRate      decimal.Decimal
	KRXSellTaxRates map[AssetType]decimal.Decimal
	USFeeRate       decimal.Decimal
	USMinFee        decimal.Decimal
	USSecPerMillion decimal.Decimal
	USTafPerShare   decimal.Decimal
	USTafCap        decimal.Decimal
}

type PaperBroker struct {
	cost CostProfile
}

func NewPaperBroker(cost CostProfile) *PaperBroker {
	return &PaperBroker{cost: cost}
}

func (p *PaperBroker) SubmitOrder(_ context.Context, req OrderRequest, q Quote) (*FillResult, error) {
	if !req.Qty.IsPositive() {
		return nil, errors.New("order qty must be positive")
	}

	fillPrice, err := p.calcFillPrice(req, q)
	if err != nil {
		return nil, err
	}

	notional := fillPrice.Mul(req.Qty)
	fee, tax, regFee := p.calcCosts(req, notional)

	fx := q.FXRate
	if req.Market == MarketKRX || !fx.IsPositive() {
		fx = decimal.NewFromInt(1)
	}

	return &FillResult{
		BrokerOrderID: fmt.Sprintf("PAPER-%d", time.Now().UnixNano()),
		FilledQty:     req.Qty,
		FilledPrice:   fillPrice,
		Fee:           fee,
		Tax:           tax,
		RegFee:        regFee,
		SlippageBps:   req.SlippageBps,
		FXRate:        fx,
		FilledAt:      time.Now().UTC(),
	}, nil
}

func (p *PaperBroker) calcFillPrice(req OrderRequest, q Quote) (decimal.Decimal, error) {
	base := q.Last
	if req.Side == SideBuy && q.BestAsk.IsPositive() {
		base = q.BestAsk
	} else if req.Side == SideSell && q.BestBid.IsPositive() {
		base = q.BestBid
	}
	if !base.IsPositive() {
		return decimal.Zero, errors.New("invalid quote price")
	}

	if req.OrderType == OrderLimit {
		if req.Side == SideBuy && base.GreaterThan(req.LimitPrice) {
			return decimal.Zero, errors.New("limit buy price not reached")
		}
		if req.Side == SideSell && base.LessThan(req.LimitPrice) {
			return decimal.Zero, errors.New("limit sell price not reached")
		}
		return roundToTick(req.Market, base, req.Side), nil
	}

	bps := decimal.NewFromInt(int64(req.SlippageBps)).Div(decimal.NewFromInt(10000))
	factor := decimal.NewFromInt(1)
	if req.Side == SideBuy {
		factor = factor.Add(bps)
	} else {
		factor = factor.Sub(bps)
	}
	return roundToTick(req.Market, base.Mul(factor), req.Side), nil
}

func (p *PaperBroker) calcCosts(req OrderRequest, notional decimal.Decimal) (fee, tax, regFee decimal.Decimal) {
	switch req.Market {
	case MarketKRX:
		fee = notional.Mul(p.cost.KRXFeeRate).Floor()
		if req.Side == SideSell {
			if rate, ok := p.cost.KRXSellTaxRates[req.AssetType]; ok {
				tax = notional.Mul(rate).Floor()
			}
		}
	case MarketUS:
		fee = notional.Mul(p.cost.USFeeRate).Round(2)
		if fee.LessThan(p.cost.USMinFee) {
			fee = p.cost.USMinFee
		}
		if req.Side == SideSell {
			million := decimal.NewFromInt(1_000_000)
			minCent := decimal.RequireFromString("0.01")

			sec := ceilCents(notional.Mul(p.cost.USSecPerMillion).Div(million))
			if sec.LessThan(minCent) {
				sec = minCent
			}
			taf := ceilCents(req.Qty.Mul(p.cost.USTafPerShare))
			if taf.LessThan(minCent) {
				taf = minCent
			}
			if taf.GreaterThan(p.cost.USTafCap) {
				taf = p.cost.USTafCap
			}
			regFee = sec.Add(taf)
		}
	}
	return fee, tax, regFee
}

func ceilCents(d decimal.Decimal) decimal.Decimal {
	return d.Shift(2).Ceil().Shift(-2)
}

func roundToTick(m Market, price decimal.Decimal, side Side) decimal.Decimal {
	tick := tickSize(m, price)
	steps := price.Div(tick)
	if side == SideBuy {
		return steps.Ceil().Mul(tick)
	}
	return steps.Floor().Mul(tick)
}

func tickSize(m Market, price decimal.Decimal) decimal.Decimal {
	if m == MarketUS {
		if price.LessThan(decimal.NewFromInt(1)) {
			return decimal.RequireFromString("0.0001")
		}
		return decimal.RequireFromString("0.01")
	}
	v := price.IntPart()
	switch {
	case v < 2000:
		return decimal.NewFromInt(1)
	case v < 5000:
		return decimal.NewFromInt(5)
	case v < 20000:
		return decimal.NewFromInt(10)
	case v < 50000:
		return decimal.NewFromInt(50)
	case v < 200000:
		return decimal.NewFromInt(100)
	case v < 500000:
		return decimal.NewFromInt(500)
	default:
		return decimal.NewFromInt(1000)
	}
}
