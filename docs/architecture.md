# 실행 구조와 API

KRX와 미국(NYSE·NASDAQ) 주식의 단기 스윙(`short`)과 중장기 전략(`mid_long`)을 한 Go 모듈에서 다룹니다. AI가 구조화한 판단은 주문이 아닙니다. 위험 검사, 체결 정산, 독립 손절은 [Go 도메인 규칙](domain-rules.md)을 따릅니다.

## 네 진입점과 실제 연결

| 진입점 | 현재 연결 | 입력이 있어야 실행되는 처리 |
| --- | --- | --- |
| [api-server](../cmd/api-server/main.go) | HTTP, DB, `PaperBroker`, 고정 호가 | 기존 제안 승인·거절, 키가 있으면 AI 초안 생성 |
| [strategy-worker](../cmd/strategy-worker/main.go) | 5분 주기 전략 검사, 빈 `stubScreener` | 후보가 있어야 필터·AI 판단·위험 검사·제안 저장 |
| [realtime-watcher](../cmd/realtime-watcher/main.go) | 10초 주기 포지션 동기화, 시세 없는 `noopFeed`, `PaperBroker` | 시세가 들어와야 고점 갱신·긴급 매도 |
| [messenger-bot](../cmd/messenger-bot/main.go) | Telegram Long Polling, DB, 내부 HTTP 클라이언트 | 봇 토큰·사용자·채팅 설정이 필요하며 승인·거절·중단 명령은 API에 위임 |

[전략 워커](../internal/strategy/worker.go)는 주말을 제외하고 `Asia/Seoul`과 `America/New_York` 현지 시간으로 장을 판별합니다. 미국은 설정에 따라 장전·장후도 포함합니다. 거래소 휴장일 달력은 사용하지 않습니다. 후보가 있으면 `MatchUniverse`와 진입 필터를 거쳐 평가합니다. `LLM_API_KEY`가 없으면 대체 평가기가 `HOLD`를 반환합니다. 평가에 성공하면 `ai_decisions`에 저장하고, 확신도와 수량 조건을 만족한 매수·매도만 위험 검사를 거쳐 제안합니다.

[봇](../internal/bot/bot.go)은 `AllowedUserID`로 발신자를 확인합니다. 제안 알림의 승인·거절 버튼과 `/kill`·`/resume` 명령을 처리합니다. 전략·감시 워커의 하트비트 주기는 30초입니다. 봇은 30초마다 90초보다 오래된 하트비트 행을 확인하며 같은 워커의 재알림 간격은 5분입니다. 하트비트는 시세 수신을 증명하지 않습니다.

## HTTP 경계

[서버](../internal/api/server.go)의 `GET /healthz`는 인증하지 않습니다. 다섯 POST 경로는 `CORE_API_BEARER_TOKEN`이 비어 있으면 인증을 건너뜁니다. 설정하면 `Authorization` 값에서 `Bearer ` 접두사를 제거한 뒤 토큰을 비교합니다. 접두사 자체를 강제하지는 않습니다.

| 메서드와 경로 | 처리 |
| --- | --- |
| `GET /healthz` | DB Ping 실패 시 503 |
| `POST /playbooks/validate` | YAML 파싱과 Gap Check, 활성화 차단 시 422 |
| `POST /strategies/ingest` | 원문에서 초안·추출 보고서·검증 결과 반환. AI 키 미설정 시 503 |
| `POST /controls/kill-switch` | 전역·시장·전략별 중단 상태 설정 |
| `POST /proposals/{id}/approve` | 모드별 브로커 확인, 호가 조회, 위험 재검사, 승인 전이, 주문 제출과 정산 |
| `POST /proposals/{id}/reject` | 대기 중인 제안 거절 |

[Compose](../docker-compose.yml)의 호스트 공개 범위는 `127.0.0.1:8080`입니다. 컨테이너 내부와 Go 기본 수신 주소는 `:8080`입니다. 직접 실행할 때는 `API_LISTEN_ADDR`와 접근 제어를 따로 확인하세요. [Dockerfile](../Dockerfile)은 다단계 빌드 후 distroless nonroot 이미지에 실행 파일만 복사합니다.

## PostgreSQL 17과 저장 경계

Compose는 새 데이터 디렉터리를 초기화할 때 [001_init.sql](../db/migrations/001_init.sql)과 [002_positions_avg_fx.sql](../db/migrations/002_positions_avg_fx.sql)을 순서대로 적용합니다. 두 번째 파일은 `positions.avg_fx_rate`를 추가합니다.

- `strategies`와 `strategy_versions`에는 전략과 버전별 `playbook_json`·상태를 둡니다. `virtual_accounts`는 버전·모드·통화 조합을 유일하게 유지합니다. `positions`는 계좌·시장·종목별 보유량과 감시 기준을 담습니다.
- `ai_decisions` 저장 뒤 `order_proposals`와 `outbox_events`를 함께 커밋합니다. 승인 상태 변경과 `orders` 생성은 별도입니다. 체결 시 `fills`와 원장 갱신은 [정산 트랜잭션](domain-rules.md)으로 묶습니다.
- `system_controls`는 중단 상태, `worker_heartbeats`는 워커의 최근 보고, `outbox_events`는 발송할 이벤트를 보관합니다. DB 저장과 Telegram 전송은 별개입니다.
