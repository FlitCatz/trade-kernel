# Domain Rules & Invariants

아래 규칙은 현재 구현한 판정과 계산을 설명합니다. 실제 입력이 연결된 범위는 [진입점과 API](architecture.md)를 확인하세요.

---

## 1. Playbook 파싱 및 Gap Check (`internal/playbook`)

[파서](../internal/playbook/parser.go)와 [검증기](../internal/playbook/validator.go)는 별도입니다. 검증 API는 권장값을 자동 적용하지 않습니다. 예를 들어 제안 TTL을 지정하지 않으면 [전략 워커](../internal/strategy/worker.go)는 15분을 사용합니다.

- **엄격한 YAML 파싱:** `yaml.Decoder.KnownFields(true)`를 적용해 오타나 AI 환각 필드를 파싱 단계에서 즉시 거부합니다. 누락(`null`)과 숫자 `0`을 구분하기 위해 손절률·최대 비중 등 선택 수치는 포인터(`*float64`, `*int`)로 관리합니다.
- **Hard Block (활성화 차단):**
  - `meta.strategy_id` 공백 또는 미지원 `horizon`(`short|mid_long`) / `markets`(`KRX|US`)
  - 대상 시장별 `universe.min_avg_daily_value_20d` 누락 또는 `<= 0`
  - 음수(`-`) `risk_and_sizing.stop_loss_pct`와 정량 청산 조건(`hard_filters.exit`)이 모두 부재하거나, `stop_loss_pct >= 0`인 경우
  - `risk_and_sizing.max_position_pct` 누락, `<= 0`, 또는 시스템 전역 상한(`25.0%`) 초과
  - `soft_rubric.criteria`가 존재할 때 가중치(`weight`) 합계가 `100`이 아닌 경우
- **Soft Warning (차단 안 함, `ApplyRecommendedDefaults`로 자동 보정 가능):**

| 필드                                      | 단기(`short`) 권장값 | 중장기(`mid_long`) 권장값 |
| :---------------------------------------- | :------------------- | :------------------------ |
| `risk_and_sizing.max_holding_days`        | `15` 영업일          | 제한 없음                 |
| `risk_and_sizing.cooldown_hours`          | `48` 시간            | `168` 시간 (7일)          |
| `execution.proposal_ttl_minutes`          | `10` 분              | `60` 분                   |
| `risk_and_sizing.max_price_deviation_pct` | `1.5%`               | `3.0%`                    |
| `execution.paper_simulation.slippage_bps` | `30` bps             | `20` bps                  |

- **Consistency Check:**
  - `lifecycle_status == paper`에 `approval_mode == auto_live` 지정 → **차단**
  - 복수 시장 전략에서 일부 시장에만 `min_market_cap` 지정 → **차단**
  - 루브릭·프롬프트에 공시 키워드(`공시`, `유상증자`, `dart`, `8-k`, `10-k`, `sec` 등)가 있으나 `required_data`에 `dart`(KRX) 또는 `sec_edgar`(US) 누락 → **차단**
  - `mid_long` 전략에 `stop_loss_pct > -3.0%` 설정 → **비차단 경고**

---

## 2. 리스크 엔진 불변 조건 (`internal/risk`)

[Checker](../internal/risk/checker.go)는 계좌 상태를 읽어 [Evaluate](../internal/risk/rules.go)에 전달합니다. 제안 생성 전에는 후보 가격으로, [승인 시](../internal/api/server.go)에는 `LatestQuote` 결과로 재검사합니다. [현재 공급자](../cmd/api-server/main.go)는 호가와 최근가를 100, 환율을 1400으로 고정합니다. 두 경로 모두 다른 보유 종목의 시가를 전달하지 않아 해당 종목은 평균단가로 평가합니다.

