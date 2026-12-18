package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FlitCatz/trade-kernel/internal/bot"
	"github.com/FlitCatz/trade-kernel/internal/telegram"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, mustEnv("DATABASE_URL"))
	if err != nil {
		logger.Error("db connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	tgClient := telegram.NewClient(mustEnv("TELEGRAM_BOT_TOKEN"))

	b := bot.New(bot.Config{
		AllowedUserID:   mustEnvInt64("TELEGRAM_ALLOWED_USER_ID"),
		AlertChatID:     mustEnvInt64("TELEGRAM_ALERT_CHAT_ID"),
		APIBaseURL:      mustEnv("CORE_API_BASE_URL"),
		APIBearerToken:  os.Getenv("CORE_API_BEARER_TOKEN"),
		WebBaseURL:      os.Getenv("WEB_BASE_URL"),
		OutboxInterval:  2 * time.Second,
		WatchdogCheck:   30 * time.Second,
		HeartbeatMaxAge: 90 * time.Second,
		AlertCooldown:   5 * time.Minute,
	}, pool, tgClient, logger)

	if err := b.Run(ctx); err != nil && ctx.Err() == nil {
		logger.Error("messenger-bot exited with error", "err", err)
		os.Exit(1)
	}
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		panic("missing required env: " + key)
	}
	return v
}

func mustEnvInt64(key string) int64 {
	v, err := strconv.ParseInt(mustEnv(key), 10, 64)
	if err != nil {
		panic("invalid int64 env " + key + ": " + err.Error())
	}
	return v
}
