package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FlitCatz/trade-kernel/internal/telegram"
)

type Config struct {
	AllowedUserID   int64
	AlertChatID     int64
	APIBaseURL      string
	APIBearerToken  string
	WebBaseURL      string
	OutboxInterval  time.Duration
	WatchdogCheck   time.Duration
	HeartbeatMaxAge time.Duration
	AlertCooldown   time.Duration
}

type Bot struct {
	cfg  Config
	pool *pgxpool.Pool
	tg   *telegram.Client
	api  *http.Client
	log  *slog.Logger

	mu            sync.Mutex
	lastAlertedAt map[string]time.Time
}

func New(cfg Config, pool *pgxpool.Pool, tg *telegram.Client, logger *slog.Logger) *Bot {
	if cfg.OutboxInterval <= 0 {
		cfg.OutboxInterval = 2 * time.Second
	}
	if cfg.WatchdogCheck <= 0 {
		cfg.WatchdogCheck = 30 * time.Second
	}
	if cfg.HeartbeatMaxAge <= 0 {
		cfg.HeartbeatMaxAge = 90 * time.Second
	}
	if cfg.AlertCooldown <= 0 {
		cfg.AlertCooldown = 5 * time.Minute
	}
	return &Bot{
		cfg:           cfg,
		pool:          pool,
		tg:            tg,
		api:           &http.Client{Timeout: 10 * time.Second},
		log:           logger,
		lastAlertedAt: make(map[string]time.Time),
	}
}

func (b *Bot) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Add(3)

	go func() {
		defer wg.Done()
		b.pollUpdates(ctx)
	}()
	go func() {
		defer wg.Done()
		b.pollOutbox(ctx)
	}()
	go func() {
		defer wg.Done()
		b.watchHeartbeats(ctx)
	}()

	b.log.Info("messenger-bot started", "alert_chat_id", b.cfg.AlertChatID)
	<-ctx.Done()
	wg.Wait()
	return ctx.Err()
}

func (b *Bot) pollUpdates(ctx context.Context) {
	var offset int64
	for {
		if ctx.Err() != nil {
			return
		}
		updates, err := b.tg.GetUpdates(ctx, offset, 30)
		if err != nil {
			if ctx.Err() == nil {
				b.log.Error("getUpdates failed", "err", err)
				time.Sleep(3 * time.Second)
			}
			continue
		}
		for _, upd := range updates {
			offset = upd.UpdateID + 1
			b.handleUpdate(ctx, upd)
		}
	}
}

func (b *Bot) handleUpdate(ctx context.Context, upd telegram.Update) {
	if upd.CallbackQuery != nil {
		cq := upd.CallbackQuery
		if cq.From.ID != b.cfg.AllowedUserID {
			b.log.Warn("unauthorized callback dropped", "user_id", cq.From.ID)
			return
		}
		b.handleCallback(ctx, cq)
		return
	}

	if upd.Message != nil && upd.Message.From != nil {
		msg := upd.Message
		if msg.From.ID != b.cfg.AllowedUserID {
			b.log.Warn("unauthorized message dropped", "user_id", msg.From.ID)
			return
		}
		b.handleCommand(ctx, msg)
	}
}

func (b *Bot) handleCommand(ctx context.Context, msg *telegram.Message) {
	fields := strings.Fields(strings.TrimSpace(msg.Text))
	if len(fields) == 0 {
		return
	}

	switch fields[0] {
	case "/kill":
		scope, target := "global", "ALL"
		if len(fields) >= 2 {
			arg := strings.ToUpper(fields[1])
			if arg == "KRX" || arg == "US" {
				scope, target = "market", arg
			}
		}
		err := b.callCoreAPI(ctx, http.MethodPost, "/controls/kill-switch", map[string]any{
			"scope":          scope,
			"target_id":      target,
			"kill_switch_on": true,
			"reason":         "telegram /kill command",
		})
		if err != nil {
			_ = b.tg.SendMessage(ctx, msg.Chat.ID, fmt.Sprintf("Kill Switch 활성화 실패: %v", err), nil)
			return
		}
		_ = b.tg.SendMessage(ctx, msg.Chat.ID, fmt.Sprintf("Kill Switch 활성화 완료 (%s:%s)", scope, target), nil)

	case "/resume":
		scope, target := "global", "ALL"
		if len(fields) >= 2 {
			arg := strings.ToUpper(fields[1])
			if arg == "KRX" || arg == "US" {
				scope, target = "market", arg
			}
		}
		err := b.callCoreAPI(ctx, http.MethodPost, "/controls/kill-switch", map[string]any{
			"scope":          scope,
			"target_id":      target,
			"kill_switch_on": false,
			"reason":         "telegram /resume command",
		})
		if err != nil {
			_ = b.tg.SendMessage(ctx, msg.Chat.ID, fmt.Sprintf("Kill Switch 해제 실패: %v", err), nil)
			return
		}
		_ = b.tg.SendMessage(ctx, msg.Chat.ID, fmt.Sprintf("Kill Switch 해제 완료 (%s:%s)", scope, target), nil)

	default:
		_ = b.tg.SendMessage(ctx, msg.Chat.ID, "지원 명령어: /kill [KRX|US], /resume [KRX|US]", nil)
	}
}

