package watcher

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/ledger"
)

type QuoteFeed interface {
	Subscribe(ctx context.Context, symbols []string) (<-chan broker.Quote, error)
}

type Config struct {
	WorkerName        string
	HeartbeatInterval time.Duration
	PositionSyncEvery time.Duration
	DefaultSlipBps    int
}

type Watcher struct {
	cfg     Config
	pool    *pgxpool.Pool
	ledger  *ledger.Service
	brokers map[string]broker.Broker
	feed    QuoteFeed
	log     *slog.Logger

	mu        sync.RWMutex
	positions map[string][]WatchedPosition
	inFlight  map[string]struct{}
	lastTick  time.Time
}

func New(
	cfg Config,
	pool *pgxpool.Pool,
	ledgerSvc *ledger.Service,
	brokers map[string]broker.Broker,
	feed QuoteFeed,
	logger *slog.Logger,
) *Watcher {
	if cfg.WorkerName == "" {
		cfg.WorkerName = "realtime-watcher"
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 30 * time.Second
	}
	if cfg.PositionSyncEvery <= 0 {
		cfg.PositionSyncEvery = 10 * time.Second
	}
	return &Watcher{
		cfg:       cfg,
		pool:      pool,
		ledger:    ledgerSvc,
		brokers:   brokers,
		feed:      feed,
		log:       logger,
		positions: make(map[string][]WatchedPosition),
		inFlight:  make(map[string]struct{}),
	}
}

func (w *Watcher) Run(ctx context.Context) error {
	if err := w.syncPositions(ctx); err != nil {
		return fmt.Errorf("initial position sync: %w", err)
	}
	w.writeHeartbeat(ctx)

	quotes, err := w.feed.Subscribe(ctx, w.watchedSymbols())
	if err != nil {
		return fmt.Errorf("subscribe quote feed: %w", err)
	}

	hbTicker := time.NewTicker(w.cfg.HeartbeatInterval)
	syncTicker := time.NewTicker(w.cfg.PositionSyncEvery)
	defer hbTicker.Stop()
	defer syncTicker.Stop()

	w.log.Info("realtime-watcher started", "worker", w.cfg.WorkerName)

	for {
		select {
		case <-ctx.Done():
			w.log.Info("realtime-watcher shutting down")
			return ctx.Err()

		case <-hbTicker.C:
			w.writeHeartbeat(ctx)

		case <-syncTicker.C:
			if err := w.syncPositions(ctx); err != nil {
				w.log.Error("position sync failed", "err", err)
			}

		case q, ok := <-quotes:
			if !ok {
				return fmt.Errorf("quote feed channel closed")
			}
			w.handleQuote(ctx, q)
		}
	}
}

func (w *Watcher) handleQuote(ctx context.Context, q broker.Quote) {
	price := q.BestBid
	if !price.IsPositive() {
		price = q.Last
	}
	if !price.IsPositive() {
		return
	}

	key := fmt.Sprintf("%s:%s", q.Market, q.Ticker)

	w.mu.Lock()
	w.lastTick = time.Now().UTC()
	targets := append([]WatchedPosition(nil), w.positions[key]...)
	w.mu.Unlock()

	for _, pos := range targets {
		outcome := EvaluateExit(pos, price)

		if outcome.NewHighWatermark != nil {
			if err := w.updateHighWatermark(ctx, pos.PositionID, *outcome.NewHighWatermark); err != nil {
				w.log.Error("update high_watermark failed", "position_id", pos.PositionID, "err", err)
			}
		}

		if !outcome.ShouldExit {
			continue
		}

		if !w.tryAcquireInFlight(pos.PositionID) {
			continue
		}

		go func(p WatchedPosition, out EvalOutcome, quote broker.Quote) {
			defer w.releaseInFlight(p.PositionID)
			if err := w.executeEmergencyExit(ctx, p, out, quote); err != nil {
				w.log.Error("emergency exit failed",
					"position_id", p.PositionID,
					"ticker", p.Ticker,
					"reason", out.Reason,
					"err", err,
				)
			}
		}(pos, outcome, q)
	}
}

