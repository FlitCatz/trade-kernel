package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	pgxdecimal "github.com/jackc/pgx-shopspring-decimal"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/ai"
	"github.com/FlitCatz/trade-kernel/internal/api"
	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/ledger"
	"github.com/FlitCatz/trade-kernel/internal/risk"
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

	costPath := os.Getenv("COST_PROFILE_PATH")
	if costPath == "" {
		costPath = "config/cost_profiles.json"
	}
	costProfile, err := broker.LoadCostProfile(costPath)
	if err != nil {
		logger.Error("load cost profile failed", "path", costPath, "err", err)
		os.Exit(1)
	}

	brokers := map[string]broker.Broker{
		"paper": broker.NewPaperBroker(costProfile),
	}

	var ingester *ai.Client
	if apiKey := os.Getenv("LLM_API_KEY"); apiKey != "" {
		ingester = ai.NewClient(ai.Config{
			BaseURL:        os.Getenv("LLM_BASE_URL"),
			APIKey:         apiKey,
			FastModel:      os.Getenv("LLM_FAST_MODEL"),
			ReasoningModel: os.Getenv("LLM_REASONING_MODEL"),
		})
	}

	srv := api.NewServer(
		pool,
		risk.NewChecker(pool, risk.DefaultEngineOptions()),
		ledger.NewService(pool),
		brokers,
		stubQuoteProvider{},
		ingester,
		os.Getenv("CORE_API_BEARER_TOKEN"),
		logger,
	)

	addr := os.Getenv("API_LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	logger.Info("api-server started", "addr", addr)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("api-server exited", "err", err)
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

type stubQuoteProvider struct{}

func (stubQuoteProvider) LatestQuote(_ context.Context, m broker.Market, ticker string) (broker.Quote, error) {
	return broker.Quote{
		Market:  m,
		Ticker:  ticker,
		BestBid: decimal.NewFromInt(100),
		BestAsk: decimal.NewFromInt(100),
		Last:    decimal.NewFromInt(100),
		FXRate:  decimal.NewFromInt(1400),
		AsOf:    time.Now().UTC(),
	}, nil
}