1. **Kill Switch 우선순위:** `global:ALL` > `market:KRX|US` > `strategy:<id>` 중 하나라도 켜져 있으면 주문을 차단합니다.
   - **유일한 예외:** `IsEmergencyExit == true && Side == SELL`이면 판정 함수가 Kill Switch를 무시합니다. 감시 워커 자체는 이 함수를 거치지 않고 긴급 매도를 제출합니다.
2. **제안서 TTL:** `now > ExpiresAt`이면 주문을 차단하고 승인 핸들러가 대기 중인 제안을 `expired`로 바꾸려고 시도합니다.
3. **가격 괴리율:** $|P_{\text{current}} - P_{\text{proposed}}| / P_{\text{proposed}} \times 100 > \text{max\_price\_deviation\_pct}$ 이면 차단합니다.
4. **매수(`BUY`) 전용 규칙 (`SELL`은 우회):**
   - **동시 보유 수:** 신규 종목(`!HasCurrentTicker`) 진입 시 `ActivePositionCount >= MaxConcurrentPositions`이면 차단합니다. 기존 종목 추가 매수에는 이 개수 제한만 적용하지 않습니다.
   - **종목당 최대 비중:** $(\text{기존 보유 평가액} + \text{신규 주문액}) / \text{NAV} \times 100$이 $\min(\text{Playbook.MaxPositionPct}, 25\%)$를 초과하면 차단합니다.
   - **재진입 쿨다운:** 동일 가상 계좌·시장·종목의 마지막 `SELL` 체결 시각(`LastSellFilledAt`)으로부터 `CooldownHours`가 경과하지 않았으면 차단합니다.

---

## 3. 실시간 손절 · 트레일링 스탑 (`internal/watcher`)

[감시 진입점](../cmd/realtime-watcher/main.go)의 `noopFeed`는 시세를 보내지 않습니다. 시세가 들어오면 [handleQuote](../internal/watcher/watcher.go)는 `BestBid`(양수가 아니면 `Last`)를 사용합니다. [EvaluateExit](../internal/watcher/trigger.go)은 가격이나 보유 수량이 양수가 아니면 청산하지 않습니다. 조건을 충족하면 포지션별 `inFlight` 잠금으로 동시 제출을 막고 승인 없이 시장가 매도와 정산을 시도합니다.

- **고점 갱신:** 현재가가 `high_watermark`보다 높으면 `GREATEST(COALESCE(high_watermark, 0), current)`로 DB 갱신을 시도합니다.
- **우선순위:** 절대 손절가(`current <= stop_loss_price`)를 트레일링 스탑(`current <= high_watermark * (1 - trailing_stop_pct / 100)`)보다 먼저 판정합니다.

---

## 4. 체결 시뮬레이션 및 2026년 비용 프로파일 (`internal/broker`)

[PaperBroker](../internal/broker/paper.go)는 `shopspring/decimal`로 체결가와 비용을 계산합니다. 아래 수치는 현행 법규가 아니라 [모의 계산 설정](../config/cost_profiles.json)입니다. 승인 코드의 `inferAssetType`은 모든 국내 종목을 KOSPI로 간주하므로 ETF 세율을 자동 선택하지 않습니다.

- **체결가 및 호가 보정:** 매수는 `BestAsk`, 매도는 `BestBid`(없으면 `Last`)를 기준가로 사용합니다. 시장가 주문은 불리한 방향으로 슬리피지(bps)를 적용한 뒤, 매수는 올림(`Ceil`), 매도는 내림(`Floor`)으로 호가 단위를 보정합니다.
  - US 호가: `$1` 미만 `$0.0001`, `$1` 이상 `$0.01`
  - KRX 통합 호가: `<2,000`(1원), `<5,000`(5원), `<20,000`(10원), `<50,000`(50원), `<200,000`(100원), `<500,000`(500원), `>=500,000`(1,000원)
