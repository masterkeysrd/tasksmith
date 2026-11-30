package store

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

// Message preserves the order of its parts. ID is a stable view identity;
// SourceID is the persisted message ID.
type Message struct {
	ID          string
	SourceID    string
	Role        api.Role
	Parts       []MessagePart
	CreatedAt   time.Time
	Streaming   bool
	Attachments []api.Attachment
}

type MessagePartType string

const (
	PartThought MessagePartType = "thought"
	PartText    MessagePartType = "text"
	PartTool    MessagePartType = "tool"
	PartMedia   MessagePartType = "media"
)

// MessagePart is a tagged union. Only the field identified by Type is set.
type MessagePart struct {
	ID      string
	Type    MessagePartType
	Thought *ThoughtPart
	Text    *TextPart
	Tool    *ToolPart
	Media   *MediaPart
}

type MediaPart struct {
	BlockType api.BlockType
	Media     api.Media
}

type ThoughtPart struct {
	Text      string
	Signature string
	Streaming bool
}

type TextPart struct {
	Text string
}

type ToolStatus string

const (
	ToolReceiving         ToolStatus = "receiving"
	ToolPending           ToolStatus = "pending"
	ToolRunning           ToolStatus = "running"
	ToolWaitingPermission ToolStatus = "waiting_permission"
	ToolSucceeded         ToolStatus = "succeeded"
	ToolFailed            ToolStatus = "failed"
	ToolInterrupted       ToolStatus = "interrupted"
)

// ToolPart joins a tool call and its response by ID.
type ToolPart struct {
	ID               string
	Call             *api.ToolCall
	Response         *api.Message
	Status           ToolStatus
	Permissions      []api.PermissionRequest
	Question         *api.QuestionRecord
	PermissionReview *api.PermissionReview
}

type StreamStatus string

const (
	StreamIdle              StreamStatus = "idle"
	StreamRunning           StreamStatus = "running"
	StreamWaitingPermission StreamStatus = "waiting_permission"
	StreamWaitingQuestion   StreamStatus = "waiting_question"
	StreamWaitingPlanReview StreamStatus = "waiting_plan_review"
	StreamCompleted         StreamStatus = "completed"
	StreamFailed            StreamStatus = "failed"
)

// StreamState holds the active stream of in-flight messages and execution status.
type StreamState struct {
	Messages          *[]Message
	Streaming         bool
	WaitingPermission bool
	WaitingQuestion   bool
	WaitingPlanReview bool
	Status            api.SessionStatus
	PendingCommand    string
	Queue             *[]api.QueueItem
	Todos             *[]api.TodoItem

	// Delegated reports that this session is waiting on child subagents rather
	// than running a turn of its own, so the work shown as in flight belongs to
	// a subagent. It only applies while Streaming is true.
	Delegated bool

	// TurnFailed reports that the turn that just ended ended in failure. The
	// stream settles back to idle immediately, so without this flag a failed
	// turn and a finished one are indistinguishable after the fact, and the
	// terminal status indicators could not show the failure at all.
	TurnFailed bool

	// TurnStartedAt is when the current turn started streaming. BaseInput and
	// BaseOutput are the session's token totals at that moment, and CallInput
	// and CallOutput are the running totals of the LLM call in flight, so the
	// turn's tokens so far are (session totals - base) + call.
	TurnStartedAt time.Time
	BaseInput     int64
	BaseOutput    int64
	CallInput     int64
	CallOutput    int64
}

// UseStream subscribes a component to a comparable slice of StreamState.
func UseStream[U comparable](selector func(StreamState) U) U {
	s := Use()
	return kites.Use(s.stream, selector)
}

// GetStream returns the current StreamState snapshot.
func (s *Store) GetStream() StreamState {
	s.conversation.mu.Lock()
	defer s.conversation.mu.Unlock()
	s.conversation.flushFrameLocked()

	return s.stream.Get()
}

// UseIsStreaming reports whether an LLM turn is currently streaming.
func UseIsStreaming() bool {
	return UseStream(func(s StreamState) bool {
		return s.Streaming
	})
}

