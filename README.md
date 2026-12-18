# trade-kernel

KRX(국내) · US(미국) 통합 개인용 AI 주식 자동 매매 시스템 Go MVP입니다.
AI의 확률적 판단(LLM Structured Output)과 코드의 결정론적 통제(리스크 엔진 · 독립 손절 워커 · 가상 원장)를 분리한 모듈러 모놀리스 구조로 설계되었습니다.

## 아키텍처 (4개 독립 프로세스)

| 프로세스 | 역할 | 장애 격리 |
| :--- | :--- | :--- |
| `cmd/api-server` | 내부망 전용 HTTP API, Playbook Gap Check, 노하우 추출, 제안서 승인/거절, Kill Switch 제어 | 모든 쓰기 요청의 단일 진입점 (`127.0.0.1:8080`) |
| `cmd/strategy-worker` | KRX/US 타임존 스케줄링, 1차 수치 스크리닝, AI 정성 판단, `order_proposals` + `outbox_events` 생성 | LLM·뉴스 지연이 손절 감시에 영향 없음 |
| `cmd/realtime-watcher` | 보유 포지션 `stop_loss_price` · `trailing_stop_pct` 감시 및 Kill Switch 우회 긴급 청산, 30초 하트비트 | AI·뉴스 의존성 완전 제거 |
| `cmd/messenger-bot` | Telegram Long Polling 봇(화이트리스트), Outbox 알림 발송, 인라인 승인 버튼, `/kill`, 워치독 경보 | 외부 포트 개방 없음, `api-server` 호출 전용 |

## 디렉터리 구조

```text
trade-kernel/
├── config/
│   ├── cost_profiles.json            # KRX/US 수수료·세금·규제비 설정
│   └── playbooks/
│       └── sample_us_swing.yaml      # 표준 Playbook 샘플
├── db/migrations/
│   ├── 001_init.sql                  # 초기 PostgreSQL 스키마
│   └── 002_positions_avg_fx.sql      # 가중평균 매입환율 컬럼 추가
├── cmd/
│   ├── api-server/
│   ├── strategy-worker/
│   ├── realtime-watcher/
│   └── messenger-bot/
├── internal/
│   ├── ai/                           # Structured Output 평가기 + 노하우 수집기
│   ├── api/                          # net/http REST 핸들러
│   ├── bot/                          # Outbox 폴링 · 명령어 · 워치독
│   ├── broker/                       # Broker 인터페이스, PaperBroker, CostProfile 로더
│   ├── ledger/                       # 단일 트랜잭션 원장 정산 + FX 손익 분해
│   ├── playbook/                     # 엄격 YAML 파서 + Gap Check 검증기
│   ├── risk/                         # 결정론적 리스크 판정 엔진
│   ├── strategy/                     # 1차 필터링 + 타임존 스케줄러 워커
│   ├── telegram/                     # 경량 Telegram Bot API 클라이언트
│   └── watcher/                      # 손절 · 트레일링 스탑 감시 코어
├── Dockerfile
├── docker-compose.yml
└── Makefile
```

## 빠른 시작

```bash
# 1. 환경변수 설정
cp .env.example .env

# 2. 의존성 정리 및 단위 테스트 실행
make tidy
make vet && make test

# 3. Docker Compose 기동 및 헬스체크
make up
make health

# 4. 샘플 Playbook Gap Check 검증
make validate-playbook FILE=config/playbooks/sample_us_swing.yaml
```
