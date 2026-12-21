package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/loom/checkpoint"
	"github.com/masterkeysrd/loom/graph"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/stream"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permreview"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

// NodeOptions holds the dynamic per-agent/model dependencies for harness graph nodes.
type NodeOptions struct {
	Model        *llm.Model
	Tools        tools.Container
	SystemPrompt string
	Limits       models.Limits
	Static       StaticContext
	// Rules, when non-nil, drives smart rule matching on tool executions.
	Rules *RuleMatcher
	// Attachments, when non-nil, resolves all user-message attachments (files,
	// directories, rules, skills, MCP resources) and rule triggers into <system_reminders>.
	Attachments *AttachmentResolver
	// Media, when non-nil, provides the session's content-addressed media store
	// for hydrating media descriptors before invoking the LLM.
	Media MediaReader
	// ModelInfo carries the resolved model's modality and provider metadata so
	// the harness can hydrate or degrade media blocks before calling the model.
	ModelInfo models.Model
	// PlansDir is the session-scoped safe plans directory (<session-dir>/plans/)
	// surfaced in plan-mode system reminders.
	PlansDir string
	// IsSubagent reports whether this harness runs a delegated child session.
	IsSubagent bool
}

// Validate checks that required model and tools container dependencies are present.
func (opts NodeOptions) Validate() error {
	if opts.Model == nil {
		return fmt.Errorf("%w: model is required", ErrInvalidConfig)
	}

	if opts.Tools == nil {
		return fmt.Errorf("%w: tools container is required", ErrInvalidConfig)
	}

	return nil
}

// Node is a workflow graph node that can update its dynamic dependencies in place.
type Node interface {
	graph.Node[State]
	Configure(opts NodeOptions)
}

type GraphConfig struct {
	Checkpointer checkpoint.Checkpointer
	Permissions  permissions.SessionManager
	Queue        Queue
	Bash         BashRunner
	Spiller      tools.Spiller
	Logger       log.Interface
	Metrics      metrics.Recorder
	Reviewer     permreview.Reviewer
}

type AgentNodeConfig struct {
	Permissions permissions.SessionManager
	Logger      log.Interface
}

type CompactionNodeConfig struct {
	Logger log.Interface
}

type ToolsNodeConfig struct {
	Metrics     metrics.Recorder
	Permissions permissions.SessionManager
	Logger      log.Interface
	// Reviewer, when non-nil, evaluates risky auto-mode permission cards
	// once before interrupting the human.
	Reviewer permreview.Reviewer
}

type InboxNodeConfig struct {
	Queue  Queue
	Logger log.Interface
}

type CommandNodeConfig struct {
	Queue   Queue
	Bash    BashRunner
	Spiller tools.Spiller
	Logger  log.Interface
}

func snapshotNode[T any, P interface {
	*T
	Node
}](options *atomic.Pointer[NodeOptions], template P) graph.Node[State] {
	return graph.NodeFunc(func(ctx context.Context, state State) (graph.Command[State], error) {
		step := *template
		node := P(&step)
		node.Configure(*options.Load())

		return node.Execute(ctx, state)
	})
}

func buildGraph(options *atomic.Pointer[NodeOptions], cfg GraphConfig) (*graph.Graph[State], error) {
	compactNode := NewCompactionNode(CompactionNodeConfig{
		Logger: cfg.Logger,
	})
	agentNode := NewAgentNode(AgentNodeConfig{
		Permissions: cfg.Permissions,
		Logger:      cfg.Logger,
	})
	toolsNode := NewToolsNode(ToolsNodeConfig{
		Metrics:     cfg.Metrics,
		Permissions: cfg.Permissions,
		Logger:      cfg.Logger,
		Reviewer:    cfg.Reviewer,
	})
	inboxNode := NewInboxNode(InboxNodeConfig{
		Queue:  cfg.Queue,
		Logger: cfg.Logger,
	})
	commandNode := NewCommandNode(CommandNodeConfig{
		Queue:   cfg.Queue,
		Bash:    cfg.Bash,
		Spiller: cfg.Spiller,
		Logger:  cfg.Logger,
	})

	hasLeadingCommand := func(_ State) bool {
		return cfg.Queue.HasLeadingCommand()
	}
	queueHasItems := func(_ State) bool {
		return cfg.Queue.HasItems()
	}

	g, err := graph.New[State]().
		WithName("harness").
		WithCheckpointer(cfg.Checkpointer).
		AddNode("command", snapshotNode(options, commandNode)).
		AddNode("inbox", snapshotNode(options, inboxNode)).
		AddNode("agent", snapshotNode(options, agentNode)).
		AddNode("tools", snapshotNode(options, toolsNode)).
		AddNode("compact", snapshotNode(options, compactNode)).
		// START routing:
		AddConditionalEdge(graph.START, "compact", State.needsCompaction).
		AddConditionalEdge(graph.START, "tools", func(s State) bool {
			return !s.needsCompaction() && s.HasPendingToolCalls()
		}).
		AddConditionalEdge(graph.START, "command", func(s State) bool {
			return !s.needsCompaction() && !s.HasPendingToolCalls()
		}).
		// Command routing:
		AddConditionalEdge("command", "command", hasLeadingCommand).
		AddConditionalEdge("command", "inbox", func(s State) bool {
			return !hasLeadingCommand(s)
		}).
		// Inbox routing:
		AddConditionalEdge("inbox", "compact", func(s State) bool {
			return s.needsCompaction() || (s.ShouldWakeAgent() && s.ShouldAutoCompact())
		}).
		AddConditionalEdge("inbox", "agent", func(s State) bool {
			return !s.needsCompaction() && !s.ShouldAutoCompact() && s.ShouldWakeAgent()
		}).
		AddConditionalEdge("inbox", graph.END, func(s State) bool {
			return !s.needsCompaction() && !s.ShouldWakeAgent()
		}).
		// Agent routing:
		AddConditionalEdge("agent", "tools", State.HasPendingToolCalls).
		AddConditionalEdge("agent", "compact", func(s State) bool {
			return !s.HasPendingToolCalls() && s.needsCompaction()
		}).
		AddConditionalEdge("agent", "command", func(s State) bool {
			return !s.HasPendingToolCalls() && !s.needsCompaction()
		}).
		// Tools routing:
		AddConditionalEdge("tools", "compact", State.ShouldAutoCompact).
		AddConditionalEdge("tools", "inbox", func(s State) bool {
			return !s.ShouldAutoCompact()
		}).
		// Compact routing:
		AddConditionalEdge("compact", "agent", State.IsAutoCompacted).
		AddConditionalEdge("compact", "command", func(s State) bool {
			return !s.IsAutoCompacted() && hasLeadingCommand(s)
		}).
		AddConditionalEdge("compact", "inbox", func(s State) bool {
			return !s.IsAutoCompacted() && !hasLeadingCommand(s) && queueHasItems(s)
		}).
		AddConditionalEdge("compact", graph.END, func(s State) bool {
			return !s.IsAutoCompacted() && !hasLeadingCommand(s) && !queueHasItems(s)
		}).
		Build()
	if err != nil {
		return nil, fmt.Errorf("harness: build graph: %w", err)
	}

	return g, nil
}

func emit(ctx context.Context, ev any) {
	var name string
	switch v := ev.(type) {
	case message.Message:
		if v == nil || SystemKindOf(v) != "" {
			return
		}
		ev = message.CloneMessage(v)
		name = "message"
	case api.CommandStartedEvent:
		name = "command_started"
	case CommandCompleted:
		name = "command_completed"
	case api.TodosUpdatedEvent:
		v.Todos = slices.Clone(v.Todos)
		ev = v
		name = "todos_updated"
	case api.CompactionStartedEvent:
		name = "compaction_started"
	case CompactionCompleted:
		name = "compaction_completed"
	case RuleLoaded:
		name = "rule_loaded"
	case api.CacheBrokenRecord:
		name = "cache_broken"
	case api.PermissionRecord:
		name = "permission_recorded"
	case api.ContextUpdatedEvent:
		name = "context_updated"
	default:
		name = "harness"
	}

	if sw, ok := stream.WriterFromContext(ctx); ok && sw != nil {
		_ = sw.Write(ctx, stream.Event{
			Name: name,
			Data: ev,
		})
	}
}

