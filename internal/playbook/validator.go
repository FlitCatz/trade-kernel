package playbook

import (
	"fmt"
	"slices"
	"strings"
)

type ValidatorOptions struct {
	GlobalMaxPositionPct float64
}

func DefaultOptions() ValidatorOptions {
	return ValidatorOptions{GlobalMaxPositionPct: 25.0}
}

func Validate(pb *Playbook, opts ValidatorOptions) ValidationReport {
	if opts.GlobalMaxPositionPct <= 0 {
		opts.GlobalMaxPositionPct = 25.0
	}

	var rep ValidationReport
	checkHardBlocks(pb, opts, &rep)
	checkSoftWarnings(pb, &rep)
	checkConsistency(pb, &rep)
	return rep
}

func checkHardBlocks(pb *Playbook, opts ValidatorOptions, rep *ValidationReport) {
	addBlock := func(field, msg string) {
		rep.Issues = append(rep.Issues, Issue{
			Severity: SeverityHardBlock, Field: field, Message: msg, Blocking: true,
		})
	}

	if strings.TrimSpace(pb.Meta.StrategyID) == "" {
		addBlock("meta.strategy_id", "전략 식별자(strategy_id)가 비어 있습니다.")
	}
	if pb.Meta.Horizon != HorizonShort && pb.Meta.Horizon != HorizonMidLong {
		addBlock("meta.horizon", "시간축(horizon)은 'short' 또는 'mid_long'이어야 합니다.")
	}

	if len(pb.Meta.Markets) == 0 {
		addBlock("meta.markets", "대상 시장(KRX 또는 US)을 최소 1개 이상 지정해야 합니다.")
	} else {
		for _, m := range pb.Meta.Markets {
			if m != "KRX" && m != "US" {
				addBlock("meta.markets", fmt.Sprintf("지원하지 않는 시장 코드입니다: %s", m))
				continue
			}
			if pb.Universe.MinAvgDailyValue20[m] <= 0 {
				addBlock("universe.min_avg_daily_value_20d."+m,
					fmt.Sprintf("%s 시장의 최소 20일 평균 거래대금 하한선이 누락되었습니다.", m))
			}
		}
	}

	hasValidStopLoss := pb.RiskAndSizing.StopLossPct != nil && *pb.RiskAndSizing.StopLossPct < 0
	hasHardExit := len(pb.HardFilters.Exit.Conditions) > 0
	if !hasValidStopLoss && !hasHardExit {
		addBlock("risk_and_sizing.stop_loss_pct",
			"음수(-) 손절선 또는 정량 청산 조건(hard_filters.exit) 중 최소 하나는 필수입니다.")
	} else if pb.RiskAndSizing.StopLossPct != nil && *pb.RiskAndSizing.StopLossPct >= 0 {
		addBlock("risk_and_sizing.stop_loss_pct", "손절선은 반드시 음수(예: -6.0)여야 합니다.")
	}

	if pb.RiskAndSizing.MaxPositionPct == nil || *pb.RiskAndSizing.MaxPositionPct <= 0 {
		addBlock("risk_and_sizing.max_position_pct", "종목당 최대 투자 비중(%)이 누락되었습니다.")
	} else if *pb.RiskAndSizing.MaxPositionPct > opts.GlobalMaxPositionPct {
		addBlock("risk_and_sizing.max_position_pct",
			fmt.Sprintf("종목당 최대 비중(%.1f%%)이 시스템 상한(%.1f%%)을 초과했습니다.",
				*pb.RiskAndSizing.MaxPositionPct, opts.GlobalMaxPositionPct))
	}

	if len(pb.SoftRubric.Criteria) > 0 {
		sum := 0
		for _, c := range pb.SoftRubric.Criteria {
			sum += c.Weight
		}
		if sum != 100 {
			addBlock("soft_rubric.criteria", fmt.Sprintf("루브릭 가중치 합계는 100이어야 합니다 (현재: %d).", sum))
		}
	}
}

