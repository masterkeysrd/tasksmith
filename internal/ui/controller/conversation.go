package controller

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/ui/state"
)

// FlushStreamSnapshot returns the current StreamState snapshot.
func (s *Controller) FlushStreamSnapshot() uistate.StreamState {
	s.conversation.mu.Lock()
	defer s.conversation.mu.Unlock()
	s.conversation.flushFrameLocked()

	return s.Stream.Get()
}

// ResetStream resets StreamState to its initial empty state.
func (s *Controller) ResetStream() {
	s.conversation.reset()
	s.Stream.Reset()
}

// ApplyEvent applies an API SSE event to the active conversation stream.
func (s *Controller) ApplyEvent(event api.Event) {
	s.conversation.applyEvent(event)
}

// refreshSubagentState republishes the stream so the delegated indicator follows
// the children's status. Subagent updates mutate the session store rather than
// the conversation accumulator, so without this the spinner would keep reporting
// a delegation after the last child finished.
func (s *Controller) refreshSubagentState() {
	s.conversation.mu.Lock()
	defer s.conversation.mu.Unlock()
	s.conversation.refreshSubagentStateLocked()
}

// refreshSubagentStateLocked republishes when the number of running children has
// changed since the last publish. It must be called with acc.mu held.
func (acc *conversationAccumulator) refreshSubagentStateLocked() {
	if acc.runningSubagents == len(acc.store.Session.Get().RunningDelegatedSubagents()) {
		return
	}
	acc.publishLocked()
}

type conversationMessage struct {
	id      string
	message api.Message
	draft   bool
	done    bool
}

type conversationHooks struct {
	onTranscript       func(...uistate.TranscriptItem)
	onEnqueueSlot      func(slot uistate.SlotItem)
	onRemoveSlot       func(slotID string)
	onPublishStream    func(state uistate.StreamState)
	onUsage            func(usage api.SessionUsage)
	onQuota            func(ev api.QuotaUpdatedEvent)
	onContext          func(ctx api.ContextState)
	onSessionUpdated   func(sess api.Session)
	onTimelineMetadata func(entry api.TimelineEntry)
	onTaskUpdated      func(task api.Task)
	onError            func(title, detail string)
	onRefreshWarnings  func()
	onTurnSettled      func(at time.Time)
}

// conversationAccumulator folds TimelineEntries and SSE events into view messages,
// splitting them into a finalized prefix flushed to Transcript and a mutable suffix in StreamState.
type conversationAccumulator struct {
	store               *Controller
	mu                  sync.Mutex
	sessionID           string
	messages            []conversationMessage
	permissions         []api.PermissionRequest
	permissionReviews   map[string]api.PermissionReview
	questions           []api.QuestionRequest
	resolvedQuestions   map[string]bool
	questionRecords     map[string]api.QuestionRecord
	planReviews         []api.PlanReviewRequest
	resolvedPlanReviews map[string]bool
	status              uistate.StreamStatus
	sessionStatus       api.SessionStatus
	err                 error
	draft               int
	pendingUser         *uistate.Message
	pendingCommand      string
	pendingCommandID    string
	parentTurnActive    bool
	runningSubagents    int
	queue               []api.QueueItem
	todos               []api.TodoItem
	resolvedTools       map[string]bool
	frame               time.Duration
	lastChunk           time.Time
	timer               *time.Timer
	textBuilder         strings.Builder
	signatureBuilder    strings.Builder
	flushedIDs          map[string]bool
	flushedToolCalls    map[string]bool
	identities          map[string]string
	nextDraft           uint64
	hooks               conversationHooks

	wasStreaming bool
	turnStart    time.Time
	baseInput    int64
	baseOutput   int64
	baseCalls    int64
	callInput    int64
	callOutput   int64
}

func (acc *conversationAccumulator) appendMessage(msg uistate.Message) {
	if acc.hooks.onTranscript != nil {
		acc.hooks.onTranscript(uistate.TranscriptItem{
			ID:   msg.ID,
			Kind: uistate.TranscriptKindMessage,
			Data: msg,
		})
	}
}

