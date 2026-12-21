package api

import "time"

// TimelineKind indicates the variety of a timeline entry.
type TimelineKind string

const (
	TimelineKindMessage           TimelineKind = "message"
	TimelineKindCommand           TimelineKind = "command"
	TimelineKindModel             TimelineKind = "model"
	TimelineKindEffort            TimelineKind = "effort"
	TimelineKindThinking          TimelineKind = "thinking"
	TimelineKindAgent             TimelineKind = "agent"
	TimelineKindMode              TimelineKind = "mode"
	TimelineKindPermission        TimelineKind = "permission"
	TimelineKindQuestion          TimelineKind = "question"
	TimelineKindPlanReview        TimelineKind = "plan_review"
	TimelineKindInterrupted       TimelineKind = "interrupted"
	TimelineKindCompacted         TimelineKind = "compacted"
	TimelineKindCacheBroken       TimelineKind = "cache_broken"
	TimelineKindTurnCompleted     TimelineKind = "turn_completed"
	TimelineKindRule              TimelineKind = "rule"
	TimelineKindForked            TimelineKind = "forked"
	TimelineKindSubagentCompleted TimelineKind = "subagent_completed"
	TimelineKindTaskCompleted     TimelineKind = "task_completed"
)

// CommandRecord captures a direct user shell command (!) and its output.
type CommandRecord struct {
	Command    string `json:"command"`
	Output     string `json:"output,omitempty"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms,omitempty"`
}

// ModelChange captures a transition of the active LLM / model.
type ModelChange struct {
	From   string `json:"from,omitempty"`
	To     string `json:"to"`
	Effort string `json:"effort,omitempty"`
}

// EffortChange captures a change in reasoning effort level.
type EffortChange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to"`
}

type ThinkingChange struct {
	From *ThinkingSetting `json:"from,omitempty"`
	To   *ThinkingSetting `json:"to,omitempty"`
}

// AgentChange captures a change of the active agent persona.
type AgentChange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to"`
}

// ModeChange captures a transition of the session permission mode.
type ModeChange struct {
	From PermissionMode `json:"from,omitempty"`
	To   PermissionMode `json:"to"`
}

// PermissionRecord captures a requested permission and its resolution decision.
type PermissionRecord struct {
	Request  PermissionRequest  `json:"request"`
	Decision PermissionDecision `json:"decision"`
	// Review carries the decision-model review receipt when the request was
	// approved once by the auto-mode permission reviewer instead of a human.
	Review *PermissionReview `json:"review,omitempty"`
}

type QuestionRecord struct {
	Request  QuestionRequest  `json:"request"`
	Response QuestionResponse `json:"response"`
}

// PlanReviewRecord captures an exit_plan_mode review prompt and its user decision.
type PlanReviewRecord struct {
	Request  PlanReviewRequest  `json:"request"`
	Decision PlanReviewDecision `json:"decision"`
}

