# 제안부터 모의 정산까지

[전략 진입점](../cmd/strategy-worker/main.go)의 `stubScreener`는 빈 후보를 반환합니다. [전략 워커](../internal/strategy/worker.go)의 `createProposalWithOutbox`는 제안과 알림만 함께 저장합니다.

## 승인과 주문

[API](../internal/api/server.go)의 `handleApproveProposal`은 [고정 호가](../cmd/api-server/main.go)로 [리스크](../internal/risk/rules.go)를 다시 검사합니다. [모의 체결](../internal/broker/paper.go) 이후의 감시 기준은 [[exits#손절 조건]]을 보세요.

## 체결 정산

[원장](../internal/ledger/ledger.go)의 [[internal/ledger/ledger.go#Service#SettleFill]]은 승인과 별도인 정산 트랜잭션입니다. [도메인 규칙](../docs/domain-rules.md)과 [손익 계산](../internal/ledger/pnl.go)을 대조하세요.
