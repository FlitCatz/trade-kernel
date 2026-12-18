package ai

import (
	"fmt"
	"strings"

	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

const ingestSystemPrompt = `당신은 투자 전략 명세서(Playbook) 변환기입니다.
사용자가 제공한 외부 투자 노하우 원문을 분석해 표준 전략 초안(draft_playbook)과 추출 리포트(extraction_report)를 생성하세요.

핵심 규칙:
1. 원문에 명시되지 않은 수치(특히 손절선, 최대 비중, 최소 거래대금, 보유 기간 등)는 절대 추측해서 채우지 말고 반드시 null로 두세요.
2. 누락된 필수 항목은 extraction_report.missing_required에 필드명과 사유를 기록하세요.
3. "거래량이 터질 때", "강한 눌림목"처럼 모호한 표현은 임의로 확정하지 말고 extraction_report.ambiguities에 원문 표현과 수치화 후보 2~3개를 제안하세요.
4. 객관적 지표나 정성 체크리스트로 옮길 수 없는 주관적 문구는 extraction_report.unmappable_rules에 기록하고 제외하세요.
5. 정성 평가 항목(soft_rubric.criteria)을 생성할 경우 가중치(weight) 합계가 정확히 100이 되도록 배분하세요.`

type ExtractionReport struct {
	MissingRequired []MissingField `json:"missing_required"`
	Ambiguities     []Ambiguity    `json:"ambiguities"`
	UnmappableRules []string       `json:"unmappable_rules"`
}

type MissingField struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type Ambiguity struct {
	OriginalPhrase    string   `json:"original_phrase"`
	SuggestedMappings []string `json:"suggested_mappings"`
}

type ingestResponseDTO struct {
	DraftPlaybook    draftPlaybookDTO `json:"draft_playbook"`
	ExtractionReport ExtractionReport `json:"extraction_report"`
}

type marketValueDTO struct {
	KRX *float64 `json:"KRX"`
	US  *float64 `json:"US"`
}

type conditionDTO struct {
	Indicator   string    `json:"indicator"`
	Operator    string    `json:"operator"`
	ValueNumber *float64  `json:"value_number"`
	ValueRange  []float64 `json:"value_range"`
}

type filterGroupDTO struct {
	Logic      string         `json:"logic"`
	Conditions []conditionDTO `json:"conditions"`
}

type draftPlaybookDTO struct {
	StrategyID             string               `json:"strategy_id"`
	Name                   string               `json:"name"`
	Horizon                string               `json:"horizon"`
	Markets                []string             `json:"markets"`
	Timezone               string               `json:"timezone"`
	CronExpr               string               `json:"cron_expr"`
	MinMarketCap           marketValueDTO       `json:"min_market_cap"`
	MinAvgDailyValue20     marketValueDTO       `json:"min_avg_daily_value_20d"`
	ExcludeFlags           []string             `json:"exclude_flags"`
	AllowedSectors         []string             `json:"allowed_sectors"`
	EntryFilters           filterGroupDTO       `json:"entry_filters"`
	ExitFilters            filterGroupDTO       `json:"exit_filters"`
	ModelTier              string               `json:"model_tier"`
	RequiredData           []string             `json:"required_data"`
	MinConfidenceToAct     *int                 `json:"min_confidence_to_act"`
	Criteria               []playbook.Criterion `json:"criteria"`
	PromptNotes            string               `json:"prompt_notes"`
	MaxPositionPct         *float64             `json:"max_position_pct"`
	MaxConcurrentPositions *int                 `json:"max_concurrent_positions"`
	StopLossPct            *float64             `json:"stop_loss_pct"`
	TrailingStopPct        *float64             `json:"trailing_stop_pct"`
	TakeProfitPct          *float64             `json:"take_profit_pct"`
	MaxHoldingDays         *int                 `json:"max_holding_days"`
	CooldownHours          *int                 `json:"cooldown_hours"`
	MaxPriceDeviationPct   *float64             `json:"max_price_deviation_pct"`
	OrderType              string               `json:"order_type"`
}

func (d draftPlaybookDTO) toPlaybook(sourceRef string) *playbook.Playbook {
	pb := &playbook.Playbook{
		SchemaVersion: "1.0",
		Meta: playbook.Meta{
			StrategyID:      strings.TrimSpace(d.StrategyID),
			Version:         1,
			Name:            strings.TrimSpace(d.Name),
			SourceRef:       sourceRef,
			Horizon:         playbook.Horizon(d.Horizon),
			Markets:         d.Markets,
			LifecycleStatus: playbook.StatusDraft,
		},
		Schedule: playbook.Schedule{
			TriggerType: "cron",
			Timezone:    d.Timezone,
			Sessions:    []string{"regular"},
			CronExpr:    d.CronExpr,
		},
		Universe: playbook.Universe{
			MinMarketCap:       toMarketMap(d.MinMarketCap),
			MinAvgDailyValue20: toMarketMap(d.MinAvgDailyValue20),
			ExcludeFlags:       d.ExcludeFlags,
			AllowedSectors:     d.AllowedSectors,
		},
		HardFilters: playbook.HardFilters{
			Entry: toFilterGroup(d.EntryFilters),
			Exit:  toFilterGroup(d.ExitFilters),
		},
		SoftRubric: playbook.SoftRubric{
			ModelTier:          d.ModelTier,
			RequiredData:       d.RequiredData,
			MinConfidenceToAct: d.MinConfidenceToAct,
			Criteria:           d.Criteria,
			PromptNotes:        d.PromptNotes,
		},
		RiskAndSizing: playbook.RiskAndSizing{
			MaxPositionPct:         d.MaxPositionPct,
			MaxConcurrentPositions: d.MaxConcurrentPositions,
			StopLossPct:            d.StopLossPct,
			TrailingStopPct:        d.TrailingStopPct,
			TakeProfitPct:          d.TakeProfitPct,
			MaxHoldingDays:         d.MaxHoldingDays,
			CooldownHours:          d.CooldownHours,
			MaxPriceDeviationPct:   d.MaxPriceDeviationPct,
		},
		Execution: playbook.Execution{
			OrderType:    d.OrderType,
			ApprovalMode: "auto_paper",
			PaperSimulation: playbook.PaperSimulation{
				ApplyBrokerFeeAndTax: true,
			},
		},
	}
	if pb.Execution.OrderType == "" {
		pb.Execution.OrderType = "limit"
	}
	return pb
}

func toMarketMap(v marketValueDTO) map[string]float64 {
	m := make(map[string]float64)
	if v.KRX != nil && *v.KRX > 0 {
		m["KRX"] = *v.KRX
	}
	if v.US != nil && *v.US > 0 {
		m["US"] = *v.US
	}
	return m
}

func toFilterGroup(g filterGroupDTO) playbook.FilterGroup {
	out := playbook.FilterGroup{Logic: g.Logic}
	if out.Logic == "" {
		out.Logic = "AND"
	}
	for _, c := range g.Conditions {
		var val any
		if strings.EqualFold(c.Operator, "between") && len(c.ValueRange) == 2 {
			val = []any{c.ValueRange[0], c.ValueRange[1]}
		} else if c.ValueNumber != nil {
			val = *c.ValueNumber
		} else {
			continue
		}
		out.Conditions = append(out.Conditions, playbook.FilterCondition{
			Indicator: c.Indicator,
			Operator:  c.Operator,
			Value:     val,
		})
	}
	return out
}

func buildIngestUserPrompt(req IngestRequest, maxChars int) string {
	var sb strings.Builder
	if req.SourceRef != "" {
		fmt.Fprintf(&sb, "출처: %s\n", req.SourceRef)
	}
	if len(req.HintMarkets) > 0 {
		fmt.Fprintf(&sb, "대상 시장 힌트: %s\n", strings.Join(req.HintMarkets, ", "))
	}
	if req.HintHorizon != "" {
		fmt.Fprintf(&sb, "시간축 힌트: %s\n", req.HintHorizon)
	}
	sb.WriteString("\n## 외부 투자 노하우 원문\n")
	sb.WriteString(truncateRunes(strings.TrimSpace(req.RawText), maxChars))
	return sb.String()
}

func ingestResponseFormat() map[string]any {
	nullableNum := map[string]any{"type": []string{"number", "null"}}
	nullableInt := map[string]any{"type": []string{"integer", "null"}}
	marketObj := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"KRX", "US"},
		"properties": map[string]any{
			"KRX": nullableNum,
			"US":  nullableNum,
		},
	}
	filterGroupObj := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"logic", "conditions"},
		"properties": map[string]any{
			"logic": map[string]any{"type": "string", "enum": []string{"AND", "OR"}},
			"conditions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"indicator", "operator", "value_number", "value_range"},
					"properties": map[string]any{
						"indicator":    map[string]any{"type": "string"},
						"operator":     map[string]any{"type": "string", "enum": []string{"gt", "gte", "lt", "lte", "eq", "between"}},
						"value_number": nullableNum,
						"value_range": map[string]any{
							"type":  []string{"array", "null"},
							"items": map[string]any{"type": "number"},
						},
					},
				},
			},
		},
	}

	return map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "playbook_ingestion",
			"strict": true,
			"schema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"draft_playbook", "extraction_report"},
				"properties": map[string]any{
					"draft_playbook": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required": []string{
							"strategy_id", "name", "horizon", "markets", "timezone", "cron_expr",
							"min_market_cap", "min_avg_daily_value_20d", "exclude_flags", "allowed_sectors",
							"entry_filters", "exit_filters", "model_tier", "required_data",
							"min_confidence_to_act", "criteria", "prompt_notes",
							"max_position_pct", "max_concurrent_positions", "stop_loss_pct",
							"trailing_stop_pct", "take_profit_pct", "max_holding_days",
							"cooldown_hours", "max_price_deviation_pct", "order_type",
						},
						"properties": map[string]any{
							"strategy_id":             map[string]any{"type": "string"},
							"name":                    map[string]any{"type": "string"},
							"horizon":                 map[string]any{"type": "string", "enum": []string{"short", "mid_long"}},
							"markets":                 map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"KRX", "US"}}},
							"timezone":                map[string]any{"type": "string"},
							"cron_expr":               map[string]any{"type": "string"},
							"min_market_cap":          marketObj,
							"min_avg_daily_value_20d": marketObj,
							"exclude_flags":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"allowed_sectors":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"entry_filters":           filterGroupObj,
							"exit_filters":            filterGroupObj,
							"model_tier":              map[string]any{"type": "string", "enum": []string{"fast", "reasoning"}},
							"required_data":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"min_confidence_to_act":   nullableInt,
							"criteria": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type":                 "object",
									"additionalProperties": false,
									"required":             []string{"key", "weight", "instruction"},
									"properties": map[string]any{
										"key":         map[string]any{"type": "string"},
										"weight":      map[string]any{"type": "integer"},
										"instruction": map[string]any{"type": "string"},
									},
								},
							},
							"prompt_notes":             map[string]any{"type": "string"},
							"max_position_pct":         nullableNum,
							"max_concurrent_positions": nullableInt,
							"stop_loss_pct":            nullableNum,
							"trailing_stop_pct":        nullableNum,
							"take_profit_pct":          nullableNum,
							"max_holding_days":         nullableInt,
							"cooldown_hours":           nullableInt,
							"max_price_deviation_pct":  nullableNum,
							"order_type":               map[string]any{"type": "string", "enum": []string{"limit", "market"}},
						},
					},
					"extraction_report": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"missing_required", "ambiguities", "unmappable_rules"},
						"properties": map[string]any{
							"missing_required": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type":                 "object",
									"additionalProperties": false,
									"required":             []string{"field", "reason"},
									"properties": map[string]any{
										"field":  map[string]any{"type": "string"},
										"reason": map[string]any{"type": "string"},
									},
								},
							},
							"ambiguities": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type":                 "object",
									"additionalProperties": false,
									"required":             []string{"original_phrase", "suggested_mappings"},
									"properties": map[string]any{
										"original_phrase":    map[string]any{"type": "string"},
										"suggested_mappings": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									},
								},
							},
							"unmappable_rules": map[string]any{
								"type":  "array",
								"items": map[string]any{"type": "string"},
							},
						},
					},
				},
			},
		},
	}
}
