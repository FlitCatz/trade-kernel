package risk

import (
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

type RuleCode string

const (
	CodeKillSwitch       RuleCode = "KILL_SWITCH_ACTIVE"
	CodeProposalExpired  RuleCode = "PROPOSAL_EXPIRED"
	CodePriceDeviation   RuleCode = "PRICE_DEVIATION_EXCEEDED"
	CodeMaxPositionPct   RuleCode = "MAX_POSITION_PCT_EXCEEDED"
	CodeMaxConcurrentPos RuleCode = "MAX_CONCURRENT_POSITIONS_EXCEEDED"
	CodeCooldownActive   RuleCode = "REENTRY_COOLDOWN_ACTIVE"
	CodeInvalidInput     RuleCode = "INVALID_INPUT"
)

type Violation struct {
	Code    RuleCode `json:"code"`
	Message string   `json:"message"`
}

type CheckResult struct {
	Allowed    bool        `json:"allowed"`
	Violations []Violation `json:"violations,omitempty"`
}

func (r *CheckResult) add(code RuleCode, msg string) {
	r.Allowed = false
	r.Violations = append(r.Violations, Violation{Code: code, Message: msg})
}

type CheckRequest struct {
	StrategyID       string
	VirtualAccountID string
	Market           broker.Market
	Ticker           string
	Side             broker.Side
	Qty              decimal.Decimal
	ProposedPrice    decimal.Decimal
	CurrentPrice     decimal.Decimal
	ExpiresAt        *time.Time
	IsEmergencyExit  bool
}

type AccountState struct {
	KillSwitchActive    bool
	KillSwitchScope     string
	KillSwitchReason    string
	CashBalance         decimal.Decimal
	TotalPositionValue  decimal.Decimal
	CurrentTickerValue  decimal.Decimal
	HasCurrentTicker    bool
	ActivePositionCount int
	LastSellFilledAt    *time.Time
}

type EngineOptions struct {
	GlobalMaxPositionPct decimal.Decimal
}

func DefaultEngineOptions() EngineOptions {
	return EngineOptions{
		GlobalMaxPositionPct: decimal.NewFromInt(25),
	}
}

func Evaluate(
	req CheckRequest,
	state AccountState,
	rules playbook.RiskAndSizing,
	opts EngineOptions,
	now time.Time,
) CheckResult {
	res := CheckResult{Allowed: true}

	if !req.Qty.IsPositive() || !req.CurrentPrice.IsPositive() {
		res.add(CodeInvalidInput, "주문 수량과 현재가는 0보다 커야 합니다.")
		return res
	}

	if state.KillSwitchActive && !(req.IsEmergencyExit && req.Side == broker.SideSell) {
		res.add(CodeKillSwitch, fmt.Sprintf(
			"Kill Switch가 활성화되어 주문이 차단되었습니다 (%s: %s).",
			state.KillSwitchScope, state.KillSwitchReason,
		))
	}

	if req.ExpiresAt != nil && now.After(*req.ExpiresAt) {
		res.add(CodeProposalExpired, fmt.Sprintf(
			"승인 유효시간이 만료되었습니다 (만료: %s).",
			req.ExpiresAt.UTC().Format(time.RFC3339),
		))
	}

	if req.ProposedPrice.IsPositive() && rules.MaxPriceDeviationPct != nil {
		maxDev := decimal.NewFromFloat(*rules.MaxPriceDeviationPct)
		devPct := req.CurrentPrice.Sub(req.ProposedPrice).Abs().
			Div(req.ProposedPrice).
			Mul(decimal.NewFromInt(100))

		if devPct.GreaterThan(maxDev) {
			res.add(CodePriceDeviation, fmt.Sprintf(
				"현재가(%s)와 제안가(%s)의 괴리율(%s%%)이 허용치(%s%%)를 초과했습니다.",
				req.CurrentPrice.StringFixed(4),
				req.ProposedPrice.StringFixed(4),
				devPct.StringFixed(2),
				maxDev.StringFixed(2),
			))
		}
	}

	if req.Side == broker.SideSell {
		return res
	}

	if rules.MaxConcurrentPositions != nil && !state.HasCurrentTicker {
		if state.ActivePositionCount >= *rules.MaxConcurrentPositions {
			res.add(CodeMaxConcurrentPos, fmt.Sprintf(
				"동시 보유 한도(%d종목)에 도달해 신규 진입할 수 없습니다 (현재 %d종목).",
				*rules.MaxConcurrentPositions, state.ActivePositionCount,
			))
		}
	}

	nav := state.CashBalance.Add(state.TotalPositionValue)
	if !nav.IsPositive() {
		res.add(CodeMaxPositionPct, "가상 계좌 순자산(NAV)이 0 이하입니다.")
	} else {
		orderValue := req.Qty.Mul(req.CurrentPrice)
		projectedPct := state.CurrentTickerValue.Add(orderValue).
			Div(nav).
			Mul(decimal.NewFromInt(100))

		limitPct := opts.GlobalMaxPositionPct
		if rules.MaxPositionPct != nil {
			pbLimit := decimal.NewFromFloat(*rules.MaxPositionPct)
			if pbLimit.LessThan(limitPct) {
				limitPct = pbLimit
			}
		}

		if projectedPct.GreaterThan(limitPct) {
			res.add(CodeMaxPositionPct, fmt.Sprintf(
				"체결 시 종목 비중(%s%%)이 최대 한도(%s%%)를 초과합니다.",
				projectedPct.StringFixed(2), limitPct.StringFixed(2),
			))
		}
	}

	if rules.CooldownHours != nil && *rules.CooldownHours > 0 && state.LastSellFilledAt != nil {
		cooldown := time.Duration(*rules.CooldownHours) * time.Hour
		unlockAt := state.LastSellFilledAt.Add(cooldown)
		if now.Before(unlockAt) {
			remain := unlockAt.Sub(now).Round(time.Minute)
			res.add(CodeCooldownActive, fmt.Sprintf(
				"최근 청산 후 재진입 쿨다운(%d시간) 중입니다 (남은 시간: %s).",
				*rules.CooldownHours, remain,
			))
		}
	}

	return res
}
