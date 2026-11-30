package state

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

// SessionState holds the active session and its configuration, permission mode,
// display model label, background tasks, and context window state.
type SessionState struct {
	Session    *api.Session
	Config     api.SessionConfig
	Context    api.ContextState
	Usage      api.SessionUsage
	ModelLabel string
	// ModelID is the identifier of the model ModelLabel was derived from. A
	// session with no explicit model selection still resolves to one (agent or
	// workspace default), so this is what identifies the active model when
	// Config.Model is empty or an alias.
	ModelID   string
	Model     *api.Model
	Thinking  string
	Tasks     []api.Task
	Subagents []api.Session
	Ready     bool

	// ModelQuotaBilled reports the active model is billed against a
	// subscription window rather than per token, so usage readouts show
	// remaining capacity instead of a dollar figure.
	ModelQuotaBilled bool
	// Quota is the most recent quota reading for the active model, pushed by
	// the daemon after each turn and on rate limits. nil until first known.
	Quota *api.ModelQuota

	// SandboxMode is the sandbox isolation backend the active or draft session
	// runs under ("native" or "local").
	SandboxMode api.SandboxMode
}

// ActiveModelID reports which model the session actually runs on. A draft
// session selects none explicitly — the daemon resolves it to the agent or
// workspace default — and an explicit selection may be an alias, so the
// resolved identifier takes precedence over the raw configuration values.
func (s SessionState) ActiveModelID() string {
	if id := strings.TrimSpace(s.ModelID); id != "" {
		return id
	}

	if s.Session != nil {
		if id := ModelIdentifier(s.Session.Model); id != "" {
			return id
		}

		return strings.TrimSpace(s.Session.Config.Model)
	}

	return strings.TrimSpace(s.Config.Model)
}

type ModelLabels struct {
	Full, Compact string
}

func (s SessionState) ModelLabels() ModelLabels {
	label := cmp.Or(strings.Join(strings.Fields(s.ModelLabel), " "), "default")
	if s.Model == nil && strings.TrimSpace(s.ModelID) == "" {
		return ModelLabels{label, label}
	}

	var provider string
	if s.Model != nil {
		provider = strings.Join(strings.Fields(s.Model.Provider), " ")
	}

	for _, id := range []string{s.ModelID, s.Config.Model} {
		if provider != "" {
			break
		}

		if prefix, model, ok := strings.Cut(id, "/"); ok && strings.TrimSpace(model) != "" {
			provider = strings.Join(strings.Fields(prefix), " ")
		}
	}

	if provider == "" {
		return ModelLabels{label, label}
	}

	suffix := " (" + provider + ")"
	if short, ok := strings.CutPrefix(label, provider+"/"); ok && short != "" {
		return ModelLabels{label, short}
	}

	if short, ok := strings.CutSuffix(label, suffix); ok && short != "" {
		return ModelLabels{label, short}
	}

	return ModelLabels{label + suffix, label}
}

// UseSession subscribes a component to a selection from SessionState.
func UseSession[U any](selector func(SessionState) U) U {
	return kites.UseContext(SessionCtx, selector)
}

// GetSession returns the current SessionState snapshot.
func (s *Stores) GetSession() SessionState {
	return s.Session.Get()
}

// UseContext subscribes a component to the active session's ContextState.
func UseContext() api.ContextState {
	return UseSession(func(s SessionState) api.ContextState {
		return s.Context
	})
}

// UseMode returns the active permission mode, defaulting to api.ModeDefault if unset.
func UseMode() api.PermissionMode {
	return UseSession(func(s SessionState) api.PermissionMode {
		return cmp.Or(s.Config.Mode, api.ModeDefault)
	})
}

func (state *SessionState) UpsertTask(task api.Task) {
	idx := slices.IndexFunc(state.Tasks, func(t api.Task) bool { return t.ID == task.ID })
	if idx < 0 {
		state.Tasks = append(state.Tasks, task)
	} else {
		state.Tasks[idx] = task
	}

	if state.Session != nil {
		state.Session.Tasks = state.Tasks
	}
}

// UseTasks subscribes a component to the active session's tasks.
func UseTasks() []api.Task {
	return UseSession(SessionState.SelectTasks)
}

// UseRunningTasks subscribes a component to the active session's running and pending tasks.
func UseRunningTasks() []api.Task {
	all := UseTasks()
	var running []api.Task

	for _, t := range all {
		if t.Status == api.TaskStatusRunning || t.Status == api.TaskStatusPending {
			running = append(running, t)
		}
	}

	return running
}

// UsageTotals is the comparable subset of session usage shown in the status line.
type UsageTotals struct {
	Calls         int64
	UnpricedCalls int64
	QuotaCalls    int64
	CostNano      int64
	InputTokens   int64
	OutputTokens  int64
}

// UseUsageTotals subscribes a component to the active session's usage totals.
func UseUsageTotals() UsageTotals { return UseSession(SessionState.SelectUsageTotals) }

