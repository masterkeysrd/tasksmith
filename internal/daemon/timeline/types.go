package timeline

import (
	"errors"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/ptr"
)

// Sentinel errors returned by the timeline package.
var (
	ErrInvalidConfig  = errors.New("timeline: invalid configuration")
	ErrEmptySessionID = errors.New("timeline: session ID must not be empty")
	ErrInvalidEntry   = errors.New("timeline: invalid entry")
	ErrEntryNotFound  = errors.New("timeline: entry not found")
)

// Entry is a single append-only timeline event in a session log.
type Entry struct {
	api.TimelineEntry
	Message message.Message `json:"-"`
}

// Clone returns a deep copy of the timeline entry.
func (e Entry) Clone() Entry {
	cp := e
	if e.Message != nil {
		cp.Message = message.CloneMessage(e.Message)
	}
	cp.Command = ptr.Clone(e.Command)
	cp.Model = ptr.Clone(e.Model)

	cp.Effort = ptr.Clone(e.Effort)
	if e.Thinking != nil {
		cp.Thinking = &api.ThinkingChange{
			From: ptr.Clone(e.Thinking.From),
			To:   ptr.Clone(e.Thinking.To),
		}
	}
	cp.Agent = ptr.Clone(e.Agent)

	cp.Mode = ptr.Clone(e.Mode)
	if e.Permission != nil {
		perm := *e.Permission
		perm.Request = e.Permission.Request.Clone()
		cp.Permission = &perm
	}

	if e.Question != nil {
		cp.Question = &api.QuestionRecord{
			Request:  *e.Question.Request.Clone(),
			Response: *e.Question.Response.Clone(),
		}
	}

	if e.PlanReview != nil {
		cp.PlanReview = &api.PlanReviewRecord{
			Request:  *e.PlanReview.Request.Clone(),
			Decision: *e.PlanReview.Decision.Clone(),
		}
	}
	cp.Compacted = ptr.Clone(e.Compacted)
	cp.CacheBroken = ptr.Clone(e.CacheBroken)
	cp.TurnCompleted = ptr.Clone(e.TurnCompleted)
	cp.Rule = ptr.Clone(e.Rule)
	cp.Forked = ptr.Clone(e.Forked)
	cp.SubagentCompleted = ptr.Clone(e.SubagentCompleted)
	cp.TaskCompleted = ptr.Clone(e.TaskCompleted)

	return cp
}

// NewMessageEntry creates an Entry initialized with a message.Message payload.
func NewMessageEntry(msg message.Message) *Entry {
	var id string
	if msg != nil {
		id = msg.GetID()
	}

	return &Entry{
		ID:      id,
		Kind:    api.TimelineKindMessage,
		Message: msg,
	}
}

// NewModelEntry creates an Entry initialized with a ModelChange payload.
func NewModelEntry(change api.ModelChange) *Entry {
	return &Entry{
		Kind:  api.TimelineKindModel,
		Model: &change,
	}
}

// NewEffortEntry creates an Entry initialized with an EffortChange payload.
func NewEffortEntry(change api.EffortChange) *Entry {
	return &Entry{
		Kind:   api.TimelineKindEffort,
		Effort: &change,
	}
}

// NewThinkingEntry creates an Entry initialized with a ThinkingChange payload.
func NewThinkingEntry(change api.ThinkingChange) *Entry {
	return &Entry{
		Kind: api.TimelineKindThinking,
		Thinking: &api.ThinkingChange{
			From: ptr.Clone(change.From),
			To:   ptr.Clone(change.To),
		},
	}
}

// NewAgentEntry creates an Entry initialized with an AgentChange payload.
func NewAgentEntry(change api.AgentChange) *Entry {
	return &Entry{
		Kind:  api.TimelineKindAgent,
		Agent: &change,
	}
}

// NewModeEntry creates an Entry initialized with a ModeChange payload.
func NewModeEntry(change api.ModeChange) *Entry {
	return &Entry{
		Kind: api.TimelineKindMode,
		Mode: &change,
	}
}

// NewPermissionEntry creates an Entry initialized with a PermissionRecord payload.
func NewPermissionEntry(record api.PermissionRecord) *Entry {
	return &Entry{
		Kind:       api.TimelineKindPermission,
		Permission: &record,
	}
}

// NewQuestionEntry creates an Entry initialized with a QuestionRecord payload.
func NewQuestionEntry(record api.QuestionRecord) *Entry {
	return &Entry{
		Kind:     api.TimelineKindQuestion,
		Question: &record,
	}
}

// NewPlanReviewEntry creates an Entry initialized with a PlanReviewRecord payload.
func NewPlanReviewEntry(record api.PlanReviewRecord) *Entry {
	return &Entry{
		Kind:       api.TimelineKindPlanReview,
		PlanReview: &record,
	}
}

// NewCommandEntry creates an Entry initialized with a CommandRecord payload.
func NewCommandEntry(cmd api.CommandRecord) *Entry {
	return &Entry{
		Kind:    api.TimelineKindCommand,
		Command: &cmd,
	}
}

// NewInterruptedEntry creates an Entry recording that a turn was interrupted/canceled by the user.
func NewInterruptedEntry() *Entry {
	return &Entry{
		Kind: api.TimelineKindInterrupted,
	}
}

// NewCompactedEntry creates an Entry initialized with a CompactedRecord payload.
func NewCompactedEntry(rec api.CompactedRecord) *Entry {
	return &Entry{
		Kind:      api.TimelineKindCompacted,
		Compacted: &rec,
	}
}

// NewCacheBrokenEntry creates an Entry initialized with a CacheBrokenRecord payload.
func NewCacheBrokenEntry(rec api.CacheBrokenRecord) *Entry {
	return &Entry{
		Kind:        api.TimelineKindCacheBroken,
		CacheBroken: &rec,
	}
}

// NewTurnCompletedEntry creates an Entry initialized with a TurnCompletedRecord payload.
func NewTurnCompletedEntry(rec api.TurnCompletedRecord) *Entry {
	return &Entry{
		Kind:          api.TimelineKindTurnCompleted,
		TurnCompleted: &rec,
	}
}

// NewRuleEntry creates an Entry initialized with a RuleRecord payload.
func NewRuleEntry(rec api.RuleRecord) *Entry {
	return &Entry{
		Kind: api.TimelineKindRule,
		Rule: &rec,
	}
}

// NewForkedEntry creates an Entry initialized with a ForkRecord payload.
func NewForkedEntry(rec api.ForkRecord) *Entry {
	return &Entry{
		Kind:   api.TimelineKindForked,
		Forked: &rec,
	}
}

// NewSubagentCompletedEntry creates an Entry initialized with a SubagentCompletedRecord payload.
func NewSubagentCompletedEntry(rec api.SubagentCompletedRecord) *Entry {
	return &Entry{
		Kind:              api.TimelineKindSubagentCompleted,
		SubagentCompleted: &rec,
	}
}

// NewTaskCompletedEntry creates an Entry initialized with a TaskCompletedRecord payload.
func NewTaskCompletedEntry(rec api.TaskCompletedRecord) *Entry {
	return &Entry{
		Kind:          api.TimelineKindTaskCompleted,
		TaskCompleted: &rec,
	}
}
