package api

import "time"

// UsageTokens is a token breakdown. Input is the total prompt size and
// includes CacheRead and CacheWrite; uncached input is
// Input - CacheRead - CacheWrite.
type UsageTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Reasoning  int64 `json:"reasoning"`
}

// Uncached returns the prompt tokens that were neither read from nor written to the cache.
func (t UsageTokens) Uncached() int64 { return max(0, t.Input-t.CacheRead-t.CacheWrite) }

// Total returns the total tokens consumed: prompt plus output. Reasoning is
// reported by providers as part of output and is not added again.
func (t UsageTokens) Total() int64 { return t.Input + t.Output }

// UsageGroup aggregates LLM calls. Key identifies the group and is empty for totals.
type UsageGroup struct {
	Key   string `json:"key,omitempty"`
	Calls int64  `json:"calls"`
	// UnpricedCalls counts calls whose model carries no pricing data, so
	// CostNano is a lower bound. Quota-billed calls land in QuotaCalls
	// instead: they have no price by design, which is not a missing price.
	// Rows whose model is unknown (nil pricing) fall back to the per-token
	// classification, so legacy records keep counting as unpriced.
	UnpricedCalls int64 `json:"unpriced_calls"`
	// QuotaCalls counts calls billed against a subscription/quota window
	// rather than per token. They contribute no cost.
	QuotaCalls int64       `json:"quota_calls,omitempty"`
	Tokens     UsageTokens `json:"tokens"`
	// CostNano is the frozen cost in nano-USD (1e-9 USD).
	CostNano int64 `json:"cost_nano"`
	// CostCacheReadNano and CostCacheWriteNano are the cache parts of CostNano.
	CostCacheReadNano  int64 `json:"cost_cache_read_nano"`
	CostCacheWriteNano int64 `json:"cost_cache_write_nano"`
	// LargeContextCostNano is the cost of calls whose prompt exceeded
	// [LargeContextTokens]. It is only computed for session usage.
	LargeContextCostNano int64 `json:"large_context_cost_nano,omitempty"`
	// Errors counts calls that failed or were canceled.
	Errors     int64 `json:"errors"`
	DurationMS int64 `json:"duration_ms"`
}

// LargeContextTokens is the prompt size above which a call counts as a
// large-context call in usage insights.
const LargeContextTokens = 150_000

// ToolUsage aggregates executions of one tool. Calls includes every outcome;
// Errors, Denied and Canceled count the non-ok ones separately.
type ToolUsage struct {
	Tool          string `json:"tool"`
	Calls         int64  `json:"calls"`
	Errors        int64  `json:"errors"`
	Denied        int64  `json:"denied"`
	Canceled      int64  `json:"canceled"`
	DurationMS    int64  `json:"duration_ms"`
	MaxDurationMS int64  `json:"max_duration_ms"`
	// LinesAdded and LinesRemoved are the code changes made through the tool.
	LinesAdded   int64 `json:"lines_added,omitempty"`
	LinesRemoved int64 `json:"lines_removed,omitempty"`
}

// UsageChanges aggregates code changes. Reverts are excluded.
type UsageChanges struct {
	LinesAdded   int64 `json:"lines_added"`
	LinesRemoved int64 `json:"lines_removed"`
	Files        int64 `json:"files"`
}

// UsageCache describes prompt-cache behavior over chat calls.
type UsageCache struct {
	Requests int64 `json:"requests"`
	// InputTokens and CacheReadTokens cover chat calls only.
	InputTokens     int64 `json:"input_tokens"`
	CacheReadTokens int64 `json:"cache_read_tokens"`
	// Misses counts calls whose cache read dropped versus the previous chat
	// call. Rebuilds counts the drops that followed a compaction, which are
	// expected and are not counted as misses.
	Misses   int64 `json:"misses"`
	Rebuilds int64 `json:"rebuilds"`
	// LastMiss* describe the most recent miss. The gap is the time since the
	// previous chat call; the cause is not guessed.
	LastMissAt             time.Time `json:"last_miss_at"`
	LastMissGapMS          int64     `json:"last_miss_gap_ms,omitempty"`
	LastMissRecachedTokens int64     `json:"last_miss_recached_tokens,omitempty"`
}

// HitRate returns the share of chat prompt tokens served from cache (0-1).
func (c UsageCache) HitRate() float64 {
	if c.InputTokens <= 0 {
		return 0
	}

	return float64(c.CacheReadTokens) / float64(c.InputTokens)
}

