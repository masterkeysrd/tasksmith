package state

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

var SessionCtx = kites.NewContext(SessionState{Config: api.SessionConfig{Mode: api.ModeDefault}})

func NewSession() *kites.Store[SessionState] {
	return kites.Create(SessionCtx.Default().Initial())
}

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
	// QuotaError holds the latest sanitized quota fetch failure for the active
	// subscription-billed model. Cleared automatically when a valid reading
	// arrives or when switching away from the model.
	QuotaError *api.QuotaError

	// SandboxMode is the sandbox isolation backend the active or draft session
	// runs under ("native" or "local").
	SandboxMode api.SandboxMode

	// LastActivityAt records when the active session last settled to idle
	// (either from turn/compaction completion or from a loaded session's
	// UpdatedAt timestamp). Zero for fresh drafts.
	LastActivityAt time.Time

	// DraftGen increments each time a new draft session starts (/clear or /new)
	// so draft-surface tips rotate even when already in a draft.
	DraftGen uint64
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

func (s *SessionState) UpsertTask(task api.Task) {
	idx := slices.IndexFunc(s.Tasks, func(t api.Task) bool { return t.ID == task.ID })
	if idx < 0 {
		s.Tasks = append(s.Tasks, task)
	} else {
		s.Tasks[idx] = task
	}

	if s.Session != nil {
		s.Session.Tasks = s.Tasks
	}
}

// UseTasks subscribes a component to the active session's tasks.
func UseTasks() []api.Task {
	return UseSession(SessionState.SelectTasks)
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
// quota bucket (or latest quota fetch failure) shown in the status line.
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
	// ErrorKind is non-empty when the most recent quota fetch failed.
	ErrorKind    api.QuotaErrorKind
	ErrorMessage string
	ErrorAction  api.QuotaErrorAction
}

// UseQuota subscribes a component to the active model's bottleneck quota reading.
func UseQuota() QuotaSnapshot { return UseSession(SessionState.SelectQuotaSnapshot) }

