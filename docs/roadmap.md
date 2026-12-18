# Implementation Roadmap

## Phase 1 — 구현한 Go 코어

완료 표시는 코어 코드에 한정합니다. [실행 구성](architecture.md)은 빈 후보 목록, 고정 호가 100, 시세 없는 피드와 모의 브로커를 사용합니다. 실제 데이터로 제안부터 청산까지 자동 실행하는 단계가 아닙니다.

[스키마](../db/migrations/001_init.sql)의 `canary`는 소액 실전 검증을 위한 전략 버전 상태입니다. 계좌 모드는 `paper`와 `live`뿐입니다. 모의 검증 후 `canary`를 거쳐 `live`로 승격하는 절차의 자동화와 실전 주문은 아직 구현하지 않았습니다.

- [x] PostgreSQL 스키마 (`001_init.sql`, `002_positions_avg_fx.sql`)
- [x] `internal/broker` (`Broker` 인터페이스, `PaperBroker`, `cost_loader.go` + 단위 테스트)
- [x] `internal/playbook` (엄격 YAML 파서, Gap Check 검증기, 기본값 보정 + 단위 테스트)
- [x] `internal/ledger` (단일 트랜잭션 정산, 이동평균, FX 손익 분해 + 단위 테스트)
- [x] `internal/risk` (순수 판정 엔진, DB 연동 검증기 + 단위 테스트)
- [x] `internal/watcher`, `internal/strategy`, `internal/telegram`, `internal/bot`, `internal/ai`
- [x] 4개 실행 프로세스 (`api-server`, `strategy-worker`, `realtime-watcher`, `messenger-bot`) 및 Docker Compose

### 현재 테스트 범위

`make test`는 [비용 설정](../internal/broker/cost_loader_test.go), [모의 체결](../internal/broker/paper_test.go), [이동평균·환손익](../internal/ledger/pnl_test.go), [위험 한도](../internal/risk/rules_test.go), [YAML·Gap Check](../internal/playbook/validator_test.go), [손절 판정](../internal/watcher/trigger_test.go)을 검사합니다. 이 여섯 파일은 DB 승인·주문·정산이나 실시간 구독, AI·Telegram 연동을 끝까지 검증하지 않습니다.

---

## Phase 2 — 증권사 실연동 및 시장 데이터 수집기 (다음 단계)

### 2.1 증권사 어댑터 (`internal/broker/kis.go` 또는 키움 REST)

- **인증 관리:** OAuth 접근 토큰 24시간 자동 갱신 및 동시성 안전 캐시(만료 전 선제 갱신).
- **시세 조회 (`api.QuoteProvider` 구현):** `LatestQuote(ctx, market, ticker)` — KRX/US 현재가, 최우선 매수/매도 호가, USD/KRW 환율 조회 (`cmd/api-server`의 `stubQuoteProvider` 교체).
- **실시간 피드 (`watcher.QuoteFeed` 구현):** WebSocket 연결, 자동 재연결(Exponential Backoff), 장중 신규 포지션 추가·청산 시 동적 심볼 구독 갱신(`AddSymbol`/`RemoveSymbol` 인터페이스 확장, `cmd/realtime-watcher`의 `noopFeed` 교체).
- **실전 주문 (`broker.Broker` 구현):** `LiveBroker.SubmitOrder` — 실전 주문 전송, 체결 확인 폴링/WebSocket 체결 통보 연동, 미체결 타임아웃 취소.

### 2.2 공시·뉴스 수집기 및 종목 마스터 (`internal/datasource`)

- **`symbol_master` 테이블 추가:** `market`, `ticker`, `asset_type`(`KOSPI|KOSDAQ|ETF|US_STOCK`), `corp_code`(DART), `cik`(SEC EDGAR), `sector`, `flags` 관리 (`internal/api/server.go`의 `inferAssetType` 교체).
- **소스별 어댑터 및 Rate Limiter:**
  - OpenDART (KRX 공시·재무), SEC EDGAR (US 8-K/10-K/10-Q, `User-Agent` 헤더 필수)
  - Naver News / Finnhub·FMP (뉴스·실적 서프라이즈·기술적 지표)
  - 소스별 Token Bucket Rate Limiter 및 단기 캐시 적용.
- **`strategy.Screener` 구현:** `cmd/strategy-worker`의 `stubScreener`를 실데이터 스크리너로 교체.

---

## Phase 3 — 일일 성과 집계 · 잔고 대사 · 운영 고도화

- **성과 집계 배치 (`daily_performance` 테이블):** 전략·버전·모드별 일일 NAV, 누적/일일 수익률, MDD, 승률, 손익비, 벤치마크(KOSPI/S&P500) 대비 초과수익, 누적 LLM 토큰 비용 집계.
- **실계좌 대사(Reconciliation) 워커:** 개장 전·마감 후 실전 브로커 잔고와 `virtual_accounts`(`mode='live'`) 합계를 비교해 불일치 시 자동 Kill Switch + 긴급 알림 발송.
- **알림 고도화:** `messenger-bot` 워치독 복구 알림 추가, 긴급 채널(승인·손절·워치독)과 정보 채널(체결·일일 브리핑) 분리.

---

## Phase 4 — 모바일 웹 (SvelteKit PWA) 및 AI 비서 연동

- **조회 및 등록 API 계획 (`internal/api`):** `GET /strategies`, `GET /positions`, `GET /decisions`, `GET /proposals/{id}`, `GET /performance`, `POST /strategies` (검증 통과 Playbook 등록 및 가상 계좌 생성).
- **모바일 웹 (`web/`):** SvelteKit + TypeScript PWA (Tailscale 내부망 전용). 전략별 모의/실전 성과 비교표, AI 판단 근거·루브릭 채점 뷰어, 외부 노하우 입력 → `extraction_report` · Gap Check 인터랙티브 편집 UI.
- **AI 비서 어댑터:** `api-server` 읽기 전용 엔드포인트를 감싸는 경량 CLI 및 MCP 서버 추가.
