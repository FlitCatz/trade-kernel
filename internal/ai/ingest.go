package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/shopspring/decimal"
	"gopkg.in/yaml.v3"

	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

type IngestRequest struct {
	RawText     string   `json:"raw_text"`
	SourceRef   string   `json:"source_ref"`
	HintMarkets []string `json:"hint_markets,omitempty"`
	HintHorizon string   `json:"hint_horizon,omitempty"`
}

type IngestResult struct {
	DraftPlaybook    *playbook.Playbook        `json:"draft_playbook"`
	DraftYAML        string                    `json:"draft_yaml"`
	ExtractionReport ExtractionReport          `json:"extraction_report"`
	ValidationReport playbook.ValidationReport `json:"validation_report"`
	CanActivate      bool                      `json:"can_activate"`
	ModelName        string                    `json:"model_name"`
	TokenCostUSD     decimal.Decimal           `json:"token_cost_usd"`
}

func (c *Client) IngestPlaybook(
	ctx context.Context, req IngestRequest, opts playbook.ValidatorOptions,
) (*IngestResult, error) {
	if strings.TrimSpace(req.RawText) == "" {
		return nil, errors.New("raw_text is empty")
	}

	model := c.selectModel("reasoning")
	if model == "" {
		return nil, errors.New("no model configured for playbook ingestion")
	}

	reqBody := map[string]any{
		"model": model,
		"store": false,
		"messages": []map[string]string{
			{"role": "system", "content": ingestSystemPrompt},
			{"role": "user", "content": buildIngestUserPrompt(req, c.cfg.MaxDocChars*2)},
		},
		"response_format": ingestResponseFormat(),
	}

	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal ingest request: %w", err)
	}

	url := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("ingest llm request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("llm api status %d: %s", resp.StatusCode, strings.TrimSpace(string(errSnippet)))
	}

	var parsed chatCompletionResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode llm response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, errors.New("llm returned empty choices")
	}
	msg := parsed.Choices[0].Message
	if msg.Refusal != nil && *msg.Refusal != "" {
		return nil, fmt.Errorf("llm refused ingestion: %s", *msg.Refusal)
	}

	var dto ingestResponseDTO
	if err := json.Unmarshal([]byte(msg.Content), &dto); err != nil {
		return nil, fmt.Errorf("unmarshal ingest output: %w", err)
	}

	pb := dto.DraftPlaybook.toPlaybook(req.SourceRef)
	valReport := playbook.Validate(pb, opts)

	yamlBytes, err := yaml.Marshal(pb)
	if err != nil {
		return nil, fmt.Errorf("marshal draft yaml: %w", err)
	}

	usedModel := parsed.Model
	if usedModel == "" {
		usedModel = model
	}

	return &IngestResult{
		DraftPlaybook:    pb,
		DraftYAML:        string(yamlBytes),
		ExtractionReport: dto.ExtractionReport,
		ValidationReport: valReport,
		CanActivate:      valReport.CanActivate(),
		ModelName:        usedModel,
		TokenCostUSD:     c.calcTokenCost(model, parsed.Usage.PromptTokens, parsed.Usage.CompletionTokens),
	}, nil
}