func (b *Bot) handleCallback(ctx context.Context, cq *telegram.CallbackQuery) {
	action, proposalID, ok := strings.Cut(cq.Data, ":")
	if !ok || (action != "approve" && action != "reject") || proposalID == "" {
		_ = b.tg.AnswerCallbackQuery(ctx, cq.ID, "잘못된 요청 형식입니다.")
		return
	}

	shortID := proposalID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}

	endpoint := fmt.Sprintf("/proposals/%s/%s", proposalID, action)
	err := b.callCoreAPI(ctx, http.MethodPost, endpoint, map[string]any{
		"source": "telegram",
	})
	if err != nil {
		_ = b.tg.AnswerCallbackQuery(ctx, cq.ID, "처리 실패")
		if cq.Message != nil {
			_ = b.tg.SendMessage(ctx, cq.Message.Chat.ID,
				fmt.Sprintf("제안서(%s) %s 실패: %v", shortID, action, err), nil)
		}
		return
	}

	_ = b.tg.AnswerCallbackQuery(ctx, cq.ID, "처리 완료")
	if cq.Message != nil {
		_ = b.tg.ClearInlineKeyboard(ctx, cq.Message.Chat.ID, cq.Message.MessageID)
		_ = b.tg.SendMessage(ctx, cq.Message.Chat.ID,
			fmt.Sprintf("제안서(%s) %s 완료", shortID, action), nil)
	}
}

func (b *Bot) pollOutbox(ctx context.Context) {
	ticker := time.NewTicker(b.cfg.OutboxInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := b.dispatchOutboxBatch(ctx); err != nil {
				b.log.Error("outbox dispatch failed", "err", err)
			}
		}
	}
}

func (b *Bot) dispatchOutboxBatch(ctx context.Context) error {
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT id, event_type, payload
		FROM outbox_events
		WHERE processed_at IS NULL
		ORDER BY id ASC
		LIMIT 20
		FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}

	type event struct {
		id        int64
		eventType string
		payload   []byte
	}
	var events []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.id, &e.eventType, &e.payload); err != nil {
			rows.Close()
			return err
		}
		events = append(events, e)
	}
	rows.Close()

	for _, ev := range events {
		text, markup := b.formatOutboxMessage(ev.eventType, ev.payload)
		if err := b.tg.SendMessage(ctx, b.cfg.AlertChatID, text, markup); err != nil {
			return fmt.Errorf("send outbox %d: %w", ev.id, err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE outbox_events SET processed_at = now() WHERE id = $1`, ev.id,
		); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (b *Bot) formatOutboxMessage(eventType string, raw []byte) (string, *telegram.InlineKeyboardMarkup) {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)

	switch eventType {
	case "proposal_created":
		proposalID, _ := p["proposal_id"].(string)
		text := fmt.Sprintf(
			"[매매 승인 요청]\n시장: %v | 종목: %v\n방향: %v | 수량: %v | 제안가: %v\n만료: %v",
			p["market"], p["ticker"], p["side"], p["qty"], p["proposed_price"], p["expires_at"],
		)
		row := []telegram.InlineKeyboardButton{
			{Text: "승인", CallbackData: "approve:" + proposalID},
			{Text: "거절", CallbackData: "reject:" + proposalID},
		}
		rows := [][]telegram.InlineKeyboardButton{row}
		if b.cfg.WebBaseURL != "" && proposalID != "" {
			rows = append(rows, []telegram.InlineKeyboardButton{
				{Text: "상세 근거 보기", URL: fmt.Sprintf("%s/proposals/%s", strings.TrimRight(b.cfg.WebBaseURL, "/"), proposalID)},
			})
		}
		return text, &telegram.InlineKeyboardMarkup{InlineKeyboard: rows}

	case "order_filled":
		text := fmt.Sprintf(
			"[체결 완료]\n시장: %v | 종목: %v\n방향: %v | 수량: %v | 체결가: %v",
			p["market"], p["ticker"], p["side"], p["filled_qty"], p["filled_price"],
		)
		return text, nil

	default:
		return fmt.Sprintf("[%s]\n%s", eventType, string(raw)), nil
	}
}

func (b *Bot) watchHeartbeats(ctx context.Context) {
	ticker := time.NewTicker(b.cfg.WatchdogCheck)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.checkStaleWorkers(ctx)
		}
	}
}

func (b *Bot) checkStaleWorkers(ctx context.Context) {
	cutoff := time.Now().UTC().Add(-b.cfg.HeartbeatMaxAge)
	rows, err := b.pool.Query(ctx, `
		SELECT worker_name, last_seen_at
		FROM worker_heartbeats
		WHERE last_seen_at < $1`, cutoff)
	if err != nil {
		b.log.Error("query worker_heartbeats failed", "err", err)
		return
	}
	defer rows.Close()

	now := time.Now().UTC()
	for rows.Next() {
		var name string
		var lastSeen time.Time
		if err := rows.Scan(&name, &lastSeen); err != nil {
			continue
		}

		b.mu.Lock()
		lastAlert, exists := b.lastAlertedAt[name]
		shouldAlert := !exists || now.Sub(lastAlert) >= b.cfg.AlertCooldown
		if shouldAlert {
			b.lastAlertedAt[name] = now
		}
		b.mu.Unlock()

		if shouldAlert {
			msg := fmt.Sprintf(
				"[긴급 워치독 경보]\n워커 '%s' 응답 없음\n마지막 하트비트: %s (경과: %s)",
				name, lastSeen.Format(time.RFC3339), now.Sub(lastSeen).Round(time.Second),
			)
			if err := b.tg.SendMessage(ctx, b.cfg.AlertChatID, msg, nil); err != nil {
				b.log.Error("send watchdog alert failed", "worker", name, "err", err)
			}
		}
	}
}

func (b *Bot) callCoreAPI(ctx context.Context, method, path string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	url := strings.TrimRight(b.cfg.APIBaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if b.cfg.APIBearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.cfg.APIBearerToken)
	}

	res, err := b.api.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("status %d: %s", res.StatusCode, strings.TrimSpace(string(errBody)))
	}
	return nil
}