func extractTodos(msg *message.Tool) ([]api.TodoItem, bool) {
	if msg == nil || msg.Name != "todos" || msg.IsError {
		return nil, false
	}

	out, ok := msg.StructuredContent.(api.TodosOutput)
	if !ok {
		if m, ok := msg.StructuredContent.(map[string]any); ok {
			data, err := json.Marshal(m)
			if err == nil {
				_ = json.Unmarshal(data, &out)
			} else {
				return nil, false
			}
		} else {
			return nil, false
		}
	}

	return slices.Clone(out.Todos), true
}

// CommandNode executes shell commands and injects their outputs into the conversation state.
type CommandNode struct {
	queue   Queue
	bash    BashRunner
	spiller tools.Spiller
	limits  models.Limits
	static  StaticContext
	logger  log.Interface
}

var _ Node = (*CommandNode)(nil)

func (n *CommandNode) Configure(opts NodeOptions) {
	n.limits = opts.Limits
	n.static = opts.Static
}

func NewCommandNode(cfg CommandNodeConfig) *CommandNode {
	return &CommandNode{
		queue:   cfg.Queue,
		bash:    cfg.Bash,
		spiller: cfg.Spiller,
		logger:  cfg.Logger.ForComponent("harness.command"),
	}
}

func (n *CommandNode) Execute(ctx context.Context, state State) (graph.Command[State], error) {
	cmdID, command, ok := n.queue.PopCommand()
	if !ok {
		return graph.Update[State](func(s State) State { return s }), nil
	}

	if cmdID == "" || !uuid.Validate(cmdID) {
		cmdID = uuid.NewString()
	}

	emit(ctx, api.CommandStartedEvent{ID: cmdID, Command: command})

	cmdCtx := scope.With(ctx, scope.Scope{ToolCallID: cmdID, ToolName: "command"})
	w := n.spiller.NewWriter(cmdCtx)

	res, err := n.bash.Bash(cmdCtx, std.BashRequest{Command: command, Output: w})

	closeErr := w.Close()
	if closeErr != nil {
		return nil, errors.Join(err, fmt.Errorf("close command output: %w", closeErr))
	}

	if err != nil {
		return nil, err
	}
	outText := strings.TrimRight(w.String(), "\r\n")

	emit(ctx, CommandCompleted{
		ID:         cmdID,
		Command:    command,
		Output:     outText,
		ExitCode:   res.ExitCode,
		DurationMs: res.Duration.Milliseconds(),
	})

	msgText := fmt.Sprintf(
		"<bash_command command=%q exit_code=\"%d\">\n%s\n</bash_command>",
		command,
		res.ExitCode,
		outText,
	)
	msg := message.NewUserTextMeta(msgText, map[string]any{MetaSystemKind: SystemKindCommand})
	msg.SetID(cmdID)

	return graph.Update[State](func(s State) State {
		s = s.AppendMessage(msg, MessageUpdateOptions{Static: n.static, Limits: n.limits})
		emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

		return s
	}), nil
}

// AgentNode is the primary reasoning and completion node in the harness workflow graph.
// It implements [github.com/masterkeysrd/loom/graph.Node].
type AgentNode struct {
	model        *llm.Model
	modelInfo    models.Model
	tools        tools.Container
	permissions  permissions.SessionManager
	systemPrompt string
	plansDir     string
	isSubagent   bool
	limits       models.Limits
	static       StaticContext
	media        MediaReader
	logger       log.Interface
}

const (
	maxOverflowCompactionRetries = 1
	maxAbnormalDoneRetries       = 1
	minEffectiveContextTokens    = 32000
)

// ErrAbnormalFinish is returned when the model provider terminates generation
// with a non-normal finish reason (such as RECITATION, SAFETY,
// MALFORMED_FUNCTION_CALL, or repeated MAX_TOKENS) instead of completing normally.
var ErrAbnormalFinish = errors.New("model stopped abnormally")

// AbnormalFinishError describes a provider-side abnormal generation stop.
type AbnormalFinishError struct {
	Reason  string
	Message string
}

func (e *AbnormalFinishError) Error() string {
	return e.Message
}

func (e *AbnormalFinishError) Is(target error) bool {
	return target == ErrAbnormalFinish
}

type abnormalDoneInfo struct {
	reason        string
	userMessage   string
	retryGuidance string
	retryable     bool
}

func classifyAbnormalDoneReason(raw string) (abnormalDoneInfo, bool) {
	reason := strings.TrimSpace(raw)
	switch strings.ToLower(reason) {
	case "", "stop", "end_turn", "tool_calls", "tool_use",
		"function_call", "stop_sequence", "completed", "pause_turn":
		return abnormalDoneInfo{}, false
	case "recitation":
		return abnormalDoneInfo{
			reason: reason,
			userMessage: fmt.Sprintf(
				"model stopped generating (%s): provider recitation/copyright filter blocked verbatim output "+
					"(often triggered by standard license or boilerplate text); avoid verbatim recitation, "+
					"download or generate it instead, or switch models",
				reason,
			),
			retryGuidance: "Your previous response was terminated early by the model provider with finish reason " +
				reason + " (copyright/recitation filter), which dropped any incomplete text or tool calls. " +
				"Do not emit the blocked passage verbatim (for example, avoid reproducing standard license or " +
				"boilerplate text verbatim—fetch or generate it programmatically, or inform the user of the " +
				"restriction and proceed with the remaining tasks).",
			retryable: true,
		}, true
	case "malformed_function_call", "unexpected_tool_call", "too_many_tool_calls":
		return abnormalDoneInfo{
			reason:      reason,
			userMessage: fmt.Sprintf("model stopped generating (%s): provider rejected an invalid tool call", reason),
			retryGuidance: "Your previous response was terminated by the model provider with finish reason " +
				reason + ". Re-emit the tool call with valid schema-compliant arguments, or split complex edits " +
				"into smaller steps.",
			retryable: true,
		}, true
	case "max_tokens", "length":
		return abnormalDoneInfo{
			reason: reason,
			userMessage: fmt.Sprintf(
				"model output was truncated (%s): response reached the maximum output token limit",
				reason,
			),
			retryGuidance: "Your previous response was truncated by the model provider at the maximum output " +
				"token limit (" + reason + "), which may have cut off text or a pending tool call. " +
				"Continue concisely from where you left off, or split large writes/edits into smaller steps.",
			retryable: true,
		}, true
	case "safety", "prohibited_content", "blocklist", "spii",
		"image_safety", "image_prohibited_content", "content_filter", "refusal":
		return abnormalDoneInfo{
			reason: reason,
			userMessage: fmt.Sprintf(
				"model stopped generating (%s): provider safety or content policy filter blocked the response",
				reason,
			),
			retryable: false,
		}, true
	default:
		return abnormalDoneInfo{
			reason:      reason,
			userMessage: fmt.Sprintf("model stopped generating unexpectedly (%s)", reason),
			retryable:   false,
		}, true
	}
}

var _ Node = (*AgentNode)(nil)

func (n *AgentNode) Configure(opts NodeOptions) {
	n.model = opts.Model
	n.modelInfo = opts.ModelInfo
	n.tools = opts.Tools
	n.systemPrompt = strings.TrimSpace(opts.SystemPrompt)
	n.plansDir = strings.TrimSpace(opts.PlansDir)
	n.isSubagent = opts.IsSubagent
	n.limits = opts.Limits
	n.static = opts.Static
	n.media = opts.Media
}

