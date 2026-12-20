package api

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"
)

// ContextBreakdown categorizes token usage within the context window.
type ContextBreakdown struct {
	SystemPrompt   int `json:"system_prompt"`
	ContextFiles   int `json:"context_files,omitempty"`
	SystemTools    int `json:"system_tools,omitempty"`
	CustomTools    int `json:"custom_tools,omitempty"`
	MCPTools       int `json:"mcp_tools,omitempty"`
	Skills         int `json:"skills,omitempty"`
	Rules          int `json:"rules,omitempty"`
	Subagents      int `json:"subagents,omitempty"`
	Summary        int `json:"summary,omitempty"`
	UserMessages   int `json:"user_messages,omitempty"`
	AgentResponses int `json:"agent_responses,omitempty"`
	ToolCalls      int `json:"tool_calls,omitempty"`
}

// ContextState tracks token usage, limits, and breakdown for a session context window.
type ContextState struct {
	UsedTokens    int              `json:"used_tokens"`
	MaxTokens     int              `json:"max_tokens"`
	OutputLimit   int              `json:"output_limit,omitempty"`
	ReserveTokens int              `json:"reserve_tokens"`
	TriggerTokens int              `json:"trigger_tokens"`
	FreeTokens    int              `json:"free_tokens"`
	Breakdown     ContextBreakdown `json:"breakdown"`
	InputTokens   int              `json:"input_tokens,omitempty"`
	OutputTokens  int              `json:"output_tokens,omitempty"`
	CachedTokens  int              `json:"cached_tokens,omitempty"`
	Compactions   int              `json:"compactions,omitempty"`
	LastCompacted time.Time        `json:"last_compacted,omitzero"`
}

// SessionStatus describes the live execution state of a session.
type SessionStatus string

const (
	StatusIdle              SessionStatus = "idle"
	StatusThinking          SessionStatus = "thinking"
	StatusGenerating        SessionStatus = "generating"
	StatusExecuting         SessionStatus = "executing"
	StatusCompacting        SessionStatus = "compacting"
	StatusWaitingPermission SessionStatus = "waiting_permission"
	StatusWaitingQuestion   SessionStatus = "waiting_question"
	StatusWaitingPlanReview SessionStatus = "waiting_plan_review"
)

// SessionConfig holds configurable runtime settings for a [Session].
type SessionConfig struct {
	Agent    string           `json:"agent,omitempty"`
	Model    string           `json:"model,omitempty"`
	Thinking *ThinkingSetting `json:"thinking,omitempty"`
	Mode     PermissionMode   `json:"mode,omitempty"`
	// Sandbox requests a sandbox isolation backend for the session:
	// "native" (OS kernel sandboxes) or "local" (in-process confinement).
	// Empty applies the default (native when the host provides a kernel
	// backend, local otherwise). The backend is fixed at session creation;
	// the effective mode is reported on Session.SandboxMode.
	Sandbox SandboxMode `json:"sandbox,omitempty"`
}

// TaskStatus describes the operational state of a background task.
type TaskStatus string

const (
	TaskStatusPending   TaskStatus = "pending"
	TaskStatusRunning   TaskStatus = "running"
	TaskStatusCompleted TaskStatus = "completed"
	TaskStatusFailed    TaskStatus = "failed"
	TaskStatusCanceled  TaskStatus = "canceled"
)