func (acc *conversationAccumulator) appendTimeline(entry api.TimelineEntry) {
	if acc.hooks.onTranscript != nil {
		acc.hooks.onTranscript(uistate.TranscriptItem{
			ID:   entry.ID,
			Kind: uistate.TranscriptKindTimeline,
			Data: entry,
		})
	}
}

func (acc *conversationAccumulator) enqueueSlot(slot uistate.SlotItem) {
	if acc.hooks.onEnqueueSlot != nil {
		acc.hooks.onEnqueueSlot(slot)
	}
}

func (acc *conversationAccumulator) removeSlot(slotID string) {
	if acc.hooks.onRemoveSlot != nil {
		acc.hooks.onRemoveSlot(slotID)
	}
}

func (acc *conversationAccumulator) publishStream(state uistate.StreamState) {
	if acc.hooks.onPublishStream != nil {
		acc.hooks.onPublishStream(state)
	}
}

func (acc *conversationAccumulator) applyTimelineMetadata(entry api.TimelineEntry) {
	if acc.hooks.onTimelineMetadata != nil {
		acc.hooks.onTimelineMetadata(entry)
	}
}

func (s *Controller) newConversationAccumulator() *conversationAccumulator {
	acc := &conversationAccumulator{
		store:            s,
		draft:            -1,
		status:           uistate.StreamIdle,
		sessionStatus:    api.StatusIdle,
		resolvedTools:    make(map[string]bool),
		flushedIDs:       make(map[string]bool),
		flushedToolCalls: make(map[string]bool),
		identities:       make(map[string]string),
	}
	acc.hooks = conversationHooks{
		onTranscript:  s.AppendTranscript,
		onEnqueueSlot: kites.Action(s.Slot, (*uistate.SlotState).Enqueue),
		onRemoveSlot:  kites.Action(s.Slot, (*uistate.SlotState).Remove),
		onPublishStream: func(state uistate.StreamState) {
			s.Stream.Set(func(uistate.StreamState) uistate.StreamState { return state })
		},
		onUsage: kites.Action(s.Session, (*uistate.SessionState).SetUsage),
		onQuota: func(ev api.QuotaUpdatedEvent) {
			if ev.Error != nil {
				s.Session.Update(func(state *uistate.SessionState) {
					state.SetQuotaError(ev.Quota.Model, *ev.Error)
				})

				return
			}

			s.Session.Update(kites.Bind((*uistate.SessionState).SetQuota, ev.Quota))
		},
		onContext: func(c api.ContextState) {
			s.Session.Set(func(snapshot uistate.SessionState) uistate.SessionState {
				snapshot.Context = c
				if snapshot.Session != nil {
					snapshot.Session.Context = c
				}

				return snapshot
			})
		},
		onSessionUpdated: func(sess api.Session) {
			if acc.sessionID == "" || sess.ID == acc.sessionID {
				s.SetSession(&sess)
			} else if sess.ParentID != "" && sess.ParentID == acc.sessionID {
				s.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, sess))
				acc.refreshSubagentStateLocked()
			}
		},
		onTimelineMetadata: func(entry api.TimelineEntry) {
			switch entry.Kind {
			case api.TimelineKindMode:
				if entry.Mode != nil && entry.Mode.To != "" {
					s.Session.Update(kites.Bind((*uistate.SessionState).SetMode, entry.Mode.To))
				}
			case api.TimelineKindModel:
				if entry.Model != nil && entry.Model.To != "" {
					s.Session.Update(kites.Bind((*uistate.SessionState).SetModelInfo, uistate.ModelInfo{
						Label:    entry.Model.To,
						Thinking: s.Session.Get().Thinking,
					}))
					s.Session.Update(kites.Bind((*uistate.SessionState).SetActiveModelID, entry.Model.To))
				}
			case api.TimelineKindAgent:
				if entry.Agent != nil && entry.Agent.To != "" {
					s.Session.Update(kites.Bind((*uistate.SessionState).SetAgent, entry.Agent.To))
				}
			case api.TimelineKindThinking:
				if entry.Thinking != nil {
					s.ApplyThinkingChange(entry.Thinking.To)
				}
			case api.TimelineKindEffort:
				if entry.Effort != nil && entry.Effort.To != "" {
					s.Session.Update(kites.Bind((*uistate.SessionState).SetModelInfo, uistate.ModelInfo{
						Label:    s.Session.Get().ModelLabel,
						Thinking: entry.Effort.To,
					}))
				}
			case api.TimelineKindCompacted:
				if s.Session.Get().Session != nil {
					s.Session.Update(kites.Bind((*uistate.SessionState).SetLastActivityAt, time.Now()))
				}
			}
		},
		onTaskUpdated:     kites.Action(s.Session, (*uistate.SessionState).UpsertTask),
		onError:           s.AppendError,
		onRefreshWarnings: s.RefreshWorkspaceWarnings,
		onTurnSettled: func(at time.Time) {
			if s.Session.Get().Session != nil {
				s.Session.Update(kites.Bind((*uistate.SessionState).SetLastActivityAt, at))
			}
		},
	}

	return acc
}

