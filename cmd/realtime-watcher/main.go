package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	pgxdecimal "github.com/jackc/pgx-shopspring-decimal"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/ledger"
	"github.com/FlitCatz/trade-kernel/internal/watcher"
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

	var feed watcher.QuoteFeed = newNoopFeed()

	w := watcher.New(
		watcher.Config{
			WorkerName:        "realtime-watcher",
			HeartbeatInterval: 30 * time.Second,
			PositionSyncEvery: 10 * time.Second,
			DefaultSlipBps:    30,
		},
		pool,
		ledger.NewService(pool),
		brokers,
		feed,
		logger,
	)

	if err := w.Run(ctx); err != nil && ctx.Err() == nil {
		logger.Error("watcher exited with error", "err", err)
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

type noopFeed struct{}

func newNoopFeed() watcher.QuoteFeed { return noopFeed{} }
func (noopFeed) Subscribe(ctx context.Context, _ []string) (<-chan broker.Quote, error) {
	ch := make(chan broker.Quote)
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch, nil
}