// Task describes a background task running or finished within a session.
type Task struct {
	ID           string     `json:"id"`
	Kind         string     `json:"kind"`
	Title        string     `json:"title"`
	Command      string     `json:"command,omitempty"`
	Status       TaskStatus `json:"status"`
	ExitCode     int        `json:"exit_code"`
	Error        string     `json:"error,omitempty"`
	LogPath      string     `json:"log_path,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   time.Time  `json:"finished_at,omitzero"`
	DurationMs   int64      `json:"duration_ms"`
	Backgrounded bool       `json:"backgrounded"`
}

// TasksResponse returns the list of background tasks in a session.
type TasksResponse struct {
	Tasks []Task `json:"tasks"`
}

type QueueKind string

const (
	QueueKindMessage  QueueKind = "message"
	QueueKindCommand  QueueKind = "command"
	QueueKindCompact  QueueKind = "compact"
	QueueKindTask     QueueKind = "task"
	QueueKindSubagent QueueKind = "subagent"
)

type QueueItem struct {
	ID          string          `json:"id"`
	Kind        QueueKind       `json:"kind"`
	Message     *Message        `json:"message,omitempty"`
	Prompt      string          `json:"prompt,omitempty"`
	Attachments []Attachment    `json:"attachments,omitempty"`
	Command     string          `json:"command,omitempty"`
	Compact     *CompactRequest `json:"compact,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// PopQueueResponse is the response payload for POST /v1/sessions/{id}/queue/pop.
type PopQueueResponse struct {
	Items []QueueItem `json:"items,omitempty"`
}

type QuestionType string

const (
	QuestionTypeSingle  QuestionType = "single"
	QuestionTypeMulti   QuestionType = "multi"
	QuestionTypeText    QuestionType = "text"
	QuestionTypeConfirm QuestionType = "confirm"
)

// PlanReviewRequest carries the plan document path and Markdown preview for
// exit_plan_mode user review prompts.
type PlanReviewRequest struct {
	ID         string `json:"id"`
	ToolCallID string `json:"tool_call_id"`
	Path       string `json:"path"`
	Content    string `json:"content,omitempty"`
}

// Clone returns a deep copy of PlanReviewRequest.
func (r *PlanReviewRequest) Clone() *PlanReviewRequest {
	if r == nil {
		return nil
	}
	cp := *r

	return &cp
}

// PlanReviewDecision carries the user's approval decision or keep-planning
// feedback for a pending PlanReviewRequest.
type PlanReviewDecision struct {
	RequestID  string         `json:"request_id,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Approved   bool           `json:"approved"`
	Mode       PermissionMode `json:"mode,omitempty"`
	Feedback   string         `json:"feedback,omitempty"`
	Canceled   bool           `json:"canceled,omitempty"`
}

// Clone returns a deep copy of PlanReviewDecision.
func (d *PlanReviewDecision) Clone() *PlanReviewDecision {
	if d == nil {
		return nil
	}
	cp := *d

	return &cp
}

type QuestionRequest struct {
	ID          string     `json:"id"`
	ToolCallID  string     `json:"tool_call_id"`
	Title       string     `json:"title,omitempty"`
	Description string     `json:"description,omitempty"`
	Questions   []Question `json:"questions"`
}

// Clone returns a deep copy of QuestionRequest with cloned slices.
func (r *QuestionRequest) Clone() *QuestionRequest {
	if r == nil {
		return nil
	}

	cp := &QuestionRequest{
		ID:          r.ID,
		ToolCallID:  r.ToolCallID,
		Title:       r.Title,
		Description: r.Description,
		Questions:   make([]Question, len(r.Questions)),
	}
	for i, q := range r.Questions {
		o := make([]QuestionOption, len(q.Options))
		copy(o, q.Options)
		cp.Questions[i] = Question{
			Type:        q.Type,
			Question:    q.Question,
			Description: q.Description,
			Label:       q.Label,
			Options:     o,
		}
	}

	return cp
}

type QuestionResponse struct {
	RequestID  string           `json:"request_id"`
	ToolCallID string           `json:"tool_call_id"`
	Canceled   bool             `json:"canceled,omitempty"`
	Answers    []QuestionAnswer `json:"answers,omitempty"`
}

// Clone returns a deep copy of QuestionResponse with cloned slices.
func (r *QuestionResponse) Clone() *QuestionResponse {
	if r == nil {
		return nil
	}

	cp := &QuestionResponse{
		RequestID:  r.RequestID,
		ToolCallID: r.ToolCallID,
		Canceled:   r.Canceled,
		Answers:    make([]QuestionAnswer, len(r.Answers)),
	}
	for i, a := range r.Answers {
		var confirmed *bool

		if a.Confirmed != nil {
			v := *a.Confirmed
			confirmed = &v
		}
		cp.Answers[i] = QuestionAnswer{
			Question:  a.Question,
			Selected:  slices.Clone(a.Selected),
			Text:      a.Text,
			Confirmed: confirmed,
		}
	}

	return cp
}

type SessionDiagnostic struct {
	Code    string `json:"code"`
	Setting string `json:"setting"`
	Message string `json:"message"`
}

// Session represents a persistent conversational session managed by the daemon.
type Session struct {
	ID                 string              `json:"id"`
	Title              string              `json:"title"`
	Config             SessionConfig       `json:"config"`
	Model              *Model              `json:"model,omitempty"`
	Diagnostics        []SessionDiagnostic `json:"diagnostics,omitempty"`
	Status             SessionStatus       `json:"status"`
	Context            ContextState        `json:"context"`
	PendingPermissions []PermissionRequest `json:"pending_permissions,omitempty"`
	PendingQuestions   []QuestionRequest   `json:"pending_questions,omitempty"`
	PendingPlanReviews []PlanReviewRequest `json:"pending_plan_reviews,omitempty"`
	Tasks              []Task              `json:"tasks,omitempty"`
	Todos              []TodoItem          `json:"todos,omitempty"`
	Queue              []QueueItem         `json:"queue,omitempty"`
	ParentID           string              `json:"parent_id,omitempty"`
	// CommandDelegated reports that this child session executes a user-invoked
	// delegated slash command (as opposed to an autonomous invoke_agent worker),
	// so parent turn cancellation (Esc) cancels it alongside the parent turn.
	CommandDelegated bool `json:"command_delegated,omitempty"`
	// ForkedFrom records the session ID this session was forked from. It is
	// provenance only: a fork is a top-level thread and never appears in the
	// source session's subagent tree.
	ForkedFrom string    `json:"forked_from,omitempty"`
	WorkDir    string    `json:"work_dir,omitempty"`
	Subagents  []Session `json:"subagents,omitempty"`
	Activity   string    `json:"activity,omitempty"`
	// SandboxMode reports the effective sandbox isolation backend this
	// session enforces ("native" or "local").
	SandboxMode SandboxMode `json:"sandbox_mode,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// CreateSessionRequest holds optional parameters for creating a new session.
//
// ID is optional. When set it must be a canonical lowercase UUIDv7 and makes
// the request idempotent: creating an ID that already exists returns the
// existing session when every supplied field matches, and fails with a
// conflict otherwise.
type CreateSessionRequest struct {
	ID     string        `json:"id,omitempty"`
	Title  string        `json:"title,omitempty"`
	Config SessionConfig `json:"config"`
}

// PreviewSessionRequest holds parameters for previewing draft session resolution.
type PreviewSessionRequest struct {
	Config SessionConfig `json:"config"`
}

// SessionPreview holds resolved model, configuration, and diagnostics for a draft session.
type SessionPreview struct {
	Config      SessionConfig       `json:"config"`
	Model       *Model              `json:"model,omitempty"`
	Diagnostics []SessionDiagnostic `json:"diagnostics,omitempty"`
}

// UpdateSessionRequest holds optional fields to update on an existing session.
type UpdateSessionRequest struct {
	Title  string        `json:"title,omitempty"`
	Config SessionConfig `json:"config"`
	Force  bool          `json:"force,omitempty"`
}

// ForkSessionRequest holds optional parameters for forking a session. An empty
// Title derives one from the source session's title.
type ForkSessionRequest struct {
	Title string `json:"title,omitempty"`
}

// Role identifies the author of a conversation message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	RoleSystem    Role = "system"
)

// BlockType discriminates the content kind of a [Block].
type BlockType string

const (
	BlockText      BlockType = "text"
	BlockReasoning BlockType = "reasoning"
	BlockToolCall  BlockType = "tool_call"
	BlockImage     BlockType = "image"
	BlockDocument  BlockType = "document"
	BlockAudio     BlockType = "audio"
	BlockVideo     BlockType = "video"
)

// Media describes a content-addressed media payload stored under
// <session-dir>/media and identified by SHA256. Raw binary or base64 bytes are
// never persisted in checkpoints, timelines, or event frames.
//
// The optional ID, Transcript, Thought, FileID, and URL fields carry provider
// metadata: ID correlates streamed audio chunks and OpenAI replay, Transcript
// is the assistant audio transcript, Thought marks interim thought media,
// FileID is a provider-uploaded file reference, and URL is a remote media URI.
//
// Source and Path are set only for images the agent produced rather than read
// or received: Source is [MediaSourceGenerated] or [MediaSourceTool], and Path
// is the file the daemon saved the image to, filled in when a response is built
// and never persisted. DisplayName is that file's name. Media viewed with the
// view tool and user uploads leave Source and Path empty.
type Media struct {
	SHA256      string `json:"sha256"`
	MIMEType    string `json:"mime_type"`
	ByteSize    int64  `json:"byte_size"`
	DisplayName string `json:"display_name,omitempty"`
	Pages       string `json:"pages,omitempty"`
	ID          string `json:"id,omitempty"`
	Transcript  string `json:"transcript,omitempty"`
	Thought     bool   `json:"thought,omitempty"`
	FileID      string `json:"file_id,omitempty"`
	URL         string `json:"url,omitempty"`
	Source      string `json:"source,omitempty"`
	Path        string `json:"path,omitempty"`
}

// Values of [Media].Source.
const (
	// MediaSourceGenerated marks an image produced by the model itself.
	MediaSourceGenerated = "generated"
	// MediaSourceTool marks an image returned by an MCP or custom tool.
	MediaSourceTool = "tool"
)

// Extras keys persisted inside loom media block Extras maps so checkpoints and
// timelines never store raw binary or base64 payloads.
const (
	MediaExtraSHA256      = "tasksmith.media.sha256"
	MediaExtraByteSize    = "tasksmith.media.byte_size"
	MediaExtraDisplayName = "tasksmith.media.display_name"
	MediaExtraPages       = "tasksmith.media.pages"
	MediaExtraSource      = "tasksmith.media.source"
)

// Extras keys written by providers that checkpoints must keep intact.
const (
	MediaExtraThought = "thought"
)

// ToolCall represents a structured tool invocation block within an assistant message.
type ToolCall struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type AnnotationKind string

const AnnotationCitation AnnotationKind = "citation"

type CitationSpan struct {
	StartByte int `json:"start_byte"`
	EndByte   int `json:"end_byte"`
}

type Annotation struct {
	Type   AnnotationKind `json:"type"`
	URL    string         `json:"url,omitempty"`
	Title  string         `json:"title,omitempty"`
	Span   *CitationSpan  `json:"span,omitempty"`
	Fields map[string]any `json:"fields,omitempty"`
}

func CloneAnnotations(anns []Annotation) []Annotation {
	out := slices.Clone(anns)
	for i, ann := range anns {
		if ann.Span != nil {
			span := *ann.Span
			out[i].Span = &span
		}

		if ann.Fields != nil {
			out[i].Fields, _ = reflect.TypeAssert[map[string]any](cloneFieldValue(reflect.ValueOf(ann.Fields)))
		}
	}

	return out
}

func cloneFieldValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			return cloneFieldValue(v.Elem())
		}
	case reflect.Map:
		if v.IsNil() {
			return v
		}

		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), cloneFieldValue(it.Value()))
		}

		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}

		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(cloneFieldValue(v.Index(i)))
		}

		return out
	}

	return v
}