func (s SessionState) SelectQuotaSnapshot() QuotaSnapshot {
	if !s.ModelQuotaBilled {
		return QuotaSnapshot{}
	}

	if s.QuotaError != nil && (s.Quota == nil || s.QuotaError.Kind == api.QuotaErrorAuth) {
		return QuotaSnapshot{
			ErrorKind:    s.QuotaError.Kind,
			ErrorMessage: s.QuotaError.Message,
			ErrorAction:  s.QuotaError.Action,
		}
	}

	if s.Quota == nil {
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

func (s SessionState) SelectTasks() []api.Task { return s.Tasks }

func (s SessionState) SelectSubagents() []api.Session { return s.Subagents }

func (s SessionState) SelectMode() api.PermissionMode { return s.Config.Mode }

func (s SessionState) SelectLastActivityAt() time.Time { return s.LastActivityAt }

func (s SessionState) SelectDraftGen() uint64 { return s.DraftGen }

func (s *SessionState) SetLastActivityAt(at time.Time) {
	s.LastActivityAt = at
}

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

type ModelInfo struct{ Label, Thinking string }

func (s *SessionState) SetModelInfo(info ModelInfo) {
	s.ModelLabel = info.Label
	s.Thinking = info.Thinking
	s.Ready = true
}

// SetUsage stores usage as the active session's usage when it belongs to that session.
func (s *SessionState) SetUsage(usage api.SessionUsage) {
	if s.Session != nil && s.Session.ID == usage.SessionID {
		s.Usage = usage
	}
}

// SetQuota records a quota reading for the active session's model. A reading
// for a different model is ignored, since showing another model's window would
// be a false fact. A valid reading clears any prior quota error.
func (s *SessionState) SetQuota(quota api.ModelQuota) {
	if id := s.ActiveModelID(); id != "" && quota.Model != "" && id != quota.Model {
		return
	}
	reading := quota
	s.Quota = &reading
	s.QuotaError = nil
}

// SetQuotaError records a quota fetch diagnostic for the active session's
// model. Errors for a different model are ignored. Authentication failures also
// clear any stale pre-logout reading so the status line reflects the error.
func (s *SessionState) SetQuotaError(modelID string, qe api.QuotaError) {
	if id := s.ActiveModelID(); id != "" && modelID != "" && id != modelID {
		return
	}

	copyErr := qe
	s.QuotaError = &copyErr

	if qe.Kind == api.QuotaErrorAuth {
		s.Quota = nil
	}
}

// SetActiveModelID records the identifier of the model the current label refers
// to, for updates that carry an identifier but no model description.
func (s *SessionState) SetActiveModelID(id string) {
	s.ModelID = strings.TrimSpace(id)
	if ModelIdentifier(s.Model) != s.ModelID {
		s.Model = nil
	}
}

// SetMode updates the permission mode in SessionState without syncing to the daemon.
func (s *SessionState) SetMode(mode api.PermissionMode) {
	if mode == "" {
		mode = api.ModeDefault
	}

	s.Config.Mode = mode
	if s.Session != nil {
		s.Session.Config.Mode = mode
	}
}

// SetAgent updates the active agent name in SessionState.
func (s *SessionState) SetAgent(agent string) {
	s.Config.Agent = agent
	if s.Session != nil {
		s.Session.Config.Agent = agent
	}
}

// UpsertSubagent updates an existing child subagent in SessionState by ID, or appends it.
func (s *SessionState) UpsertSubagent(sub api.Session) {
	current := s.Subagents
	found := false

	for i, existing := range current {
		if existing.ID == sub.ID {
			current[i] = sub
			found = true

			break
		}
	}

	if !found {
		current = append(current, sub)
	}

	s.Subagents = current
	if s.Session != nil {
		s.Session.Subagents = current
	}
}

// ActiveModelSupports reports whether the active (or draft) session model
// supports the requested input modality ("image", "pdf", "audio"), returning the
// model ID for notices when explicitly unsupported. Models with unknown
// modalities (nil InputModalities) report supported=true.
func (s SessionState) ActiveModelSupports(mod string) (modelID string, supported bool) {
	m := s.Model
	if s.Session != nil && s.Session.Model != nil {
		m = s.Session.Model
	}

	if m == nil {
		return s.ActiveModelID(), true
	}

	if m.Capabilities.InputModalities != nil && !slices.Contains(m.Capabilities.InputModalities, mod) {
		return m.ID, false
	}

	return m.ID, true
}

// UseRunningTasks subscribes a component to the active session's running and pending tasks.
func UseRunningTasks() []api.Task {
	return UseSession(SessionState.RunningTasks)
}

func (s SessionState) RunningTasks() []api.Task {
	all := s.Tasks
	var running []api.Task

	for _, t := range all {
		if t.Status == api.TaskStatusRunning || t.Status == api.TaskStatusPending {
			running = append(running, t)
		}
	}

	return running
}

// UseRunningSubagents subscribes a component to the active session's running subagents.
func UseRunningSubagents() []api.Session {
	return UseSession(SessionState.RunningSubagents)
}

func (s SessionState) RunningSubagents() []api.Session {
	all := s.Subagents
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
	return UseSession(SessionState.RunningDelegatedSubagents)
}

func (s SessionState) RunningDelegatedSubagents() []api.Session {
	all := s.Subagents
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
	return UseSession(SessionState.WaitingSubagents)
}

func (s SessionState) WaitingSubagents() []api.Session {
	all := s.Subagents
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

// NextPermissionMode returns the next permission mode in the cycle sequence:
// default -> accept_edits -> plan -> ask -> auto -> default.
func NextPermissionMode(current api.PermissionMode) api.PermissionMode {
	switch current {
	case "", api.ModeDefault:
		return api.ModeAcceptEdits
	case api.ModeAcceptEdits:
		return api.ModePlan
	case api.ModePlan:
		return api.ModeAsk
	case api.ModeAsk:
		return api.ModeAuto
	default:
		return api.ModeDefault
	}
}