func checkSoftWarnings(pb *Playbook, rep *ValidationReport) {
	addWarn := func(field, msg, suggestion string) {
		rep.Issues = append(rep.Issues, Issue{
			Severity: SeveritySoftWarning, Field: field, Message: msg, Suggestion: suggestion, Blocking: false,
		})
	}

	isShort := pb.Meta.Horizon == HorizonShort

	if isShort && pb.RiskAndSizing.MaxHoldingDays == nil {
		addWarn("risk_and_sizing.max_holding_days",
			"단기 전략에 최대 보유 기간(시간 손절)이 지정되지 않았습니다.", "15 영업일 권장")
	}
	if pb.RiskAndSizing.CooldownHours == nil {
		rec := "168시간 (7일)"
		if isShort {
			rec = "48시간"
		}
		addWarn("risk_and_sizing.cooldown_hours", "재진입 금지 쿨다운이 비어 있습니다.", rec+" 권장")
	}
	if pb.Execution.ProposalTTLMinutes == nil {
		rec := "60분"
		if isShort {
			rec = "10분"
		}
		addWarn("execution.proposal_ttl_minutes", "승인 버튼 유효시간(TTL)이 비어 있습니다.", rec+" 권장")
	}
	if pb.RiskAndSizing.MaxPriceDeviationPct == nil {
		rec := "3.0%"
		if isShort {
			rec = "1.5%"
		}
		addWarn("risk_and_sizing.max_price_deviation_pct", "승인 시점 가격 괴리 허용치가 비어 있습니다.", rec+" 권장")
	}
	if pb.Execution.PaperSimulation.SlippageBps == nil {
		rec := "20 bps (0.20%)"
		if isShort {
			rec = "30 bps (0.30%)"
		}
		addWarn("execution.paper_simulation.slippage_bps", "모의투자 슬리피지 설정이 비어 있습니다.", rec+" 권장")
	}
}

func checkConsistency(pb *Playbook, rep *ValidationReport) {
	addCons := func(field, msg string, blocking bool) {
		rep.Issues = append(rep.Issues, Issue{
			Severity: SeverityConsistency, Field: field, Message: msg, Blocking: blocking,
		})
	}

	if pb.Meta.LifecycleStatus == StatusPaper && pb.Execution.ApprovalMode == "auto_live" {
		addCons("execution.approval_mode",
			"모의투자(paper) 전략에 'auto_live' 실행 모드를 지정할 수 없습니다.", true)
	}

	if pb.Meta.Horizon == HorizonMidLong &&
		pb.RiskAndSizing.StopLossPct != nil && *pb.RiskAndSizing.StopLossPct > -3.0 {
		addCons("risk_and_sizing.stop_loss_pct",
			fmt.Sprintf("중장기 전략에 %.1f%% 손절선은 일반 변동성에도 잦은 손절을 유발할 수 있습니다.",
				*pb.RiskAndSizing.StopLossPct), false)
	}

	if len(pb.Universe.MinMarketCap) > 0 {
		for _, m := range pb.Meta.Markets {
			if pb.Universe.MinMarketCap[m] <= 0 {
				addCons("universe.min_market_cap."+m,
					fmt.Sprintf("다른 시장에는 min_market_cap이 있으나 %s 시장 설정이 누락되었습니다.", m), true)
			}
		}
	}

	if rubricMentionsFiling(pb.SoftRubric) {
		if slices.Contains(pb.Meta.Markets, "KRX") && !hasAnyPrefix(pb.SoftRubric.RequiredData, "dart") {
			addCons("soft_rubric.required_data",
				"루브릭에 공시/유상증자 확인 지시가 있으나 KRX 공시 소스(dart)가 누락되었습니다.", true)
		}
		if slices.Contains(pb.Meta.Markets, "US") && !hasAnyPrefix(pb.SoftRubric.RequiredData, "sec_edgar") {
			addCons("soft_rubric.required_data",
				"루브릭에 공시/필링 확인 지시가 있으나 US 공시 소스(sec_edgar)가 누락되었습니다.", true)
		}
	}
}

func ApplyRecommendedDefaults(pb *Playbook) {
	isShort := pb.Meta.Horizon == HorizonShort

	if isShort && pb.RiskAndSizing.MaxHoldingDays == nil {
		pb.RiskAndSizing.MaxHoldingDays = ptr(15)
	}
	if pb.RiskAndSizing.CooldownHours == nil {
		pb.RiskAndSizing.CooldownHours = ptr(ternary(isShort, 48, 168))
	}
	if pb.Execution.ProposalTTLMinutes == nil {
		pb.Execution.ProposalTTLMinutes = ptr(ternary(isShort, 10, 60))
	}
	if pb.RiskAndSizing.MaxPriceDeviationPct == nil {
		pb.RiskAndSizing.MaxPriceDeviationPct = ptr(ternary(isShort, 1.5, 3.0))
	}
	if pb.Execution.PaperSimulation.SlippageBps == nil {
		pb.Execution.PaperSimulation.SlippageBps = ptr(ternary(isShort, 30, 20))
	}
}

func rubricMentionsFiling(r SoftRubric) bool {
	keywords := []string{"공시", "유상증자", "전환사채", "dart", "8-k", "10-k", "10-q", "sec", "filing"}
	var sb strings.Builder
	sb.WriteString(strings.ToLower(r.PromptNotes))
	for _, c := range r.Criteria {
		sb.WriteString(" ")
		sb.WriteString(strings.ToLower(c.Instruction))
	}
	text := sb.String()
	for _, kw := range keywords {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}

func hasAnyPrefix(items []string, prefix string) bool {
	for _, it := range items {
		if strings.HasPrefix(strings.ToLower(it), prefix) {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

func ternary[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}