// NewAgentNode constructs a new [AgentNode] bound to the resolved LLM model,
// tool container, system prompt, limits, static context, and structured logger.
func NewAgentNode(cfg AgentNodeConfig) *AgentNode {
	return &AgentNode{
		permissions: cfg.Permissions,
		logger:      cfg.Logger.ForComponent("harness.agent"),
	}
}

func bindModelTools(model *llm.Model, modelInfo models.Model, container tools.Container) *llm.Model {
	if modelInfo.Capabilities.Tools != nil && !*modelInfo.Capabilities.Tools {
		return model
	}

	if defs := container.Definitions(); len(defs) > 0 {
		return model.BindToolDefs(defs...)
	}

	return model
}

// modeTransitionReminder constructs a cache-safe <system_reminders> user
// message when entering or leaving non-act behavioral modes (plan or ask).
// Transitions among default, accept_edits, and auto return nil.
func modeTransitionReminder(prev, next api.PermissionMode, plansDir string) *message.User {
	return NewSystemReminder(ModeTransitionReminder{
		Prev:     prev,
		Next:     next,
		PlansDir: plansDir,
	})
}

// Execute binds all registered tool definitions to the LLM model, invokes it with
// the transient system prompt prepended to the conversation state, emits the
// resulting assistant message to the stream, and appends it to [State.Messages].
func (n *AgentNode) Execute(ctx context.Context, state State) (graph.Command[State], error) {
	targetMode := api.ModeDefault
	if n.permissions != nil {
		targetMode = cmp.Or(n.permissions.Mode(), api.ModeDefault)
	}

	var modeReminder *message.User
	if !n.isSubagent && state.Mode != targetMode {
		modeReminder = modeTransitionReminder(state.Mode, targetMode, n.plansDir)
	}

	llmMessages := make([]message.Message, 0, len(state.Messages)+2)
	if n.systemPrompt != "" {
		llmMessages = append(llmMessages, message.NewSystemText(n.systemPrompt))
	}

	llmMessages = append(llmMessages, state.Messages...)
	if modeReminder != nil {
		llmMessages = append(llmMessages, modeReminder)
	}

	boundModel := bindModelTools(n.model, n.modelInfo, n.tools)

	// The message ID is generated before the call so that the metrics
	// middleware can attribute the LLM call to its assistant message and turn.
	msgID := uuid.NewString()
	callCtx := scope.With(ctx, scope.Scope{
		TurnID:    state.LastUserMessageID(),
		MessageID: msgID,
		Purpose:   api.PurposeChat,
	})
	llmMessages = hydrateMessagesForLLM(n.media, n.modelInfo, llmMessages)

	resp, err := boundModel.Invoke(callCtx, llmMessages)
	if err != nil {
		overLimit := n.limits.Context > 0 && state.Context.UsedTokens >= n.limits.Context
		if (gateway.IsContextLengthExceeded(err) || overLimit) &&
			state.OverflowRetries < maxOverflowCompactionRetries &&
			len(state.Messages) > 0 {
			n.logger.Warn("context window exceeded; compacting before retry", log.String("error", err.Error()))

			return graph.Update[State](func(s State) State {
				model := n.modelInfo.ID.String()
				s.clearStaleCeiling(model)
				s.OverflowCompaction = true
				s.OverflowRetries++

				if observed := s.Context.UsedTokens; observed > 0 && observed < n.limits.Context {
					ceiling := max(minEffectiveContextTokens, observed)
					if s.EffectiveMaxTokens == 0 || ceiling < s.EffectiveMaxTokens {
						s.EffectiveMaxTokens = ceiling
						s.EffectiveMaxModel = model
					}
				}

				return s
			}), nil
		}

		return nil, fmt.Errorf("harness: invoke llm: %w", err)
	}

	resp.ID = msgID
	tagGeneratedMedia(resp.GetContent())
	dehydrateMessageMedia(ctx, n.media, resp)

	if abnormal, isAbnormal := classifyAbnormalDoneReason(resp.DoneReason); isAbnormal {
		n.logger.Warn(
			"llm response ended with abnormal finish reason",
			log.String("done_reason", abnormal.reason),
			log.Int("retries", state.AbnormalDoneRetries),
			log.Int("tool_calls", len(resp.ToolCalls())),
		)

		if !abnormal.retryable ||
			len(resp.ToolCalls()) > 0 ||
			state.AbnormalDoneRetries >= maxAbnormalDoneRetries {
			return nil, &AbnormalFinishError{
				Reason:  abnormal.reason,
				Message: abnormal.userMessage,
			}
		}

		if len(resp.Content) > 0 {
			emit(ctx, resp)
		}

		if resp.Metrics != nil {
			prevCached := state.Context.CachedTokens

			currCached := resp.Metrics.Tokens.CacheRead
			if isCacheBroken(prevCached, currCached) {
				emit(ctx, api.CacheBrokenRecord{
					PrevCached:  prevCached,
					CurrCached:  currCached,
					InputTokens: resp.Metrics.Tokens.Input,
				})
			}
		}

		retryReminder := NewSystemReminder(AbnormalFinishReminder{
			Reason:   abnormal.reason,
			Guidance: abnormal.retryGuidance,
		})

		return graph.Update[State](func(s State) State {
			s.OverflowCompaction = false
			s.OverflowRetries = 0
			s.AbnormalDoneRetries++
			s.clearStaleCeiling(n.modelInfo.ID.String())

			if modeReminder != nil {
				s = s.AppendMessage(
					modeReminder,
					MessageUpdateOptions{Static: n.static, Limits: n.limits, SkipContextRecalculation: true},
				)
			}

			s.Mode = targetMode
			if len(resp.Content) > 0 {
				s = s.AppendMessage(resp, MessageUpdateOptions{Static: n.static, Limits: n.limits})
			}

			if retryReminder != nil {
				s = s.AppendMessage(
					retryReminder,
					MessageUpdateOptions{Static: n.static, Limits: n.limits, SkipContextRecalculation: true},
				)
			}

			emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

			return s
		}), nil
	}

	emit(ctx, resp)

	if resp.Metrics != nil {
		prevCached := state.Context.CachedTokens

		currCached := resp.Metrics.Tokens.CacheRead
		if isCacheBroken(prevCached, currCached) {
			emit(ctx, api.CacheBrokenRecord{
				PrevCached:  prevCached,
				CurrCached:  currCached,
				InputTokens: resp.Metrics.Tokens.Input,
			})
		}
	}

	return graph.Update[State](func(s State) State {
		s.OverflowCompaction = false
		s.OverflowRetries = 0
		s.AbnormalDoneRetries = 0
		s.clearStaleCeiling(n.modelInfo.ID.String())

		if modeReminder != nil {
			s = s.AppendMessage(
				modeReminder,
				MessageUpdateOptions{Static: n.static, Limits: n.limits, SkipContextRecalculation: true},
			)
		}
		s.Mode = targetMode
		s = s.AppendMessage(resp, MessageUpdateOptions{Static: n.static, Limits: n.limits})
		emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

		return s
	}), nil
}

// cacheDropThresholdPct is the minimum relative drop in cached tokens (3%)
// required to report a prompt cache miss, ignoring minor prefix-boundary jitter.
const cacheDropThresholdPct = 3

func isCacheBroken(prevCached, currCached int) bool {
	if prevCached <= 0 || currCached >= prevCached {
		return false
	}
	drop := int64(prevCached - currCached)

	return drop*100 >= int64(prevCached)*cacheDropThresholdPct
}

// InboxNode drains messages from the session queue and injects them into the conversation state.
// It implements [github.com/masterkeysrd/loom/graph.Node].
type InboxNode struct {
	modelID     string
	queue       Queue
	limits      models.Limits
	static      StaticContext
	media       MediaReader
	attachments *AttachmentResolver
	logger      log.Interface
}

