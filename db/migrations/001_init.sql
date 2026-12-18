CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- 1. 전략 메타 및 버전 관리
CREATE TABLE strategies (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code        TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    horizon     TEXT NOT NULL CHECK (horizon IN ('short', 'mid_long')),
    markets     TEXT[] NOT NULL,
    source_ref  TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE strategy_versions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id     UUID NOT NULL REFERENCES strategies(id),
    version         INT NOT NULL,
    playbook_json   JSONB NOT NULL,
    status          TEXT NOT NULL CHECK (status IN ('draft', 'paper', 'canary', 'live', 'archived')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (strategy_id, version)
);

-- 2. 전략·버전·모드별 독립 가상 원장 및 포지션
CREATE TABLE virtual_accounts (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id),
    mode                TEXT NOT NULL CHECK (mode IN ('paper', 'live')),
    currency            TEXT NOT NULL CHECK (currency IN ('KRW', 'USD')),
    initial_capital     NUMERIC(20, 4) NOT NULL,
    cash_balance        NUMERIC(20, 4) NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (strategy_version_id, mode, currency)
);

CREATE TABLE positions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    virtual_account_id  UUID NOT NULL REFERENCES virtual_accounts(id),
    market              TEXT NOT NULL CHECK (market IN ('KRX', 'US')),
    asset_type          TEXT NOT NULL CHECK (asset_type IN ('KOSPI', 'KOSDAQ', 'ETF', 'US_STOCK')),
    ticker              TEXT NOT NULL,
    qty                 NUMERIC(20, 6) NOT NULL DEFAULT 0,
    avg_price           NUMERIC(20, 6) NOT NULL DEFAULT 0,
    stop_loss_price     NUMERIC(20, 6),
    trailing_stop_pct   NUMERIC(6, 4),
    high_watermark      NUMERIC(20, 6),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (virtual_account_id, market, ticker)
);

-- 3. AI 판단 근거 및 승인 대기 제안서
CREATE TABLE ai_decisions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy_versions(id),
    market              TEXT NOT NULL,
    ticker              TEXT NOT NULL,
    model_name          TEXT NOT NULL,
    action              TEXT NOT NULL CHECK (action IN ('BUY', 'SELL', 'HOLD')),
    confidence          INT NOT NULL CHECK (confidence BETWEEN 0 AND 100),
    reasoning           TEXT NOT NULL,
    input_snapshot      JSONB NOT NULL,
    token_cost_usd      NUMERIC(12, 6) NOT NULL DEFAULT 0,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE order_proposals (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    ai_decision_id      UUID REFERENCES ai_decisions(id),
    virtual_account_id  UUID NOT NULL REFERENCES virtual_accounts(id),
    market              TEXT NOT NULL,
    ticker              TEXT NOT NULL,
    side                TEXT NOT NULL CHECK (side IN ('BUY', 'SELL')),
    qty                 NUMERIC(20, 6) NOT NULL,
    proposed_price      NUMERIC(20, 6) NOT NULL,
    expires_at          TIMESTAMPTZ NOT NULL,
    approval_status     TEXT NOT NULL CHECK (approval_status IN ('pending', 'approved', 'rejected', 'expired', 'auto')),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 4. 주문(멱등성 보장) 및 체결 스냅샷
CREATE TABLE orders (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    proposal_id         UUID UNIQUE REFERENCES order_proposals(id),
    virtual_account_id  UUID NOT NULL REFERENCES virtual_accounts(id),
    broker_order_id     TEXT,
    mode                TEXT NOT NULL CHECK (mode IN ('paper', 'live')),
    market              TEXT NOT NULL,
    ticker              TEXT NOT NULL,
    side                TEXT NOT NULL CHECK (side IN ('BUY', 'SELL')),
    order_type          TEXT NOT NULL CHECK (order_type IN ('LIMIT', 'MARKET')),
    req_qty             NUMERIC(20, 6) NOT NULL,
    limit_price         NUMERIC(20, 6),
    status              TEXT NOT NULL CHECK (status IN ('created', 'submitted', 'partial', 'filled', 'canceled', 'rejected')),
    reject_reason       TEXT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE fills (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id        UUID NOT NULL REFERENCES orders(id),
    filled_qty      NUMERIC(20, 6) NOT NULL,
    filled_price    NUMERIC(20, 6) NOT NULL,
    fee             NUMERIC(20, 6) NOT NULL DEFAULT 0,
    tax             NUMERIC(20, 6) NOT NULL DEFAULT 0,
    reg_fee         NUMERIC(20, 6) NOT NULL DEFAULT 0,
    slippage_bps    INT NOT NULL DEFAULT 0,
    fx_rate         NUMERIC(14, 6) NOT NULL DEFAULT 1,
    filled_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 5. 긴급 정지(Kill Switch) 및 워커 워치독
CREATE TABLE system_controls (
    scope               TEXT NOT NULL CHECK (scope IN ('global', 'market', 'strategy')),
    target_id           TEXT NOT NULL,
    kill_switch_on      BOOLEAN NOT NULL DEFAULT false,
    reason              TEXT,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, target_id)
);

CREATE TABLE worker_heartbeats (
    worker_name         TEXT PRIMARY KEY,
    last_seen_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    status_meta         JSONB
);

-- 6. 알림·이벤트 유실 방지용 Outbox
CREATE TABLE outbox_events (
    id              BIGSERIAL PRIMARY KEY,
    event_type      TEXT NOT NULL,
    payload         JSONB NOT NULL,
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_outbox_unprocessed ON outbox_events (id) WHERE processed_at IS NULL;
