package ai

import (
	"fmt"
	"slices"
	"strings"

	"github.com/FlitCatz/trade-kernel/internal/playbook"
	"github.com/FlitCatz/trade-kernel/internal/strategy"
)

const systemPrompt = `당신은 객관적인 주식 리서치 분석가입니다.
제공된 정량 지표, 공시·뉴스 요약, 그리고 평가 루브릭만을 근거로 매매 의견을 판단하세요.

규칙:
1. 제공된 자료에 없는 사실이나 수치를 절대 추측하거나 지어내지 마세요.
2. 근거가 부족하거나 호재·악재가 상충하면 보수적으로 "HOLD"를 반환하세요.
3. 각 루브릭 항목(criteria_scores)은 0~100 정수로 채점하고, 한 문장 근거를 남기세요.
4. 반드시 지정된 JSON 스키마 형식으로만 응답하세요.`

func BuildUserPrompt(pb playbook.Playbook, cand strategy.Candidate, maxDocChars int) string {
	if maxDocChars <= 0 {
		maxDocChars = 8000
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "## 전략 정보\n- 전략명: %s (%s)\n- 시간축: %s\n",
		pb.Meta.Name, pb.Meta.StrategyID, pb.Meta.Horizon)
	fmt.Fprintf(&sb, "- 대상: %s:%s | 현재가: %s\n\n", cand.Market, cand.Ticker, cand.Price.String())

	sb.WriteString("## 1차 스크리닝 통과 지표\n")
	keys := make([]string, 0, len(cand.Indicators))
	for k := range cand.Indicators {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(&sb, "- %s: %.4f\n", k, cand.Indicators[k])
	}

	sb.WriteString("\n## 평가 루브릭 (soft_rubric)\n")
	for _, c := range pb.SoftRubric.Criteria {
		fmt.Fprintf(&sb, "- [%s] (가중치 %d%%): %s\n", c.Key, c.Weight, c.Instruction)
	}
	if strings.TrimSpace(pb.SoftRubric.PromptNotes) != "" {
		fmt.Fprintf(&sb, "\n추가 지침: %s\n", pb.SoftRubric.PromptNotes)
	}

	sb.WriteString("\n## 공시 및 뉴스 요약\n")
	if len(cand.ContextDocs) == 0 {
		sb.WriteString("(제공된 공시·뉴스 없음 — 보수적 판단 필요)\n")
	} else {
		remain := maxDocChars
		for i, doc := range cand.ContextDocs {
			if remain <= 0 {
				sb.WriteString("...(토큰 한도로 이하 문서 생략)\n")
				break
			}
			chunk := truncateRunes(strings.TrimSpace(doc), remain)
			fmt.Fprintf(&sb, "[문서 %d]\n%s\n\n", i+1, chunk)
			remain -= len([]rune(chunk))
		}
	}

	return sb.String()
}

func decisionResponseFormat() map[string]any {
	return map[string]any{
		"type": "json_schema",
		"json_schema": map[string]any{
			"name":   "trade_decision",
			"strict": true,
			"schema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"action", "confidence", "criteria_scores", "reasoning"},
				"properties": map[string]any{
					"action": map[string]any{
						"type": "string",
						"enum": []string{"BUY", "SELL", "HOLD"},
					},
					"confidence": map[string]any{
						"type":    "integer",
						"minimum": 0,
						"maximum": 100,
					},
					"criteria_scores": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"required":             []string{"key", "score", "note"},
							"properties": map[string]any{
								"key":   map[string]any{"type": "string"},
								"score": map[string]any{"type": "integer", "minimum": 0, "maximum": 100},
								"note":  map[string]any{"type": "string"},
							},
						},
					},
					"reasoning": map[string]any{
						"type": "string",
					},
				},
			},
		},
	}
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
