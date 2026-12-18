package broker

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
)

type Market string
type AssetType string
type Side string
type OrderType string

const (
	MarketKRX Market = "KRX"
	MarketUS  Market = "US"

	AssetKOSPI   AssetType = "KOSPI"
	AssetKOSDAQ  AssetType = "KOSDAQ"
	AssetETF     AssetType = "ETF"
	AssetUSStock AssetType = "US_STOCK"

	SideBuy  Side = "BUY"
	SideSell Side = "SELL"

	OrderLimit  OrderType = "LIMIT"
	OrderMarket OrderType = "MARKET"
)

type Quote struct {
	Market  Market
	Ticker  string
	BestBid decimal.Decimal
	BestAsk decimal.Decimal
	Last    decimal.Decimal
	FXRate  decimal.Decimal // USD/KRW 환율 (KRX는 1)
	AsOf    time.Time
}

type OrderRequest struct {
	Market      Market
	AssetType   AssetType
	Ticker      string
	Side        Side
	OrderType   OrderType
	Qty         decimal.Decimal
	LimitPrice  decimal.Decimal
	SlippageBps int
}

type FillResult struct {
	BrokerOrderID string
	FilledQty     decimal.Decimal
	FilledPrice   decimal.Decimal
	Fee           decimal.Decimal
	Tax           decimal.Decimal
	RegFee        decimal.Decimal
	SlippageBps   int
	FXRate        decimal.Decimal
	FilledAt      time.Time
}

type Broker interface {
	SubmitOrder(ctx context.Context, req OrderRequest, quote Quote) (*FillResult, error)
}
