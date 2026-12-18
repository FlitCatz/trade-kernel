package playbook

type Horizon string
type LifecycleStatus string
type Severity string

const (
	HorizonShort   Horizon = "short"
	HorizonMidLong Horizon = "mid_long"

	StatusDraft    LifecycleStatus = "draft"
	StatusPaper    LifecycleStatus = "paper"
	StatusCanary   LifecycleStatus = "canary"
	StatusLive     LifecycleStatus = "live"
	StatusArchived LifecycleStatus = "archived"

	SeverityHardBlock   Severity = "HARD_BLOCK"
	SeveritySoftWarning Severity = "SOFT_WARNING"
	SeverityConsistency Severity = "CONSISTENCY"
)

type Playbook struct {
	SchemaVersion string        `yaml:"schema_version" json:"schema_version"`
	Meta          Meta          `yaml:"meta" json:"meta"`
	Schedule      Schedule      `yaml:"schedule" json:"schedule"`
	Universe      Universe      `yaml:"universe" json:"universe"`
	HardFilters   HardFilters   `yaml:"hard_filters" json:"hard_filters"`
	SoftRubric    SoftRubric    `yaml:"soft_rubric" json:"soft_rubric"`
	RiskAndSizing RiskAndSizing `yaml:"risk_and_sizing" json:"risk_and_sizing"`
	Execution     Execution     `yaml:"execution" json:"execution"`
}

type Meta struct {
	StrategyID      string          `yaml:"strategy_id" json:"strategy_id"`
	Version         int             `yaml:"version" json:"version"`
	Name            string          `yaml:"name" json:"name"`
	SourceRef       string          `yaml:"source_ref" json:"source_ref"`
	Horizon         Horizon         `yaml:"horizon" json:"horizon"`
	Markets         []string        `yaml:"markets" json:"markets"`
	LifecycleStatus LifecycleStatus `yaml:"lifecycle_status" json:"lifecycle_status"`
}

type Schedule struct {
	TriggerType   string   `yaml:"trigger_type" json:"trigger_type"`
	Timezone      string   `yaml:"timezone" json:"timezone"`
	Sessions      []string `yaml:"sessions" json:"sessions"`
	CronExpr      string   `yaml:"cron_expr" json:"cron_expr"`
	EventTriggers []string `yaml:"event_triggers" json:"event_triggers"`
}

type Universe struct {
	MinMarketCap       map[string]float64 `yaml:"min_market_cap" json:"min_market_cap"`
	MinAvgDailyValue20 map[string]float64 `yaml:"min_avg_daily_value_20d" json:"min_avg_daily_value_20d"`
	ExcludeFlags       []string           `yaml:"exclude_flags" json:"exclude_flags"`
	AllowedSectors     []string           `yaml:"allowed_sectors" json:"allowed_sectors"`
}

type HardFilters struct {
	Entry FilterGroup `yaml:"entry" json:"entry"`
	Exit  FilterGroup `yaml:"exit" json:"exit"`
}

type FilterGroup struct {
	Logic      string            `yaml:"logic" json:"logic"`
	Conditions []FilterCondition `yaml:"conditions" json:"conditions"`
}

type FilterCondition struct {
	Indicator string `yaml:"indicator" json:"indicator"`
	Operator  string `yaml:"operator" json:"operator"`
	Value     any    `yaml:"value" json:"value"`
}

type SoftRubric struct {
	ModelTier          string      `yaml:"model_tier" json:"model_tier"`
	RequiredData       []string    `yaml:"required_data" json:"required_data"`
	MinConfidenceToAct *int        `yaml:"min_confidence_to_act" json:"min_confidence_to_act"`
	Criteria           []Criterion `yaml:"criteria" json:"criteria"`
	PromptNotes        string      `yaml:"prompt_notes" json:"prompt_notes"`
}

type Criterion struct {
	Key         string `yaml:"key" json:"key"`
	Weight      int    `yaml:"weight" json:"weight"`
	Instruction string `yaml:"instruction" json:"instruction"`
}

type RiskAndSizing struct {
	MaxPositionPct         *float64 `yaml:"max_position_pct" json:"max_position_pct"`
	MaxConcurrentPositions *int     `yaml:"max_concurrent_positions" json:"max_concurrent_positions"`
	StopLossPct            *float64 `yaml:"stop_loss_pct" json:"stop_loss_pct"`
	TrailingStopPct        *float64 `yaml:"trailing_stop_pct" json:"trailing_stop_pct"`
	TakeProfitPct          *float64 `yaml:"take_profit_pct" json:"take_profit_pct"`
	MaxHoldingDays         *int     `yaml:"max_holding_days" json:"max_holding_days"`
	CooldownHours          *int     `yaml:"cooldown_hours" json:"cooldown_hours"`
	MaxPriceDeviationPct   *float64 `yaml:"max_price_deviation_pct" json:"max_price_deviation_pct"`
}

type Execution struct {
	OrderType          string          `yaml:"order_type" json:"order_type"`
	ApprovalMode       string          `yaml:"approval_mode" json:"approval_mode"`
	ProposalTTLMinutes *int            `yaml:"proposal_ttl_minutes" json:"proposal_ttl_minutes"`
	PaperSimulation    PaperSimulation `yaml:"paper_simulation" json:"paper_simulation"`
}

type PaperSimulation struct {
	SlippageBps          *int `yaml:"slippage_bps" json:"slippage_bps"`
	ApplyBrokerFeeAndTax bool `yaml:"apply_broker_fee_and_tax" json:"apply_broker_fee_and_tax"`
}

type Issue struct {
	Severity   Severity `json:"severity"`
	Field      string   `json:"field"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion,omitempty"`
	Blocking   bool     `json:"blocking"`
}

type ValidationReport struct {
	Issues []Issue `json:"issues"`
}

func (r ValidationReport) CanActivate() bool {
	for _, iss := range r.Issues {
		if iss.Blocking {
			return false
		}
	}
	return true
}
