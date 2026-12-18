package strategy

import (
	"slices"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/broker"
	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

type Candidate struct {
	Market          broker.Market
	Ticker          string
	MarketCap       float64
	AvgDailyValue20 float64
	Flags           []string
	Sector          string
	Price           decimal.Decimal
	Indicators      map[string]float64
	ContextDocs     []string
}

func MatchUniverse(c Candidate, u playbook.Universe) bool {
	mkt := string(c.Market)

	if minVal, ok := u.MinAvgDailyValue20[mkt]; ok && c.AvgDailyValue20 < minVal {
		return false
	}
	if minCap, ok := u.MinMarketCap[mkt]; ok && minCap > 0 && c.MarketCap < minCap {
		return false
	}
	for _, flag := range c.Flags {
		if slices.Contains(u.ExcludeFlags, strings.ToLower(flag)) {
			return false
		}
	}
	if len(u.AllowedSectors) > 0 && !slices.Contains(u.AllowedSectors, c.Sector) {
		return false
	}
	return true
}

func EvaluateFilterGroup(c Candidate, g playbook.FilterGroup) bool {
	if len(g.Conditions) == 0 {
		return true
	}

	isOR := strings.EqualFold(g.Logic, "OR")
	for _, cond := range g.Conditions {
		ok := evalCondition(c.Indicators, cond)
		if isOR && ok {
			return true
		}
		if !isOR && !ok {
			return false
		}
	}
	return !isOR
}

func evalCondition(ind map[string]float64, cond playbook.FilterCondition) bool {
	val, exists := ind[cond.Indicator]
	if !exists {
		return false
	}

	switch strings.ToLower(cond.Operator) {
	case "gt":
		v, ok := toFloat(cond.Value)
		return ok && val > v
	case "gte":
		v, ok := toFloat(cond.Value)
		return ok && val >= v
	case "lt":
		v, ok := toFloat(cond.Value)
		return ok && val < v
	case "lte":
		v, ok := toFloat(cond.Value)
		return ok && val <= v
	case "eq":
		v, ok := toFloat(cond.Value)
		return ok && val == v
	case "between":
		lo, hi, ok := toFloatPair(cond.Value)
		return ok && val >= lo && val <= hi
	default:
		return false
	}
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func toFloatPair(v any) (float64, float64, bool) {
	arr, ok := v.([]any)
	if !ok || len(arr) != 2 {
		return 0, 0, false
	}
	lo, ok1 := toFloat(arr[0])
	hi, ok2 := toFloat(arr[1])
	return lo, hi, ok1 && ok2
}