func (s SessionState) SelectUsageTotals() UsageTotals {
	t := s.Usage.Totals

	return UsageTotals{
		Calls:         t.Calls,
		UnpricedCalls: t.UnpricedCalls,
		QuotaCalls:    t.QuotaCalls,
		CostNano:      t.CostNano,
		InputTokens:   t.Tokens.Input,
		OutputTokens:  t.Tokens.Output,
	}
}

// QuotaSnapshot is the comparable snapshot of the active model's bottleneck
// quota bucket shown in the status line.
type QuotaSnapshot struct {
	Known    bool
	BucketID string
	// RemainingPct is whole percent of the window still available (0-100).
	RemainingPct int
	Unlimited    bool
	// ResetAt is when the window refills; zero when the provider did not say.
	ResetAt time.Time
	// Account is the authenticated identity behind the window, when known.
	Account string
}

// UseQuota subscribes a component to the active model's bottleneck quota reading.
func UseQuota() QuotaSnapshot { return UseSession(SessionState.SelectQuotaSnapshot) }

func (s SessionState) SelectQuotaSnapshot() QuotaSnapshot {
	if !s.ModelQuotaBilled || s.Quota == nil {
		return QuotaSnapshot{}
	}

	bucket, ok := s.Quota.Bottleneck()
	if !ok {
		return QuotaSnapshot{}
	}

	pct := quotaPercent(bucket.RemainingFraction)
	if bucket.Unlimited {
		pct = 100
	}

	var resetAt time.Time
	if bucket.ResetAt != nil {
		resetAt = *bucket.ResetAt
	}

	return QuotaSnapshot{
		Known:        true,
		BucketID:     bucket.ID,
		RemainingPct: pct,
		Unlimited:    bucket.Unlimited,
		ResetAt:      resetAt,
		Account:      s.Quota.Account,
	}
}

// quotaPercent clamps a remaining fraction to a whole percentage.
func quotaPercent(fraction float64) int {
	pct := int(fraction * 100)
	return min(max(pct, 0), 100)
}

// SetModelInfo sets the display model label and reasoning effort.
func (s *Stores) SetModelInfo(label, thinking string) {
	s.Session.Set(func(state SessionState) SessionState {
		state.ModelLabel = label
		state.Thinking = thinking
		state.Ready = true

		return state
	})
}
func ModelIdentifier(model *api.Model) string {
	if model == nil {
		return ""
	}

	return strings.TrimSpace(model.ID)
}

// UseSubagents subscribes a component to the active session's child subagents.
func UseSubagents() []api.Session {
	return UseSession(SessionState.SelectSubagents)
}

// IsCommandDelegatedSubagent reports whether sub represents a user-invoked
// delegated slash command rather than an autonomous invoke_agent subagent.
func IsCommandDelegatedSubagent(sub api.Session) bool {
	return sub.CommandDelegated || strings.HasPrefix(strings.TrimSpace(sub.Title), "/")
}

// UseRunningSubagents subscribes a component to the active session's running subagents.
func UseRunningSubagents() []api.Session {
	all := UseSubagents()
	var running []api.Session

	for _, s := range all {
		if s.Status != "" && s.Status != api.StatusIdle {
			running = append(running, s)
		}
	}

	return running
}

// UseRunningDelegatedSubagents subscribes a component to running delegated
// slash-command subagents (excluding autonomous invoke_agent background workers).
func UseRunningDelegatedSubagents() []api.Session {
	all := UseSubagents()
	var running []api.Session

	for _, s := range all {
		if s.Status != "" && s.Status != api.StatusIdle && IsCommandDelegatedSubagent(s) {
			running = append(running, s)
		}
	}

	return running
}

// UseWaitingSubagents subscribes a component to the active session's subagents waiting for permission or a question.
func UseWaitingSubagents() []api.Session {
	all := UseSubagents()
	var waiting []api.Session

	for _, s := range all {
		if s.Status == api.StatusWaitingPermission || s.Status == api.StatusWaitingQuestion ||
			s.Status == api.StatusWaitingPlanReview ||
			len(s.PendingPermissions) > 0 ||
			len(s.PendingQuestions) > 0 ||
			len(s.PendingPlanReviews) > 0 {
			waiting = append(waiting, s)
		}
	}

	return waiting
}

func (s SessionState) SelectTasks() []api.Task { return s.Tasks }

func (s SessionState) SelectSubagents() []api.Session { return s.Subagents }

func (s SessionState) SelectMode() api.PermissionMode { return s.Config.Mode }

func (s SessionState) SubagentByID(id string) api.Session {
	if id == "" {
		return api.Session{}
	}

	for _, sub := range s.Subagents {
		if sub.ID == id {
			return sub
		}
	}

	return api.Session{}
}

func (s SessionState) SessionID() string {
	if s.Session == nil {
		return ""
	}

	return s.Session.ID
}