- **2026년 비용 기준 (`config/cost_profiles.json`):**
  - **KRX:** 위탁수수료 `0.00015`(원 미만 절사), 매도 거래세 `KOSPI`/`KOSDAQ` `0.0020`, `ETF` `0.0000`(원 미만 절사).
  - **US:** 위탁수수료 `0.0007`(소수 둘째 자리 반올림), 매도 규제비 = SEC `$20.60 / 1M`(센트 올림, 최소 `$0.01`) + FINRA TAF `$0.000195 / 주`(센트 올림, 최소 `$0.01`, 건당 상한 `$9.79`).
- **설정 로더 방어 (`cost_loader.go`):** 미정의 JSON 키 차단(`DisallowUnknownFields`), 수수료/세율 `>= 5%` 및 환전 스프레드 `>= 10%` 오타 차단, `KOSPI`/`KOSDAQ`/`ETF` 필수 세율 검증.

---

## 5. 가상 원장 정산 및 FX 손익 분해 (`internal/ledger`)

[전략 워커](../internal/strategy/worker.go)는 제안과 `proposal_created` 이벤트를 한 트랜잭션에 저장합니다. [승인 핸들러](../internal/api/server.go)는 `pending` 조건으로 `approved` 전이를 먼저 확정하고 주문을 별도로 생성한 뒤 브로커에 제출합니다. `orders.proposal_id`의 유일성은 같은 제안의 중복 주문을 막지만, 이후 단계가 실패해도 승인이 자동으로 취소되지는 않습니다.

[SettleFill](../internal/ledger/ledger.go)은 가상 계좌와 기존 포지션을 `SELECT ... FOR UPDATE`로 잠급니다. 포지션 갱신(전량 매도 시 삭제), 예수금 증감, `fills` 기록, 주문 상태 갱신과 `order_filled` 이벤트 저장만 이 정산 트랜잭션에 묶입니다. [손익 계산](../internal/ledger/pnl.go)은 다음과 같습니다.

- **추가 매수 이동평균:**
  - 평균단가: $(\text{기존수량} \times \text{기존단가} + \text{신규수량} \times \text{체결가}) / \text{총수량}$
  - 가중평균 매입환율(`avg_fx_rate`): 취득 원금($\text{수량} \times \text{단가}$) 가중평균
- **매도 시 실현 손익 분해 (KRX는 환율 1 고정이므로 FX 손익 = 0):**
  - 순수 매매 손익(KRW): $(\text{매도가} - \text{평균단가}) \times \text{수량} \times \text{매도환율}$
  - 환차손익(KRW): $\text{평균단가} \times \text{수량} \times (\text{매도환율} - \text{평균매입환율})$
  - 총 비용(KRW): $(\text{수수료} + \text{거래세} + \text{규제비}) \times \text{매도환율}$
  - 최종 실현 순손익(KRW): $\text{순수 매매 손익} + \text{환차손익} - \text{총 비용}$

---

## 6. AI 평가 및 노하우 수집 (`internal/ai`)

AI 평가와 초안 생성은 OpenAI 호환 Chat Completions에 `strict: true` 형식과 `store: false`를 요청합니다. 평가는 모델별 입력·출력 토큰 수와 설정 단가로 USD 비용을 계산합니다.

- **확신도 산출:** [평가기](../internal/ai/client.go)는 루브릭과 일치하는 점수(`0~100`)의 가중 평균을 계산합니다. 항목·점수가 없거나 일치한 가중치 합이 0이면 모델의 `confidence`를 0~100 범위로 제한해 사용합니다.
- **[노하우 수집](../internal/ai/ingest.go):** 원문에 명시되지 않은 수치는 `null`로 두고 `extraction_report`(`missing_required`, `ambiguities`, `unmappable_rules`)에 기록하도록 모델에 요청합니다. [초안 변환](../internal/ai/ingest_schema.go)에서 `lifecycle_status: draft`로 고정하고 `playbook.Validate` 결과를 함께 반환합니다. 초안 반환은 검증 통과나 활성화를 의미하지 않습니다.
