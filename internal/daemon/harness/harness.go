package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/loom/checkpoint"
	"github.com/masterkeysrd/loom/checkpoint/sqlite"
	"github.com/masterkeysrd/loom/graph"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permreview"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

// Sentinel errors returned by the harness package.
var (
	ErrInvalidConfig                = errors.New("harness: invalid configuration")
	ErrEmptyThreadID                = errors.New("harness: thread ID must not be empty")
	ErrNilMessage                   = errors.New("harness: input message must not be nil")
	ErrNoPendingPermissions         = errors.New("harness: no pending permissions for thread")
	ErrPendingPermissionsUnresolved = errors.New("harness: all pending permissions must be resolved before resuming")
	ErrNoPendingQuestions           = errors.New("harness: no pending questions for thread")
	ErrPendingQuestionsUnresolved   = errors.New("harness: all pending questions must be resolved before resuming")
	ErrNoPendingPlanReviews         = errors.New("harness: no pending plan reviews for thread")
	ErrPendingPlanReviewsUnresolved = errors.New("harness: all pending plan reviews must be resolved before resuming")
)

// Queue is the consumer interface for the session's execution queue
// accessed by the harness execution graph.
type Queue interface {
	HasItems() bool
	HasLeadingCommand() bool
	PopCommand() (id, command string, ok bool)
	PopMessages() []message.Message
}

// BashRunner executes a shell command inside the session environment.
// Satisfied by *std.Std.
type BashRunner interface {
	Bash(ctx context.Context, req std.BashRequest) (*std.BashResult, error)
}

type CommandCompleted struct {
	ID string
	api.CommandRecord
}

type CompactionCompleted struct {
	ID string
	api.CompactedRecord
}

type Interrupted struct {
	Permissions []api.PermissionRequest
	Questions   []api.QuestionRequest
	PlanReviews []api.PlanReviewRequest
}

type Completed struct {
	Message message.Message
}

// RuleLoaded is emitted when a conditional workspace rule is auto-injected into
// <system_reminders> (via an @rule: reference, a keyword trigger, or a
// tool/path trigger) or loaded on demand via the load_rule tool.
type RuleLoaded struct {
	ID      string `json:"id"`
	Rule    string `json:"rule"`
	Trigger string `json:"trigger"` // "glob" | "tool" | "manual"
	Matched string `json:"matched,omitempty"`
	Path    string `json:"path,omitempty"`
}

// Input represents the conversational input to [Harness.Stream].
// It can provide either a new user message, resolved permission decisions and question answers,
// or a compaction request.
type Input struct {
	Message     message.Message
	Decisions   map[string]api.PermissionDecision
	Answers     map[string]api.QuestionResponse
	PlanReviews map[string]api.PlanReviewDecision
	Compact     *api.CompactRequest
	// ModelOverride, when non-empty, temporarily overrides the session's model
	// for the duration of this turn (used by commands declaring spec.models).
	// The session restores its original model when the turn exits.
	ModelOverride string
}

func (input Input) HasResponses() bool {
	return input.Decisions != nil || input.Answers != nil || input.PlanReviews != nil
}

func (input Input) HasInteractiveContent() bool {
	return input.Message != nil || input.HasResponses()
}

func (input Input) Validate() error {
	if input.Compact != nil && input.HasInteractiveContent() {
		return fmt.Errorf("%w: cannot specify both compact and message/responses", ErrInvalidConfig)
	}

	if input.Message != nil && input.HasResponses() {
		return fmt.Errorf("%w: cannot specify both message and responses", ErrInvalidConfig)
	}

	return nil
}

// Config holds the mandatory dependencies required to construct a [Harness].
type Config struct {
	ID          string
	DB          *sql.DB
	Bash        BashRunner
	Spiller     tools.Spiller
	Permissions permissions.SessionManager
	Queue       Queue
	Logger      log.Interface
	// Metrics receives tool call metrics. A nil recorder disables them.
	Metrics metrics.Recorder
	// Reviewer, when non-nil, evaluates risky auto-mode permission cards
	// once before the graph interrupts for a human decision.
	Reviewer permreview.Reviewer
}

