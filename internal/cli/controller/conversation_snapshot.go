package controller

import (
	"slices"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (acc *conversationAccumulator) loadTimeline(entries []api.TimelineEntry, pending ...[]api.QuestionRequest) {
	var pendingQuestions []api.QuestionRequest
	if len(pending) > 0 {
		pendingQuestions = pending[0]
	}
	acc.loadTimelineSnapshot(nil, entries, pendingQuestions)
}

// loadTimelineSnapshot rebuilds the transcript from a journal timeline. When a
// session snapshot is provided, its pending permissions and live status are
// seeded before the timeline is projected: an assistant message with an
// unresolved tool call belongs to the in-flight turn, so it must stay in the
// mutable stream as running or waiting-permission instead of being marked
// interrupted and flushed to immutable scrollback, where a later status
// reconcile would duplicate it under the live spinner.
func (acc *conversationAccumulator) loadTimelineSnapshot(
	sess *api.Session,
	entries []api.TimelineEntry,
	pendingQuestions []api.QuestionRequest,
	pendingPlanReviews ...[]api.PlanReviewRequest,
) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	var planReviews []api.PlanReviewRequest
	if len(pendingPlanReviews) > 0 {
		planReviews = pendingPlanReviews[0]
	}

	// Pass 1: Process state mutations and accumulate messages
	for _, entry := range entries {
		switch entry.Kind {
		case api.TimelineKindInterrupted:
			acc.status = uistate.StreamIdle
			acc.sessionStatus = api.StatusIdle
			acc.err = nil
			acc.pendingUser = nil
			acc.clearPermissionsLocked()
			acc.clearQuestionsLocked()
			acc.clearPlanReviewsLocked()
			acc.discardDraftLocked()
		case api.TimelineKindQuestion:
			if entry.Question != nil {
				acc.recordQuestionLocked(*entry.Question)
				acc.removeQuestionLocked(entry.Question.Request.ID)
			}
		case api.TimelineKindPlanReview:
			if entry.PlanReview != nil {
				acc.removePlanReviewLocked(entry.PlanReview.Request.ID)
			}
		case api.TimelineKindPermission:
			if entry.Permission != nil {
				if entry.Permission.Review != nil && entry.Permission.Request.ToolCallID != "" {
					if acc.permissionReviews == nil {
						acc.permissionReviews = make(map[string]api.PermissionReview)
					}
					acc.permissionReviews[entry.Permission.Request.ToolCallID] = *entry.Permission.Review
				}
				reqID := entry.Permission.Request.ID
				acc.permissions = slices.DeleteFunc(acc.permissions, func(r api.PermissionRequest) bool {
					return r.ID == reqID
				})
				acc.removeSlot(permSlotID(reqID))
			}
		case api.TimelineKindMode,
			api.TimelineKindModel,
			api.TimelineKindAgent,
			api.TimelineKindEffort,
			api.TimelineKindThinking:
			acc.applyTimelineMetadata(entry)
		case api.TimelineKindMessage:
			if entry.Message != nil {
				if acc.pendingUser != nil && acc.pendingUser.ID == entry.Message.ID {
					acc.pendingUser = nil
				}
				acc.queue = slices.DeleteFunc(acc.queue, func(item api.QueueItem) bool {
					return item.ID == entry.Message.ID
				})
				_ = acc.addMessageLocked(*entry.Message)
			}
		}
	}

	if len(pendingQuestions) > 0 {
		acc.addQuestionsLocked(pendingQuestions)

		if len(acc.questions) > 0 && len(acc.permissions) == 0 {
			acc.status, acc.sessionStatus = uistate.StreamWaitingQuestion, api.StatusWaitingQuestion
		}
	}

	if len(planReviews) > 0 {
		acc.addPlanReviewsLocked(planReviews)

		if len(acc.planReviews) > 0 && len(acc.permissions) == 0 && len(acc.questions) == 0 {
			acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
		}
	}

	// Seed the live snapshot before projecting so in-flight tool calls project
	// as mutable stream state instead of interrupted scrollback history, and
	// sessions waiting solely on delegated subagents (e.g. a slash command
	// running in clean/fork context while the parent sits idle) surface their
	// delegated spinner immediately.
	if sess != nil && (sess.ID == "" || acc.sessionID == "" || sess.ID == acc.sessionID) && acc.pendingUser == nil &&
		acc.pendingCommand == "" {
		if len(sess.PendingPermissions) > 0 {
			acc.addPermissionsLocked(sess.PendingPermissions)
		}

		if len(sess.PendingPlanReviews) > 0 {
			acc.addPlanReviewsLocked(sess.PendingPlanReviews)
		}

		switch sess.Status {
		case api.StatusThinking, api.StatusGenerating, api.StatusExecuting, api.StatusCompacting:
			acc.status, acc.sessionStatus, acc.err = uistate.StreamRunning, sess.Status, nil
			acc.parentTurnActive = true
		case api.StatusWaitingPermission:
			acc.status, acc.sessionStatus, acc.err = uistate.StreamWaitingPermission, sess.Status, nil
			acc.parentTurnActive = true
		case api.StatusWaitingQuestion:
			acc.status, acc.sessionStatus, acc.err = uistate.StreamWaitingQuestion, sess.Status, nil
			acc.parentTurnActive = true
		case api.StatusWaitingPlanReview:
			acc.status, acc.sessionStatus, acc.err = uistate.StreamWaitingPlanReview, sess.Status, nil
			acc.parentTurnActive = true
		case api.StatusIdle, "":
			if hasRunningDelegatedSubagents(sess.Subagents) {
				acc.status, acc.sessionStatus, acc.err = uistate.StreamRunning, api.StatusThinking, nil
				acc.parentTurnActive = false
			}
		}
	}

	if acc.pendingUser == nil && acc.pendingCommand == "" &&
		(acc.status == uistate.StreamRunning ||
			acc.status == uistate.StreamWaitingPermission ||
			acc.status == uistate.StreamWaitingQuestion ||
			acc.status == uistate.StreamWaitingPlanReview) {
		if start := inFlightTurnStart(sess, entries); !start.IsZero() {
			acc.turnStart = start
		}
	}

	// Project history after all messages are accumulated so tool calls & responses are properly paired
	history, _ := acc.projectLocked()

	historyBySourceID := make(map[string]uistate.Message, len(history))
	for _, h := range history {
		if h.SourceID != "" {
			historyBySourceID[h.SourceID] = h
		}
	}

	// Pass 2: Flush in exact chronological timeline order
	items := make([]uistate.TranscriptItem, 0, len(entries))
	for _, entry := range entries {
		switch {
		case entry.Kind == api.TimelineKindMessage:
			if entry.Message != nil {
				if h, ok := historyBySourceID[entry.Message.ID]; ok && !acc.flushedIDs[h.ID] {
					acc.markFlushedLocked(h)
					items = append(items, uistate.TranscriptItem{
						ID:   h.ID,
						Kind: uistate.TranscriptKindMessage,
						Data: h,
					})
				}
			}
		case entry.Kind == api.TimelineKindPermission && entry.Permission != nil &&
			entry.Permission.Request.ToolName == "net" && entry.Permission.Review != nil:
			items = append(items, uistate.TranscriptItem{
				ID:   entry.ID,
				Kind: uistate.TranscriptKindTimeline,
				Data: entry,
			})
		case entry.Kind == api.TimelineKindCompacted ||
			entry.Kind == api.TimelineKindCacheBroken ||
			(entry.Kind != api.TimelineKindPermission &&
				entry.Kind != api.TimelineKindQuestion &&
				entry.Kind != api.TimelineKindPlanReview):
			items = append(items, uistate.TranscriptItem{
				ID:   entry.ID,
				Kind: uistate.TranscriptKindTimeline,
				Data: entry,
			})
		}
	}

	if acc.hooks.onTranscript != nil {
		acc.hooks.onTranscript(items...)
	}

	acc.publishLocked()
}

