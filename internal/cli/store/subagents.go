package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
)

// SetSubagentOpener registers a callback that opens a subagent's live view.
func (s *Store) SetSubagentOpener(fn func(string)) {
	s.subagentOpenerMu.Lock()
	defer s.subagentOpenerMu.Unlock()
	s.subagentOpener = fn
}

// OpenSubagent opens the subagent live view for the specified subagent ID.
func (s *Store) OpenSubagent(subagentID string) {
	s.subagentOpenerMu.RLock()
	fn := s.subagentOpener
	s.subagentOpenerMu.RUnlock()

	if fn != nil {
		fn(subagentID)
	}
}

// UseSubagents subscribes a component to the active session's child subagents.
func UseSubagents() []api.Session {
	subs := UseSession(func(s SessionState) *[]api.Session {
		return s.Subagents
	})
	if subs == nil {
		return nil
	}

	return *subs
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

// GetSubagents returns a snapshot of child subagents for the active session.
func (s *Store) GetSubagents() []api.Session {
	st := s.GetSession()
	if st.Subagents == nil {
		return nil
	}

	return *st.Subagents
}

// GetRunningSubagents returns a snapshot of running subagents for the active session.
func (s *Store) GetRunningSubagents() []api.Session {
	all := s.GetSubagents()
	var running []api.Session

	for _, state := range all {
		if state.Status != "" && state.Status != api.StatusIdle {
			running = append(running, state)
		}
	}

	return running
}

// GetRunningDelegatedSubagents returns running delegated slash-command subagents
// (excluding autonomous invoke_agent background subagents).
func (s *Store) GetRunningDelegatedSubagents() []api.Session {
	all := s.GetSubagents()
	var running []api.Session

	for _, state := range all {
		if state.Status != "" && state.Status != api.StatusIdle && IsCommandDelegatedSubagent(state) {
			running = append(running, state)
		}
	}

	return running
}

// GetWaitingSubagents returns a snapshot of subagents waiting for permission or a question.
func (s *Store) GetWaitingSubagents() []api.Session {
	all := s.GetSubagents()
	var waiting []api.Session

	for _, state := range all {
		if state.Status == api.StatusWaitingPermission || state.Status == api.StatusWaitingQuestion ||
			state.Status == api.StatusWaitingPlanReview ||
			len(state.PendingPermissions) > 0 ||
			len(state.PendingQuestions) > 0 ||
			len(state.PendingPlanReviews) > 0 {
			waiting = append(waiting, state)
		}
	}

	return waiting
}

// UpsertSubagent updates an existing child subagent in SessionState by ID, or appends it.
func (s *Store) UpsertSubagent(sub api.Session) {
	s.session.Set(func(state SessionState) SessionState {
		var current []api.Session
		if state.Subagents != nil {
			current = make([]api.Session, len(*state.Subagents))
			copy(current, *state.Subagents)
		}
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

		state.Subagents = &current
		if state.Session != nil {
			state.Session.Subagents = current
		}

		return state
	})
}

// KillSubagent sends a cancel request to terminate an active child subagent.
func (s *Store) KillSubagent(subagentID string) error {
	subagentID = strings.TrimSpace(subagentID)
	if subagentID == "" {
		return errors.New("repl: subagent ID must not be empty")
	}
	s.sessMu.Lock()
	c := s.activeClient
	ctx := s.activeCtx
	s.sessMu.Unlock()

	if c == nil {
		return errors.New("repl: no active client")
	}

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}

	return c.Cancel(ctx, subagentID)
}

// DecideSubagentPermission submits a user decision on a pending permission request for a child subagent.
func (s *Store) DecideSubagentPermission(subagentID string, req api.PermissionRequest, dec api.PermissionDecision) {
	if req.ID == "" || subagentID == "" {
		return
	}
	dec.RequestID = req.ID
	dec.ToolCallID = req.ToolCallID

	// Optimistically remove req.ID from that subagent's PendingPermissions in SessionState
	s.session.Set(func(state SessionState) SessionState {
		if state.Subagents == nil {
			return state
		}
		subs := make([]api.Session, len(*state.Subagents))
		copy(subs, *state.Subagents)

		for i := range subs {
			if subs[i].ID == subagentID {
				subs[i].PendingPermissions = slices.DeleteFunc(
					subs[i].PendingPermissions,
					func(p api.PermissionRequest) bool {
						return p.ID == req.ID
					},
				)
				if len(subs[i].PendingPermissions) == 0 && len(subs[i].PendingQuestions) == 0 &&
					subs[i].Status == api.StatusWaitingPermission {
					subs[i].Status = api.StatusExecuting
				}

				break
			}
		}

		state.Subagents = &subs
		if state.Session != nil {
			state.Session.Subagents = subs
		}

		return state
	})

	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil {
		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, subagentID, api.SendRequest{Decision: &dec})
		if err != nil && ctx.Err() == nil {
			s.AppendError("Error", err.Error())
		}
	})
}