func UniqueCitations(anns []Annotation) []Annotation {
	var out []Annotation

	seen := make(map[string]int)

	for _, ann := range anns {
		ann.URL = strings.TrimSpace(ann.URL)
		if ann.Type != AnnotationCitation || ann.URL == "" {
			continue
		}

		ann.Title = strings.TrimSpace(ann.Title)
		if i, ok := seen[ann.URL]; ok {
			if out[i].Title == "" {
				out[i].Title = ann.Title
			}

			continue
		}

		seen[ann.URL] = len(out)
		out = append(out, ann)
	}

	return CloneAnnotations(out)
}

// Block represents a single typed unit of message content.
type Block struct {
	Annotations []Annotation `json:"annotations,omitempty"`
	Type        BlockType    `json:"type"`
	Text        string       `json:"text,omitempty"`
	Signature   string       `json:"signature,omitempty"`
	ToolCall    *ToolCall    `json:"tool_call,omitempty"`
	Media       *Media       `json:"media,omitempty"`
}

// Message represents a persisted turn in a session's UI conversation history.
type Message struct {
	ID                string          `json:"id"`
	Role              Role            `json:"role"`
	Content           []Block         `json:"content,omitempty"`
	StructuredContent json.RawMessage `json:"structured_content,omitempty"`
	ToolCallID        string          `json:"tool_call_id,omitempty"`
	Name              string          `json:"name,omitempty"`
	IsError           bool            `json:"is_error,omitempty"`
	CreatedAt         time.Time       `json:"created_at,omitzero"`
	Attachments       []Attachment    `json:"attachments,omitempty"`
	// PermissionReview carries the decision-model review receipt when a
	// risky tool plan was auto-approved once in auto mode.
	PermissionReview *PermissionReview `json:"permission_review,omitempty"`
}