// Validate checks that all required configuration dependencies are present.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ID) == "" {
		return fmt.Errorf("%w: id is required", ErrInvalidConfig)
	}

	if c.DB == nil {
		return fmt.Errorf("%w: database is required", ErrInvalidConfig)
	}

	if c.Bash == nil {
		return fmt.Errorf("%w: bash runner is required", ErrInvalidConfig)
	}

	if c.Spiller == nil {
		return fmt.Errorf("%w: spiller is required", ErrInvalidConfig)
	}

	if c.Permissions == nil {
		return fmt.Errorf("%w: permissions manager is required", ErrInvalidConfig)
	}

	if c.Queue == nil {
		return fmt.Errorf("%w: queue is required", ErrInvalidConfig)
	}

	if c.Logger == nil {
		return fmt.Errorf("%w: logger is required", ErrInvalidConfig)
	}

	return nil
}

// Harness orchestrates stateful, multi-turn agent conversations and tool
// execution over a compiled Loom workflow graph.
type Harness interface {
	Stream(ctx context.Context, input Input) iter.Seq2[any, error]
	LoadState(ctx context.Context) (State, error)
	Configure(opts NodeOptions) error
	// ForkFrom copies the latest checkpoint (all state channels) from
	// parentThreadID into this harness's thread as its initial checkpoint,
	// recording fork provenance in checkpoint metadata.
	ForkFrom(ctx context.Context, parentThreadID string) error
}

type harness struct {
	id           string
	logger       log.Interface
	graph        *graph.Graph[State]
	options      *atomic.Pointer[NodeOptions]
	queue        Queue
	checkpointer checkpoint.Checkpointer
}

var _ Harness = (*harness)(nil)

// New constructs and compiles a new [Harness] from the provided [Config].
func New(cfg Config) (Harness, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	cp, err := sqlite.NewCheckpointer(cfg.DB)
	if err != nil {
		return nil, fmt.Errorf("harness: initialize sqlite checkpointer: %w", err)
	}

	logger := cfg.Logger.ForComponent("harness")

	options := new(atomic.Pointer[NodeOptions])
	options.Store(&NodeOptions{})

	g, err := buildGraph(options, GraphConfig{
		Checkpointer: cp,
		Permissions:  cfg.Permissions,
		Queue:        cfg.Queue,
		Bash:         cfg.Bash,
		Spiller:      cfg.Spiller,
		Logger:       logger,
		Metrics:      cfg.Metrics,
		Reviewer:     cfg.Reviewer,
	})
	if err != nil {
		return nil, err
	}

	return &harness{
		id:           strings.TrimSpace(cfg.ID),
		logger:       logger,
		graph:        g,
		options:      options,
		queue:        cfg.Queue,
		checkpointer: cp,
	}, nil
}

// Configure updates the dynamic model, tool container, system prompt, limits, and static context
// across the harness and all workflow graph nodes in place.
func (h *harness) Configure(opts NodeOptions) error {
	if err := opts.Validate(); err != nil {
		return err
	}
	opts.ModelInfo = opts.ModelInfo.Clone()
	h.options.Store(&opts)

	return nil
}

// Stream executes a conversational turn on the configured session ID, returning an
// iterator that yields incremental events: *message.AssistantChunk, message.Message,
// CommandCompleted, CompactionCompleted, Interrupted, Completed, and api.* events.
func (h *harness) Stream(ctx context.Context, input Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		if err := ctx.Err(); err != nil {
			yield(nil, err)
			return
		}

		if err := input.Validate(); err != nil {
			yield(nil, err)
			return
		}

		snap, err := h.loadSnapshot(ctx)
		if err != nil {
			yield(nil, err)
			return
		}

		update, inputMsg, loadedRules, err := h.prepareInput(ctx, input, snap)
		if err != nil {
			yield(nil, err)
			return
		}

		if inputMsg != nil && !yield(inputMsg, nil) {
			return
		}

		for _, ev := range loadedRules {
			if !yield(ev, nil) {
				return
			}
		}

		runCtx := scope.With(ctx, scope.Scope{SessionID: h.id})

		stream, err := h.graph.Stream(runCtx, update, &checkpoint.Location{ThreadID: h.id})
		if err != nil {
			yield(nil, err)
			return
		}

		h.consumeGraphStream(ctx, stream, yield)
	}
}

