# Architecture

`trade-kernel`은 KRX(국내)와 US(미국) 시장을 통합 지원하는 개인용 AI 주식 자동 매매 시스템입니다. 코드베이스는 단일 Go 모노레포(모듈러 모놀리스)로 유지하되, 실행 시점에는 장애 격리 수준에 따라 **4개의 독립 프로세스**로 분리합니다.

## 1. 핵심 설계 원칙

1. **확률적 판단과 결정론적 통제의 분리:** LLM은 `soft_rubric` 기반 정성 평가와 노하우 구조화만 수행합니다. 비중·한도·쿨다운·가격 괴리율·손절선·원장 정산은 모두 Go 코드와 PostgreSQL 트랜잭션으로 강제합니다.
2. **장애 격리 최우선:** 뉴스 수집 지연, 외부 데이터 API 429, LLM 타임아웃이 발생하더라도 보유 포지션의 실시간 손절 감시(`realtime-watcher`)는 중단되지 않아야 합니다.
3. **단일 쓰기 진입점과 멱등성:** 사용자 승인, 거절, Kill Switch 제어 등 상태 변경은 `api-server`를 단일 진입점으로 통일하며, `orders.proposal_id` UNIQUE 제약과 상태 전이 조건(`WHERE approval_status = 'pending'`)으로 중복 주문을 차단합니다.
4. **동일 브로커 인터페이스:** `PaperBroker`와 추후 구현할 `LiveBroker`(KIS/키움)가 동일한 `broker.Broker` 인터페이스를 구현하여, 전략 코드 수정 없이 모드(`paper`/`live`)를 전환합니다.

---

## 2. 4개 실행 프로세스 구성

| 프로세스               | 진입점                 | 주요 역할                                                                                                                    | 격리 및 보안 포인트                                                                                    |
| :--------------------- | :--------------------- | :--------------------------------------------------------------------------------------------------------------------------- | :----------------------------------------------------------------------------------------------------- |
| **`api-server`**       | `cmd/api-server`       | Playbook 검증, 노하우 추출, Kill Switch 제어, 제안서 승인/거절 및 체결·원장 정산                                             | `127.0.0.1:8080`(또는 Tailscale IP) 바인딩, Bearer 토큰 인증                                           |
| **`strategy-worker`**  | `cmd/strategy-worker`  | KRX/US 타임존·장 시간 판별, 1차 수치 스크리닝, AI 평가, `ai_decisions` 저장, `order_proposals` + `outbox_events` 생성        | `time/tzdata` 내장(distroless 서머타임 대응), 30초 하트비트                                            |
| **`realtime-watcher`** | `cmd/realtime-watcher` | 보유 포지션 `stop_loss_price`·`trailing_stop_pct` 실시간 감시, 고점(`high_watermark`) DB 갱신, 조건 도달 시 즉시 시장가 청산 | AI·뉴스 패키지 의존성 완전 제거, 포지션별 `inFlight` 중복 청산 잠금, 30초 하트비트                     |
| **`messenger-bot`**    | `cmd/messenger-bot`    | Telegram Long Polling 수신, `outbox_events` 알림 발송, 인라인 버튼(`[승인]/[거절]`) 및 `/kill`·`/resume` 처리, 워치독 경보   | 외부 인바운드 포트 개방 없음, `AllowedUserID` 화이트리스트 외 전면 폐기, 쓰기 작업은 `api-server` 위임 |

---

## 3. 데이터 흐름

### 3.1 매매 제안 및 승인 실행 흐름

1. `strategy-worker`가 정규장 여부를 판별하고 `Screener`에서 후보 종목을 수집합니다.
2. `MatchUniverse`와 `EvaluateFilterGroup`으로 1차 정량 필터링을 수행합니다(AI 비용 0).
3. 통과 종목만 `ai.Client.Evaluate`를 호출하고, 결과(`BUY`/`SELL`/`HOLD`)와 무관하게 `ai_decisions`에 영구 기록합니다.
4. 확신도 기준을 충족한 `BUY`/`SELL` 신호는 `risk.Checker` 1차 검증을 통과한 뒤 단일 트랜잭션으로 `order_proposals`와 `outbox_events(proposal_created)`에 저장됩니다.
5. `messenger-bot`이 `outbox_events`(`FOR UPDATE SKIP LOCKED`)를 폴링해 Telegram 인라인 버튼 메시지를 발송합니다.
6. 사용자가 `[승인]`을 누르면 `messenger-bot`이 `api-server`(`POST /proposals/{id}/approve`)를 호출합니다.
7. `api-server`는 **최신 호가 재조회 → `risk.Checker` 2차 재검증(TTL·가격 괴리율 포함) → `pending → approved` 원자적 전이 → `orders` 생성 → `broker.SubmitOrder` → `ledger.SettleFill`** 순서로 체결을 확정합니다.

### 3.2 독립 손절 · 트레일링 스탑 흐름

1. `realtime-watcher`는 10초마다 `stop_loss_price` 또는 `trailing_stop_pct`가 설정된 보유 포지션을 DB에서 동기화합니다.
2. 실시간 시세 수신 시 `EvaluateExit`을 실행해 신고가 돌파 시 `high_watermark`를 DB에 갱신합니다.
3. 손절가 또는 트레일링 스탑 도달 시 `inFlight` 잠금을 획득한 뒤 Kill Switch와 AI 승인을 거치지 않고 즉시 `MARKET` 매도 주문을 실행하고 `ledger.SettleFill`로 정산합니다.

### 3.3 워치독(Heartbeat) 감시

- `strategy-worker`와 `realtime-watcher`는 30초마다 `worker_heartbeats`를 갱신합니다.
- `messenger-bot`은 30초마다 `last_seen_at < now() - 90초`인 워커를 조회해 긴급 경보를 발송합니다(동일 워커 재알림 쿨다운 5분).

---

## 4. 데이터베이스 스키마 요약 (PostgreSQL 17)

- **전략 관리:** `strategies`, `strategy_versions` (`playbook_json`, `status`: `draft|paper|canary|live|archived`)
- **가상 원장 격리:** `virtual_accounts` (`UNIQUE(strategy_version_id, mode, currency)`), `positions` (`stop_loss_price`, `trailing_stop_pct`, `high_watermark`, `avg_fx_rate`)
- **감사·주문·체결:** `ai_decisions`, `order_proposals`, `orders` (`proposal_id` UNIQUE), `fills` (`fee`, `tax`, `reg_fee`, `slippage_bps`, `fx_rate`)
- **통제·이벤트:** `system_controls` (`global|market|strategy`), `worker_heartbeats`, `outbox_events` (미처리 부분 인덱스)
- 모든 금액·수량·단가·환율은 `NUMERIC` 타입을 사용하며, `pgxpool` 연결 시 `pgx-shopspring-decimal` 코덱을 등록해 `decimal.Decimal`과 오차 없이 매핑합니다.

---

## 5. 배포 및 보안 경계

- **컨테이너:** 단일 멀티스테이지 `Dockerfile` + `gcr.io/distroless/static-debian12:nonroot`로 4개 바이너리를 빌드합니다.
- **네트워크:** 외부 인터넷에 어떤 포트도 열지 않습니다. `api-server`는 `127.0.0.1:8080` 또는 사설 VPN(Tailscale) 인터페이스에만 바인딩하고, Telegram은 Long Polling 아웃바운드 연결만 사용합니다.
- **시크릿·데이터 보호:** 모든 API 키와 DB 비밀번호는 `.env`(Git 추적 제외)로 주입하며, LLM 호출 시 `store: false`를 기본 설정합니다.