// Chunk represents an incremental streaming assistant delta.
type Chunk struct {
	ID      string  `json:"id"`
	Content []Block `json:"content,omitempty"`
	Done    bool    `json:"done,omitempty"`
	// Usage is the cumulative input and output token count of the LLM call
	// this chunk belongs to, when the provider reported it. Each chunk
	// carries the running total, not a delta.
	Usage *ChunkUsage `json:"usage,omitempty"`
}

// ChunkUsage is the cumulative token usage of an in-flight LLM call.
type ChunkUsage struct {
	Input  int `json:"input,omitempty"`
	Output int `json:"output,omitempty"`
}

// CompactRequest specifies optional focus parameters for manual context compaction.
type CompactRequest struct {
	Focus string `json:"focus,omitempty"`
}

// SendRequest specifies the user message payload or permission decision to submit to the session.
type SendRequest struct {
	ID          string              `json:"id,omitempty"`
	Content     string              `json:"content,omitempty"`
	Blocks      []Block             `json:"blocks,omitempty"`
	Command     string              `json:"command,omitempty"`
	Decision    *PermissionDecision `json:"decision,omitempty"`
	Question    *QuestionResponse   `json:"question,omitempty"`
	PlanReview  *PlanReviewDecision `json:"plan_review,omitempty"`
	Compact     *CompactRequest     `json:"compact,omitempty"`
	Attachments []Attachment        `json:"attachments,omitempty"`
}