// SessionUsage is the usage of one session (including child sessions).
type SessionUsage struct {
	SessionID string       `json:"session_id"`
	Totals    UsageGroup   `json:"totals"`
	Models    []UsageGroup `json:"models,omitempty"`
	Tiers     []UsageGroup `json:"tiers,omitempty"`
	Purposes  []UsageGroup `json:"purposes,omitempty"`
	Tools     []ToolUsage  `json:"tools,omitempty"`
	Changes   UsageChanges `json:"changes"`
	Cache     UsageCache   `json:"cache"`
	// Review summarizes the auto-mode permission reviewer's outcomes. Its
	// inference cost lives in Purposes under the permission_review purpose,
	// keeping review latency out of tool execution durations.
	Review *UsagePermissionReview `json:"review,omitempty"`
	// FirstAt and LastAt bound the session's recorded activity; their
	// difference is the wall-clock duration.
	FirstAt time.Time `json:"first_at"`
	LastAt  time.Time `json:"last_at"`
}

// UsagePermissionReview aggregates auto-mode permission-reviewer outcomes.
type UsagePermissionReview struct {
	// Reviews counts eligible asks the reviewer evaluated (including
	// no-model and oversize deferrals).
	Reviews int64 `json:"reviews"`
	// Approved counts the approve_once verdicts that advanced execution.
	Approved int64 `json:"approved"`
	// Deferred counts every verdict that fell back to the human flow.
	Deferred int64 `json:"deferred"`
	// Outcomes breaks reviews down by bounded outcome code
	// (approved, deferred, below_threshold, no_model, oversize,
	// invalid_manifest, timeout, canceled, error).
	Outcomes   map[string]int64 `json:"outcomes,omitempty"`
	DurationMS int64            `json:"duration_ms"`
}

// UsageSession is one session's share of a [UsageSummary].
type UsageSession struct {
	SessionID string `json:"session_id"`
	Workspace string `json:"workspace,omitempty"`
	Title     string `json:"title,omitempty"`
	CostNano  int64  `json:"cost_nano"`
	Calls     int64  `json:"calls"`
}

// UsageScope selects the extent of a [UsageSummary].
type UsageScope string

// Usage scopes.
const (
	UsageScopeWorkspace UsageScope = "workspace"
	UsageScopeGlobal    UsageScope = "global"
)

// UsageGroupBy selects how a [UsageSummary] groups LLM calls.
type UsageGroupBy string

// Usage group-by values.
const (
	UsageGroupByModel    UsageGroupBy = "model"
	UsageGroupByProvider UsageGroupBy = "provider"
	UsageGroupByAgent    UsageGroupBy = "agent"
	UsageGroupByPurpose  UsageGroupBy = "purpose"
	UsageGroupByTier     UsageGroupBy = "tier"
	UsageGroupByDay      UsageGroupBy = "day"
)

// UsageSummary is the usage across sessions of a workspace or of all workspaces.
type UsageSummary struct {
	Scope   UsageScope   `json:"scope"`
	GroupBy UsageGroupBy `json:"group_by"`
	Since   time.Time    `json:"since"`
	Until   time.Time    `json:"until"`
	Totals  UsageGroup   `json:"totals"`
	Groups  []UsageGroup `json:"groups,omitempty"`
	Tools   []ToolUsage  `json:"tools,omitempty"`
	Changes UsageChanges `json:"changes"`
	// Sessions is the number of sessions with recorded calls.
	Sessions int64 `json:"sessions"`
	// TopSessions lists the most expensive sessions, highest cost first.
	TopSessions []UsageSession `json:"top_sessions,omitempty"`
	// Workspaces groups usage by workspace root (global scope only).
	Workspaces []UsageGroup `json:"workspaces,omitempty"`
	// Previous holds the totals of the period of equal length that precedes
	// Since; it is nil when the summary has no start time.
	Previous *UsageGroup `json:"previous,omitempty"`
}

// Purpose values.
const (
	PurposeChat       = "chat"
	PurposeCompaction = "compaction"
	PurposeTitle      = "title"
	// PurposePermissionReview labels inference performed by the auto-mode
	// permission reviewer rather than the conversational agent.
	PurposePermissionReview = "permission_review"
)

// Kinds written by TaskSmith.
const (
	KindLLMCall    = "llm_call"
	KindToolCall   = "tool_call"
	KindFileChange = "file_change"
	// KindPermissionReview records one auto-mode permission-reviewer outcome
	// (including deferrals), separate from the llm_call inference record.
	KindPermissionReview = "permission_review"
)

// Attribute keys written by TaskSmith.
const (
	AttrProvider   = "provider"
	AttrModel      = "model"
	AttrPurpose    = "purpose"
	AttrCostTier   = "cost_tier"
	AttrPriced     = "priced"
	AttrBilling    = "billing"
	AttrErrorKind  = "error_kind"
	AttrTool       = "tool"
	AttrToolCallID = "tool_call_id"
	AttrPath       = "path"
	AttrSource     = "source"
	AttrChange     = "change"
	AttrRevert     = "revert"

	AttrOutcome      = "outcome"
	AttrSubReason    = "sub_reason"
	AttrRequestClass = "request_class"
	AttrDecision     = "decision_scope"
	AttrRubricDigest = "rubric_digest"
)

