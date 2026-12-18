package risk

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

func TestEvaluate_Boundaries(t *testing.T) {
	now := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	opts := DefaultEngineOptions()

	baseRules := func() playbook.RiskAndSizing {
		return playbook.RiskAndSizing{
			MaxPositionPct:         f64Ptr(10.0),
			MaxConcurrentPositions: intPtr(5),
			CooldownHours:          intPtr(48),
			MaxPriceDeviationPct:   f64Ptr(1.5),
		}
	}

	baseState := func() AccountState {
		return AccountState{
			CashBalance:         decimal.NewFromInt(10000),
			TotalPositionValue:  decimal.Zero,
			ActivePositionCount: 0,
		}
	}

	baseReq := func() CheckRequest {
		return CheckRequest{
			StrategyID:       "strat-1",
			VirtualAccountID: "va-1",
			Market:           broker.MarketUS,
			Ticker:           "NVDA",
			Side:             broker.SideBuy,
			Qty:              decimal.NewFromInt(10),
			ProposedPrice:    decimal.NewFromInt(100),
			CurrentPrice:     decimal.NewFromInt(100),
		}
	}

	t.Run("정상_매수_통과", func(t *testing.T) {
		res := Evaluate(baseReq(), baseState(), baseRules(), opts, now)
		if !res.Allowed {
			t.Fatalf("expected allowed, got violations: %+v", res.Violations)
		}
	})

	t.Run("KillSwitch_일반매수_차단_및_긴급손절_우회허용", func(t *testing.T) {
		st := baseState()
		st.KillSwitchActive = true
		st.KillSwitchScope = "global:ALL"
		st.KillSwitchReason = "manual kill"

		resBuy := Evaluate(baseReq(), st, baseRules(), opts, now)
		assertHasViolation(t, resBuy, CodeKillSwitch)

		sellReq := baseReq()
		sellReq.Side = broker.SideSell
		resSell := Evaluate(sellReq, st, baseRules(), opts, now)
		assertHasViolation(t, resSell, CodeKillSwitch)

		sellReq.IsEmergencyExit = true
		resEmergency := Evaluate(sellReq, st, baseRules(), opts, now)
		if !resEmergency.Allowed {
			t.Fatalf("emergency exit must bypass kill switch, got: %+v", resEmergency.Violations)
		}
	})

	t.Run("제안서_TTL_만료_차단", func(t *testing.T) {
		req := baseReq()
		expired := now.Add(-1 * time.Second)
		req.ExpiresAt = &expired

		res := Evaluate(req, baseState(), baseRules(), opts, now)
		assertHasViolation(t, res, CodeProposalExpired)
	})

	t.Run("가격괴리율_경계값_1.5%허용_1.51%차단", func(t *testing.T) {
		reqOK := baseReq()
		reqOK.CurrentPrice = decimal.RequireFromString("101.50")
		reqOK.Qty = decimal.NewFromInt(9)
		if res := Evaluate(reqOK, baseState(), baseRules(), opts, now); !res.Allowed {
			t.Fatalf("expected 1.50%% deviation allowed, got: %+v", res.Violations)
		}

		reqFail := baseReq()
		reqFail.CurrentPrice = decimal.RequireFromString("101.51")
		reqFail.Qty = decimal.NewFromInt(9)
		assertHasViolation(t, Evaluate(reqFail, baseState(), baseRules(), opts, now), CodePriceDeviation)
	})

	t.Run("동시보유한도_신규진입차단_기존종목추매허용", func(t *testing.T) {
		st := baseState()
		st.ActivePositionCount = 5

		assertHasViolation(t, Evaluate(baseReq(), st, baseRules(), opts, now), CodeMaxConcurrentPos)

		st.HasCurrentTicker = true
		req := baseReq()
		req.Qty = decimal.NewFromInt(5)
		if res := Evaluate(req, st, baseRules(), opts, now); !res.Allowed {
			t.Fatalf("scale-in on existing ticker should be allowed, got: %+v", res.Violations)
		}
	})

	t.Run("종목비중_전역하드상한25%강제", func(t *testing.T) {
		rules := baseRules()
		rules.MaxPositionPct = f64Ptr(30.0)

		req := baseReq()
		req.Qty = decimal.NewFromInt(26)
		assertHasViolation(t, Evaluate(req, baseState(), rules, opts, now), CodeMaxPositionPct)
	})

	t.Run("재진입쿨다운_47시간59분차단_48시간통과", func(t *testing.T) {
		st := baseState()
		recent := now.Add(-47*time.Hour - 59*time.Minute)
		st.LastSellFilledAt = &recent
		assertHasViolation(t, Evaluate(baseReq(), st, baseRules(), opts, now), CodeCooldownActive)

		unlocked := now.Add(-48 * time.Hour)
		st.LastSellFilledAt = &unlocked
		if res := Evaluate(baseReq(), st, baseRules(), opts, now); !res.Allowed {
			t.Fatalf("expected cooldown unlocked at exact 48h, got: %+v", res.Violations)
		}
	})

	t.Run("매도주문은_매수전용규칙_우회", func(t *testing.T) {
		st := baseState()
		st.ActivePositionCount = 5
		recent := now.Add(-1 * time.Hour)
		st.LastSellFilledAt = &recent

		req := baseReq()
		req.Side = broker.SideSell
		req.Qty = decimal.NewFromInt(50)

		if res := Evaluate(req, st, baseRules(), opts, now); !res.Allowed {
			t.Fatalf("sell order should skip buy-only rules, got: %+v", res.Violations)
		}
	})
}

func assertHasViolation(t *testing.T, res CheckResult, want RuleCode) {
	t.Helper()
	if res.Allowed {
		t.Fatalf("expected violation %s, but result was allowed", want)
	}
	for _, v := range res.Violations {
		if v.Code == want {
			return
		}
	}
	t.Fatalf("expected violation %s, got: %+v", want, res.Violations)
}

func f64Ptr(v float64) *float64 { return &v }
func intPtr(v int) *int         { return &v }
