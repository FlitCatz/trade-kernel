package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/ai"
	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/ledger"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
	"github.com/FlitCatz/trade-kernel/internal/risk"
)

type QuoteProvider interface {
	LatestQuote(ctx context.Context, market broker.Market, ticker string) (broker.Quote, error)
}

type Server struct {
	pool        *pgxpool.Pool
	riskChecker *risk.Checker
	ledgerSvc   *ledger.Service
	brokers     map[string]broker.Broker
	quotes      QuoteProvider
	ingester    *ai.Client
	bearerToken string
	log         *slog.Logger
}

func NewServer(
	pool *pgxpool.Pool,
	riskChecker *risk.Checker,
	ledgerSvc *ledger.Service,
	brokers map[string]broker.Broker,
	quotes QuoteProvider,
	ingester *ai.Client,
	bearerToken string,
	logger *slog.Logger,
) *Server {
	return &Server{
		pool:        pool,
		riskChecker: riskChecker,
		ledgerSvc:   ledgerSvc,
		brokers:     brokers,
		quotes:      quotes,
		ingester:    ingester,
		bearerToken: bearerToken,
		log:         logger,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("POST /playbooks/validate", s.withAuth(s.handleValidatePlaybook))
	mux.HandleFunc("POST /strategies/ingest", s.withAuth(s.handleIngestStrategy))
	mux.HandleFunc("POST /controls/kill-switch", s.withAuth(s.handleKillSwitch))
	mux.HandleFunc("POST /proposals/{id}/approve", s.withAuth(s.handleApproveProposal))
	mux.HandleFunc("POST /proposals/{id}/reject", s.withAuth(s.handleRejectProposal))

	return mux
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bearerToken != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.bearerToken)) != 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.pool.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "db_down"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleValidatePlaybook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read body"})
		return
	}

	pb, err := playbook.ParseYAML(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	report := playbook.Validate(pb, playbook.DefaultOptions())
	status := http.StatusOK
	if !report.CanActivate() {
		status = http.StatusUnprocessableEntity
	}

	writeJSON(w, status, map[string]any{
		"can_activate": report.CanActivate(),
		"issues":       report.Issues,
		"playbook":     pb,
	})
}

func (s *Server) handleIngestStrategy(w http.ResponseWriter, r *http.Request) {
	if s.ingester == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ingester not configured"})
		return
	}
	var req ai.IngestRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	res, err := s.ingester.IngestPlaybook(r.Context(), req, playbook.DefaultOptions())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleKillSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope        string `json:"scope"`
		TargetID     string `json:"target_id"`
		KillSwitchOn bool   `json:"kill_switch_on"`
		Reason       string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if req.Scope != "global" && req.Scope != "market" && req.Scope != "strategy" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid scope"})
		return
	}
	if strings.TrimSpace(req.TargetID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_id required"})
		return
	}

	_, err := s.pool.Exec(r.Context(), `
		INSERT INTO system_controls (scope, target_id, kill_switch_on, reason, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (scope, target_id) DO UPDATE
		SET kill_switch_on = EXCLUDED.kill_switch_on,
		    reason         = EXCLUDED.reason,
		    updated_at     = now()`,
		req.Scope, req.TargetID, req.KillSwitchOn, req.Reason,
	)
	if err != nil {
		s.log.Error("update kill switch failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db update failed"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"scope":          req.Scope,
		"target_id":      req.TargetID,
		"kill_switch_on": req.KillSwitchOn,
	})
}

