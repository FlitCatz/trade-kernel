package watcher

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestEvaluateExit(t *testing.T) {
	decPtr := func(s string) *decimal.Decimal {
		d := decimal.RequireFromString(s)
		return &d
	}

	basePos := func() WatchedPosition {
		return WatchedPosition{
			PositionID:      "pos-1",
			Ticker:          "NVDA",
			Qty:             decimal.NewFromInt(10),
			StopLossPrice:   decPtr("94.00"),
			TrailingStopPct: decPtr("4.0"),
			HighWatermark:   decimal.RequireFromString("100.00"),
		}
	}

	t.Run("비정상_가격_또는_수량0_무시", func(t *testing.T) {
		out := EvaluateExit(basePos(), decimal.Zero)
		if out.ShouldExit || out.NewHighWatermark != nil {
			t.Fatalf("expected empty outcome, got: %+v", out)
		}

		zeroQtyPos := basePos()
		zeroQtyPos.Qty = decimal.Zero
		out2 := EvaluateExit(zeroQtyPos, decimal.RequireFromString("50.00"))
		if out2.ShouldExit {
			t.Fatalf("expected no exit for zero qty")
		}
	})

	t.Run("신고가_돌파_고점갱신_청산없음", func(t *testing.T) {
		out := EvaluateExit(basePos(), decimal.RequireFromString("110.00"))
		if out.ShouldExit {
			t.Fatalf("expected no exit on new high, got: %+v", out)
		}
		if out.NewHighWatermark == nil || !out.NewHighWatermark.Equal(decimal.RequireFromString("110.00")) {
			t.Fatalf("expected NewHighWatermark=110.00, got: %v", out.NewHighWatermark)
		}
	})

	t.Run("정상_변동구간_고점유지_청산없음", func(t *testing.T) {
		out := EvaluateExit(basePos(), decimal.RequireFromString("96.01"))
		if out.ShouldExit || out.NewHighWatermark != nil {
			t.Fatalf("expected hold with no HWM change, got: %+v", out)
		}
	})

	t.Run("트레일링스탑_경계값_정확히_도달시_청산", func(t *testing.T) {
		pos := basePos()
		pos.HighWatermark = decimal.RequireFromString("110.00")

		out := EvaluateExit(pos, decimal.RequireFromString("105.60"))
		if !out.ShouldExit || out.Reason != ExitTrailingStop {
			t.Fatalf("expected ExitTrailingStop, got: %+v", out)
		}
		if !out.TriggerPrice.Equal(decimal.RequireFromString("105.60")) {
			t.Errorf("got trigger price %s, want 105.60", out.TriggerPrice)
		}
	})

	t.Run("절대손절가_경계값_도달시_청산", func(t *testing.T) {
		pos := basePos()
		pos.TrailingStopPct = nil

		out := EvaluateExit(pos, decimal.RequireFromString("94.00"))
		if !out.ShouldExit || out.Reason != ExitStopLoss {
			t.Fatalf("expected ExitStopLoss, got: %+v", out)
		}
		if !out.TriggerPrice.Equal(decimal.RequireFromString("94.00")) {
			t.Errorf("got trigger price %s, want 94.00", out.TriggerPrice)
		}
	})

	t.Run("손절가와_트레일링스탑_동시이탈시_절대손절가_우선", func(t *testing.T) {
		out := EvaluateExit(basePos(), decimal.RequireFromString("90.00"))
		if !out.ShouldExit || out.Reason != ExitStopLoss {
			t.Fatalf("expected ExitStopLoss precedence, got: %+v", out)
		}
	})

	t.Run("손절가없이_트레일링스탑만_설정된_포지션_청산", func(t *testing.T) {
		pos := basePos()
		pos.StopLossPrice = nil
		pos.HighWatermark = decimal.RequireFromString("200.00")

		out := EvaluateExit(pos, decimal.RequireFromString("191.50"))
		if !out.ShouldExit || out.Reason != ExitTrailingStop {
			t.Fatalf("expected ExitTrailingStop, got: %+v", out)
		}
	})
}