func (w *Watcher) executeEmergencyExit(
	ctx context.Context,
	pos WatchedPosition,
	out EvalOutcome,
	q broker.Quote,
) error {
	brk, ok := w.brokers[pos.Mode]
	if !ok {
		return fmt.Errorf("no broker registered for mode %q", pos.Mode)
	}

	var orderID string
	err := w.pool.QueryRow(ctx, `
		INSERT INTO orders (
			virtual_account_id, mode, market, ticker,
			side, order_type, req_qty, status
		) VALUES ($1, $2, $3, $4, 'SELL', 'MARKET', $5, 'submitted')
		RETURNING id`,
		pos.VirtualAccountID, pos.Mode, pos.Market, pos.Ticker, pos.Qty,
	).Scan(&orderID)
	if err != nil {
		return fmt.Errorf("insert emergency order: %w", err)
	}

	fill, err := brk.SubmitOrder(ctx, broker.OrderRequest{
		Market:      broker.Market(pos.Market),
		AssetType:   broker.AssetType(pos.AssetType),
		Ticker:      pos.Ticker,
		Side:        broker.SideSell,
		OrderType:   broker.OrderMarket,
		Qty:         pos.Qty,
		SlippageBps: w.cfg.DefaultSlipBps,
	}, q)
	if err != nil {
		_, _ = w.pool.Exec(ctx,
			`UPDATE orders SET status = 'rejected', reject_reason = $1, updated_at = now() WHERE id = $2`,
			err.Error(), orderID,
		)
		return fmt.Errorf("submit emergency sell: %w", err)
	}

	settleOut, err := w.ledger.SettleFill(ctx, ledger.SettleInput{
		OrderID:          orderID,
		VirtualAccountID: pos.VirtualAccountID,
		Market:           broker.Market(pos.Market),
		AssetType:        broker.AssetType(pos.AssetType),
		Ticker:           pos.Ticker,
		Side:             broker.SideSell,
	}, fill)
	if err != nil {
		return fmt.Errorf("settle emergency fill: %w", err)
	}

	w.log.Warn("emergency exit executed",
		"reason", out.Reason,
		"trigger_price", out.TriggerPrice,
		"filled_price", fill.FilledPrice,
		"ticker", pos.Ticker,
		"fill_id", settleOut.FillID,
	)

	_ = w.syncPositions(ctx)
	return nil
}

func (w *Watcher) syncPositions(ctx context.Context) error {
	rows, err := w.pool.Query(ctx, `
		SELECT p.id, p.virtual_account_id, va.mode, p.market, p.asset_type,
		       p.ticker, p.qty, p.stop_loss_price, p.trailing_stop_pct,
		       COALESCE(p.high_watermark, p.avg_price)
		FROM positions p
		JOIN virtual_accounts va ON va.id = p.virtual_account_id
		WHERE p.qty > 0
		  AND (p.stop_loss_price IS NOT NULL OR p.trailing_stop_pct IS NOT NULL)`)
	if err != nil {
		return err
	}
	defer rows.Close()

	next := make(map[string][]WatchedPosition)
	for rows.Next() {
		var p WatchedPosition
		var sl, ts decimal.NullDecimal
		if err := rows.Scan(
			&p.PositionID, &p.VirtualAccountID, &p.Mode, &p.Market, &p.AssetType,
			&p.Ticker, &p.Qty, &sl, &ts, &p.HighWatermark,
		); err != nil {
			return err
		}
		if sl.Valid {
			v := sl.Decimal
			p.StopLossPrice = &v
		}
		if ts.Valid {
			v := ts.Decimal
			p.TrailingStopPct = &v
		}
		key := fmt.Sprintf("%s:%s", p.Market, p.Ticker)
		next[key] = append(next[key], p)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	w.mu.Lock()
	w.positions = next
	w.mu.Unlock()
	return nil
}

func (w *Watcher) updateHighWatermark(ctx context.Context, posID string, hwm decimal.Decimal) error {
	_, err := w.pool.Exec(ctx, `
		UPDATE positions
		SET high_watermark = GREATEST(COALESCE(high_watermark, 0), $1),
		    updated_at = now()
		WHERE id = $2`,
		hwm, posID,
	)
	return err
}

func (w *Watcher) writeHeartbeat(ctx context.Context) {
	w.mu.RLock()
	watchedCount := 0
	for _, list := range w.positions {
		watchedCount += len(list)
	}
	lastTick := w.lastTick
	w.mu.RUnlock()

	meta, _ := json.Marshal(map[string]any{
		"watched_positions": watchedCount,
		"last_tick_at":      lastTick,
	})

	_, err := w.pool.Exec(ctx, `
		INSERT INTO worker_heartbeats (worker_name, last_seen_at, status_meta)
		VALUES ($1, now(), $2)
		ON CONFLICT (worker_name) DO UPDATE
		SET last_seen_at = EXCLUDED.last_seen_at,
		    status_meta  = EXCLUDED.status_meta`,
		w.cfg.WorkerName, meta,
	)
	if err != nil {
		w.log.Error("write heartbeat failed", "err", err)
	}
}

func (w *Watcher) watchedSymbols() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	syms := make([]string, 0, len(w.positions))
	for k := range w.positions {
		syms = append(syms, k)
	}
	return syms
}

func (w *Watcher) tryAcquireInFlight(posID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.inFlight[posID]; exists {
		return false
	}
	w.inFlight[posID] = struct{}{}
	return true
}

func (w *Watcher) releaseInFlight(posID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.inFlight, posID)
}