// ReconcileStreamStatus aligns the stream state with a session snapshot so
// attaching or switching to a session mid-turn shows the spinner and status on
// the first frame instead of waiting seconds for the next live event, and a
// stream frozen by missed events settles to the snapshot's truth. It only
// touches a stream with no locally pending state: a waiting-permission or
// waiting-question state seeded from the snapshot, or a turn the user just
// started from this client, is never overwritten. Callers invoke it after the
// timeline and pending requests are loaded.
func (acc *conversationAccumulator) ReconcileStreamStatus(sess *api.Session) {
	if sess == nil {
		return
	}
	acc.mu.Lock()
	defer acc.mu.Unlock()

	if sess.ID != "" && acc.sessionID != "" && sess.ID != acc.sessionID {
		return
	}

	if acc.pendingUser != nil || acc.pendingCommand != "" {
		return
	}

	switch acc.status {
	case uistate.StreamIdle:
		switch sess.Status {
		case api.StatusThinking, api.StatusGenerating, api.StatusExecuting, api.StatusCompacting:
			acc.status = uistate.StreamRunning
			acc.sessionStatus = sess.Status
			acc.err = nil
			acc.parentTurnActive = true
		case api.StatusIdle, "":
			if !hasRunningDelegatedSubagents(sess.Subagents) {
				return
			}
			acc.status = uistate.StreamRunning
			acc.sessionStatus = api.StatusThinking
			acc.err = nil
			acc.parentTurnActive = false
		default:
			return
		}
		acc.turnStart = inFlightTurnStart(sess, nil)
	case uistate.StreamRunning:
		// A snapshot that reports the turn over (or waiting on the user) means
		// the terminal event was missed; settle so the UI never spins forever,
		// unless the session is actively waiting on delegated child subagents.
		switch sess.Status {
		case api.StatusIdle:
			if hasRunningDelegatedSubagents(sess.Subagents) {
				acc.parentTurnActive = false
				acc.discardDraftLocked()
			} else {
				acc.status = uistate.StreamCompleted
				acc.sessionStatus = api.StatusIdle
				acc.discardDraftLocked()
			}
		case api.StatusWaitingPermission:
			acc.status = uistate.StreamWaitingPermission
			acc.sessionStatus = api.StatusWaitingPermission
		case api.StatusWaitingQuestion:
			acc.status = uistate.StreamWaitingQuestion
			acc.sessionStatus = api.StatusWaitingQuestion
		case api.StatusWaitingPlanReview:
			acc.status = uistate.StreamWaitingPlanReview
			acc.sessionStatus = api.StatusWaitingPlanReview
		default:
			acc.sessionStatus = sess.Status
			return
		}
	default:
		return
	}
	acc.publishLocked()
}

