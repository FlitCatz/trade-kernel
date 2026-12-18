package risk

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

type Checker struct {
	pool *pgxpool.Pool
	opts EngineOptions
}

func NewChecker(pool *pgxpool.Pool, opts EngineOptions) *Checker {
	if !opts.GlobalMaxPositionPct.IsPositive() {
		opts = DefaultEngineOptions()
	}
	return &Checker{pool: pool, opts: opts}
}

func (c *Checker) Check(
	ctx context.Context,
	req CheckRequest,
	rules playbook.RiskAndSizing,
	markPrices map[string]decimal.Decimal,
) (CheckResult, error) {
	state, err := c.loadAccountState(ctx, req, markPrices)
	if err != nil {
		return CheckResult{Allowed: false}, err
	}
	return Evaluate(req, state, rules, c.opts, time.Now().UTC()), nil
}

func (c *Checker) loadAccountState(
	ctx context.Context,
	req CheckRequest,
	markPrices map[string]decimal.Decimal,
) (AccountState, error) {
	var state AccountState

	var scope, targetID string
	var reason *string
	err := c.pool.QueryRow(ctx, `
		SELECT scope, target_id, reason
		FROM system_controls
		WHERE kill_switch_on = true
		  AND (
		        (scope = 'global'   AND target_id = 'ALL')
		     OR (scope = 'market'   AND target_id = $1)
		     OR (scope = 'strategy' AND target_id = $2)
		  )
		ORDER BY CASE scope WHEN 'global' THEN 1 WHEN 'market' THEN 2 ELSE 3 END
		LIMIT 1`,
		string(req.Market), req.StrategyID,
	).Scan(&scope, &targetID, &reason)
	if err == nil {
		state.KillSwitchActive = true
		state.KillSwitchScope = fmt.Sprintf("%s:%s", scope, targetID)
		if reason != nil {
			state.KillSwitchReason = *reason
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return state, fmt.Errorf("query kill switch: %w", err)
	}

	if err = c.pool.QueryRow(ctx,
		`SELECT cash_balance FROM virtual_accounts WHERE id = $1`,
		req.VirtualAccountID,
	).Scan(&state.CashBalance); err != nil {
		return state, fmt.Errorf("query cash balance: %w", err)
	}

	rows, err := c.pool.Query(ctx, `
		SELECT market, ticker, qty, avg_price
		FROM positions
		WHERE virtual_account_id = $1 AND qty > 0`,
		req.VirtualAccountID,
	)
	if err != nil {
		return state, fmt.Errorf("query positions: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var mkt, tkr string
		var qty, avgPrice decimal.Decimal
		if err = rows.Scan(&mkt, &tkr, &qty, &avgPrice); err != nil {
			return state, fmt.Errorf("scan position: %w", err)
		}

		price := avgPrice
		if mkt == string(req.Market) && tkr == req.Ticker {
			price = req.CurrentPrice
			state.HasCurrentTicker = true
		} else if p, ok := lookupMarkPrice(markPrices, mkt, tkr); ok {
			price = p
		}

		val := qty.Mul(price)
		state.TotalPositionValue = state.TotalPositionValue.Add(val)
		state.ActivePositionCount++
		if mkt == string(req.Market) && tkr == req.Ticker {
			state.CurrentTickerValue = val
		}
	}
	if err = rows.Err(); err != nil {
		return state, fmt.Errorf("iterate positions: %w", err)
	}

	if req.Side == broker.SideBuy {
		var lastSell time.Time
		err = c.pool.QueryRow(ctx, `
			SELECT f.filled_at
			FROM fills f
			JOIN orders o ON o.id = f.order_id
			WHERE o.virtual_account_id = $1
			  AND o.market = $2
			  AND o.ticker = $3
			  AND o.side = 'SELL'
			ORDER BY f.filled_at DESC
			LIMIT 1`,
			req.VirtualAccountID, string(req.Market), req.Ticker,
		).Scan(&lastSell)
		if err == nil {
			state.LastSellFilledAt = &lastSell
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return state, fmt.Errorf("query last sell fill: %w", err)
		}
	}

	return state, nil
}

func lookupMarkPrice(prices map[string]decimal.Decimal, market, ticker string) (decimal.Decimal, bool) {
	if len(prices) == 0 {
		return decimal.Zero, false
	}
	if p, ok := prices[market+":"+ticker]; ok && p.IsPositive() {
		return p, true
	}
	if p, ok := prices[ticker]; ok && p.IsPositive() {
		return p, true
	}
	return decimal.Zero, false
}