func (s *Controller) newIsolatedConversationAccumulator(sessionID string) *conversationAccumulator {
	return &conversationAccumulator{
		store:            s,
		sessionID:        sessionID,
		draft:            -1,
		status:           uistate.StreamIdle,
		sessionStatus:    api.StatusIdle,
		resolvedTools:    make(map[string]bool),
		flushedIDs:       make(map[string]bool),
		flushedToolCalls: make(map[string]bool),
		identities:       make(map[string]string),
	}
}

func permSlotID(reqID string) string {
	return "perm-" + reqID
}

func questionSlotID(reqID string) string {
	return "question-" + reqID
}

func planReviewSlotID(reqID string) string {
	return "plan_review-" + reqID
}

func (acc *conversationAccumulator) clearQuestionsLocked() {
	for _, req := range acc.questions {
		acc.removeSlot(questionSlotID(req.ID))
	}
	acc.questions = nil
}

func (acc *conversationAccumulator) clearPlanReviewsLocked() {
	for _, req := range acc.planReviews {
		acc.removeSlot(planReviewSlotID(req.ID))
	}
	acc.planReviews = nil
}

func (acc *conversationAccumulator) clearPermissionsLocked() {
	for _, req := range acc.permissions {
		acc.removeSlot(permSlotID(req.ID))
	}
	acc.permissions = nil
}

func (acc *conversationAccumulator) reset() {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.sessionID = ""
	acc.messages = nil
	acc.textBuilder.Reset()
	acc.signatureBuilder.Reset()
	acc.clearPermissionsLocked()
	acc.permissionReviews = nil
	acc.clearQuestionsLocked()
	acc.resolvedQuestions = nil
	acc.questionRecords = nil
	acc.clearPlanReviewsLocked()
	acc.resolvedPlanReviews = nil
	acc.status = uistate.StreamIdle
	acc.sessionStatus = api.StatusIdle
	acc.err = nil
	acc.draft = -1
	acc.pendingUser = nil
	acc.pendingCommand = ""
	acc.pendingCommandID = ""
	acc.parentTurnActive = false
	acc.runningSubagents = 0
	acc.queue = nil
	acc.todos = nil
	acc.stopFrameLocked()
	clear(acc.resolvedTools)
	acc.flushedIDs = make(map[string]bool)
	acc.flushedToolCalls = make(map[string]bool)
	acc.identities = make(map[string]string)
	acc.nextDraft = 0
	acc.endTurnLocked()
}

// endTurnLocked clears the per-turn spinner statistics.
func (acc *conversationAccumulator) endTurnLocked() {
	acc.wasStreaming = false
	acc.parentTurnActive = false
	acc.turnStart = time.Time{}
	acc.baseInput, acc.baseOutput, acc.baseCalls = 0, 0, 0
	acc.callInput, acc.callOutput = 0, 0
}

