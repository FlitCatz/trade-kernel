package strategy

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
	"github.com/FlitCatz/trade-kernel/internal/risk"
)

type Config struct {
	WorkerName        string
	ScanInterval      time.Duration
	HeartbeatInterval time.Duration
}

type Worker struct {
	cfg         Config
	pool        *pgxpool.Pool
	screener    Screener
	ai          AIEvaluator
	riskChecker *risk.Checker
	log         *slog.Logger
}

func NewWorker(
	cfg Config,
	pool *pgxpool.Pool,
	screener Screener,
	ai AIEvaluator,
	riskChecker *risk.Checker,
	logger *slog.Logger,
) *Worker {
	if cfg.WorkerName == "" {
		cfg.WorkerName = "strategy-worker"
	}
	if cfg.ScanInterval <= 0 {
		cfg.ScanInterval = 5 * time.Minute
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 30 * time.Second
	}
	return &Worker{
		cfg:         cfg,
		pool:        pool,
		screener:    screener,
		ai:          ai,
		riskChecker: riskChecker,
		log:         logger,
	}
}

func (w *Worker) Run(ctx context.Context) error {
	w.writeHeartbeat(ctx)

	scanTicker := time.NewTicker(w.cfg.ScanInterval)
	hbTicker := time.NewTicker(w.cfg.HeartbeatInterval)
	defer scanTicker.Stop()
	defer hbTicker.Stop()

	w.log.Info("strategy-worker started", "scan_interval", w.cfg.ScanInterval)

	w.runCycle(ctx)

	for {
		select {
		case <-ctx.Done():
			w.log.Info("strategy-worker shutting down")
			return ctx.Err()
		case <-hbTicker.C:
			w.writeHeartbeat(ctx)
		case <-scanTicker.C:
			w.runCycle(ctx)
		}
	}
}

type activeStrategy struct {
	StrategyID       string
	VersionID        string
	VirtualAccountID string
	Mode             string
	Currency         string
	CashBalance      decimal.Decimal
	Playbook         playbook.Playbook
}

func (w *Worker) runCycle(ctx context.Context) {
	strategies, err := w.loadActiveStrategies(ctx)
	if err != nil {
		w.log.Error("load active strategies failed", "err", err)
		return
	}

	nowUTC := time.Now().UTC()
	for _, st := range strategies {
		for _, mkt := range st.Playbook.Meta.Markets {
			if !isMarketSessionOpen(mkt, st.Playbook.Schedule, nowUTC) {
				continue
			}
			w.evaluateMarket(ctx, st, mkt)
		}
	}
}

func (w *Worker) evaluateMarket(ctx context.Context, st activeStrategy, market string) {
	cands, err := w.screener.FetchCandidates(ctx, market, st.Playbook)
	if err != nil {
		w.log.Error("fetch candidates failed", "strategy", st.Playbook.Meta.StrategyID, "market", market, "err", err)
		return
	}

	minConf := 70
	if st.Playbook.SoftRubric.MinConfidenceToAct != nil {
		minConf = *st.Playbook.SoftRubric.MinConfidenceToAct
	}

	for _, c := range cands {
		if !MatchUniverse(c, st.Playbook.Universe) {
			continue
		}
		if !EvaluateFilterGroup(c, st.Playbook.HardFilters.Entry) {
			continue
		}

		dec, err := w.ai.Evaluate(ctx, st.Playbook, c)
		if err != nil {
			w.log.Error("ai evaluate failed", "ticker", c.Ticker, "err", err)
			continue
		}

		decisionID, err := w.saveAIDecision(ctx, st.VersionID, c, dec)
		if err != nil {
			w.log.Error("save ai_decision failed", "ticker", c.Ticker, "err", err)
			continue
		}

		if (dec.Action != "BUY" && dec.Action != "SELL") || dec.Confidence < minConf {
			continue
		}

		qty := w.calcOrderQty(st, c.Price)
		if !qty.IsPositive() {
			continue
		}

		riskRes, err := w.riskChecker.Check(ctx, risk.CheckRequest{
			StrategyID:       st.StrategyID,
			VirtualAccountID: st.VirtualAccountID,
			Market:           c.Market,
			Ticker:           c.Ticker,
			Side:             broker.Side(dec.Action),
			Qty:              qty,
			ProposedPrice:    c.Price,
			CurrentPrice:     c.Price,
		}, st.Playbook.RiskAndSizing, nil)
		if err != nil {
			w.log.Error("risk check error", "ticker", c.Ticker, "err", err)
			continue
		}
		if !riskRes.Allowed {
			w.log.Info("proposal blocked by risk engine",
				"ticker", c.Ticker, "action", dec.Action, "violations", riskRes.Violations)
			continue
		}

		ttlMin := 15
		if st.Playbook.Execution.ProposalTTLMinutes != nil && *st.Playbook.Execution.ProposalTTLMinutes > 0 {
			ttlMin = *st.Playbook.Execution.ProposalTTLMinutes
		}
		expiresAt := time.Now().UTC().Add(time.Duration(ttlMin) * time.Minute)

		if err := w.createProposalWithOutbox(ctx, decisionID, st, c, dec.Action, qty, expiresAt); err != nil {
			w.log.Error("create proposal failed", "ticker", c.Ticker, "err", err)
		}
	}
}