// DeleteCheckpoints removes all persisted graph checkpoints, writes, and blobs
// belonging to threadID via the loom SQLite checkpointer.
func DeleteCheckpoints(ctx context.Context, db *sql.DB, threadID string) error {
	if db == nil {
		return nil
	}

	cp, err := sqlite.NewCheckpointer(db)
	if err != nil {
		return fmt.Errorf("harness: open checkpointer for delete %q: %w", threadID, err)
	}

	return cp.DeleteThread(ctx, threadID)
}

// InterruptedThreads inspects the latest checkpoint metadata for each ID in
// threadIDs via [checkpoint.Checkpointer.LoadMetadata] and returns the subset
// whose graph is still paused with pending next nodes (for example, waiting on
// a permission, question, or plan review). No channel blobs are loaded.
func InterruptedThreads(ctx context.Context, db *sql.DB, threadIDs []string) (map[string]bool, error) {
	if db == nil || len(threadIDs) == 0 {
		return nil, nil
	}

	cp, err := sqlite.NewCheckpointer(db)
	if err != nil {
		return nil, fmt.Errorf("harness: open checkpointer for metadata: %w", err)
	}

	var interrupted map[string]bool

	for _, id := range threadIDs {
		info, err := cp.LoadMetadata(ctx, checkpoint.Location{ThreadID: id})
		if err != nil {
			return nil, fmt.Errorf("harness: load metadata for %q: %w", id, err)
		}

		if info != nil && hasPendingNext(info.Next) {
			if interrupted == nil {
				interrupted = make(map[string]bool)
			}

			interrupted[id] = true
		}
	}

	return interrupted, nil
}

func hasPendingNext(next []string) bool {
	for _, n := range next {
		if n != graph.END {
			return true
		}
	}

	return false
}

func (h *harness) prepareInput(
	ctx context.Context,
	input Input,
	snap graph.Snapshot[State],
) (graph.Command[State], message.Message, []RuleLoaded, error) {
	state := snap.State

	if !input.HasInteractiveContent() {
		if len(state.PendingPermissions) > 0 {
			return nil, nil, nil, ErrPendingPermissionsUnresolved
		}

		if len(state.PendingQuestions) > 0 {
			return nil, nil, nil, ErrPendingQuestionsUnresolved
		}

		if len(state.PendingPlanReviews) > 0 {
			return nil, nil, nil, ErrPendingPlanReviewsUnresolved
		}

		if input.Compact != nil {
			return prepareCompaction(input.Compact), nil, nil, nil
		}

		if !snap.IsDone() && !slices.Equal(snap.Next, []string{graph.START}) {
			return nil, nil, nil, nil
		}

		if !h.queue.HasItems() {
			return nil, nil, nil, ErrNilMessage
		}

		return graph.Update[State](func(s State) State { return s }), nil, nil, nil
	}

	if input.HasResponses() {
		update, err := prepareResponses(input, state)
		return update, nil, nil, err
	}

	update, msg, rules := h.prepareMessage(ctx, input.Message, state)

	return update, msg, rules, nil
}

func prepareCompaction(input *api.CompactRequest) graph.Update[State] {
	return graph.Update[State](func(s State) State {
		s.PendingCompaction = input
		return s
	})
}