// markParentTurnLocked records that this session produced evidence of a turn of
// its own. While a subagent runs this is what separates "the parent is working"
// from "the parent is merely waiting on its children", so the spinner can say
// which one the user is watching. The caller's own message echo is deliberately
// not evidence: a command delegated to a subagent records it before the parent
// starts any turn.
func (acc *conversationAccumulator) markParentTurnLocked() {
	acc.parentTurnActive = true
}

func (acc *conversationAccumulator) setSessionID(id string) {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.sessionID = id
}

func (acc *conversationAccumulator) promotePendingUserLocked() {
	if acc.pendingUser == nil {
		return
	}
	u := acc.pendingUser
	acc.pendingUser = nil

	var text string
	if len(u.Parts) > 0 && u.Parts[0].Text != nil {
		text = u.Parts[0].Text.Text
	}
	_ = acc.addMessageLocked(api.Message{
		ID:          u.ID,
		Role:        api.RoleUser,
		CreatedAt:   u.CreatedAt,
		Content:     []api.Block{{Type: api.BlockText, Text: text}},
		Attachments: slices.Clone(u.Attachments),
	})
}

// resolvePendingUserLocked settles an optimistic user message when a turn ends
// without the daemon ever confirming it. Commands delegated to a subagent run in
// a child session, so the invoking message is never echoed back on this session's
// stream; without this the spinner would keep running after the turn completed.
func (acc *conversationAccumulator) resolvePendingUserLocked() {
	if acc.pendingUser == nil {
		return
	}

	if acc.pendingCommandID != "" && acc.pendingUser.SourceID == acc.pendingCommandID {
		acc.pendingCommand = ""
		acc.pendingCommandID = ""
	}
	acc.promotePendingUserLocked()
}

func (acc *conversationAccumulator) messageID(sourceID, draftID string) string {
	if sourceID == "" {
		acc.nextDraft++
		return "stream:" + acc.sessionID + ":" + strconv.FormatUint(acc.nextDraft, 10)
	}

	if id, ok := acc.identities[sourceID]; ok {
		return id
	}

	if draftID == "" {
		draftID = sourceID
	}
	acc.identities[sourceID] = draftID

	return draftID
}

func (acc *conversationAccumulator) addPendingUser(id, text string, atts ...[]api.Attachment) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	var attachments []api.Attachment
	if len(atts) > 0 && len(atts[0]) > 0 {
		attachments = slices.Clone(atts[0])
	}

	if acc.status == uistate.StreamRunning ||
		acc.status == uistate.StreamWaitingPermission ||
		acc.status == uistate.StreamWaitingQuestion ||
		acc.status == uistate.StreamWaitingPlanReview {
		if !slices.ContainsFunc(acc.queue, func(item api.QueueItem) bool { return item.ID == id }) {
			acc.queue = append(acc.queue, api.QueueItem{
				ID:          id,
				Kind:        api.QueueKindMessage,
				Prompt:      text,
				Attachments: slices.Clone(attachments),
				Message: &api.Message{
					ID:          id,
					Role:        api.RoleUser,
					CreatedAt:   time.Now().UTC(),
					Attachments: slices.Clone(attachments),
					Content: []api.Block{
						{
							Type: api.BlockText,
							Text: text,
						},
					},
				},
				CreatedAt: time.Now().UTC(),
			})
		}
		acc.publishLocked()

		return
	}
	acc.status = uistate.StreamRunning
	acc.sessionStatus = api.StatusThinking
	acc.pendingUser = &uistate.Message{
		ID:          id,
		SourceID:    id,
		Role:        api.RoleUser,
		CreatedAt:   time.Now(),
		Attachments: slices.Clone(attachments),
		Parts: []uistate.MessagePart{
			{
				ID:   id + ":0",
				Type: uistate.PartText,
				Text: &uistate.TextPart{Text: text},
			},
		},
	}
	acc.publishLocked()
}

