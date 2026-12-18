package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	pgxdecimal "github.com/jackc/pgx-shopspring-decimal"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/ai"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
	"github.com/FlitCatz/trade-kernel/internal/risk"
	"github.com/FlitCatz/trade-kernel/internal/strategy"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := newPool(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		logger.Error("db connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	var evaluator strategy.AIEvaluator = stubAIEvaluator{}
	if apiKey := os.Getenv("LLM_API_KEY"); apiKey != "" {
		fastModel := os.Getenv("LLM_FAST_MODEL")
		reasonModel := os.Getenv("LLM_REASONING_MODEL")
		prices := map[string]ai.ModelPrice{}
		if fastModel != "" {
			prices[fastModel] = ai.ModelPrice{
				InputPer1M:  parseDecOrZero(os.Getenv("LLM_FAST_INPUT_PER_1M")),
				OutputPer1M: parseDecOrZero(os.Getenv("LLM_FAST_OUTPUT_PER_1M")),
			}
		}
		if reasonModel != "" {
			prices[reasonModel] = ai.ModelPrice{
				InputPer1M:  parseDecOrZero(os.Getenv("LLM_REASONING_INPUT_PER_1M")),
				OutputPer1M: parseDecOrZero(os.Getenv("LLM_REASONING_OUTPUT_PER_1M")),
			}
		}
		evaluator = ai.NewClient(ai.Config{
			BaseURL:        os.Getenv("LLM_BASE_URL"),
			APIKey:         apiKey,
			FastModel:      fastModel,
			ReasoningModel: reasonModel,
			Prices:         prices,
		})
	}

	w := strategy.NewWorker(
		strategy.Config{
			WorkerName:        "strategy-worker",
			ScanInterval:      5 * time.Minute,
			HeartbeatInterval: 30 * time.Second,
		},
		pool,
		stubScreener{},
		evaluator,
		risk.NewChecker(pool, risk.DefaultEngineOptions()),
		logger,
	)

	if err := w.Run(ctx); err != nil && ctx.Err() == nil {
		logger.Error("strategy-worker exited with error", "err", err)
		os.Exit(1)
	}
}

func newPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		pgxdecimal.Register(conn.TypeMap())
		return nil
	}
	return pgxpool.NewWithConfig(ctx, cfg)
}

func parseDecOrZero(s string) decimal.Decimal {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero
	}
	return d
}

type stubScreener struct{}

func (stubScreener) FetchCandidates(_ context.Context, _ string, _ playbook.Playbook) ([]strategy.Candidate, error) {
	return nil, nil
}

type stubAIEvaluator struct{}

func (stubAIEvaluator) Evaluate(_ context.Context, _ playbook.Playbook, _ strategy.Candidate) (strategy.AIDecision, error) {
	return strategy.AIDecision{
		ModelName:    "stub",
		Action:       "HOLD",
		Confidence:   0,
		Reasoning:    "stub evaluator",
		TokenCostUSD: decimal.Zero,
	}, nil
}
