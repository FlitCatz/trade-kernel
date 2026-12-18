# Domain Rules & Invariants

이 문서는 코드 변경이나 신규 어댑터 추가 시 절대 깨져서는 안 되는 `trade-kernel`의 도메인 불변 규칙을 정의합니다.

---

## 1. Playbook 파싱 및 Gap Check (`internal/playbook`)

- **엄격한 YAML 파싱:** `yaml.Decoder.KnownFields(true)`를 적용해 오타나 AI 환각 필드를 파싱 단계에서 즉시 거부합니다. 누락(`null`)과 숫자 `0`을 구분하기 위해 수치 필드는 포인터(`*float64`, `*int`)로 관리합니다.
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

리스크 엔진(`Evaluate`)은 **① 제안서 생성 시점(`strategy-worker`)**과 **② 승인·주문 실행 직전(`api-server`, 최신 시세 기준)** 두 번 호출합니다.

1. **Kill Switch 우선순위:** `global:ALL` > `market:KRX|US` > `strategy:<id>` 중 하나라도 켜져 있으면 주문을 차단합니다.
   - **유일한 예외:** `IsEmergencyExit == true && Side == SELL`(`realtime-watcher`의 손절·트레일링 스탑 청산)은 Kill Switch를 우회합니다.
2. **제안서 TTL:** `now > ExpiresAt`이면 주문을 차단하고 제안서 상태를 `expired`로 정리합니다.
3. **가격 괴리율:** $|P_{\text{current}} - P_{\text{proposed}}| / P_{\text{proposed}} \times 100 > \text{max\_price\_deviation\_pct}$ 이면 차단합니다.
4. **매수(`BUY`) 전용 규칙 (`SELL`은 우회):**
   - **동시 보유 수:** 신규 종목(`!HasCurrentTicker`) 진입 시 `ActivePositionCount >= MaxConcurrentPositions`이면 차단합니다. 기존 보유 종목 추가 매수는 허용합니다.
   - **종목당 최대 비중:** $(\text{기존 보유 평가액} + \text{신규 주문액}) / \text{NAV} \times 100$이 $\min(\text{Playbook.MaxPositionPct}, 25\%)$를 초과하면 차단합니다.
   - **재진입 쿨다운:** 동일 가상 계좌·시장·종목의 마지막 `SELL` 체결 시각(`LastSellFilledAt`)으로부터 `CooldownHours`가 경과하지 않았으면 차단합니다.

---

## 3. 실시간 손절 · 트레일링 스탑 (`internal/watcher`)

- **고점 갱신:** 현재가가 `high_watermark`보다 높으면 즉시 `GREATEST(high_watermark, current)`로 DB를 갱신합니다.
- **우선순위:** 절대 손절가(`current <= stop_loss_price`)를 트레일링 스탑(`current <= high_watermark * (1 - trailing_stop_pct / 100)`)보다 먼저 판정합니다.

---

## 4. 체결 시뮬레이션 및 2026년 비용 프로파일 (`internal/broker`)

- 모든 금액·수량·요율 계산은 `shopspring/decimal` 고정소수점 연산만 사용합니다.
- **체결가 및 호가 보정:** 매수는 `BestAsk`, 매도는 `BestBid`(없으면 `Last`)를 기준가로 사용합니다. 시장가 주문은 불리한 방향으로 슬리피지(bps)를 적용한 뒤, 매수는 올림(`Ceil`), 매도는 내림(`Floor`)으로 호가 단위를 보정합니다.
  - US 호가: `$1` 미만 `$0.0001`, `$1` 이상 `$0.01`
  - KRX 통합 호가: `<2,000`(1원), `<5,000`(5원), `<20,000`(10원), `<50,000`(50원), `<200,000`(100원), `<500,000`(500원), `>=500,000`(1,000원)
- **2026년 비용 기준 (`config/cost_profiles.json`):**
  - **KRX:** 위탁수수료 `0.00015`(원 미만 절사), 매도 거래세 `KOSPI`/`KOSDAQ` `0.0020`, `ETF` `0.0000`(원 미만 절사).
  - **US:** 위탁수수료 `0.0007`(소수 둘째 자리 반올림), 매도 규제비 = SEC `$20.60 / 1M`(센트 올림, 최소 `$0.01`) + FINRA TAF `$0.000195 / 주`(센트 올림, 최소 `$0.01`, 건당 상한 `$9.79`).
- **설정 로더 방어 (`cost_loader.go`):** 미정의 JSON 키 차단(`DisallowUnknownFields`), 수수료/세율 `>= 5%` 및 환전 스프레드 `>= 10%` 오타 차단, `KOSPI`/`KOSDAQ`/`ETF` 필수 세율 검증.

---

## 5. 가상 원장 정산 및 FX 손익 분해 (`internal/ledger`)

- `SettleFill`은 `virtual_accounts`와 `positions`에 `SELECT ... FOR UPDATE` 행 잠금을 걸고 **예수금 증감 → 포지션 갱신(전량 매도 시 행 삭제) → `fills` 기록 → `orders` 상태 갱신 → `outbox_events(order_filled)` 발행**을 단일 트랜잭션으로 커밋합니다.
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

- **확신도 산출:** LLM이 반환한 루브릭 항목별 점수(`0~100`)와 Playbook 가중치(`weight`)를 사용해 Go 코드에서 결정론적으로 가중 평균 `confidence`를 계산합니다.
- **노하우 수집(`IngestPlaybook`):** 원문에 명시되지 않은 수치는 반드시 `null`로 두고 `extraction_report`(`missing_required`, `ambiguities`, `unmappable_rules`)에 기록합니다. 생성된 초안은 항상 `lifecycle_status: draft`로 고정되며 즉시 `playbook.Validate`를 통과시켜 반환합니다.