// CompactedRecord captures a context compaction event in the session timeline.
type CompactedRecord struct {
	Trigger      string `json:"trigger,omitempty"`
	Focus        string `json:"focus,omitempty"`
	Summary      string `json:"summary,omitempty"`
	BeforeTokens int    `json:"before_tokens,omitempty"`
	AfterTokens  int    `json:"after_tokens,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
}

// CacheBrokenRecord captures a prompt cache drop between turns in the session timeline.
type CacheBrokenRecord struct {
	PrevCached  int `json:"prev_cached"`
	CurrCached  int `json:"curr_cached"`
	InputTokens int `json:"input_tokens,omitempty"`
}

// RuleRecord captures a workspace rule auto-injected by smart matching or @rule: attachment.
type RuleRecord struct {
	Rule    string `json:"rule"`
	Trigger string `json:"trigger"` // "glob" | "tool" | "manual"
	Matched string `json:"matched,omitempty"`
	Path    string `json:"path,omitempty"`
}

// ForkRecord captures a session fork marker. The forked session records the
// source it branched from; the source session records the fork it produced.
type ForkRecord struct {
	// Direction distinguishes the two perspectives of the same fork event.
	// "forked_from" marks the forked session, "forked_into" marks the source.
	Direction string `json:"direction"`
	// SessionID is the counterpart session of the fork event: the source for
	// "forked_from" markers and the new fork for "forked_into" markers.
	SessionID string `json:"session_id"`
	// Title is the counterpart session's title at fork time.
	Title string `json:"title,omitempty"`
}

// Fork marker directions of a [ForkRecord].
const (
	ForkDirectionFrom = "forked_from"
	ForkDirectionInto = "forked_into"
)

// Turn completion statuses of a [TurnCompletedRecord].
const (
	TurnStatusDone     = "done"
	TurnStatusCanceled = "canceled"
	TurnStatusFailed   = "failed"
)

// TurnCompletedRecord summarizes a finished turn: the span from a user message
// until the agent's final answer, or until the turn was canceled or failed.
type TurnCompletedRecord struct {
	TurnID       string `json:"turn_id"`
	Status       string `json:"status"`
	ElapsedMs    int64  `json:"elapsed_ms"`
	InputTokens  int64  `json:"input_tokens,omitempty"`
	OutputTokens int64  `json:"output_tokens,omitempty"`
	CostNano     int64  `json:"cost_nano,omitempty"`
	// Unpriced reports that some calls of the turn had no pricing, so
	// CostNano is a lower bound.
	Unpriced bool `json:"unpriced,omitempty"`
	// QuotaBilled reports that every call of the turn was billed against a
	// subscription/quota window, so the turn has no meaningful dollar cost.
	QuotaBilled bool `json:"quota_billed,omitempty"`
}

// Subagent completion statuses of a [SubagentCompletedRecord].
const (
	SubagentStatusCompleted = "completed"
	SubagentStatusFailed    = "failed"
	SubagentStatusCanceled  = "canceled"
)

// SubagentCompletedRecord captures a child subagent reaching a terminal state
// (completed, failed, or canceled) in the parent session's timeline.
type SubagentCompletedRecord struct {
	SessionID  string `json:"session_id"`
	Agent      string `json:"agent"`
	Title      string `json:"title,omitempty"`
	Model      string `json:"model,omitempty"`
	ModelLabel string `json:"model_label,omitempty"`
	Status     string `json:"status"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Error      string `json:"error,omitempty"`
	Output     string `json:"output,omitempty"`
}

// TaskCompletedRecord captures a background task reaching a terminal state
// (completed, failed, or canceled) in the session's timeline.
type TaskCompletedRecord struct {
	TaskID     string     `json:"task_id"`
	Kind       string     `json:"kind,omitempty"`
	Title      string     `json:"title,omitempty"`
	Command    string     `json:"command,omitempty"`
	Status     TaskStatus `json:"status"`
	ExitCode   int        `json:"exit_code,omitempty"`
	DurationMs int64      `json:"duration_ms,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// TimelineEntry represents an append-only entry in a session's chronological timeline.
type TimelineEntry struct {
	ID                string                   `json:"id"`
	SessionID         string                   `json:"session_id"`
	Kind              TimelineKind             `json:"kind"`
	CreatedAt         time.Time                `json:"created_at"`
	Message           *Message                 `json:"message,omitempty"`
	Command           *CommandRecord           `json:"command,omitempty"`
	Model             *ModelChange             `json:"model,omitempty"`
	Effort            *EffortChange            `json:"effort,omitempty"`
	Thinking          *ThinkingChange          `json:"thinking,omitempty"`
	Agent             *AgentChange             `json:"agent,omitempty"`
	Mode              *ModeChange              `json:"mode,omitempty"`
	Permission        *PermissionRecord        `json:"permission,omitempty"`
	Question          *QuestionRecord          `json:"question,omitempty"`
	PlanReview        *PlanReviewRecord        `json:"plan_review,omitempty"`
	Compacted         *CompactedRecord         `json:"compacted,omitempty"`
	CacheBroken       *CacheBrokenRecord       `json:"cache_broken,omitempty"`
	TurnCompleted     *TurnCompletedRecord     `json:"turn_completed,omitempty"`
	Rule              *RuleRecord              `json:"rule,omitempty"`
	Forked            *ForkRecord              `json:"forked,omitempty"`
	SubagentCompleted *SubagentCompletedRecord `json:"subagent_completed,omitempty"`
	TaskCompleted     *TaskCompletedRecord     `json:"task_completed,omitempty"`
}