var _ Node = (*InboxNode)(nil)

func (n *InboxNode) Configure(opts NodeOptions) {
	n.modelID = opts.ModelInfo.ID.String()
	n.limits = opts.Limits
	n.static = opts.Static
	n.attachments = opts.Attachments
	n.media = opts.Media
}

// NewInboxNode constructs a new [InboxNode] bound to the queue and logger.
func NewInboxNode(cfg InboxNodeConfig) *InboxNode {
	return &InboxNode{
		queue:  cfg.Queue,
		logger: cfg.Logger.ForComponent("harness.inbox"),
	}
}

// Execute drains queued messages from the queue, generates IDs if needed, emits notifications,
// and appends them to [State.Messages].
func (n *InboxNode) Execute(ctx context.Context, state State) (graph.Command[State], error) {
	queued := n.queue.PopMessages()
	if len(queued) == 0 {
		return graph.Update[State](func(s State) State { return s }), nil
	}

	drained := make(message.MessageList, 0, len(queued))
	tempState := state

	for _, msg := range queued {
		if msg == nil {
			continue
		}
		cloned := message.CloneMessage(msg)

		cloned, msgNewTools := tempState.DeduplicateToolBlocks(cloned)
		if cloned.GetID() == "" || !uuid.Validate(cloned.GetID()) {
			cloned.SetID(uuid.NewString())
		}
		tempState = tempState.RecordLoadedTools(msgNewTools...)

		var reminder *message.User
		var loaded []RuleLoaded

		if n.attachments != nil {
			tempState, reminder, loaded = n.attachments.ResolveUserMessage(ctx, cloned, tempState)
		}

		dehydrateMessageMedia(ctx, n.media, cloned)
		emit(ctx, cloned)

		drained = append(drained, cloned)
		if reminder != nil {
			drained = append(drained, reminder)
		}

		for _, ev := range loaded {
			emit(ctx, ev)
		}
	}

	return graph.Update[State](func(s State) State {
		s.clearStaleCeiling(n.modelID)
		s.OverflowRetries = 0
		s.AbnormalDoneRetries = 0
		s = s.RecordLoadedTools(tempState.LoadedTools...)
		s = s.RecordLoadedRules(tempState.LoadedRules...)
		s = s.RecordLoadedSkills(tempState.LoadedSkills...)
		s = s.RecordSuggestedRules(tempState.SuggestedRules...)
		s = s.AppendMessages(drained, MessageUpdateOptions{Static: n.static, Limits: n.limits})
		emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

		return s
	}), nil
}

// ToolsNode orchestrates pre-flight tool preparation, permission gate evaluation,
// interrupt/resume lifecycles, and tool execution.
// It implements [github.com/masterkeysrd/loom/graph.Node].
type ToolsNode struct {
	media       MediaReader
	tools       tools.Container
	permissions permissions.SessionManager
	limits      models.Limits
	static      StaticContext
	rules       *RuleMatcher
	logger      log.Interface
	metrics     metrics.Recorder
	reviewer    permreview.Reviewer
}

var _ Node = (*ToolsNode)(nil)

func (n *ToolsNode) Configure(opts NodeOptions) {
	n.media = opts.Media
	n.tools = opts.Tools
	n.limits = opts.Limits
	n.static = opts.Static
	n.rules = opts.Rules
}

// NewToolsNode constructs a new [ToolsNode] bound to the tool container, permission manager, and logger.
func NewToolsNode(cfg ToolsNodeConfig) *ToolsNode {
	return &ToolsNode{
		permissions: cfg.Permissions,
		logger:      cfg.Logger.ForComponent("harness.tools"),
		metrics:     cfg.Metrics,
		reviewer:    cfg.Reviewer,
	}
}

// permissionReviewTimeout bounds one auto-mode permission review so slow or
// cold-stalled inference falls back promptly to the human approval flow.
const permissionReviewTimeout = 10 * time.Second

type cachedAutoReview struct {
	res      permreview.Result
	approved bool
}

func autoReviewBatchKey(req *api.PermissionRequest) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%t\x00%t\x00%s\x00%s\x00%s",
		req.ToolName, req.Action, req.Safety, req.Unsandboxed, req.BypassSandbox,
		req.Target, req.Summary, req.Diff)
}

// reviewAutoAsk consults the permission reviewer for a risky card that the
// deterministic engine would otherwise interrupt for (reusing an identical
// review already evaluated in the same tool-call batch). It returns the review
// result only when the verdict survives post-inference liveness and policy
// re-checks; every other path (nil reviewer, non-auto mode, defer, cancel,
// mode flip, or a policy that turned to deny while inference ran) returns
// false so the caller keeps the human permission flow.
func (n *ToolsNode) reviewAutoAsk(
	ctx context.Context,
	req *api.PermissionRequest,
	plan *tools.Plan,
	userIntent string,
	batchCache map[string]cachedAutoReview,
) (permreview.Result, bool) {
	if n.reviewer == nil || n.permissions.Mode() != api.ModeAuto {
		return permreview.Result{}, false
	}

	key := autoReviewBatchKey(req)
	if cached, ok := batchCache[key]; ok {
		if !cached.approved || cached.res.Receipt == nil {
			return cached.res, false
		}

		if ctx.Err() != nil || n.permissions.Mode() != api.ModeAuto {
			return permreview.Result{}, false
		}

		if recheck, _, err := n.permissions.Evaluate(plan); err != nil || recheck == tools.AccessDeny {
			return permreview.Result{}, false
		}
		cloned := *cached.res.Receipt
		cloned.RequestID = req.ID
		out := cached.res
		out.Receipt = &cloned
		n.permissions.RecordApproval(req, permissions.ApprovedByReviewer)

		return out, true
	}

	reviewCtx, cancel := context.WithTimeout(ctx, permissionReviewTimeout)
	defer cancel()

	res := n.reviewer.Review(reviewCtx, permreview.ReviewRequest{
		Request:         *req,
		InsideWorkspace: plan.InsideWorkspace,
		ProtectedPath:   plan.ProtectedPath,
		ScriptPaths:     plan.ScriptPaths,
		UserIntent:      userIntent,
	})
	if res.WarnOnce != "" {
		n.logger.Warn(res.WarnOnce)
	}

	if res.Verdict != permreview.VerdictApproveOnce || res.Receipt == nil {
		if batchCache != nil && ctx.Err() == nil {
			batchCache[key] = cachedAutoReview{res: res, approved: false}
		}

		return res, false
	}

	if ctx.Err() != nil || n.permissions.Mode() != api.ModeAuto {
		return permreview.Result{}, false
	}

	if recheck, _, err := n.permissions.Evaluate(plan); err != nil || recheck == tools.AccessDeny {
		return permreview.Result{}, false
	}

	if batchCache != nil {
		batchCache[key] = cachedAutoReview{res: res, approved: true}
	}

	n.permissions.RecordApproval(req, permissions.ApprovedByReviewer)

	return res, true
}

// executeTool runs the tool and records a tool_call metric. The duration
// covers execution only; permission and question waits happen before it.
// When planReadOnly is true, the context is tagged so execution-capable tools
// apply a per-command read-only kernel profile inside native sandboxes even
// though the sandbox itself may be writable. When planUnsandboxed is true, the
// context is tagged so those tools skip the kernel wrapper for this call's
// child process — the permission engine already approved that posture.
func (n *ToolsNode) executeTool(
	ctx context.Context,
	tc *message.ToolCall,
	planReadOnly, planUnsandboxed bool,
) (*message.Tool, error) {
	start := time.Now()
	msg, err := n.tools.Execute(
		tools.WithUnsandboxedExecution(tools.WithReadOnlyExecution(ctx, planReadOnly), planUnsandboxed),
		tc,
	)
	// Strip any tool-supplied receipt key across every execution path
	// (evaluate and resume) so custom or MCP tools cannot spoof an approval.
	SetPermissionReview(msg, nil)

	if msg != nil {
		dehydrateMessageMedia(ctx, n.media, msg)
	}

	dur := time.Since(start)

	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		n.recordTool(ctx, tc, metrics.StatusCanceled, "canceled", dur)
	case err != nil:
		n.recordTool(ctx, tc, metrics.StatusError, "execute_error", dur)
	case msg != nil && msg.IsError:
		n.recordTool(ctx, tc, metrics.StatusError, "tool_error", dur)
	default:
		n.recordTool(ctx, tc, metrics.StatusOK, "", dur)
	}

	return msg, err
}