func prepareResponses(input Input, state State) (graph.Update[State], error) {
	if len(state.PendingPermissions) == 0 && len(state.PendingQuestions) == 0 && len(state.PendingPlanReviews) == 0 {
		if input.Answers != nil {
			return nil, ErrNoPendingQuestions
		}

		if input.PlanReviews != nil {
			return nil, ErrNoPendingPlanReviews
		}

		return nil, ErrNoPendingPermissions
	}

	normalized := make(map[string]api.PermissionDecision, len(state.PendingPermissions)*2)
	for _, req := range state.PendingPermissions {
		dec, ok := lookupDecision(input.Decisions, req)
		if !ok {
			return nil, ErrPendingPermissionsUnresolved
		}
		dec.RequestID = req.ID
		dec.ToolCallID = req.ToolCallID
		normalized[req.ID] = dec
		normalized[req.ToolCallID] = dec
	}

	answers := make(map[string]api.QuestionResponse, len(state.PendingQuestions)*2)
	for _, req := range state.PendingQuestions {
		response, ok := lookupQuestionResponse(input.Answers, req)
		if !ok {
			return nil, ErrPendingQuestionsUnresolved
		}
		response = *response.Clone()
		response.RequestID, response.ToolCallID = req.ID, req.ToolCallID
		answers[req.ID] = response
		answers[req.ToolCallID] = response
	}

	planReviews := make(map[string]api.PlanReviewDecision, len(state.PendingPlanReviews)*2)
	for _, req := range state.PendingPlanReviews {
		dec, ok := lookupPlanReviewDecision(input.PlanReviews, req)
		if !ok {
			return nil, ErrPendingPlanReviewsUnresolved
		}
		dec = *dec.Clone()
		dec.RequestID, dec.ToolCallID = req.ID, req.ToolCallID
		planReviews[req.ID] = dec
		planReviews[req.ToolCallID] = dec
	}

	return graph.Update[State](func(s State) State {
		s.PermissionDecisions = normalized
		s.QuestionResponses = answers
		s.PlanReviewDecisions = planReviews

		return s
	}), nil
}

func (h *harness) prepareMessage(
	ctx context.Context,
	msg message.Message,
	state State,
) (graph.Update[State], message.Message, []RuleLoaded) {
	in := message.CloneMessage(msg)
	in, newTools := state.DeduplicateToolBlocks(in)
	_, _, unfulfilled, _ := state.ActiveToolCalls()

	nextState := state.RecordLoadedTools(newTools...)
	var reminder *message.User
	var loadedRules []RuleLoaded

	opts := h.options.Load()
	if opts.Attachments != nil {
		nextState, reminder, loadedRules = opts.Attachments.ResolveUserMessage(ctx, in, nextState)
	}

	dehydrateMessageMedia(ctx, opts.Media, in)

	var inputMsg message.Message

	if len(unfulfilled) == 0 {
		if strings.TrimSpace(in.GetID()) == "" {
			in.SetID(uuid.NewString())
		}
		inputMsg = message.CloneMessage(in)
	}

	return graph.Update[State](func(s State) State {
		s.OverflowRetries = 0
		s.AbnormalDoneRetries = 0
		s.clearStaleCeiling(opts.ModelInfo.ID.String())
		s = s.RecordLoadedTools(nextState.LoadedTools...)
		s = s.AppendMessage(
			in,
			MessageUpdateOptions{
				Static:                   opts.Static,
				Limits:                   opts.Limits,
				SkipContextRecalculation: len(unfulfilled) > 0,
			},
		)
		s = s.RecordLoadedRules(nextState.LoadedRules...)
		s = s.RecordLoadedSkills(nextState.LoadedSkills...)

		s = s.RecordSuggestedRules(nextState.SuggestedRules...)
		if reminder != nil {
			s = s.AppendMessage(
				reminder,
				MessageUpdateOptions{
					Static:                   opts.Static,
					Limits:                   opts.Limits,
					SkipContextRecalculation: len(unfulfilled) > 0,
				},
			)
		}

		return s
	}), inputMsg, loadedRules
}