// PermissionMode controls the session-wide tool approval policy.
type PermissionMode string

const (
	ModeDefault     PermissionMode = "default"
	ModeAcceptEdits PermissionMode = "accept_edits"
	ModePlan        PermissionMode = "plan"
	ModeAsk         PermissionMode = "ask"
	ModeAuto        PermissionMode = "auto"
)

func (m PermissionMode) String() string {
	return string(m)
}

func (m PermissionMode) IsValid() bool {
	switch m {
	case ModeDefault, ModeAcceptEdits, ModePlan, ModeAsk, ModeAuto:
		return true
	default:
		return false
	}
}

// TodoStatus describes the completion status of a task checklist item.
type TodoStatus string

const (
	TodoStatusPending    TodoStatus = "pending"
	TodoStatusInProgress TodoStatus = "in_progress"
	TodoStatusCompleted  TodoStatus = "completed"
)

func (s TodoStatus) IsValid() bool {
	switch s {
	case TodoStatusPending, TodoStatusInProgress, TodoStatusCompleted:
		return true
	default:
		return false
	}
}

// DecisionKind represents a user's approval or rejection choice for a permission request.
type DecisionKind string

const (
	DecisionAllowOnce    DecisionKind = "allow_once"
	DecisionAllowSession DecisionKind = "allow_session"
	DecisionReject       DecisionKind = "reject"
)

