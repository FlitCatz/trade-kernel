package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/playbook"
	"github.com/FlitCatz/trade-kernel/internal/strategy"
)

type ModelPrice struct {
	InputPer1M  decimal.Decimal
	OutputPer1M decimal.Decimal
}

type Config struct {
	BaseURL        string
	APIKey         string
	FastModel      string
	ReasoningModel string
	Prices         map[string]ModelPrice
	Timeout        time.Duration
	MaxDocChars    int
}

type Client struct {
	cfg  Config
	http *http.Client
}

func NewClient(cfg Config) *Client {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 45 * time.Second
	}
	if cfg.MaxDocChars <= 0 {
		cfg.MaxDocChars = 8000
	}
	return &Client{
		cfg:  cfg,
		http: &http.Client{Timeout: cfg.Timeout},
	}
}

type rawDecisionPayload struct {
	Action         string `json:"action"`
	Confidence     int    `json:"confidence"`
	CriteriaScores []struct {
		Key   string `json:"key"`
		Score int    `json:"score"`
		Note  string `json:"note"`
	} `json:"criteria_scores"`
	Reasoning string `json:"reasoning"`
}

type chatCompletionResp struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content string  `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

func (c *Client) Evaluate(
	ctx context.Context, pb playbook.Playbook, cand strategy.Candidate,
) (strategy.AIDecision, error) {
	model := c.selectModel(pb.SoftRubric.ModelTier)
	if model == "" {
		return strategy.AIDecision{}, errors.New("no model configured for tier: " + pb.SoftRubric.ModelTier)
	}

	reqBody := map[string]any{
		"model": model,
		"store": false,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": BuildUserPrompt(pb, cand, c.cfg.MaxDocChars)},
		},
		"response_format": decisionResponseFormat(),
	}
	if !strings.EqualFold(pb.SoftRubric.ModelTier, "reasoning") {
		reqBody["temperature"] = 0
	}

	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return strategy.AIDecision{}, fmt.Errorf("marshal llm request: %w", err)
	}

	url := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawReq))
	if err != nil {
		return strategy.AIDecision{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return strategy.AIDecision{}, fmt.Errorf("llm http request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return strategy.AIDecision{}, fmt.Errorf("llm api status %d: %s", resp.StatusCode, strings.TrimSpace(string(errSnippet)))
	}

	var parsed chatCompletionResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return strategy.AIDecision{}, fmt.Errorf("decode llm response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return strategy.AIDecision{}, errors.New("llm returned empty choices")
	}
	msg := parsed.Choices[0].Message
	if msg.Refusal != nil && *msg.Refusal != "" {
		return strategy.AIDecision{}, fmt.Errorf("llm refused request: %s", *msg.Refusal)
	}

	var out rawDecisionPayload
	if err := json.Unmarshal([]byte(msg.Content), &out); err != nil {
		return strategy.AIDecision{}, fmt.Errorf("unmarshal structured output: %w", err)
	}
	if out.Action != "BUY" && out.Action != "SELL" && out.Action != "HOLD" {
		return strategy.AIDecision{}, fmt.Errorf("invalid action from llm: %q", out.Action)
	}

	confidence := calcWeightedConfidence(pb.SoftRubric.Criteria, out)
	reasoning := formatReasoning(out)
	costUSD := c.calcTokenCost(model, parsed.Usage.PromptTokens, parsed.Usage.CompletionTokens)

	usedModel := parsed.Model
	if usedModel == "" {
		usedModel = model
	}

	return strategy.AIDecision{
		ModelName:    usedModel,
		Action:       out.Action,
		Confidence:   confidence,
		Reasoning:    reasoning,
		TokenCostUSD: costUSD,
	}, nil
}

func (c *Client) selectModel(tier string) string {
	if strings.EqualFold(tier, "reasoning") && c.cfg.ReasoningModel != "" {
		return c.cfg.ReasoningModel
	}
	return c.cfg.FastModel
}

func (c *Client) calcTokenCost(model string, promptTokens, completionTokens int64) decimal.Decimal {
	price, ok := c.cfg.Prices[model]
	if !ok {
		return decimal.Zero
	}
	million := decimal.NewFromInt(1_000_000)
	inCost := decimal.NewFromInt(promptTokens).Mul(price.InputPer1M).Div(million)
	outCost := decimal.NewFromInt(completionTokens).Mul(price.OutputPer1M).Div(million)
	return inCost.Add(outCost).Round(6)
}

func calcWeightedConfidence(criteria []playbook.Criterion, out rawDecisionPayload) int {
	if len(criteria) == 0 || len(out.CriteriaScores) == 0 {
		return clampInt(out.Confidence, 0, 100)
	}

	scoreMap := make(map[string]int, len(out.CriteriaScores))
	for _, s := range out.CriteriaScores {
		scoreMap[s.Key] = clampInt(s.Score, 0, 100)
	}

	weightedSum := 0.0
	weightTotal := 0
	for _, c := range criteria {
		if sc, ok := scoreMap[c.Key]; ok {
			weightedSum += float64(sc * c.Weight)
			weightTotal += c.Weight
		}
	}
	if weightTotal == 0 {
		return clampInt(out.Confidence, 0, 100)
	}
	return clampInt(int(math.Round(weightedSum/float64(weightTotal))), 0, 100)
}

func formatReasoning(out rawDecisionPayload) string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(out.Reasoning))
	if len(out.CriteriaScores) > 0 {
		sb.WriteString("\n\n[루브릭 채점]")
		for _, s := range out.CriteriaScores {
			fmt.Fprintf(&sb, "\n- %s (%d점): %s", s.Key, s.Score, strings.TrimSpace(s.Note))
		}
	}
	return sb.String()
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
