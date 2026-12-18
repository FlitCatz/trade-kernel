package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
)

var (
	ErrInsufficientCash     = errors.New("insufficient cash balance in virtual account")
	ErrInsufficientPosition = errors.New("insufficient position quantity to sell")
)

type SettleInput struct {
	OrderID          string
	VirtualAccountID string
	Market           broker.Market
	AssetType        broker.AssetType
	Ticker           string
	Side             broker.Side
	StopLossPrice    *decimal.Decimal
	TrailingStopPct  *decimal.Decimal
}

type SettleOutput struct {
	FillID      string
	NewCash     decimal.Decimal
	RealizedPnL *RealizedPnL
}

type Service struct {
	pool *pgxpool.Pool
}

func NewService(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

func (s *Service) SettleFill(
	ctx context.Context, in SettleInput, fill *broker.FillResult,
) (*SettleOutput, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)

	var cashBalance decimal.Decimal
	err = tx.QueryRow(ctx,
		`SELECT cash_balance FROM virtual_accounts WHERE id = $1 FOR UPDATE`,
		in.VirtualAccountID,
	).Scan(&cashBalance)
	if err != nil {
		return nil, fmt.Errorf("lock virtual account: %w", err)
	}

	var (
		posID        string
		posQty       decimal.Decimal
		posAvgPrice  decimal.Decimal
		posAvgFX     decimal.Decimal
		posHighWater decimal.NullDecimal
		hasPosition  = true
	)
	err = tx.QueryRow(ctx, `
		SELECT id, qty, avg_price, avg_fx_rate, high_watermark
		FROM positions
		WHERE virtual_account_id = $1 AND market = $2 AND ticker = $3
		FOR UPDATE`,
		in.VirtualAccountID, string(in.Market), in.Ticker,
	).Scan(&posID, &posQty, &posAvgPrice, &posAvgFX, &posHighWater)
	if errors.Is(err, pgx.ErrNoRows) {
		hasPosition = false
	} else if err != nil {
		return nil, fmt.Errorf("lock position: %w", err)
	}

	notional := fill.FilledPrice.Mul(fill.FilledQty)
	totalCosts := fill.Fee.Add(fill.Tax).Add(fill.RegFee)

	var (
		newCash     decimal.Decimal
		realizedPnL *RealizedPnL
	)

	switch in.Side {
	case broker.SideBuy:
		totalDebit := notional.Add(totalCosts)
		if cashBalance.LessThan(totalDebit) {
			return nil, fmt.Errorf("%w: need %s, have %s", ErrInsufficientCash, totalDebit, cashBalance)
		}
		newCash = cashBalance.Sub(totalDebit)

		if !hasPosition {
			_, err = tx.Exec(ctx, `
				INSERT INTO positions (
					virtual_account_id, market, asset_type, ticker,
					qty, avg_price, avg_fx_rate,
					stop_loss_price, trailing_stop_pct, high_watermark
				) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
				in.VirtualAccountID, string(in.Market), string(in.AssetType), in.Ticker,
				fill.FilledQty, fill.FilledPrice, fill.FXRate,
				in.StopLossPrice, in.TrailingStopPct, fill.FilledPrice,
			)
		} else {
			newQty := posQty.Add(fill.FilledQty)
			newAvg := CalcWeightedAvgPrice(posQty, posAvgPrice, fill.FilledQty, fill.FilledPrice)
			newAvgFX := CalcWeightedAvgFX(posQty, posAvgPrice, posAvgFX, fill.FilledQty, fill.FilledPrice, fill.FXRate)
			highWater := fill.FilledPrice
			if posHighWater.Valid && posHighWater.Decimal.GreaterThan(highWater) {
				highWater = posHighWater.Decimal
			}
			_, err = tx.Exec(ctx, `
				UPDATE positions
				SET qty = $1, avg_price = $2, avg_fx_rate = $3,
				    stop_loss_price = COALESCE($4, stop_loss_price),
				    trailing_stop_pct = COALESCE($5, trailing_stop_pct),
				    high_watermark = $6, updated_at = now()
				WHERE id = $7`,
				newQty, newAvg, newAvgFX, in.StopLossPrice, in.TrailingStopPct, highWater, posID,
			)
		}
		if err != nil {
			return nil, fmt.Errorf("upsert buy position: %w", err)
		}

	case broker.SideSell:
		if !hasPosition || posQty.LessThan(fill.FilledQty) {
			return nil, fmt.Errorf("%w: req %s, held %s", ErrInsufficientPosition, fill.FilledQty, posQty)
		}
		netCredit := notional.Sub(totalCosts)
		newCash = cashBalance.Add(netCredit)

		pnl := CalcRealizedPnL(
			fill.FilledQty, posAvgPrice, posAvgFX, fill.FilledPrice, fill.FXRate, totalCosts,
		)
		realizedPnL = &pnl

		remainQty := posQty.Sub(fill.FilledQty)
		if remainQty.IsZero() {
			_, err = tx.Exec(ctx, `DELETE FROM positions WHERE id = $1`, posID)
		} else {
			_, err = tx.Exec(ctx, `
				UPDATE positions SET qty = $1, updated_at = now() WHERE id = $2`,
				remainQty, posID,
			)
		}
		if err != nil {
			return nil, fmt.Errorf("update sell position: %w", err)
		}

	default:
		return nil, fmt.Errorf("unsupported side: %s", in.Side)
	}

	if _, err = tx.Exec(ctx,
		`UPDATE virtual_accounts SET cash_balance = $1 WHERE id = $2`,
		newCash, in.VirtualAccountID,
	); err != nil {
		return nil, fmt.Errorf("update cash balance: %w", err)
	}

	var fillID string
	err = tx.QueryRow(ctx, `
		INSERT INTO fills (
			order_id, filled_qty, filled_price, fee, tax, reg_fee,
			slippage_bps, fx_rate, filled_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id`,
		in.OrderID, fill.FilledQty, fill.FilledPrice, fill.Fee, fill.Tax, fill.RegFee,
		fill.SlippageBps, fill.FXRate, fill.FilledAt,
	).Scan(&fillID)
	if err != nil {
		return nil, fmt.Errorf("insert fill: %w", err)
	}

	if _, err = tx.Exec(ctx, `
		UPDATE orders
		SET broker_order_id = $1, status = 'filled', updated_at = now()
		WHERE id = $2`,
		fill.BrokerOrderID, in.OrderID,
	); err != nil {
		return nil, fmt.Errorf("update order status: %w", err)
	}

	payload, err := json.Marshal(map[string]any{
		"fill_id":            fillID,
		"order_id":           in.OrderID,
		"virtual_account_id": in.VirtualAccountID,
		"market":             in.Market,
		"ticker":             in.Ticker,
		"side":               in.Side,
		"filled_qty":         fill.FilledQty,
		"filled_price":       fill.FilledPrice,
		"fx_rate":            fill.FXRate,
		"realized_pnl":       realizedPnL,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal outbox payload: %w", err)
	}
	if _, err = tx.Exec(ctx,
		`INSERT INTO outbox_events (event_type, payload) VALUES ('order_filled', $1)`,
		payload,
	); err != nil {
		return nil, fmt.Errorf("insert outbox event: %w", err)
	}

	if err = tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit ledger tx: %w", err)
	}

	return &SettleOutput{
		FillID:      fillID,
		NewCash:     newCash,
		RealizedPnL: realizedPnL,
	}, nil
}