// SubmitSubagentQuestion submits a user answer to a pending question for a child subagent.
func (s *Store) SubmitSubagentQuestion(
	subagentID string,
	req api.QuestionRequest,
	resp api.QuestionResponse,
	done func(error),
) {
	if req.ID == "" || subagentID == "" {
		if done != nil {
			done(errors.New("repl: invalid subagent or question request"))
		}

		return
	}
	resp.RequestID = req.ID
	resp.ToolCallID = req.ToolCallID

	// Optimistically remove req.ID from that subagent's PendingQuestions in SessionState
	s.session.Set(func(state SessionState) SessionState {
		if state.Subagents == nil {
			return state
		}
		subs := make([]api.Session, len(*state.Subagents))
		copy(subs, *state.Subagents)

		for i := range subs {
			if subs[i].ID == subagentID {
				subs[i].PendingQuestions = slices.DeleteFunc(
					subs[i].PendingQuestions,
					func(q api.QuestionRequest) bool {
						return q.ID == req.ID
					},
				)
				if len(subs[i].PendingPermissions) == 0 && len(subs[i].PendingQuestions) == 0 &&
					subs[i].Status == api.StatusWaitingQuestion {
					subs[i].Status = api.StatusExecuting
				}

				break
			}
		}

		state.Subagents = &subs
		if state.Session != nil {
			state.Session.Subagents = subs
		}

		return state
	})

	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil {
		if done != nil {
			done(errors.New("repl: no active client"))
		}

		return
	}

	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, subagentID, api.SendRequest{Question: &resp})
		if done != nil {
			done(err)
		}
	})
}

func (s *Store) SubmitSubagentPlanReview(
	id string,
	req api.PlanReviewRequest,
	decision api.PlanReviewDecision,
	done func(error),
) {
	s.sessMu.Lock()
	c := s.activeClient
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()

	if c == nil || id == "" || req.ID == "" {
		if done != nil {
			done(errors.New("repl: no active client or plan review"))
		}

		return
	}
	decision.RequestID, decision.ToolCallID = req.ID, req.ToolCallID
	lc.goRun(func(ctx context.Context) {
		err := c.Send(ctx, id, api.SendRequest{PlanReview: &decision})
		if err == nil && ctx.Err() == nil {
			s.session.Set(func(state SessionState) SessionState {
				if state.Subagents == nil {
					return state
				}

				subs := slices.Clone(*state.Subagents)
				for i := range subs {
					sub := &subs[i]
					if sub.ID != id {
						continue
					}
					sub.PendingPlanReviews = slices.DeleteFunc(
						slices.Clone(sub.PendingPlanReviews),
						func(p api.PlanReviewRequest) bool {
							return p.ID == req.ID
						},
					)

					if len(sub.PendingPlanReviews) == 0 && sub.Status == api.StatusWaitingPlanReview {
						sub.Status = api.StatusExecuting
					}

					state.Subagents = &subs
					if state.Session != nil {
						parent := *state.Session
						parent.Subagents = subs
						state.Session = &parent
					}

					break
				}

				return state
			})
		}

		if done != nil {
			done(err)
		}
	})
}

func (s *SubagentConversation) PendingPlanReviews() []api.PlanReviewRequest {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return slices.Clone(s.acc.planReviews)
}

func (s *SubagentConversation) RemovePlanReview(id string) {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	s.acc.removePlanReviewLocked(id)
}

// SubagentConversation maintains an isolated conversation stream for a subagent session.
type SubagentConversation struct {
	acc     *conversationAccumulator
	history []Message
}

// NewSubagentConversation creates an isolated accumulator for tracking a subagent session's live timeline and events.
func (s *Store) NewSubagentConversation(sessionID string) *SubagentConversation {
	state := &SubagentConversation{acc: s.newIsolatedConversationAccumulator(sessionID)}
	state.acc.hooks.onTranscript = func(items ...TranscriptItem) {
		for _, item := range items {
			if msg, ok := item.Data.(Message); ok {
				state.history = append(state.history, msg)
			}
		}
	}

	return state
}

// LoadTimeline initializes or updates the conversation history from timeline entries.
func (s *SubagentConversation) LoadTimeline(entries []api.TimelineEntry, pending ...[]api.QuestionRequest) {
	s.acc.loadTimeline(entries, pending...)
}