func hasRunningDelegatedSubagents(subs []api.Session) bool {
	for _, s := range subs {
		if s.Status != "" && s.Status != api.StatusIdle && uistate.IsCommandDelegatedSubagent(s) {
			return true
		}
	}

	return false
}

// inFlightTurnStart derives when the active turn began from a session snapshot
// and its persisted timeline so reattaching or switching to a running session
// preserves elapsed time instead of restarting the spinner at zero.
func inFlightTurnStart(sess *api.Session, entries []api.TimelineEntry) time.Time {
	var start time.Time

	for _, entry := range entries {
		switch entry.Kind {
		case api.TimelineKindTurnCompleted, api.TimelineKindInterrupted, api.TimelineKindCommand:
			start = time.Time{}
		case api.TimelineKindModel,
			api.TimelineKindEffort,
			api.TimelineKindThinking,
			api.TimelineKindAgent,
			api.TimelineKindMode,
			api.TimelineKindCompacted,
			api.TimelineKindForked,
			api.TimelineKindSubagentCompleted,
			api.TimelineKindTaskCompleted:
			// Idle configuration changes, finished compactions, fork markers,
			// and background completion markers sit between turns.
		default:
			if start.IsZero() {
				start = timelineEntryTime(entry)
			}
		}
	}

	if start.IsZero() && sess != nil {
		for _, sub := range sess.Subagents {
			if sub.Status != "" && sub.Status != api.StatusIdle && uistate.IsCommandDelegatedSubagent(sub) &&
				!sub.CreatedAt.IsZero() {
				if start.IsZero() || sub.CreatedAt.Before(start) {
					start = sub.CreatedAt
				}
			}
		}
	}

	if start.IsZero() && sess != nil {
		if !sess.UpdatedAt.IsZero() {
			return sess.UpdatedAt
		}

		return sess.CreatedAt
	}

	return start
}

func timelineEntryTime(entry api.TimelineEntry) time.Time {
	if !entry.CreatedAt.IsZero() {
		return entry.CreatedAt
	}

	if entry.Message != nil {
		return entry.Message.CreatedAt
	}

	return time.Time{}
}

// SeedPermissions imports pending permission requests (e.g. from session state) into the active turn.
func (acc *conversationAccumulator) SeedPermissions(requests []api.PermissionRequest) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	acc.addPermissionsLocked(requests)

	if len(acc.permissions) > 0 {
		acc.status, acc.err = uistate.StreamWaitingPermission, nil
	}
	acc.publishLocked()
}

