# 손절과 고점 추적

[감시 진입점](../cmd/realtime-watcher/main.go)의 `noopFeed`는 시세를 보내지 않습니다. [감시 흐름](../docs/architecture.md)과 [[orders#체결 정산]]을 함께 확인하세요.

## 손절 조건

[손절 규칙](../docs/domain-rules.md)은 [판정 함수](../internal/watcher/trigger.go) [[internal/watcher/trigger.go#EvaluateExit]]에서 확인합니다. [호출부](../internal/watcher/watcher.go)의 `handleQuote`가 고점 갱신과 긴급 매도를 처리합니다.
