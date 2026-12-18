package playbook

import (
	"testing"
)

const validShortYAML = `
schema_version: "1.0"
meta:
  strategy_id: "us_swing_01"
  version: 1
  name: "미국 단기 스윙"
  horizon: "short"
  markets: ["US"]
  lifecycle_status: "paper"
schedule:
  trigger_type: "cron"
  timezone: "America/New_York"
  sessions: ["regular"]
  cron_expr: "*/30 9-15 * * 1-5"
universe:
  min_avg_daily_value_20d:
    US: 20000000
hard_filters:
  entry:
    logic: "AND"
    conditions:
      - indicator: "volume_ratio_20d"
        operator: "gte"
        value: 1.5
soft_rubric:
  model_tier: "fast"
  required_data: ["sec_edgar_8k", "recent_news_7d"]
  min_confidence_to_act: 75
  criteria:
    - key: "catalyst"
      weight: 60
      instruction: "실적 가이던스 상향 확인"
    - key: "risk"
      weight: 40
      instruction: "8-K 공시 악재 부재 확인"
risk_and_sizing:
  max_position_pct: 10.0
  max_concurrent_positions: 5
  stop_loss_pct: -6.0
  max_holding_days: 15
  cooldown_hours: 48
  max_price_deviation_pct: 1.5
execution:
  order_type: "limit"
  approval_mode: "auto_paper"
  proposal_ttl_minutes: 10
  paper_simulation:
    slippage_bps: 30
    apply_broker_fee_and_tax: true
`

func TestParseYAML_StrictKnownFields(t *testing.T) {
	t.Run("정상_YAML_파싱", func(t *testing.T) {
		pb, err := ParseYAML([]byte(validShortYAML))
		if err != nil {
			t.Fatalf("unexpected parse error: %v", err)
		}
		if pb.Meta.StrategyID != "us_swing_01" {
			t.Errorf("got strategy_id %q, want %q", pb.Meta.StrategyID, "us_swing_01")
		}
	})

	t.Run("미정의_필드_오타_즉시_거부", func(t *testing.T) {
		badYAML := validShortYAML + "\nunknown_hallucinated_key: true\n"
		if _, err := ParseYAML([]byte(badYAML)); err == nil {
			t.Fatalf("expected error for unknown YAML field, got nil")
		}
	})
}

func TestValidate_GapCheckRules(t *testing.T) {
	opts := DefaultOptions()

	mustParse := func(t *testing.T) *Playbook {
		t.Helper()
		pb, err := ParseYAML([]byte(validShortYAML))
		if err != nil {
			t.Fatalf("parse base yaml: %v", err)
		}
		return pb
	}

	t.Run("완전한_Playbook_이슈없음", func(t *testing.T) {
		pb := mustParse(t)
		rep := Validate(pb, opts)
		if !rep.CanActivate() || len(rep.Issues) != 0 {
			t.Fatalf("expected clean validation, got: %+v", rep.Issues)
		}
	})

	t.Run("HardBlock_손절선_누락_및_양수값_차단", func(t *testing.T) {
		pb := mustParse(t)
		pb.RiskAndSizing.StopLossPct = nil
		pb.HardFilters.Exit.Conditions = nil

		rep := Validate(pb, opts)
		assertIssue(t, rep, SeverityHardBlock, "risk_and_sizing.stop_loss_pct", true)

		posVal := 3.0
		pb.RiskAndSizing.StopLossPct = &posVal
		repPos := Validate(pb, opts)
		assertIssue(t, repPos, SeverityHardBlock, "risk_and_sizing.stop_loss_pct", true)
	})

	t.Run("HardBlock_전역_최대비중_25%_초과_차단", func(t *testing.T) {
		pb := mustParse(t)
		over := 30.0
		pb.RiskAndSizing.MaxPositionPct = &over

		rep := Validate(pb, opts)
		assertIssue(t, rep, SeverityHardBlock, "risk_and_sizing.max_position_pct", true)
	})

	t.Run("HardBlock_루브릭_가중치_합계_100_미충족_차단", func(t *testing.T) {
		pb := mustParse(t)
		pb.SoftRubric.Criteria[1].Weight = 30

		rep := Validate(pb, opts)
		assertIssue(t, rep, SeverityHardBlock, "soft_rubric.criteria", true)
	})

	t.Run("SoftWarning_발생_후_ApplyRecommendedDefaults로_자동보정", func(t *testing.T) {
		pb := mustParse(t)
		pb.RiskAndSizing.MaxHoldingDays = nil
		pb.RiskAndSizing.CooldownHours = nil
		pb.RiskAndSizing.MaxPriceDeviationPct = nil
		pb.Execution.ProposalTTLMinutes = nil
		pb.Execution.PaperSimulation.SlippageBps = nil

		rep := Validate(pb, opts)
		if !rep.CanActivate() {
			t.Fatalf("soft warnings should not block activation, got: %+v", rep.Issues)
		}
		if len(rep.Issues) != 5 {
			t.Fatalf("expected 5 soft warnings, got %d: %+v", len(rep.Issues), rep.Issues)
		}

		ApplyRecommendedDefaults(pb)

		repAfter := Validate(pb, opts)
		if len(repAfter.Issues) != 0 {
			t.Fatalf("expected 0 issues after applying defaults, got: %+v", repAfter.Issues)
		}
		if *pb.RiskAndSizing.CooldownHours != 48 || *pb.Execution.PaperSimulation.SlippageBps != 30 {
			t.Errorf("unexpected short-horizon defaults: cooldown=%d, slip=%d",
				*pb.RiskAndSizing.CooldownHours, *pb.Execution.PaperSimulation.SlippageBps)
		}
	})

	t.Run("Consistency_모의투자에_auto_live_지정_차단", func(t *testing.T) {
		pb := mustParse(t)
		pb.Meta.LifecycleStatus = StatusPaper
		pb.Execution.ApprovalMode = "auto_live"

		rep := Validate(pb, opts)
		assertIssue(t, rep, SeverityConsistency, "execution.approval_mode", true)
	})

	t.Run("Consistency_루브릭_공시언급_및_공시소스_누락_차단", func(t *testing.T) {
		pb := mustParse(t)
		pb.SoftRubric.RequiredData = []string{"recent_news_7d"}

		rep := Validate(pb, opts)
		assertIssue(t, rep, SeverityConsistency, "soft_rubric.required_data", true)
	})

	t.Run("Consistency_중장기_좁은_손절선_비차단_경고", func(t *testing.T) {
		pb := mustParse(t)
		pb.Meta.Horizon = HorizonMidLong
		tightSL := -2.0
		pb.RiskAndSizing.StopLossPct = &tightSL

		rep := Validate(pb, opts)
		if !rep.CanActivate() {
			t.Fatalf("tight mid_long stop loss should be non-blocking warning, got: %+v", rep.Issues)
		}
		assertIssue(t, rep, SeverityConsistency, "risk_and_sizing.stop_loss_pct", false)
	})
}

func assertIssue(t *testing.T, rep ValidationReport, sev Severity, field string, wantBlocking bool) {
	t.Helper()
	if wantBlocking && rep.CanActivate() {
		t.Fatalf("expected CanActivate()=false for %s:%s", sev, field)
	}
	for _, iss := range rep.Issues {
		if iss.Severity == sev && iss.Field == field && iss.Blocking == wantBlocking {
			return
		}
	}
	t.Fatalf("expected issue (sev=%s, field=%s, blocking=%v), got: %+v", sev, field, wantBlocking, rep.Issues)
}