func (acc *conversationAccumulator) reconcilePermissions(requests []api.PermissionRequest) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	for _, existing := range acc.permissions {
		if !slices.ContainsFunc(requests, func(req api.PermissionRequest) bool { return req.ID == existing.ID }) {
			acc.store.Slot.Update(kites.Bind((*uistate.SlotState).Remove, permSlotID(existing.ID)))
		}
	}
	acc.permissions = slices.DeleteFunc(acc.permissions, func(existing api.PermissionRequest) bool {
		return !slices.ContainsFunc(requests, func(req api.PermissionRequest) bool { return req.ID == existing.ID })
	})

	acc.addPermissionsLocked(requests)

	switch {
	case len(acc.permissions) > 0:
		acc.status, acc.sessionStatus, acc.err = uistate.StreamWaitingPermission, api.StatusWaitingPermission, nil
	case len(acc.questions) > 0:
		acc.status, acc.sessionStatus = uistate.StreamWaitingQuestion, api.StatusWaitingQuestion
	case len(acc.planReviews) > 0:
		acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
	case acc.status == uistate.StreamWaitingPermission:
		acc.status, acc.sessionStatus = uistate.StreamRunning, api.StatusThinking
	}
	acc.publishLocked()
}

// SeedQueue imports initial queue items (e.g. from session state) into the active conversation queue.
func (s *Controller) SeedQueue(items []api.QueueItem) {
	s.conversation.SeedQueue(items)
}

// SeedQueue imports initial queue items (e.g. from session state) into the active conversation queue.
func (acc *conversationAccumulator) SeedQueue(items []api.QueueItem) {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.queue = acc.filterActiveQueueLocked(items)
	acc.publishLocked()
}

// SeedTodos imports initial todos (e.g. from session state) into the active conversation checklist.
func (s *Controller) SeedTodos(items []api.TodoItem) {
	s.conversation.SeedTodos(items)
}

// SeedTodos imports initial todos (e.g. from session state) into the active conversation checklist.
func (acc *conversationAccumulator) SeedTodos(items []api.TodoItem) {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.todos = slices.Clone(items)
	acc.publishLocked()
}

func (acc *conversationAccumulator) SeedQuestions(requests []api.QuestionRequest) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	for _, existing := range acc.questions {
		if !slices.ContainsFunc(requests, func(r api.QuestionRequest) bool { return r.ID == existing.ID }) {
			acc.store.Slot.Update(kites.Bind((*uistate.SlotState).Remove, questionSlotID(existing.ID)))
		}
	}

	acc.questions = slices.DeleteFunc(acc.questions, func(r api.QuestionRequest) bool {
		return !slices.ContainsFunc(requests, func(req api.QuestionRequest) bool { return req.ID == r.ID })
	})
	for _, req := range requests {
		delete(acc.resolvedQuestions, req.ID)
	}
	acc.addQuestionsLocked(requests)

	if len(acc.questions) > 0 && len(acc.permissions) == 0 {
		acc.status, acc.sessionStatus = uistate.StreamWaitingQuestion, api.StatusWaitingQuestion
	} else if len(acc.questions) == 0 && acc.status == uistate.StreamWaitingQuestion {
		if len(acc.planReviews) > 0 {
			acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
		} else {
			acc.status, acc.sessionStatus = uistate.StreamRunning, api.StatusThinking
		}
	}
	acc.publishLocked()
}

func (acc *conversationAccumulator) SeedPlanReviews(requests []api.PlanReviewRequest) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	for _, existing := range acc.planReviews {
		if !slices.ContainsFunc(requests, func(r api.PlanReviewRequest) bool { return r.ID == existing.ID }) {
			acc.store.Slot.Update(kites.Bind((*uistate.SlotState).Remove, planReviewSlotID(existing.ID)))
		}
	}

	acc.planReviews = slices.DeleteFunc(acc.planReviews, func(r api.PlanReviewRequest) bool {
		return !slices.ContainsFunc(requests, func(req api.PlanReviewRequest) bool { return req.ID == r.ID })
	})
	for _, req := range requests {
		delete(acc.resolvedPlanReviews, req.ID)
	}
	acc.addPlanReviewsLocked(requests)

	if len(acc.planReviews) > 0 && len(acc.permissions) == 0 && len(acc.questions) == 0 {
		acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
	} else if len(acc.planReviews) == 0 && acc.status == uistate.StreamWaitingPlanReview {
		acc.status, acc.sessionStatus = uistate.StreamRunning, api.StatusThinking
	}
	acc.publishLocked()
}