func (acc *conversationAccumulator) setPendingUserAttachments(id string, atts []api.Attachment) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	if acc.pendingUser != nil && acc.pendingUser.ID == id {
		acc.pendingUser.Attachments = slices.Clone(atts)
		acc.publishLocked()

		return
	}

	for i := range acc.queue {
		if acc.queue[i].ID == id && acc.queue[i].Message != nil {
			acc.queue[i].Attachments = slices.Clone(atts)
			acc.queue[i].Message.Attachments = slices.Clone(atts)
			acc.publishLocked()

			return
		}
	}
}

func (acc *conversationAccumulator) removeQueueItems(items []api.QueueItem) {
	if len(items) == 0 {
		return
	}

	ids := make(map[string]struct{}, len(items))
	for _, item := range items {
		if item.ID != "" {
			ids[item.ID] = struct{}{}
		}
	}

	if len(ids) == 0 {
		return
	}

	acc.mu.Lock()
	defer acc.mu.Unlock()

	before := len(acc.queue)
	acc.queue = slices.DeleteFunc(acc.queue, func(item api.QueueItem) bool {
		_, ok := ids[item.ID]
		return ok
	})

	if len(acc.queue) != before {
		acc.publishLocked()
	}
}

func (acc *conversationAccumulator) addPendingCommand(id, cmd string) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	if acc.status == uistate.StreamRunning ||
		acc.status == uistate.StreamWaitingPermission ||
		acc.status == uistate.StreamWaitingQuestion ||
		acc.status == uistate.StreamWaitingPlanReview {
		if !slices.ContainsFunc(acc.queue, func(item api.QueueItem) bool { return item.ID == id }) {
			acc.queue = append(acc.queue, api.QueueItem{
				ID:        id,
				Kind:      api.QueueKindCommand,
				Command:   cmd,
				CreatedAt: time.Now().UTC(),
			})
		}
		acc.publishLocked()

		return
	}
	acc.markParentTurnLocked()
	acc.status = uistate.StreamRunning
	acc.sessionStatus = api.StatusExecuting
	acc.pendingCommandID = id
	acc.pendingCommand = cmd
	acc.publishLocked()
}

func (acc *conversationAccumulator) filterActiveQueueLocked(items []api.QueueItem) []api.QueueItem {
	if len(items) == 0 {
		return nil
	}

	var activeUserID string
	if acc.pendingUser != nil {
		activeUserID = acc.pendingUser.ID
	}

	if acc.pendingCommandID == "" && activeUserID == "" {
		return slices.Clone(items)
	}

	filtered := make([]api.QueueItem, 0, len(items))
	for _, item := range items {
		if item.ID != "" && (item.ID == acc.pendingCommandID || item.ID == activeUserID) {
			continue
		}
		filtered = append(filtered, item)
	}

	if len(filtered) == 0 {
		return nil
	}

	return filtered
}

func (acc *conversationAccumulator) cancelPendingUser(id string, err error) {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	wasPending := false

	if acc.pendingUser != nil && acc.pendingUser.ID == id {
		acc.pendingUser = nil
		wasPending = true
	}

	if acc.pendingCommandID == id {
		acc.pendingCommand = ""
		acc.pendingCommandID = ""
		wasPending = true
	}

	acc.queue = slices.DeleteFunc(acc.queue, func(item api.QueueItem) bool {
		return item.ID == id
	})
	if wasPending {
		acc.status = uistate.StreamFailed
		acc.sessionStatus = api.StatusIdle
		acc.err = err
		acc.endTurnLocked()
	}
	acc.publishLocked()
	acc.store.AppendError("Error", err.Error())
}

func (acc *conversationAccumulator) cancelTurn() {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.status = uistate.StreamIdle
	acc.sessionStatus = api.StatusIdle
	acc.err = nil
	acc.pendingUser = nil
	acc.pendingCommand = ""
	acc.pendingCommandID = ""
	acc.queue = nil
	acc.clearPermissionsLocked()
	acc.clearQuestionsLocked()
	acc.discardDraftLocked()
	acc.publishLocked()
}

// CancelTurn resets the active turn stream state to idle and discards drafts.
func (s *Controller) CancelTurn() {
	s.conversation.cancelTurn()
}