func (h *harness) consumeGraphStream(
	ctx context.Context,
	stream iter.Seq2[graph.StreamEvent, error],
	yield func(any, error) bool,
) {
	var stopped bool
	stream(func(ev graph.StreamEvent, err error) bool {
		if stopped {
			return false
		}

		if err != nil {
			stopped = true
			yield(nil, err)

			return false
		}

		if ev.Event == graph.EventLLMChunk {
			if ev.Node != "agent" {
				return true
			}

			chunk, ok := ev.Data.(message.AssistantChunk)
			if !ok {
				return true
			}

			chunkCopy := message.CloneAssistantChunk(chunk)
			tagGeneratedMedia(chunkCopy.Content)
			dehydrateChunkMedia(ctx, h.options.Load().Media, chunkCopy.Content, chunkCopy.ID)

			if !yield(&chunkCopy, nil) {
				stopped = true
				return false
			}

			return true
		}

		switch custom := ev.Data.(type) {
		case message.Message,
			api.CommandStartedEvent,
			CommandCompleted,
			api.TodosUpdatedEvent,
			api.CompactionStartedEvent,
			CompactionCompleted,
			RuleLoaded,
			api.CacheBrokenRecord,
			api.PermissionRecord,
			api.ContextUpdatedEvent:
			if !yield(custom, nil) {
				stopped = true
				return false
			}

			return true
		}

		switch ev.Event {
		case graph.EventInterrupted:
			snap, ok := ev.Data.(graph.Snapshot[State])
			if !ok {
				return true
			}

			if !yield(Interrupted{
				Permissions: clonePermissionRequests(snap.State.PendingPermissions),
				Questions:   cloneQuestionRequests(snap.State.PendingQuestions),
				PlanReviews: clonePlanReviewRequests(snap.State.PendingPlanReviews),
			}, nil) {
				stopped = true
				return false
			}

		case graph.EventCompleted:
			snap, ok := ev.Data.(graph.Snapshot[State])
			if !ok || len(snap.State.Messages) == 0 {
				if !yield(Completed{}, nil) {
					stopped = true
					return false
				}

				return true
			}

			lastMsg := snap.State.Messages[len(snap.State.Messages)-1]
			if SystemKindOf(lastMsg) == SystemKindCommand || SystemKindOf(lastMsg) == SystemKindCompaction {
				if !yield(Completed{}, nil) {
					stopped = true
					return false
				}

				return true
			}

			if asst, ok := lastMsg.(*message.Assistant); ok && asst != nil {
				if !yield(Completed{
					Message: message.CloneMessage(asst),
				}, nil) {
					stopped = true
					return false
				}

				return true
			}

			if !yield(Completed{}, nil) {
				stopped = true
				return false
			}
		}

		return true
	})
}

// LoadState retrieves the latest checkpointed [State] for this session.
// If no checkpoint exists, it returns an empty [State] and nil error.
func (h *harness) LoadState(ctx context.Context) (State, error) {
	snap, err := h.loadSnapshot(ctx)
	return snap.State.Copy(), err
}

func (h *harness) loadSnapshot(ctx context.Context) (graph.Snapshot[State], error) {
	if err := ctx.Err(); err != nil {
		return graph.Snapshot[State]{}, err
	}

	snap, err := h.graph.Load(ctx, checkpoint.Location{ThreadID: h.id})
	if errors.Is(err, checkpoint.ErrNotFound) {
		return graph.Snapshot[State]{}, nil
	}

	if err != nil || snap == nil {
		return graph.Snapshot[State]{}, err
	}

	return *snap, nil
}

// ForkFrom copies the latest checkpoint (all state channels) from
// parentThreadID into this harness's thread as its initial checkpoint,
// recording fork provenance in checkpoint metadata. It is used to fork a
// parent session's full conversation and state into a child session so the
// child begins with the parent's prior context.
func (h *harness) ForkFrom(ctx context.Context, parentThreadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if h.checkpointer == nil {
		return nil
	}

	parentThreadID = strings.TrimSpace(parentThreadID)
	if parentThreadID == "" {
		return nil
	}

	parentCP, err := h.checkpointer.Load(ctx, checkpoint.Location{ThreadID: parentThreadID})
	if err != nil {
		if errors.Is(err, checkpoint.ErrNotFound) {
			return nil
		}

		return fmt.Errorf("harness: load parent checkpoint %q: %w", parentThreadID, err)
	}

	if parentCP == nil || len(parentCP.State) == 0 {
		return nil
	}

	clonedState := make(checkpoint.StateMap, len(parentCP.State))
	for channel, value := range parentCP.State {
		clonedState[channel] = slices.Clone(value)
	}

	meta, _ := json.Marshal(map[string]any{
		"source":               "fork",
		"parent_thread_id":     parentCP.Location.ThreadID,
		"parent_checkpoint_id": parentCP.Location.CheckpointID,
	})

	return h.checkpointer.Record(ctx, checkpoint.Checkpoint{
		Location: checkpoint.Location{
			ThreadID:     h.id,
			CheckpointNS: parentCP.Location.CheckpointNS,
			CheckpointID: uuid.NewString(),
		},
		State:     clonedState,
		Next:      []string{graph.START},
		Timestamp: time.Now().UTC(),
		Metadata:  meta,
	})
}