// recordFailure records a tool call that failed before executing, classifying
// permission rejections as denied.
func (n *ToolsNode) recordFailure(ctx context.Context, tc *message.ToolCall, err error) {
	if errors.Is(err, tools.ErrPermissionDenied) {
		n.recordTool(ctx, tc, metrics.StatusDenied, "permission_denied", 0)
		return
	}
	n.recordTool(ctx, tc, metrics.StatusError, "prepare_error", 0)
}

func (n *ToolsNode) recordTool(
	ctx context.Context,
	tc *message.ToolCall,
	status metrics.Status,
	errKind string,
	dur time.Duration,
) {
	err := metrics.RecordToolCall(ctx, n.metrics, metrics.ToolCall{
		Tool:       tc.Name,
		ToolCallID: tc.ID,
		Status:     status,
		ErrorKind:  errKind,
		Duration:   dur,
	})
	if err != nil {
		n.logger.Warn("failed to record tool call metrics", log.String("error", err.Error()))
	}
}

// Execute handles tool call evaluation, permission interrupts, permission resumes,
// and cancellation when a user sends a new message while tool calls are pending.
func (n *ToolsNode) Execute(ctx context.Context, state State) (graph.Command[State], error) {
	asstIdx, _, unfulfilled, hasUserAfter := state.ActiveToolCalls()
	if asstIdx < 0 || len(unfulfilled) == 0 {
		return clearPermissionsUpdate(), nil
	}

	if hasUserAfter {
		return n.cancelCalls(ctx, asstIdx, unfulfilled, state.Messages)
	}

	asstMsgID := state.Messages[asstIdx].GetID()
	turnID := state.LastUserMessageID()
	ctx = scope.With(ctx, scope.Scope{TurnID: turnID, MessageID: asstMsgID})

	if len(state.PendingPermissions) > 0 || len(state.PendingQuestions) > 0 || len(state.PendingPlanReviews) > 0 {
		return n.resumeCalls(
			ctx,
			unfulfilled,
			state.PendingPermissions,
			state.PermissionDecisions,
			state.PendingQuestions,
			state.QuestionResponses,
			state.PendingPlanReviews,
			state.PlanReviewDecisions,
			state.LoadedTools,
		)
	}

	return n.evaluateCalls(ctx, unfulfilled, state.LoadedTools, state.LastUserIntentText())
}

// emitPermissionReview audits a reviewer-approved card on the timeline with an
// allow-once decision carrying the review receipt.
func emitPermissionReview(ctx context.Context, req *api.PermissionRequest, receipt *api.PermissionReview) {
	emit(ctx, api.PermissionRecord{
		Request:  *req,
		Decision: api.PermissionDecision{RequestID: req.ID, ToolCallID: req.ToolCallID, Kind: api.DecisionAllowOnce},
		Review:   receipt,
	})
}

func (n *ToolsNode) cancelCalls(
	ctx context.Context,
	asstIdx int,
	unfulfilled []*message.ToolCall,
	messages message.MessageList,
) (graph.Command[State], error) {
	canceledMsgs := make(message.MessageList, 0, len(unfulfilled))
	for _, tc := range unfulfilled {
		toolMsg, err := newErrorToolMessage(tc, "tool execution canceled: user sent a new message")
		if err != nil {
			return nil, err
		}
		n.recordTool(ctx, tc, metrics.StatusCanceled, "canceled", 0)
		emit(ctx, toolMsg)
		canceledMsgs = append(canceledMsgs, toolMsg)
	}

	trailingIdx := len(messages) - 1
	for trailingIdx > asstIdx && SystemKindOf(messages[trailingIdx]) != "" {
		trailingIdx--
	}

	trailingUser := message.CloneMessage(messages[trailingIdx])
	if strings.TrimSpace(trailingUser.GetID()) == "" {
		trailingUser.SetID(uuid.NewString())
	}
	emit(ctx, trailingUser)

	return graph.Update[State](func(s State) State {
		if trailingIdx >= 0 && trailingIdx < len(s.Messages) {
			s.Messages[trailingIdx].SetID(trailingUser.GetID())
		}
		insertIdx := firstNonToolIndex(s.Messages, asstIdx+1)
		updated := make(message.MessageList, 0, len(s.Messages)+len(canceledMsgs))
		updated = append(updated, s.Messages[:insertIdx]...)
		updated = append(updated, canceledMsgs...)
		updated = append(updated, s.Messages[insertIdx:]...)
		s.Messages = updated
		s.PendingPermissions = nil
		s.PendingToolPlans = nil
		s.PermissionDecisions = nil
		s.PendingQuestions = nil
		s.QuestionResponses = nil
		s.PendingPlanReviews = nil
		s.PlanReviewDecisions = nil
		s.recalculateContext(n.static, n.limits)
		emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

		return s
	}), nil
}

const maxParallelReadTools = 8

type preparedReadCall struct {
	tc   *message.ToolCall
	plan *tools.Plan
}

func isParallelReadOnly(tc *message.ToolCall, plan *tools.Plan) bool {
	if tc == nil || plan == nil || !plan.ReadOnly || plan.Action != api.ActionRead || plan.Unsandboxed {
		return false
	}

	switch tc.Name {
	case "enter_plan_mode", "exit_plan_mode", "ask_question", "todos", "bash", "manage_agents":
		return false
	default:
		return true
	}
}

func (n *ToolsNode) executeReadBatch(ctx context.Context, batch []preparedReadCall) ([]*message.Tool, error) {
	if len(batch) == 0 {
		return nil, nil
	}

	results := make([]*message.Tool, len(batch))
	if len(batch) == 1 {
		call := batch[0]

		msg, err := n.executeTool(ctx, call.tc, call.plan.ReadOnly, call.plan.Unsandboxed)
		if err != nil {
			return nil, fmt.Errorf("harness: execute tool %q: %w", call.tc.Name, err)
		}
		results[0] = msg

		return results, nil
	}

	sem := make(chan struct{}, min(len(batch), maxParallelReadTools))
	errs := make([]error, len(batch))

	var wg sync.WaitGroup

	for i, call := range batch {
		wg.Add(1)

		go func(idx int, c preparedReadCall) {
			defer wg.Done()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errs[idx] = ctx.Err()
				return
			}

			msg, err := n.executeTool(ctx, c.tc, c.plan.ReadOnly, c.plan.Unsandboxed)
			if err != nil {
				errs[idx] = fmt.Errorf("harness: execute tool %q: %w", c.tc.Name, err)
				return
			}
			results[idx] = msg
		}(i, call)
	}

	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	return results, nil
}

