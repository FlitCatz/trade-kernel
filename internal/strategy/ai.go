package strategy

import (
	"context"

	"github.com/shopspring/decimal"

	"github.com/FlitCatz/trade-kernel/internal/playbook"
)

type AIDecision struct {
	ModelName    string          `json:"model_name"`
	Action       string          `json:"action"`
	Confidence   int             `json:"confidence"`
	Reasoning    string          `json:"reasoning"`
	TokenCostUSD decimal.Decimal `json:"token_cost_usd"`
}

type AIEvaluator interface {
	Evaluate(ctx context.Context, pb playbook.Playbook, cand Candidate) (AIDecision, error)
}

type Screener interface {
	FetchCandidates(ctx context.Context, market string, pb playbook.Playbook) ([]Candidate, error)
}