func (acc *conversationAccumulator) addPlanReviewsLocked(requests []api.PlanReviewRequest) {
	for _, req := range requests {
		if req.ID == "" || req.ToolCallID == "" || req.Path == "" || acc.resolvedPlanReviews[req.ID] {
			continue
		}

		if acc.resolvedTools[req.ToolCallID] {
			continue
		}

		if slices.ContainsFunc(acc.planReviews, func(r api.PlanReviewRequest) bool { return r.ID == req.ID }) {
			continue
		}
		acc.planReviews = append(acc.planReviews, req)
		acc.enqueueSlot(uistate.SlotItem{
			ID:   planReviewSlotID(req.ID),
			Kind: uistate.SlotKindPlanReview,
			Data: req,
		})
	}
}

func (acc *conversationAccumulator) removePlanReviewLocked(id string) {
	if id == "" {
		return
	}

	if acc.resolvedPlanReviews == nil {
		acc.resolvedPlanReviews = make(map[string]bool)
	}
	acc.resolvedPlanReviews[id] = true
	acc.removeSlot(planReviewSlotID(id))

	acc.planReviews = slices.DeleteFunc(acc.planReviews, func(r api.PlanReviewRequest) bool { return r.ID == id })
	if len(acc.planReviews) == 0 && len(acc.permissions) == 0 && len(acc.questions) == 0 &&
		acc.status == uistate.StreamWaitingPlanReview {
		acc.status, acc.sessionStatus = uistate.StreamRunning, api.StatusThinking
	}
}

func (acc *conversationAccumulator) addQuestionsLocked(requests []api.QuestionRequest) {
	for _, req := range requests {
		if req.ID == "" || req.ToolCallID == "" || len(req.Questions) == 0 || acc.resolvedQuestions[req.ID] {
			continue
		}

		if acc.resolvedTools[req.ToolCallID] {
			continue
		}

		if slices.ContainsFunc(acc.questions, func(r api.QuestionRequest) bool { return r.ID == req.ID }) {
			continue
		}
		acc.questions = append(acc.questions, req)
		acc.enqueueSlot(uistate.SlotItem{ID: questionSlotID(req.ID), Kind: uistate.SlotKindQuestion, Data: req})
	}
}

func (acc *conversationAccumulator) recordQuestionLocked(record api.QuestionRecord) {
	if record.Request.ToolCallID == "" {
		return
	}

	if acc.questionRecords == nil {
		acc.questionRecords = make(map[string]api.QuestionRecord)
	}
	acc.questionRecords[record.Request.ToolCallID] = record
}

func (acc *conversationAccumulator) removeQuestionLocked(id string) {
	if id == "" {
		return
	}

	if acc.resolvedQuestions == nil {
		acc.resolvedQuestions = make(map[string]bool)
	}
	acc.resolvedQuestions[id] = true
	acc.removeSlot(questionSlotID(id))

	acc.questions = slices.DeleteFunc(acc.questions, func(r api.QuestionRequest) bool { return r.ID == id })
	if len(acc.questions) == 0 && len(acc.permissions) == 0 && acc.status == uistate.StreamWaitingQuestion {
		if len(acc.planReviews) > 0 {
			acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
		} else {
			acc.status, acc.sessionStatus = uistate.StreamRunning, api.StatusThinking
		}
	}
}

func (acc *conversationAccumulator) removePermission(reqID string) {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.permissions = slices.DeleteFunc(acc.permissions, func(r api.PermissionRequest) bool {
		return r.ID == reqID
	})
	acc.removeSlot(permSlotID(reqID))

	if len(acc.permissions) == 0 && acc.status == uistate.StreamWaitingPermission {
		switch {
		case len(acc.questions) > 0:
			acc.status, acc.sessionStatus = uistate.StreamWaitingQuestion, api.StatusWaitingQuestion
		case len(acc.planReviews) > 0:
			acc.status, acc.sessionStatus = uistate.StreamWaitingPlanReview, api.StatusWaitingPlanReview
		default:
			acc.status = uistate.StreamRunning
		}
	}
	acc.publishLocked()
}

func (acc *conversationAccumulator) addPermissionsLocked(requests []api.PermissionRequest) {
	for _, request := range requests {
		if request.ID == "" || request.ToolCallID == "" {
			continue
		}

		if acc.resolvedTools[request.ToolCallID] {
			continue
		}
		index := slices.IndexFunc(acc.permissions, func(existing api.PermissionRequest) bool {
			return existing.ID == request.ID
		})

		request = request.Clone()
		if index >= 0 {
			acc.permissions[index] = request
		} else {
			acc.permissions = append(acc.permissions, request)
		}
		acc.enqueueSlot(uistate.SlotItem{
			ID:   permSlotID(request.ID),
			Kind: uistate.SlotKindPermission,
			Data: request,
		})
	}
}