func (n *ToolsNode) evaluateCalls(
	ctx context.Context,
	unfulfilled []*message.ToolCall,
	loadedTools []string,
	userIntent string,
) (graph.Command[State], error) {
	toolMsgs := make(message.MessageList, 0, len(unfulfilled))
	pendingEmits := make([]any, 0, len(unfulfilled))
	var pending []api.PermissionRequest
	var pendingPlans map[string]tools.Plan
	addPending := func(req *api.PermissionRequest, plan *tools.Plan) {
		pending = append(pending, *req)

		if pendingPlans == nil {
			pendingPlans = make(map[string]tools.Plan)
		}
		probe := *plan
		probe.Diff = ""
		probe.PlanReview = nil
		pendingPlans[req.ID] = probe
	}
	var questions []api.QuestionRequest
	var planReviews []api.PlanReviewRequest
	var updatedTodos []api.TodoItem
	var hasTodos bool
	var newTools []string
	plans := make(map[string]*tools.Plan)
	reviewCache := make(map[string]cachedAutoReview)

	dedupState := State{LoadedTools: loadedTools}

	recordToolResult := func(toolMsg *message.Tool, review *api.PermissionReview) {
		if review != nil {
			SetPermissionReview(toolMsg, review)
		}
		deduped, msgNewTools := dedupState.DeduplicateToolBlocks(toolMsg)
		dedupState = dedupState.RecordLoadedTools(msgNewTools...)
		newTools = append(newTools, msgNewTools...)
		pendingEmits = append(pendingEmits, deduped)

		toolMsgs = append(toolMsgs, deduped)
		if dedupedTool, ok := deduped.(*message.Tool); ok {
			if todos, ok := extractTodos(dedupedTool); ok {
				updatedTodos = todos
				hasTodos = true
				pendingEmits = append(pendingEmits, api.TodosUpdatedEvent{Todos: updatedTodos})
			}
		}
	}

	var readBatch []preparedReadCall
	flushReadBatch := func() error {
		if len(readBatch) == 0 {
			return nil
		}

		results, err := n.executeReadBatch(ctx, readBatch)
		readBatch = nil

		if err != nil {
			return err
		}

		for _, msg := range results {
			recordToolResult(msg, nil)
		}

		return nil
	}

	for _, tc := range unfulfilled {
		if tc.Name == "ask_question" || tc.Name == "exit_plan_mode" {
			if err := flushReadBatch(); err != nil {
				return nil, err
			}

			plan, err := n.tools.Prepare(ctx, tc)
			if err == nil {
				var access tools.AccessDecision
				var req *api.PermissionRequest

				access, req, err = n.permissions.Evaluate(plan)
				if err == nil {
					switch access {
					case tools.AccessAsk:
						if req == nil {
							err = tools.ErrPermissionDenied
						} else if res, approved := n.reviewAutoAsk(ctx, req, plan, userIntent, reviewCache); approved {
							// A reviewer approval only clears the permission
							// gate to ask: the question or plan review below
							// still interrupts for the human.
							emitPermissionReview(ctx, req, res.Receipt)
						} else if ctx.Err() != nil {
							return nil, ctx.Err()
						} else {
							if summary := permreview.DeferralSummary(res); summary != "" {
								req.ReviewReason = summary
							}
							addPending(req, plan)

							continue
						}
					case tools.AccessAllow:
					default:
						err = tools.ErrPermissionDenied
					}
				}
			}

			if err == nil {
				if tc.Name == "exit_plan_mode" {
					var pr api.PlanReviewRequest

					pr, err = newPlanReviewRequest(tc, plan)
					if err == nil {
						planReviews = append(planReviews, pr)
						continue
					}
				} else {
					var q api.QuestionRequest

					q, err = newQuestionRequest(tc)
					if err == nil {
						questions = append(questions, q)
						continue
					}
				}
			}
			n.recordFailure(ctx, tc, err)

			msg, msgErr := newErrorToolMessage(tc, err.Error())
			if msgErr != nil {
				return nil, msgErr
			}
			pendingEmits = append(pendingEmits, msg)
			toolMsgs = append(toolMsgs, msg)

			continue
		}

		plan, err := n.tools.Prepare(ctx, tc)
		if err != nil {
			if flushErr := flushReadBatch(); flushErr != nil {
				return nil, flushErr
			}
			n.recordFailure(ctx, tc, err)

			msg, msgErr := newErrorToolMessage(tc, err.Error())
			if msgErr != nil {
				return nil, msgErr
			}
			pendingEmits = append(pendingEmits, msg)
			toolMsgs = append(toolMsgs, msg)

			continue
		}
		plans[tc.ID] = plan

		access, req, err := n.permissions.Evaluate(plan)
		if err != nil {
			if flushErr := flushReadBatch(); flushErr != nil {
				return nil, flushErr
			}
			n.recordFailure(ctx, tc, err)

			msg, msgErr := newErrorToolMessage(tc, err.Error())
			if msgErr != nil {
				return nil, msgErr
			}
			pendingEmits = append(pendingEmits, msg)
			toolMsgs = append(toolMsgs, msg)

			continue
		}

		if access == tools.AccessAllow && isParallelReadOnly(tc, plan) {
			readBatch = append(readBatch, preparedReadCall{tc: tc, plan: plan})
			continue
		}

		if err := flushReadBatch(); err != nil {
			return nil, err
		}

		toolMsg, pendingReq, review, err := n.evaluatePreparedCall(ctx, tc, plan, access, req, userIntent, reviewCache)
		if err != nil {
			return nil, err
		}

		if pendingReq != nil {
			addPending(pendingReq, plan)
			continue
		}
		recordToolResult(toolMsg, review)
	}

	if err := flushReadBatch(); err != nil {
		return nil, err
	}

	for _, ev := range pendingEmits {
		emit(ctx, ev)
	}

	if len(pending) > 0 || len(questions) > 0 || len(planReviews) > 0 {
		return graph.InterruptUpdate[State](func(s State) State {
			s.Messages = append(s.Messages, toolMsgs...)
			s.PendingPermissions = clonePermissionRequests(pending)
			s.PendingToolPlans = pendingPlans
			s.PermissionDecisions = nil
			s.PendingQuestions = cloneQuestionRequests(questions)
			s.QuestionResponses = nil
			s.PendingPlanReviews = clonePlanReviewRequests(planReviews)

			s.PlanReviewDecisions = nil
			if hasTodos {
				s.Todos = slices.Clone(updatedTodos)
			}
			s = applyPlanToolStateUpdates(s, toolToolMessages(toolMsgs))
			s = s.RecordLoadedTools(newTools...)
			s.recalculateContext(n.static, n.limits)
			emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

			return s
		}), nil
	}

	return n.appendToolMessagesUpdate(ctx, toolMsgs, unfulfilled, plans, updatedTodos, hasTodos, newTools), nil
}

func newPlanReviewRequest(tc *message.ToolCall, plan *tools.Plan) (api.PlanReviewRequest, error) {
	if plan == nil || plan.PlanReview == nil {
		return api.PlanReviewRequest{}, fmt.Errorf("%w: plan review payload missing", ErrInvalidConfig)
	}

	return api.PlanReviewRequest{
		ID:         uuid.NewString(),
		ToolCallID: tc.ID,
		Path:       plan.PlanReview.Path,
		Content:    plan.PlanReview.Content,
	}, nil
}

func planReviewOutcome(dec api.PlanReviewDecision) tools.PlanReviewOutcome {
	if dec.Canceled {
		return tools.PlanReviewOutcome{Approved: false}
	}

	return tools.PlanReviewOutcome{
		Approved: dec.Approved,
		Mode:     dec.Mode,
		Feedback: strings.TrimSpace(dec.Feedback),
	}
}

func applyPlanToolStateUpdates(s State, results []*message.Tool) State {
	for _, res := range results {
		if res == nil || res.IsError {
			continue
		}

		switch res.Name {
		case "enter_plan_mode":
			s.Mode = api.ModePlan
		case "exit_plan_mode":
			if out, ok := res.StructuredContent.(api.ExitPlanModeOutput); ok {
				if out.PlanPath != "" {
					s.PlanPath = out.PlanPath
				}

				if out.Approved && out.Mode != "" {
					s.Mode = api.PermissionMode(out.Mode)
				}
			}
		}
	}

	return s
}