// PermissionRequest describes a pending tool operation awaiting user approval.
type PermissionRequest struct {
	ID            string      `json:"id"`
	ToolCallID    string      `json:"tool_call_id"`
	ToolName      string      `json:"tool_name"`
	Action        ActionType  `json:"action"`
	Safety        SafetyLevel `json:"safety"`
	Target        string      `json:"target,omitempty"`
	Summary       string      `json:"summary"`
	Diff          string      `json:"diff,omitempty"`
	GrantPatterns []string    `json:"grant_patterns,omitempty"`
	// Unsandboxed marks a request whose approved execution runs directly on
	// the host instead of inside the kernel sandbox; clients must surface
	// this unmistakably before the user can approve.
	Unsandboxed bool `json:"unsandboxed,omitempty"`
	// BypassSandbox distinguishes an explicit kernel-bypass retry (which is
	// approved through the tool_unsandboxed(...) rule namespace) from a
	// trusted excludedCommands match (which keeps ordinary tool(...) rules).
	// Both variants set Unsandboxed so the UI warning badge shows for either.
	BypassSandbox bool `json:"bypass_sandbox,omitempty"`
	// RepeatInSession counts earlier allow-once approvals of this exact
	// request (same tool, sandbox posture, and target) in the current session,
	// whether granted by the user or by the auto-mode reviewer. It is zero
	// when there are none or when no grant pattern is available to suggest.
	// It is a hint only: clients must never choose a wider scope on the
	// user's behalf.
	RepeatInSession int `json:"repeat_in_session,omitempty"`
	// SuggestedScope names the scope a client may highlight for an
	// allow_session decision when RepeatInSession is positive (always
	// [ScopeSession]). The default action stays allow once.
	SuggestedScope PermissionScope `json:"suggested_scope,omitempty"`
	// Parts breaks a compound shell command into the programs it runs (each
	// command of "a && b | c", including substitutions), marking the ones an
	// existing allow rule already covers. It is populated only for scripts the
	// daemon fully understands, never for dangerous combinations (such as piping
	// a download into a shell), unparsable scripts, or eval/"sh -c"/dynamic
	// command names, and only when the script has more than one program and at
	// least one is uncovered. GrantPatterns then derive only from the uncovered
	// parts when PerPart is true, and are empty when four or more parts are
	// uncovered.
	Parts []PermissionPart `json:"parts,omitempty"`
	// PerPart reports that one to three parts are uncovered, so a client
	// should collect one choice per uncovered part and answer with
	// [PermissionDecision.Parts]. When false, Parts is informational (four or
	// more uncovered parts collapse to a whole-command prompt with empty
	// GrantPatterns) and the request is decided as a whole.
	PerPart bool `json:"per_part,omitempty"`
	// ReviewReason explains why the auto-mode permission reviewer deferred this
	// request to the human prompt (for example "auto-review: timed out"). Empty
	// when the reviewer did not run.
	ReviewReason string `json:"review_reason,omitempty"`
}

// Clone returns a deep copy of the request, so queued or recorded copies never
// alias the slices of the one a client holds.
func (r PermissionRequest) Clone() PermissionRequest {
	r.GrantPatterns = slices.Clone(r.GrantPatterns)

	if r.Parts != nil {
		parts := make([]PermissionPart, len(r.Parts))

		for i, part := range r.Parts {
			part.GrantPatterns = slices.Clone(part.GrantPatterns)
			parts[i] = part
		}

		r.Parts = parts
	}

	return r
}

// PermissionPart is one program of a compound shell command inside a
// [PermissionRequest].
type PermissionPart struct {
	// ID identifies the part within its request ("p1", "p2", ...).
	ID string `json:"id"`
	// Command is the normalized program text ("go test ./...").
	Command string `json:"command"`
	// Covered marks a part an allow rule already approves: it is shown for
	// context and takes no decision.
	Covered bool `json:"covered,omitempty"`
	// GrantPatterns are the rules a session or workspace grant of this part may
	// persist, most specific first. Empty when no safe pattern exists, in which
	// case only allow once or reject is possible.
	GrantPatterns []string `json:"grant_patterns,omitempty"`
}