// LoadTimelineSnapshot hydrates the subagent conversation from its session snapshot and persisted timeline.
func (s *SubagentConversation) LoadTimelineSnapshot(
	sess *api.Session,
	entries []api.TimelineEntry,
	pendingQuestions []api.QuestionRequest,
) {
	s.acc.loadTimelineSnapshot(sess, entries, pendingQuestions)
}

// ReconcileStreamStatus aligns the subagent stream state with its session snapshot.
func (s *SubagentConversation) ReconcileStreamStatus(sess *api.Session) {
	s.acc.ReconcileStreamStatus(sess)
}

// SeedPermissions imports pending permission requests into the subagent conversation.
func (s *SubagentConversation) SeedPermissions(requests []api.PermissionRequest) {
	s.acc.SeedPermissions(requests)
}

// RemovePermission removes a resolved permission request by ID from the subagent conversation.
func (s *SubagentConversation) RemovePermission(reqID string) {
	s.acc.removePermission(reqID)
}

// RemoveQuestion removes a resolved question request by ID from the subagent conversation.
func (s *SubagentConversation) RemoveQuestion(reqID string) {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	s.acc.removeQuestionLocked(reqID)
	s.acc.publishLocked()
}

// ApplyEvent processes a live SSE event for this subagent session.
func (s *SubagentConversation) ApplyEvent(event api.Event) {
	s.acc.applyEvent(event)
}

// Messages returns all projected messages (finalized history + live stream) in chronological order.
func (s *SubagentConversation) Messages() []Message {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	history, streamMsgs := s.acc.projectLocked()
	all := make([]Message, 0, len(s.history)+len(history)+len(streamMsgs))
	all = append(all, s.history...)
	all = append(all, history...)
	all = append(all, streamMsgs...)

	return all
}

// SessionStatus returns the current execution status of the subagent.
func (s *SubagentConversation) SessionStatus() api.SessionStatus {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return s.acc.sessionStatus
}

// IsStreaming reports whether an LLM turn is currently streaming.
func (s *SubagentConversation) IsStreaming() bool {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return s.acc.status == StreamRunning ||
		s.acc.status == StreamWaitingPermission ||
		s.acc.status == StreamWaitingQuestion ||
		s.acc.status == StreamWaitingPlanReview ||
		s.acc.pendingUser != nil ||
		(s.acc.draft >= 0 &&
			s.acc.status != StreamIdle &&
			s.acc.status != StreamCompleted &&
			s.acc.status != StreamFailed)
}

// Todos returns a snapshot of active checklist items for the subagent.
func (s *SubagentConversation) Todos() []api.TodoItem {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return slices.Clone(s.acc.todos)
}

// TurnStats returns the start time, input tokens, and output tokens for the current turn.
func (s *SubagentConversation) TurnStats() (startedAt time.Time, input int64, output int64) {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return s.acc.turnStart, s.acc.callInput, s.acc.callOutput
}

// PendingPermissions returns the pending permission requests for this subagent.
func (s *SubagentConversation) PendingPermissions() []api.PermissionRequest {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return slices.Clone(s.acc.permissions)
}

// PendingQuestions returns the pending questions for this subagent.
func (s *SubagentConversation) PendingQuestions() []api.QuestionRequest {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()

	return slices.Clone(s.acc.questions)
}

func SetSubagentOpener(fn func(string)) { defaultStore.SetSubagentOpener(fn) }

func OpenSubagent(subagentID string) { defaultStore.OpenSubagent(subagentID) }

func GetSubagents() []api.Session { return defaultStore.GetSubagents() }

func GetRunningSubagents() []api.Session { return defaultStore.GetRunningSubagents() }

func GetRunningDelegatedSubagents() []api.Session { return defaultStore.GetRunningDelegatedSubagents() }

func GetWaitingSubagents() []api.Session { return defaultStore.GetWaitingSubagents() }

func UpsertSubagent(sub api.Session) { defaultStore.UpsertSubagent(sub) }

func KillSubagent(subagentID string) error { return defaultStore.KillSubagent(subagentID) }

func DecideSubagentPermission(subagentID string, req api.PermissionRequest, dec api.PermissionDecision) {
	defaultStore.DecideSubagentPermission(subagentID, req, dec)
}

func SubmitSubagentQuestion(subagentID string, req api.QuestionRequest, resp api.QuestionResponse, done func(error)) {
	defaultStore.SubmitSubagentQuestion(subagentID, req, resp, done)
}

func SubmitSubagentPlanReview(id string, req api.PlanReviewRequest, decision api.PlanReviewDecision, done func(error)) {
	defaultStore.SubmitSubagentPlanReview(id, req, decision, done)
}

func NewSubagentConversation(sessionID string) *SubagentConversation {
	return defaultStore.NewSubagentConversation(sessionID)
}