func newQuestionRequest(tc *message.ToolCall) (api.QuestionRequest, error) {
	data, err := json.Marshal(tc.Args)
	if err != nil {
		return api.QuestionRequest{}, err
	}

	var input api.AskQuestionInput
	if err := json.Unmarshal(data, &input); err != nil {
		return api.QuestionRequest{}, err
	}

	return api.QuestionRequest{
		ID:          uuid.NewString(),
		ToolCallID:  tc.ID,
		Title:       input.Title,
		Description: input.Description,
		Questions:   input.Questions,
	}, nil
}

func (n *ToolsNode) evaluatePreparedCall(
	ctx context.Context,
	tc *message.ToolCall,
	plan *tools.Plan,
	access tools.AccessDecision,
	req *api.PermissionRequest,
	userIntent string,
	reviewCache map[string]cachedAutoReview,
) (*message.Tool, *api.PermissionRequest, *api.PermissionReview, error) {
	var receipt *api.PermissionReview

	if access == tools.AccessAsk && req != nil {
		res, approved := n.reviewAutoAsk(ctx, req, plan, userIntent, reviewCache)
		if !approved {
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, err
			}

			recheck, _, recErr := n.permissions.Evaluate(plan)
			if recErr != nil {
				n.recordFailure(ctx, tc, recErr)
				msg, msgErr := newErrorToolMessage(tc, recErr.Error())

				return msg, nil, nil, msgErr
			}

			if recheck == tools.AccessDeny {
				n.recordTool(ctx, tc, metrics.StatusDenied, "permission_denied", 0)
				msg, msgErr := newErrorToolMessage(tc, tools.ErrPermissionDenied.Error())

				return msg, nil, nil, msgErr
			}

			if summary := permreview.DeferralSummary(res); summary != "" {
				req.ReviewReason = summary
			}

			return nil, req, nil, nil
		}
		receipt = res.Receipt
		// Audit the approval before execution so the timeline records it
		// even if the tool later hangs or the turn is interrupted.
		emitPermissionReview(ctx, req, receipt)
	}

	if access == tools.AccessDeny {
		n.recordTool(ctx, tc, metrics.StatusDenied, "permission_denied", 0)
		msg, msgErr := newErrorToolMessage(tc, tools.ErrPermissionDenied.Error())

		return msg, nil, nil, msgErr
	}

	msg, execErr := n.executeTool(ctx, tc, plan.ReadOnly, plan.Unsandboxed)
	if execErr != nil {
		return nil, nil, nil, fmt.Errorf("harness: execute tool %q: %w", tc.Name, execErr)
	}

	return msg, nil, receipt, nil
}

func (n *ToolsNode) resumeCalls(
	ctx context.Context,
	unfulfilled []*message.ToolCall,
	pending []api.PermissionRequest,
	decisions map[string]api.PermissionDecision,
	questions []api.QuestionRequest,
	answers map[string]api.QuestionResponse,
	planReviews []api.PlanReviewRequest,
	planReviewDecisions map[string]api.PlanReviewDecision,
	loadedTools []string,
) (graph.Command[State], error) {
	pendingByCall := make(map[string]api.PermissionRequest, len(pending))
	for _, req := range pending {
		pendingByCall[req.ToolCallID] = req
	}

	questionsByCall := make(map[string]api.QuestionRequest, len(questions))
	for _, req := range questions {
		questionsByCall[req.ToolCallID] = req
	}

	planReviewsByCall := make(map[string]api.PlanReviewRequest, len(planReviews))
	for _, req := range planReviews {
		planReviewsByCall[req.ToolCallID] = req
	}

	toolMsgs := make(message.MessageList, 0, len(unfulfilled))
	pendingEmits := make([]any, 0, len(unfulfilled))
	var nextQuestions []api.QuestionRequest
	var nextPlanReviews []api.PlanReviewRequest
	var updatedTodos []api.TodoItem
	var hasTodos bool
	var newTools []string

	// Re-prepare each resumed call so rule matching can read plan.Target/Paths.
	// DryRun preparation is side-effect-free, so this is safe to repeat.
	var plans map[string]*tools.Plan
	if n.tools != nil {
		plans = make(map[string]*tools.Plan, len(unfulfilled))
		for _, tc := range unfulfilled {
			if plan, err := n.tools.Prepare(ctx, tc); err == nil {
				plans[tc.ID] = plan
			}
		}
	}

	dedupState := State{LoadedTools: loadedTools}

	for _, tc := range unfulfilled {
		if req, ok := planReviewsByCall[tc.ID]; ok {
			dec, found := lookupPlanReviewDecision(planReviewDecisions, req)
			if !found {
				return nil, ErrPendingPlanReviewsUnresolved
			}
			outcome := planReviewOutcome(dec)

			toolMsg, err := n.executeTool(tools.WithPlanReviewOutcome(ctx, outcome), tc, true, false)
			if err != nil {
				return nil, fmt.Errorf("harness: execute tool %q: %w", tc.Name, err)
			}
			pendingEmits = append(pendingEmits, toolMsg)
			toolMsgs = append(toolMsgs, toolMsg)

			continue
		}

		if req, ok := questionsByCall[tc.ID]; ok {
			response, found := lookupQuestionResponse(answers, req)
			if !found {
				return nil, ErrPendingQuestionsUnresolved
			}
			out := api.AskQuestionOutput{
				Canceled: response.Canceled,
				Answers:  make([]api.QuestionAnswer, 0, len(response.Answers)),
			}
			matched := make([]int, len(req.Questions))
			used := make([]bool, len(response.Answers))

			for i := range matched {
				matched[i] = -1
				if i < len(response.Answers) && response.Answers[i].Question == req.Questions[i].Question {
					matched[i] = i
					used[i] = true
				}
			}

			for i, question := range req.Questions {
				if matched[i] >= 0 {
					continue
				}

				for j, answer := range response.Answers {
					if !used[j] && answer.Question == question.Question {
						matched[i] = j
						used[j] = true

						break
					}
				}
			}

			for _, j := range matched {
				if j < 0 {
					continue
				}
				answer := response.Answers[j]
				converted := api.QuestionAnswer{
					Question:  answer.Question,
					Selected:  slices.Clone(answer.Selected),
					Text:      answer.Text,
					Confirmed: answer.Confirmed,
				}
				out.Answers = append(out.Answers, converted)
			}

			for i, answer := range response.Answers {
				if !used[i] {
					out.Answers = append(
						out.Answers,
						api.QuestionAnswer{
							Question: answer.Question,
							Selected: slices.Clone(answer.Selected),
							Text:     answer.Text,
						},
					)
				}
			}

			data, err := json.Marshal(out)
			if err != nil {
				return nil, err
			}
			msg := &message.Tool{
				ID:                uuid.NewString(),
				ToolCallID:        tc.ID,
				Name:              tc.Name,
				Content:           message.Content{&message.TextBlock{Text: string(data)}},
				StructuredContent: out,
			}
			n.recordTool(ctx, tc, metrics.StatusOK, "", 0)
			pendingEmits = append(pendingEmits, msg)
			toolMsgs = append(toolMsgs, msg)

			continue
		}

		req, ok := pendingByCall[tc.ID]
		if !ok {
			return nil, ErrPendingPermissionsUnresolved
		}

		if tc.Name == "ask_question" || tc.Name == "exit_plan_mode" {
			dec, ok := lookupDecision(decisions, req)
			if !ok {
				return nil, ErrPendingPermissionsUnresolved
			}

			if err := n.permissions.ApplyDecision(&req, dec); err != nil {
				n.recordFailure(ctx, tc, err)

				msg, msgErr := newErrorToolMessage(tc, err.Error())
				if msgErr != nil {
					return nil, msgErr
				}
				pendingEmits = append(pendingEmits, msg)
				toolMsgs = append(toolMsgs, msg)

				continue
			}

			if tc.Name == "exit_plan_mode" {
				pr, err := newPlanReviewRequest(tc, plans[tc.ID])
				if err != nil {
					return nil, err
				}
				nextPlanReviews = append(nextPlanReviews, pr)
			} else {
				question, err := newQuestionRequest(tc)
				if err != nil {
					return nil, err
				}
				nextQuestions = append(nextQuestions, question)
			}

			continue
		}

		var planReadOnly bool
		if p, ok := plans[tc.ID]; ok && p != nil {
			planReadOnly = p.ReadOnly
		}

		toolMsg, err := n.resumeSingleCall(ctx, tc, req, decisions, planReadOnly)
		if err != nil {
			return nil, err
		}
		deduped, msgNewTools := dedupState.DeduplicateToolBlocks(toolMsg)
		dedupState = dedupState.RecordLoadedTools(msgNewTools...)
		newTools = append(newTools, msgNewTools...)
		pendingEmits = append(pendingEmits, deduped)

		toolMsgs = append(toolMsgs, deduped)
		if dedupedTool, ok := deduped.(*message.Tool); ok {
			if todos, ok := extractTodos(dedupedTool); ok {
				updatedTodos = todos
				hasTodos = true
				pendingEmits = append(pendingEmits, api.TodosUpdatedEvent{Todos: updatedTodos})
			}
		}
	}

	for _, ev := range pendingEmits {
		emit(ctx, ev)
	}

	if len(nextQuestions) > 0 || len(nextPlanReviews) > 0 {
		return graph.InterruptUpdate[State](func(s State) State {
			s = n.appendToolMessagesUpdate(ctx, toolMsgs, unfulfilled, plans, updatedTodos, hasTodos, newTools)(s)
			s.PendingQuestions = cloneQuestionRequests(nextQuestions)
			s.PendingPlanReviews = clonePlanReviewRequests(nextPlanReviews)

			return s
		}), nil
	}

	return n.appendToolMessagesUpdate(ctx, toolMsgs, unfulfilled, plans, updatedTodos, hasTodos, newTools), nil
}