// ResetStream resets StreamState to its initial empty state.
func (s *Store) ResetStream() {
	s.conversation.reset()
	s.stream.Set(func(StreamState) StreamState {
		return StreamState{}
	})
}

// ApplyEvent applies an API SSE event to the active conversation stream.
func (s *Store) ApplyEvent(event api.Event) {
	s.conversation.applyEvent(event)
}

// refreshSubagentState republishes the stream so the delegated indicator follows
// the children's status. Subagent updates mutate the session store rather than
// the conversation accumulator, so without this the spinner would keep reporting
// a delegation after the last child finished.
func (s *Store) refreshSubagentState() {
	s.conversation.mu.Lock()
	defer s.conversation.mu.Unlock()
	s.conversation.refreshSubagentStateLocked()
}

// refreshSubagentStateLocked republishes when the number of running children has
// changed since the last publish. It must be called with acc.mu held.
func (acc *conversationAccumulator) refreshSubagentStateLocked() {
	if acc.runningSubagents == len(acc.store.GetRunningDelegatedSubagents()) {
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
	onTranscript       func(...TranscriptItem)
	onEnqueueSlot      func(slot SlotItem)
	onRemoveSlot       func(slotID string)
	onPublishStream    func(state StreamState)
	onUsage            func(usage api.SessionUsage)
	onQuota            func(quota api.ModelQuota)
	onContext          func(ctx api.ContextState)
	onSessionUpdated   func(sess api.Session)
	onTimelineMetadata func(entry api.TimelineEntry)
	onTaskUpdated      func(task api.Task)
	onError            func(title, detail string)
	onRefreshWarnings  func()
}

// conversationAccumulator folds TimelineEntries and SSE events into view messages,
// splitting them into a finalized prefix flushed to Transcript and a mutable suffix in StreamState.
type conversationAccumulator struct {
	store               *Store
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
	status              StreamStatus
	sessionStatus       api.SessionStatus
	err                 error
	draft               int
	pendingUser         *Message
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

func (acc *conversationAccumulator) appendMessage(msg Message) {
	if acc.hooks.onTranscript != nil {
		acc.hooks.onTranscript(TranscriptItem{ID: msg.ID, Kind: TranscriptKindMessage, Data: msg})
	}
}

func (acc *conversationAccumulator) appendTimeline(entry api.TimelineEntry) {
	if acc.hooks.onTranscript != nil {
		acc.hooks.onTranscript(TranscriptItem{ID: entry.ID, Kind: TranscriptKindTimeline, Data: entry})
	}
}

func (acc *conversationAccumulator) enqueueSlot(slot SlotItem) {
	if acc.hooks.onEnqueueSlot != nil {
		acc.hooks.onEnqueueSlot(slot)
	}
}

func (acc *conversationAccumulator) removeSlot(slotID string) {
	if acc.hooks.onRemoveSlot != nil {
		acc.hooks.onRemoveSlot(slotID)
	}
}

func (acc *conversationAccumulator) publishStream(state StreamState) {
	if acc.hooks.onPublishStream != nil {
		acc.hooks.onPublishStream(state)
	}
}

func (acc *conversationAccumulator) applyTimelineMetadata(entry api.TimelineEntry) {
	if acc.hooks.onTimelineMetadata != nil {
		acc.hooks.onTimelineMetadata(entry)
	}
}

func (s *Store) newConversationAccumulator() *conversationAccumulator {
	acc := &conversationAccumulator{
		store:         s,
		draft:         -1,
		status:        StreamIdle,
		sessionStatus: api.StatusIdle,
		resolvedTools: make(map[string]bool),
		flushedIDs:    make(map[string]bool),
		identities:    make(map[string]string),
	}
	acc.hooks = conversationHooks{
		onTranscript:  s.AppendTranscript,
		onEnqueueSlot: s.EnqueueSlot,
		onRemoveSlot:  s.RemoveSlot,
		onPublishStream: func(state StreamState) {
			s.stream.Set(func(StreamState) StreamState { return state })
		},
		onUsage: s.SetUsage,
		onQuota: s.SetQuota,
		onContext: func(c api.ContextState) {
			s.session.Set(func(snapshot SessionState) SessionState {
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
				s.UpsertSubagent(sess)
				acc.refreshSubagentStateLocked()
			}
		},
		onTimelineMetadata: func(entry api.TimelineEntry) {
			switch entry.Kind {
			case api.TimelineKindMode:
				if entry.Mode != nil && entry.Mode.To != "" {
					s.SetSessionMode(entry.Mode.To)
				}
			case api.TimelineKindModel:
				if entry.Model != nil && entry.Model.To != "" {
					s.SetModelInfo(entry.Model.To, s.GetSession().Thinking)
					s.SetActiveModelID(entry.Model.To)
				}
			case api.TimelineKindAgent:
				if entry.Agent != nil && entry.Agent.To != "" {
					s.SetSessionAgent(entry.Agent.To)
				}
			case api.TimelineKindThinking:
				if entry.Thinking != nil {
					s.ApplyThinkingChange(entry.Thinking.To)
				}
			case api.TimelineKindEffort:
				if entry.Effort != nil && entry.Effort.To != "" {
					s.SetModelInfo(s.GetSession().ModelLabel, entry.Effort.To)
				}
			}
		},
		onTaskUpdated:     s.UpsertTask,
		onError:           s.AppendError,
		onRefreshWarnings: s.RefreshWorkspaceWarnings,
	}

	return acc
}

func (s *Store) newIsolatedConversationAccumulator(sessionID string) *conversationAccumulator {
	return &conversationAccumulator{
		store:         s,
		sessionID:     sessionID,
		draft:         -1,
		status:        StreamIdle,
		sessionStatus: api.StatusIdle,
		resolvedTools: make(map[string]bool),
		flushedIDs:    make(map[string]bool),
		identities:    make(map[string]string),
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
	acc.status = StreamIdle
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

	if acc.status == StreamRunning || acc.status == StreamWaitingPermission || acc.status == StreamWaitingQuestion ||
		acc.status == StreamWaitingPlanReview {
		if !slices.ContainsFunc(acc.queue, func(item api.QueueItem) bool { return item.ID == id }) {
			acc.queue = append(acc.queue, api.QueueItem{
				ID:   id,
				Kind: api.QueueKindMessage,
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
	acc.status = StreamRunning
	acc.sessionStatus = api.StatusThinking
	acc.pendingUser = &Message{
		ID:          id,
		SourceID:    id,
		Role:        api.RoleUser,
		CreatedAt:   time.Now(),
		Attachments: slices.Clone(attachments),
		Parts: []MessagePart{
			{
				ID:   id + ":0",
				Type: PartText,
				Text: &TextPart{Text: text},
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
			acc.queue[i].Message.Attachments = slices.Clone(atts)
			acc.publishLocked()

			return
		}
	}
}

func (acc *conversationAccumulator) addPendingCommand(id, cmd string) {
	acc.mu.Lock()
	defer acc.mu.Unlock()

	if acc.status == StreamRunning || acc.status == StreamWaitingPermission || acc.status == StreamWaitingQuestion ||
		acc.status == StreamWaitingPlanReview {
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
	acc.status = StreamRunning
	acc.sessionStatus = api.StatusExecuting
	acc.pendingCommandID = id
	acc.pendingCommand = cmd
	acc.publishLocked()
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
		acc.status = StreamFailed
		acc.sessionStatus = api.StatusIdle
		acc.err = err
	}
	acc.publishLocked()
	acc.store.AppendError("Error", err.Error())
}

func (acc *conversationAccumulator) cancelTurn() {
	acc.mu.Lock()
	defer acc.mu.Unlock()
	acc.status = StreamIdle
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
func (s *Store) CancelTurn() {
	s.conversation.cancelTurn()
}

func GetStream() StreamState { return defaultStore.GetStream() }

func ResetStream() { defaultStore.ResetStream() }

func ApplyEvent(event api.Event) { defaultStore.ApplyEvent(event) }

func CancelTurn() { defaultStore.CancelTurn() }
