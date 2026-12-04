package state

import (
	"encoding/json"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

var StreamCtx = kites.NewContext(StreamState{})

func NewStream() *kites.Store[StreamState] {
	return kites.Create(StreamCtx.Default().Initial())
}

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

type MessagePartKind string

const (
	PartThought MessagePartKind = "thought"
	PartText    MessagePartKind = "text"
	PartTool    MessagePartKind = "tool"
	PartMedia   MessagePartKind = "media"
)

// MessagePart is a tagged union. Only the field identified by Type is set.
type MessagePart struct {
	ID      string
	Type    MessagePartKind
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
	Text        string
	Annotations []api.Annotation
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

// Input decodes the tool call's arguments into T.
func (t ToolPart) Input[T any]() T {
	var input T

	if t.Call != nil && len(t.Call.Args) > 0 {
		if data, err := json.Marshal(t.Call.Args); err == nil {
			_ = json.Unmarshal(data, &input)
		}
	}

	return input
}

// Output decodes the tool response's structured content into T.
func (t ToolPart) Output[T any]() T {
	var output T
	if t.Response != nil && len(t.Response.StructuredContent) > 0 {
		_ = json.Unmarshal(t.Response.StructuredContent, &output)
	}

	return output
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
	Messages          []Message
	Streaming         bool
	WaitingPermission bool
	WaitingQuestion   bool
	WaitingPlanReview bool
	Status            api.SessionStatus
	PendingCommand    string
	Queue             []api.QueueItem
	Todos             []api.TodoItem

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

// UseStream subscribes a component to a selection from StreamState.
func UseStream[U any](selector func(StreamState) U) U {
	return kites.UseContext(StreamCtx, selector)
}

// UseIsStreaming reports whether an LLM turn is currently streaming.
func UseIsStreaming() bool {
	return UseStream(StreamState.IsActive)
}

func (s StreamState) SelectMessages() []Message { return s.Messages }

func (s StreamState) SelectQueue() []api.QueueItem { return s.Queue }

func (s StreamState) SelectTodos() []api.TodoItem { return s.Todos }

func (s StreamState) IsActive() bool { return s.Streaming }