func (w *Worker) calcOrderQty(st activeStrategy, price decimal.Decimal) decimal.Decimal {
	if !price.IsPositive() || st.Playbook.RiskAndSizing.MaxPositionPct == nil {
		return decimal.Zero
	}
	pct := decimal.NewFromFloat(*st.Playbook.RiskAndSizing.MaxPositionPct).Div(decimal.NewFromInt(100))
	budget := st.CashBalance.Mul(pct)
	return budget.Div(price).Floor()
}

func (w *Worker) saveAIDecision(ctx context.Context, versionID string, c Candidate, dec AIDecision) (string, error) {
	snapshot, _ := json.Marshal(map[string]any{
		"price":      c.Price,
		"indicators": c.Indicators,
		"docs_count": len(c.ContextDocs),
	})

	var id string
	err := w.pool.QueryRow(ctx, `
		INSERT INTO ai_decisions (
			strategy_version_id, market, ticker, model_name,
			action, confidence, reasoning, input_snapshot, token_cost_usd
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id`,
		versionID, string(c.Market), c.Ticker, dec.ModelName,
		dec.Action, dec.Confidence, dec.Reasoning, snapshot, dec.TokenCostUSD,
	).Scan(&id)
	return id, err
}

func (w *Worker) createProposalWithOutbox(
	ctx context.Context,
	decisionID string,
	st activeStrategy,
	c Candidate,
	side string,
	qty decimal.Decimal,
	expiresAt time.Time,
) error {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var proposalID string
	err = tx.QueryRow(ctx, `
		INSERT INTO order_proposals (
			ai_decision_id, virtual_account_id, market, ticker,
			side, qty, proposed_price, expires_at, approval_status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'pending')
		RETURNING id`,
		decisionID, st.VirtualAccountID, string(c.Market), c.Ticker,
		side, qty, c.Price, expiresAt,
	).Scan(&proposalID)
	if err != nil {
		return fmt.Errorf("insert order_proposal: %w", err)
	}

	payload, _ := json.Marshal(map[string]any{
		"proposal_id":    proposalID,
		"strategy_id":    st.Playbook.Meta.StrategyID,
		"mode":           st.Mode,
		"market":         c.Market,
		"ticker":         c.Ticker,
		"side":           side,
		"qty":            qty,
		"proposed_price": c.Price,
		"expires_at":     expiresAt.Format(time.RFC3339),
	})

	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox_events (event_type, payload) VALUES ('proposal_created', $1)`,
		payload,
	); err != nil {
		return fmt.Errorf("insert outbox_event: %w", err)
	}

	return tx.Commit(ctx)
}

func (w *Worker) loadActiveStrategies(ctx context.Context) ([]activeStrategy, error) {
	rows, err := w.pool.Query(ctx, `
		SELECT sv.strategy_id, sv.id, va.id, va.mode, va.currency, va.cash_balance, sv.playbook_json
		FROM strategy_versions sv
		JOIN virtual_accounts va ON va.strategy_version_id = sv.id
		WHERE sv.status IN ('paper', 'canary', 'live')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []activeStrategy
	for rows.Next() {
		var st activeStrategy
		var raw []byte
		if err := rows.Scan(
			&st.StrategyID, &st.VersionID, &st.VirtualAccountID,
			&st.Mode, &st.Currency, &st.CashBalance, &raw,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &st.Playbook); err != nil {
			w.log.Error("skip corrupted playbook_json", "version_id", st.VersionID, "err", err)
			continue
		}
		list = append(list, st)
	}
	return list, rows.Err()
}

func (w *Worker) writeHeartbeat(ctx context.Context) {
	meta, _ := json.Marshal(map[string]any{"scan_interval_sec": int(w.cfg.ScanInterval.Seconds())})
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

func isMarketSessionOpen(market string, sched playbook.Schedule, nowUTC time.Time) bool {
	tzName := "Asia/Seoul"
	if market == "US" {
		tzName = "America/New_York"
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return false
	}

	local := nowUTC.In(loc)
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday {
		return false
	}

	hhmm := local.Hour()*100 + local.Minute()
	switch market {
	case "KRX":
		return hhmm >= 900 && hhmm <= 1530
	case "US":
		if slices.Contains(sched.Sessions, "pre") && hhmm >= 400 && hhmm < 930 {
			return true
		}
		if slices.Contains(sched.Sessions, "after") && hhmm > 1600 && hhmm <= 2000 {
			return true
		}
		return hhmm >= 930 && hhmm <= 1600
	default:
		return false
	}
}