// PermissionReview is the audit receipt of a calibrated decision-model review
// that approved a permission card once in auto mode. It never represents a
// standing grant: the approval applies exactly once to the reviewed request.
type PermissionReview struct {
	RequestID     string  `json:"request_id"`
	Source        string  `json:"source"` // "decision_model"
	Verdict       string  `json:"verdict"`
	Model         string  `json:"model"`          // "<provider>/<model>"
	DecisionScope string  `json:"decision_scope"` // "system" | "user" | "workspace" | "local"
	RubricDigest  string  `json:"rubric_digest"`  // short SHA-256 of the rendered rubric + question spec
	Probability   float64 `json:"probability"`    // P(approve_once) in [0,1]
	Confidence    float64 `json:"confidence"`     // normalized entropy 1 - H(p)/ln(2)
	Threshold     float64 `json:"threshold"`      // effective P(approve_once) threshold applied
	LatencyMs     int64   `json:"latency_ms"`
}

// PermissionDecision submits a user's resolution for a pending [PermissionRequest].
type PermissionDecision struct {
	RequestID    string          `json:"request_id,omitempty"`
	ToolCallID   string          `json:"tool_call_id,omitempty"`
	Kind         DecisionKind    `json:"kind"`
	GrantPattern string          `json:"grant_pattern,omitempty"`
	Scope        PermissionScope `json:"scope,omitempty"`
	Feedback     string          `json:"feedback,omitempty"`
	// Parts answers a request whose PerPart is true: exactly one entry per
	// uncovered [PermissionPart]. Kind is then allow_once (approve, with each
	// part's own choice deciding persistence) or reject; any rejected part
	// rejects the whole call and persists nothing.
	Parts []PermissionPartDecision `json:"parts,omitempty"`
}

// PermissionPartDecision is the choice for one uncovered [PermissionPart].
type PermissionPartDecision struct {
	PartID string `json:"part_id"`
	// Kind is allow_once, allow_session (persist the part's rule at Scope), or
	// reject.
	Kind DecisionKind `json:"kind"`
	// GrantPattern must be one of the part's GrantPatterns; empty selects the
	// first.
	GrantPattern string `json:"grant_pattern,omitempty"`
	// Scope is session (default), project (the workspace), or global.
	Scope PermissionScope `json:"scope,omitempty"`
}

// AllowsOnce reports whether the decision approved this execution without a
// persistent rule for at least part of the request: a whole-call allow_once, or
// an approving per-part decision (no rejected row) that includes an allow_once
// row.
func (d PermissionDecision) AllowsOnce() bool {
	if len(d.Parts) == 0 {
		return d.Kind == DecisionAllowOnce
	}

	if d.Kind == DecisionReject {
		return false
	}

	once := false

	for _, part := range d.Parts {
		switch part.Kind {
		case DecisionReject:
			return false
		case DecisionAllowOnce:
			once = true
		}
	}

	return once
}

// ChangeSource identifies whether a file change was made by the agent or externally.
type ChangeSource string

const (
	SourceAgent    ChangeSource = "agent"
	SourceExternal ChangeSource = "external"
)

// ChangeKind classifies the type of file modification.
type ChangeKind string

const (
	KindCreated  ChangeKind = "created"
	KindModified ChangeKind = "modified"
	KindDeleted  ChangeKind = "deleted"
)

// FileChange represents a single recorded file mutation entry in a session's change journal.
type FileChange struct {
	ID         string       `json:"id"`
	Path       string       `json:"path"`
	Source     ChangeSource `json:"source"`
	Tool       string       `json:"tool,omitempty"`
	Kind       ChangeKind   `json:"kind"`
	BeforeHash string       `json:"before_hash,omitempty"`
	AfterHash  string       `json:"after_hash,omitempty"`
	TurnID     string       `json:"turn_id,omitempty"`
	MessageID  string       `json:"message_id,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	Additions  int          `json:"additions,omitempty"`
	Deletions  int          `json:"deletions,omitempty"`
	Timestamp  time.Time    `json:"timestamp"`
}

// DiffResponse carries the unified diff for a specific journal entry.
type DiffResponse struct {
	Path    string `json:"path"`
	EntryID string `json:"entry_id"`
	Diff    string `json:"diff"`
}

// RevertRequest specifies the scope of a file or session revert operation.
type RevertRequest struct {
	Path    string `json:"path,omitempty"`
	EntryID string `json:"entry_id,omitempty"`
	Before  bool   `json:"before,omitempty"`
	Force   bool   `json:"force,omitempty"`
}