// Metric names written by TaskSmith.
const (
	TokensInput      = "tokens.input"
	TokensOutput     = "tokens.output"
	TokensCacheRead  = "tokens.cache_read"
	TokensCacheWrite = "tokens.cache_write"
	TokensReasoning  = "tokens.reasoning"

	CostInput      = "cost.input"
	CostOutput     = "cost.output"
	CostCacheRead  = "cost.cache_read"
	CostCacheWrite = "cost.cache_write"
	CostReasoning  = "cost.reasoning"
	CostTotal      = "cost.total"

	LatencyDuration   = "latency.duration_ms"
	LatencyTTFT       = "latency.ttft_ms"
	LatencyProcessing = "latency.processing_ms"
	LatencyGeneration = "latency.generation_ms"

	LinesAdded   = "lines.added"
	LinesRemoved = "lines.removed"
	FilesChanged = "files.changed"
)

// AggFunc is an aggregate function over a metric.
type AggFunc string

// Aggregate functions. COUNT is per-metric: it counts only records that
// recorded the metric, so sum/COUNT is the mean over the calls that measured
// it rather than over all calls.
const (
	AggSum   AggFunc = "sum"
	AggMin   AggFunc = "min"
	AggMax   AggFunc = "max"
	AggCount AggFunc = "count"
)

type Bucket string

// Time buckets.
const (
	BucketNone  Bucket = ""
	BucketHour  Bucket = "hour"
	BucketDay   Bucket = "day"
	BucketWeek  Bucket = "week"
	BucketMonth Bucket = "month"
)

const AttrPrefix = "attr."

// MetricsQuery is the request body of POST /v1/metrics/query.
type MetricsQuery struct {
	Kind       string             `json:"kind,omitempty"`
	Aggregates []MetricsAggregate `json:"aggregates,omitempty"`
	GroupBy    []string           `json:"group_by,omitempty"`
	Bucket     Bucket             `json:"bucket,omitempty"`
	Filter     MetricsFilter      `json:"filter"`
	Since      time.Time          `json:"since"`
	Until      time.Time          `json:"until"`
}

// MetricsAggregate selects a metric and aggregate function (sum, min, max).
type MetricsAggregate struct {
	Metric string  `json:"metric"`
	Func   AggFunc `json:"func,omitempty"`
}

// MetricsFilter restricts the records a [MetricsQuery] considers.
type MetricsFilter struct {
	WorkspaceRoot   string            `json:"workspace_root,omitempty"`
	SessionID       string            `json:"session_id,omitempty"`
	TurnIDs         []string          `json:"turn_ids,omitempty"`
	IncludeChildren bool              `json:"include_children,omitempty"`
	Agent           string            `json:"agent,omitempty"`
	Status          []string          `json:"status,omitempty"`
	Attrs           map[string]string `json:"attrs,omitempty"`
}

// MetricsResult is the response of POST /v1/metrics/query.
type MetricsResult struct {
	Rows []MetricsRow `json:"rows"`
}

// MetricsRow is one group of a [MetricsResult].
type MetricsRow struct {
	Bucket time.Time         `json:"bucket"`
	Group  map[string]string `json:"group,omitempty"`
	Count  int64             `json:"count"`
	Values map[string]int64  `json:"values,omitempty"`
}

// UsageUpdatedEvent represents the payload for an [EventUsageUpdated] event.
type UsageUpdatedEvent struct {
	SessionID string       `json:"session_id"`
	Usage     SessionUsage `json:"usage"`
}

func (UsageUpdatedEvent) EventType() string { return string(EventUsageUpdated) }

// QuotaUpdatedEvent represents the payload for an [EventQuotaUpdated] event.
// It carries the latest quota reading for the model a session is running on,
// emitted after a turn completes and whenever a call is rate limited. When
// refreshing the active model's quota fails, Error carries the sanitized
// diagnostic so clients can surface it instead of silently omitting quota.
type QuotaUpdatedEvent struct {
	SessionID string      `json:"session_id"`
	Quota     ModelQuota  `json:"quota"`
	Error     *QuotaError `json:"error,omitempty"`
}

func (QuotaUpdatedEvent) EventType() string { return string(EventQuotaUpdated) }

// UsageRequest selects a [UsageSummary]. Zero values select the default:
// workspace scope, grouped by model, over the last 30 days.
type UsageRequest struct {
	Scope   UsageScope   `json:"scope,omitempty"`
	GroupBy UsageGroupBy `json:"group_by,omitempty"`
	Since   time.Time    `json:"since"`
	Until   time.Time    `json:"until"`
}