func (s *Server) handleApproveProposal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	proposalID := r.PathValue("id")

	var (
		virtualAccountID string
		mode             string
		strategyID       string
		market           string
		ticker           string
		side             string
		qty              decimal.Decimal
		proposedPrice    decimal.Decimal
		expiresAt        time.Time
		approvalStatus   string
		playbookRaw      []byte
	)

	err := s.pool.QueryRow(ctx, `
		SELECT p.virtual_account_id, va.mode, sv.strategy_id,
		       p.market, p.ticker, p.side, p.qty, p.proposed_price,
		       p.expires_at, p.approval_status, sv.playbook_json
		FROM order_proposals p
		JOIN virtual_accounts va ON va.id = p.virtual_account_id
		JOIN strategy_versions sv ON sv.id = va.strategy_version_id
		WHERE p.id = $1`, proposalID,
	).Scan(
		&virtualAccountID, &mode, &strategyID,
		&market, &ticker, &side, &qty, &proposedPrice,
		&expiresAt, &approvalStatus, &playbookRaw,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "proposal not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "load proposal failed"})
		return
	}
	if approvalStatus != "pending" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "proposal already " + approvalStatus})
		return
	}

	var pb playbook.Playbook
	if err := json.Unmarshal(playbookRaw, &pb); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "corrupted playbook_json"})
		return
	}

	brk, ok := s.brokers[mode]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "broker not configured for " + mode})
		return
	}

	quote, err := s.quotes.LatestQuote(ctx, broker.Market(market), ticker)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "quote lookup failed: " + err.Error()})
		return
	}
	currentPrice := quote.Last
	if broker.Side(side) == broker.SideBuy && quote.BestAsk.IsPositive() {
		currentPrice = quote.BestAsk
	} else if broker.Side(side) == broker.SideSell && quote.BestBid.IsPositive() {
		currentPrice = quote.BestBid
	}

	riskRes, err := s.riskChecker.Check(ctx, risk.CheckRequest{
		StrategyID:       strategyID,
		VirtualAccountID: virtualAccountID,
		Market:           broker.Market(market),
		Ticker:           ticker,
		Side:             broker.Side(side),
		Qty:              qty,
		ProposedPrice:    proposedPrice,
		CurrentPrice:     currentPrice,
		ExpiresAt:        &expiresAt,
	}, pb.RiskAndSizing, nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "risk check error"})
		return
	}
	if !riskRes.Allowed {
		if time.Now().UTC().After(expiresAt) {
			_, _ = s.pool.Exec(ctx,
				`UPDATE order_proposals SET approval_status = 'expired' WHERE id = $1 AND approval_status = 'pending'`,
				proposalID,
			)
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      "risk check blocked",
			"violations": riskRes.Violations,
		})
		return
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE order_proposals
		SET approval_status = 'approved'
		WHERE id = $1 AND approval_status = 'pending'`, proposalID)
	if err != nil || tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "proposal already processed"})
		return
	}

	orderType := broker.OrderLimit
	if strings.EqualFold(pb.Execution.OrderType, "market") {
		orderType = broker.OrderMarket
	}

	var orderID string
	err = s.pool.QueryRow(ctx, `
		INSERT INTO orders (
			proposal_id, virtual_account_id, mode, market, ticker,
			side, order_type, req_qty, limit_price, status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'submitted')
		RETURNING id`,
		proposalID, virtualAccountID, mode, market, ticker,
		side, string(orderType), qty, currentPrice,
	).Scan(&orderID)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "create order failed: " + err.Error()})
		return
	}

	slipBps := 30
	if pb.Execution.PaperSimulation.SlippageBps != nil {
		slipBps = *pb.Execution.PaperSimulation.SlippageBps
	}
	assetType := inferAssetType(broker.Market(market))

	fill, err := brk.SubmitOrder(ctx, broker.OrderRequest{
		Market:      broker.Market(market),
		AssetType:   assetType,
		Ticker:      ticker,
		Side:        broker.Side(side),
		OrderType:   orderType,
		Qty:         qty,
		LimitPrice:  currentPrice,
		SlippageBps: slipBps,
	}, quote)
	if err != nil {
		_, _ = s.pool.Exec(ctx,
			`UPDATE orders SET status = 'rejected', reject_reason = $1, updated_at = now() WHERE id = $2`,
			err.Error(), orderID,
		)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "broker submit failed: " + err.Error()})
		return
	}

	var stopLossPrice, trailingPct *decimal.Decimal
	if broker.Side(side) == broker.SideBuy {
		if pb.RiskAndSizing.StopLossPct != nil && *pb.RiskAndSizing.StopLossPct < 0 {
			factor := decimal.NewFromInt(1).Add(decimal.NewFromFloat(*pb.RiskAndSizing.StopLossPct).Div(decimal.NewFromInt(100)))
			sl := fill.FilledPrice.Mul(factor)
			stopLossPrice = &sl
		}
		if pb.RiskAndSizing.TrailingStopPct != nil && *pb.RiskAndSizing.TrailingStopPct > 0 {
			tp := decimal.NewFromFloat(*pb.RiskAndSizing.TrailingStopPct)
			trailingPct = &tp
		}
	}

	settleOut, err := s.ledgerSvc.SettleFill(ctx, ledger.SettleInput{
		OrderID:          orderID,
		VirtualAccountID: virtualAccountID,
		Market:           broker.Market(market),
		AssetType:        assetType,
		Ticker:           ticker,
		Side:             broker.Side(side),
		StopLossPrice:    stopLossPrice,
		TrailingStopPct:  trailingPct,
	}, fill)
	if err != nil {
		s.log.Error("ledger settle failed", "order_id", orderID, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "ledger settle failed: " + err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"order_id":     orderID,
		"fill_id":      settleOut.FillID,
		"filled_price": fill.FilledPrice,
		"new_cash":     settleOut.NewCash,
		"realized_pnl": settleOut.RealizedPnL,
	})
}

func (s *Server) handleRejectProposal(w http.ResponseWriter, r *http.Request) {
	proposalID := r.PathValue("id")
	tag, err := s.pool.Exec(r.Context(), `
		UPDATE order_proposals
		SET approval_status = 'rejected'
		WHERE id = $1 AND approval_status = 'pending'`, proposalID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db update failed"})
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "proposal not found or already processed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "rejected", "proposal_id": proposalID})
}

func inferAssetType(m broker.Market) broker.AssetType {
	if m == broker.MarketUS {
		return broker.AssetUSStock
	}
	return broker.AssetKOSPI
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