func (n *ToolsNode) resumeSingleCall(
	ctx context.Context,
	tc *message.ToolCall,
	req api.PermissionRequest,
	decisions map[string]api.PermissionDecision,
	planReadOnly bool,
) (*message.Tool, error) {
	dec, ok := lookupDecision(decisions, req)
	if !ok {
		return nil, ErrPendingPermissionsUnresolved
	}

	if err := n.permissions.ApplyDecision(&req, dec); err != nil {
		n.recordFailure(ctx, tc, err)
		return newErrorToolMessage(tc, err.Error())
	}

	if dec.AllowsOnce() {
		n.permissions.RecordApproval(&req, permissions.ApprovedByUser)
	}

	// The pending request carries the exact posture the user was shown and
	// approved, so resume execution re-applies it instead of re-deriving.
	toolMsg, err := n.executeTool(ctx, tc, planReadOnly, req.Unsandboxed)
	if err != nil {
		return nil, fmt.Errorf("harness: execute tool %q: %w", tc.Name, err)
	}

	return toolMsg, nil
}

func firstNonToolIndex(messages message.MessageList, start int) int {
	idx := start
	for idx < len(messages) {
		if _, isTool := messages[idx].(*message.Tool); !isTool {
			return idx
		}
		idx++
	}

	return idx
}

func clearPermissionsUpdate() graph.Update[State] {
	return func(s State) State {
		s.PendingPermissions = nil
		s.PendingToolPlans = nil
		s.PermissionDecisions = nil
		s.PendingQuestions = nil
		s.QuestionResponses = nil
		s.PendingPlanReviews = nil
		s.PlanReviewDecisions = nil

		return s
	}
}

func (n *ToolsNode) appendToolMessagesUpdate(
	ctx context.Context,
	toolMsgs message.MessageList,
	calls []*message.ToolCall,
	plans map[string]*tools.Plan,
	todos []api.TodoItem,
	hasTodos bool,
	newTools []string,
) graph.Update[State] {
	return func(s State) State {
		s = s.AppendMessages(toolMsgs, MessageUpdateOptions{Static: n.static, Limits: n.limits})
		s.PendingPermissions = nil
		s.PendingToolPlans = nil
		s.PermissionDecisions = nil
		s.PendingQuestions = nil
		s.QuestionResponses = nil
		s.PendingPlanReviews = nil

		s.PlanReviewDecisions = nil
		if hasTodos {
			s.Todos = slices.Clone(todos)
		}
		s = s.RecordLoadedTools(newTools...)
		toolResults := toolToolMessages(toolMsgs)
		s = applyPlanToolStateUpdates(s, toolResults)
		s = s.RecordLoadedSkills(loadedSkillsFromToolResults(toolResults)...)
		// Smart rule matching after tool results are appended: tool-name and
		// path triggers auto-inject matching conditional rules as reminders.
		if n.rules != nil {
			reminder, loaded := n.rules.MatchToolBatch(calls, plans, toolResults, s)
			if len(loaded) > 0 {
				s = s.RecordLoadedRules(ruleLoadedNames(loaded)...)
			}

			if reminder != nil {
				s = s.AppendMessage(reminder, MessageUpdateOptions{Static: n.static, Limits: n.limits})

				for _, ev := range loaded {
					if ev.Trigger != "manual" {
						emit(ctx, ev)
					}
				}
			}
		}
		emit(ctx, api.ContextUpdatedEvent{Context: s.Context})

		return s
	}
}

func loadedSkillsFromToolResults(results []*message.Tool) []string {
	var names []string

	for _, res := range results {
		if res == nil || res.IsError || res.Name != "load_skill" {
			continue
		}

		if out, ok := res.StructuredContent.(api.LoadSkillOutput); ok && strings.TrimSpace(out.Skill) != "" {
			names = append(names, strings.TrimSpace(out.Skill))
		}
	}

	return names
}

// toolToolMessages extracts the *message.Tool results from a mixed message list.
func toolToolMessages(msgs message.MessageList) []*message.Tool {
	var out []*message.Tool

	for _, m := range msgs {
		if t, ok := m.(*message.Tool); ok {
			out = append(out, t)
		}
	}

	return out
}

func lookupQuestionResponse(
	answers map[string]api.QuestionResponse,
	req api.QuestionRequest,
) (api.QuestionResponse, bool) {
	if response, ok := answers[req.ID]; ok {
		return response, true
	}
	response, ok := answers[req.ToolCallID]

	return response, ok
}

func lookupPlanReviewDecision(
	decisions map[string]api.PlanReviewDecision,
	req api.PlanReviewRequest,
) (api.PlanReviewDecision, bool) {
	if dec, ok := decisions[req.ID]; ok {
		return dec, true
	}
	dec, ok := decisions[req.ToolCallID]

	return dec, ok
}

func lookupDecision(
	decisions map[string]api.PermissionDecision,
	req api.PermissionRequest,
) (api.PermissionDecision, bool) {
	if len(decisions) == 0 {
		return api.PermissionDecision{}, false
	}

	if dec, ok := decisions[req.ID]; ok && isValidDecisionKind(dec.Kind) {
		return dec, true
	}

	if dec, ok := decisions[req.ToolCallID]; ok && isValidDecisionKind(dec.Kind) {
		return dec, true
	}

	return api.PermissionDecision{}, false
}

func isValidDecisionKind(k api.DecisionKind) bool {
	switch k {
	case api.DecisionAllowOnce, api.DecisionAllowSession, api.DecisionReject:
		return true
	default:
		return false
	}
}

func newErrorToolMessage(tc *message.ToolCall, errText string) (*message.Tool, error) {
	return &message.Tool{
		ID:         uuid.NewString(),
		ToolCallID: tc.ID,
		Name:       tc.Name,
		IsError:    true,
		Content: message.Content{
			&message.TextBlock{Text: errText},
		},
	}, nil
}
