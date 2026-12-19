package harness

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"text/template"
	"time"

	"unicode/utf8"

	"github.com/masterkeysrd/loom/graph"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/tokenizer"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

// StaticContext represents the token cost of the static prefix (system prompt,
// workspace context files, tools, skills, and subagents) measured at harness init.
type StaticContext struct {
	SystemPrompt int
	ContextFiles int
	SystemTools  int
	CustomTools  int
	MCPTools     int
	Skills       int
	Subagents    int
	Rules        int
}

// Total returns the sum of all static context token buckets.
func (s StaticContext) Total() int {
	return s.SystemPrompt + s.ContextFiles + s.SystemTools + s.CustomTools +
		s.MCPTools + s.Skills + s.Subagents + s.Rules
}

// Breakdown converts StaticContext into an api.ContextBreakdown.
func (s StaticContext) Breakdown() api.ContextBreakdown {
	return api.ContextBreakdown{
		SystemPrompt: s.SystemPrompt,
		ContextFiles: s.ContextFiles,
		SystemTools:  s.SystemTools,
		CustomTools:  s.CustomTools,
		MCPTools:     s.MCPTools,
		Skills:       s.Skills,
		Subagents:    s.Subagents,
		Rules:        s.Rules,
	}
}

// StaticContextFromBreakdown creates a StaticContext from an api.ContextBreakdown.
func StaticContextFromBreakdown(b api.ContextBreakdown) StaticContext {
	return StaticContext{
		SystemPrompt: b.SystemPrompt,
		ContextFiles: b.ContextFiles,
		SystemTools:  b.SystemTools,
		CustomTools:  b.CustomTools,
		MCPTools:     b.MCPTools,
		Skills:       b.Skills,
		Subagents:    b.Subagents,
		Rules:        b.Rules,
	}
}

// estimateTokens returns an approximate token count using the code-calibrated
// tokenizer density (⌈bytes / 3⌉).
func estimateTokens(s string) int {
	return tokenizer.Estimate(s)
}

// videoTokenEstimate is the fixed token estimate for a video block, whose real
// cost depends on duration and frame sampling the daemon does not decode.
const videoTokenEstimate = 4096

// estimateBlockTokens estimates token usage for an individual message block.
func estimateBlockTokens(b message.Block) int {
	if b == nil {
		return 0
	}
	switch blk := b.(type) {
	case *message.TextBlock:
		return estimateTokens(blk.Text)
	case *message.ThinkingBlock:
		return estimateTokens(blk.Thinking)
	case *message.ToolCall:
		data, _ := json.Marshal(blk.Args)
		return estimateTokens(blk.Name) + estimateTokens(string(data))
	case *message.ImageBlock:
		return 1024
	case *message.DocumentBlock:
		desc, _, _ := media.DescriptorFromBlock(blk)
		if desc.ByteSize > 0 {
			return min(16384, max(1024, int(desc.ByteSize/256)))
		}

		return 2048
	case *message.AudioBlock:
		return 1024 + estimateTokens(blk.Transcript)
	case *message.VideoBlock:
		return videoTokenEstimate
	default:
		return estimateTokens(fmt.Sprint(blk))
	}
}

// CompactionTriggerTokens calculates the safety reserve and auto-compaction trigger
// threshold per compaction.md Section 2.4.
func CompactionTriggerTokens(limits models.Limits) (reserveTokens, triggerTokens int) {
	contextLimit := limits.Context
	if contextLimit <= 0 {
		contextLimit = 128000
	}

	outputLimit := limits.Output
	if outputLimit <= 0 {
		outputLimit = 16384
	}

	outputReserve := min(outputLimit, 32000)

	safetyMargin := int(float64(contextLimit) * 0.03)
	if safetyMargin < 8000 {
		safetyMargin = 8000
	} else if safetyMargin > 32000 {
		safetyMargin = 32000
	}

	reserveTokens = outputReserve + safetyMargin
	triggerTokens = max(contextLimit-reserveTokens, 0)

	return reserveTokens, triggerTokens
}

type messageEstimate struct {
	content    message.Content
	structured any
	name       string
	role       message.Role
	summary    bool
	tokens     int
	tools      int
	valid      bool
}

func estimateFor(msg message.Message, prior messageEstimate) messageEstimate {
	if msg == nil {
		return messageEstimate{}
	}
	var structured any

	var name string
	if tool, ok := msg.(*message.Tool); ok {
		structured, name = tool.StructuredContent, tool.Name
	}

	summary := msg.Role() == message.RoleUser && SystemKindOf(msg) == SystemKindCompaction
	if prior.valid && prior.role == msg.Role() && prior.name == name && prior.summary == summary &&
		reflect.DeepEqual(prior.content, msg.GetContent()) && reflect.DeepEqual(prior.structured, structured) {
		return prior
	}

	next := messageEstimate{name: name, role: msg.Role(), summary: summary}
	for _, block := range msg.GetContent() {
		count := estimateBlockTokens(block)

		next.tokens += count
		if _, ok := block.(*message.ToolCall); ok {
			next.tools += count
		}
	}

	if tool, ok := msg.(*message.Tool); ok {
		next.tokens += estimateTokens(name)

		if structured != nil {
			data, err := tool.CanonicalStructuredContent()
			if err != nil {
				return next
			}
			next.tokens += estimateTokens(string(data))

			dst := reflect.New(reflect.TypeOf(structured))
			if err := json.Unmarshal(data, dst.Interface()); err != nil {
				return next
			}
			next.structured = dst.Elem().Interface()
		}
	}

	content := msg.GetContent()
	if content != nil {
		next.content = make(message.Content, len(content))
	}

	for i, block := range content {
		switch b := block.(type) {
		case nil:
			continue
		case *message.TextBlock:
			next.content[i] = &message.TextBlock{
				Text:        b.Text,
				Annotations: b.Annotations.Clone(),
				Extras:      b.Extras,
			}
		case *message.ThinkingBlock:
			next.content[i] = &message.ThinkingBlock{
				ID:       b.ID,
				Thinking: b.Thinking,
				Extras:   b.Extras,
			}
		default:
			data, err := json.Marshal(content[i : i+1])
			if err != nil {
				return next
			}

			var cloned message.Content
			if err := json.Unmarshal(data, &cloned); err != nil || len(cloned) != 1 {
				return next
			}
			next.content[i] = cloned[0]
		}
	}
	next.valid = reflect.DeepEqual(next.content, content) && reflect.DeepEqual(next.structured, structured)

	return next
}

func (s *State) recalculateContext(static StaticContext, limits models.Limits) {
	estimates := make([]messageEstimate, len(s.Messages))
	for i, msg := range s.Messages {
		var prior messageEstimate
		if i < len(s.estimates) {
			prior = s.estimates[i]
		}
		estimates[i] = estimateFor(msg, prior)
	}
	s.estimates = estimates
	s.Context = contextFromEstimates(static, *s, limits)
}

func contextFromEstimates(static StaticContext, state State, limits models.Limits) api.ContextState {
	contextLimit := limits.Context
	if contextLimit <= 0 {
		contextLimit = 128000
	}

	outputLimit := limits.Output
	if outputLimit <= 0 {
		outputLimit = 16384
	}

	reserveTokens, triggerTokens := CompactionTriggerTokens(limits)
	const minConversationHeadroom = 4096

	if ceiling := state.EffectiveMaxTokens; ceiling > static.Total()+1 && ceiling < contextLimit {
		effectiveLimits := limits
		effectiveLimits.Context = ceiling
		effectiveLimits.Output = min(outputLimit, ceiling/4)
		_, trigger := CompactionTriggerTokens(effectiveLimits)
		trigger = min(ceiling-1, max(trigger, static.Total()+minConversationHeadroom))

		if trigger < triggerTokens {
			triggerTokens = trigger
			reserveTokens = ceiling - trigger
		}
	}

	rawSummary := 0
	rawUser := 0
	rawAgent := 0
	rawTools := 0

	for _, est := range state.estimates {
		switch {
		case est.summary:
			rawSummary += est.tokens
		case est.role == message.RoleAssistant:
			rawTools += est.tools
			rawAgent += est.tokens - est.tools
		case est.role == message.RoleTool:
			rawTools += est.tokens
		default:
			rawUser += est.tokens
		}
	}

	staticTotal := static.Total()
	rawConversationEstimate := rawSummary + rawUser + rawAgent + rawTools

	// Locate the latest Assistant message with valid TokenMetrics
	lastAsstIdx := -1
	var lastAsst *message.Assistant

	for i, v := range slices.Backward(state.Messages) {
		if asst, ok := v.(*message.Assistant); ok && asst != nil {
			if asst.Metrics != nil &&
				(asst.Metrics.TotalTokens > 0 || (asst.Metrics.Tokens.Input+asst.Metrics.Tokens.Output) > 0) {
				lastAsstIdx = i
				lastAsst = asst

				break
			}
		}
	}

	var usedTokens int
	var inputTokens, outputTokens, cachedTokens int

	if lastAsstIdx >= 0 {
		asstTokens := lastAsst.Metrics.TotalTokens
		if asstTokens == 0 {
			asstTokens = lastAsst.Metrics.Tokens.Input + lastAsst.Metrics.Tokens.Output
		}
		trailingEstimate := 0
		for j := lastAsstIdx + 1; j < len(state.Messages); j++ {
			trailingEstimate += state.estimates[j].tokens
		}
		usedTokens = asstTokens + trailingEstimate
		inputTokens = lastAsst.Metrics.Tokens.Input
		outputTokens = lastAsst.Metrics.Tokens.Output
		cachedTokens = lastAsst.Metrics.Tokens.CacheRead
	} else {
		usedTokens = staticTotal + rawConversationEstimate
		cachedTokens = state.Context.CachedTokens
	}

	if cachedTokens > usedTokens {
		usedTokens = cachedTokens
	}

	if lastAsstIdx < 0 && state.Context.UsedTokens > usedTokens {
		usedTokens = state.Context.UsedTokens
	}

	var summaryTokens, userTokens, agentTokens, toolTokens int

	if rawConversationEstimate > 0 {
		convUsed := max(0, usedTokens-staticTotal)
		scale := float64(convUsed) / float64(rawConversationEstimate)
		summaryTokens = int(math.Round(float64(rawSummary) * scale))
		userTokens = int(math.Round(float64(rawUser) * scale))
		agentTokens = int(math.Round(float64(rawAgent) * scale))
		toolTokens = int(math.Round(float64(rawTools) * scale))
	}

	freeTokens := max(0, triggerTokens-usedTokens)

	breakdown := api.ContextBreakdown{
		SystemPrompt:   static.SystemPrompt,
		ContextFiles:   static.ContextFiles,
		SystemTools:    static.SystemTools,
		CustomTools:    static.CustomTools,
		MCPTools:       static.MCPTools,
		Skills:         static.Skills,
		Subagents:      static.Subagents,
		Rules:          static.Rules,
		Summary:        summaryTokens,
		UserMessages:   userTokens,
		AgentResponses: agentTokens,
		ToolCalls:      toolTokens,
	}

	return api.ContextState{
		UsedTokens:    usedTokens,
		MaxTokens:     contextLimit,
		OutputLimit:   outputLimit,
		ReserveTokens: reserveTokens,
		TriggerTokens: triggerTokens,
		FreeTokens:    freeTokens,
		Breakdown:     breakdown,
		InputTokens:   inputTokens,
		OutputTokens:  outputTokens,
		CachedTokens:  cachedTokens,
		Compactions:   state.Context.Compactions,
		LastCompacted: state.Context.LastCompacted,
	}
}

// extractUserRequests deterministically extracts chronological user prompts across turns,
// preserving any earlier # User Requests from preceding compaction messages.
func extractUserRequests(messages message.MessageList) []string {
	var userRequests []string

	for _, msg := range messages {
		if SystemKindOf(msg) == SystemKindCompaction {
			switch requests := msg.GetMetadata()[MetaCompactionRequests].(type) {
			case []string:
				userRequests = append(userRequests, requests...)
			case []any:
				for _, value := range requests {
					if request, ok := value.(string); ok {
						userRequests = append(userRequests, request)
					}
				}
			}

			break
		}
	}

	// Append chronological real user requests
	for _, msg := range messages {
		u, ok := msg.(*message.User)
		if !ok || u == nil {
			continue
		}

		if SystemKindOf(u) != "" {
			continue
		}

		text := strings.TrimSpace(u.GetContent().Text())
		if text != "" {
			userRequests = append(userRequests, text)
		}
	}

	// Keep up to last N = 10 requests, always keeping the latest
	if len(userRequests) > 10 {
		userRequests = userRequests[len(userRequests)-10:]
	}

	return userRequests
}

// splitEntryCompactionMessages splits messages into the history prefix up to the last
// Assistant message and any trailing non-tool messages (such as a newly arrived user prompt)
// when triggered by entry auto-compaction. For mid-turn or manual compaction, returns all
// messages without splitting.
func splitEntryCompactionMessages(msgs message.MessageList, trigger string) (history, trailing message.MessageList) {
	if trigger != "auto" {
		return msgs, nil
	}
	lastAsstIdx := -1

	for i, m := range slices.Backward(msgs) {
		if _, ok := m.(*message.Assistant); ok {
			lastAsstIdx = i
			break
		}
	}

	if lastAsstIdx <= 0 || lastAsstIdx == len(msgs)-1 {
		return msgs, nil
	}

	for _, m := range msgs[lastAsstIdx+1:] {
		if _, isTool := m.(*message.Tool); isTool {
			// Mid-turn after tools: tool results cannot be separated from their Assistant tool_call.
			return msgs, nil
		}
	}

	return msgs[:lastAsstIdx+1], msgs[lastAsstIdx+1:]
}

// formatTodos formats the session todo checklist for compaction summary injection.
func formatTodos(todos []api.TodoItem) string {
	if len(todos) == 0 {
		return "- (none)"
	}
	var sb strings.Builder

	for i, t := range todos {
		if i > 0 {
			sb.WriteString("\n")
		}
		fmt.Fprintf(&sb, "- [%s] %s", t.Status, t.Content)
	}

	return sb.String()
}

// buildContextSummaryMessage creates the synthetic <context_summary> message replacing state.Messages.
func buildContextSummaryMessage(
	userRequests []string,
	todos []api.TodoItem,
	summary string,
	trigger string,
	focus string,
	hasTrailing bool,
) message.Message {
	var sb strings.Builder
	sb.WriteString("<context_summary>\n")
	sb.WriteString("The conversation history prior to this point was compacted to free context window space.\n\n")

	sb.WriteString("# User Requests (Chronological)\n")

	if len(userRequests) == 0 {
		sb.WriteString("1. (none)\n")
	} else {
		for i, req := range userRequests {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, req)
		}
	}
	sb.WriteString("\n")

	sb.WriteString("# Active Todos\n")
	sb.WriteString(formatTodos(todos))
	sb.WriteString("\n\n")

	sb.WriteString("# Conversation Summary\n")
	sb.WriteString(strings.TrimSpace(summary))
	sb.WriteString("\n</context_summary>")

	if trigger == "auto" && !hasTrailing {
		sb.WriteString(
			"\n\n" +
				"Continue working on the latest user request above from the current state without asking " +
				"for confirmation or repeating completed steps.",
		)
	}

	meta := map[string]any{
		MetaSystemKind:         SystemKindCompaction,
		MetaCompactionTrigger:  trigger,
		MetaCompactionRequests: slices.Clone(userRequests),
	}
	if strings.TrimSpace(focus) != "" {
		meta[MetaCompactionFocus] = strings.TrimSpace(focus)
	}

	return message.NewUserTextMeta(sb.String(), meta)
}

const maxCompactionTrimAttempts = 4

func pruneCompactionHistory(history message.MessageList) message.MessageList {
	pruned := make(message.MessageList, len(history))
	for i, original := range history {
		msg := message.CloneMessage(original)
		tool, isTool := msg.(*message.Tool)
		content := msg.GetContent()

		for j, block := range content {
			switch b := block.(type) {
			case *message.AudioBlock:
				if strings.TrimSpace(b.Transcript) != "" {
					content[j] = &message.TextBlock{Text: media.TranscriptPlaceholder(b.Transcript)}
				} else {
					content[j] = &message.TextBlock{Text: "[media omitted for compaction]"}
				}
			case *message.ImageBlock, *message.DocumentBlock, *message.VideoBlock:
				content[j] = &message.TextBlock{Text: "[media omitted for compaction]"}
			case *message.ToolReferenceBlock, *message.ToolDefinitionBlock:
				content[j] = &message.TextBlock{Text: "[tool definition omitted for compaction]"}
			case *message.TextBlock:
				if isTool && utf8.RuneCountInString(b.Text) > 2000 {
					content[j] = compactionPreview(b.Text)
				}
			}
		}

		if isTool && tool.StructuredContent != nil {
			data, err := tool.CanonicalStructuredContent()
			if err != nil || utf8.RuneCount(data) > 2000 {
				tool.StructuredContent = nil
				if len(tool.Content) == 0 {
					preview := &message.TextBlock{Text: "[tool output omitted for compaction]"}
					if err == nil {
						preview = compactionPreview(string(data))
					}
					tool.Content = message.Content{preview}
				}
			}
		}
		pruned[i] = msg
	}

	return pruned
}

func compactionPreview(text string) *message.TextBlock {
	runes := []rune(text)

	return &message.TextBlock{Text: string(runes[:500]) +
		"\n[... omitted for compaction ...]\n" + string(runes[len(runes)-500:])}
}

func trimCompactionHistory(history message.MessageList) message.MessageList {
	const anchorKind = "compaction_trim_anchor"
	var starts []int

	for i, msg := range history {
		if i == 0 && SystemKindOf(msg) == anchorKind {
			continue
		}

		if _, isTool := msg.(*message.Tool); !isTool {
			starts = append(starts, i)
		}
	}

	if len(starts) < 2 {
		return nil
	}

	cut := (len(starts)*3 + 9) / 10
	for _, start := range starts[cut:min(cut+2, len(starts))] {
		if _, ok := history[start].(*message.User); ok {
			return history[start:]
		}
	}

	trimmed := history[starts[cut]:]
	if _, ok := trimmed[0].(*message.Assistant); ok {
		anchor := message.NewUserTextMeta("[earlier conversation omitted for compaction]", map[string]any{
			MetaSystemKind: anchorKind,
		})

		return append(message.MessageList{anchor}, trimmed...)
	}

	return trimmed
}

//go:embed prompts/summarize.md
var summarizePromptTemplate string

var summarizeTemplate = template.Must(template.New("summarize").Parse(summarizePromptTemplate))

// CompactionNode performs in-chat conversation summarization and state replacement.
type CompactionNode struct {
	model        *llm.Model
	modelInfo    models.Model
	tools        tools.Container
	systemPrompt string
	limits       models.Limits
	static       StaticContext
	media        MediaReader
	logger       log.Interface
}

var _ Node = (*CompactionNode)(nil)

func (n *CompactionNode) Configure(opts NodeOptions) {
	n.model = opts.Model
	n.modelInfo = opts.ModelInfo
	n.tools = opts.Tools
	n.systemPrompt = strings.TrimSpace(opts.SystemPrompt)
	n.limits = opts.Limits
	n.static = opts.Static
	n.media = opts.Media
}

// NewCompactionNode constructs a new CompactionNode bound to dependencies.
func NewCompactionNode(cfg CompactionNodeConfig) *CompactionNode {
	return &CompactionNode{
		logger: cfg.Logger.ForComponent("harness.compact"),
	}
}

func (n *CompactionNode) historyExceedsBudget(
	state State,
	history message.MessageList,
	promptTokens int,
) bool {
	limits := n.limits
	if ceiling := state.EffectiveMaxTokens; ceiling > 0 && ceiling < limits.Context {
		limits.Context = ceiling
		limits.Output = min(limits.Output, ceiling/4)
	}

	contextLimit := limits.Context
	if contextLimit <= 0 {
		contextLimit = 128000
	}

	outputLimit := limits.Output
	if outputLimit <= 0 {
		outputLimit = 16384
	}

	if state.Context.UsedTokens >= contextLimit {
		return true
	}

	budget := contextLimit - min(outputLimit, 32000) - n.static.Total() - promptTokens

	return budget > 0 && estimateHistoryTokens(history) > budget
}

func estimateHistoryTokens(history message.MessageList) int {
	total := 0
	for _, msg := range history {
		total += estimateFor(msg, messageEstimate{}).tokens
	}

	return total
}

// Execute performs in-chat summarization and atomically replaces state.Messages with <context_summary>.
func (n *CompactionNode) Execute(ctx context.Context, state State) (graph.Command[State], error) {
	focus := ""

	trigger := "auto"
	if state.PendingCompaction != nil {
		trigger = "manual"
		focus = state.PendingCompaction.Focus
	}

	compactID := uuid.NewString()
	emit(ctx, api.CompactionStartedEvent{
		ID:      compactID,
		Trigger: trigger,
		Focus:   focus,
	})

	// For entry auto-compaction, split messages into history prefix and trailing user message.
	startTime := time.Now()
	beforeTokens := state.Context.UsedTokens
	history, trailing := splitEntryCompactionMessages(state.Messages, trigger)
	userRequests := extractUserRequests(history)

	var buf strings.Builder

	compactCtx := struct{ Focus string }{
		Focus: strings.TrimSpace(focus),
	}
	if err := summarizeTemplate.Execute(&buf, compactCtx); err != nil {
		return nil, fmt.Errorf("harness: execute compaction prompt template: %w", err)
	}
	prompt := message.NewUserText(buf.String())

	model := n.model
	if defs := n.tools.Definitions(); len(defs) > 0 {
		model = model.BindToolDefs(defs...)
	}

	compactCtxScope := scope.With(ctx, scope.Scope{
		TurnID:  state.LastUserMessageID(),
		Purpose: api.PurposeCompaction,
	})
	invoke := func(model *llm.Model, history message.MessageList) (*message.Assistant, error) {
		messages := make(message.MessageList, 0, len(history)+2)
		if n.systemPrompt != "" {
			messages = append(messages, message.NewSystemText(n.systemPrompt))
		}
		messages = append(messages, history...)
		messages = append(messages, prompt)

		return model.Invoke(compactCtxScope, hydrateMessagesForLLM(n.media, n.modelInfo, messages))
	}

	promptTokens := estimateTokens(buf.String())
	tooLarge := func(err error, history message.MessageList) bool {
		return err != nil &&
			(gateway.IsContextLengthExceeded(err) || n.historyExceedsBudget(state, history, promptTokens))
	}

	resp, err := invoke(model, history)
	if tooLarge(err, history) {
		pruned := pruneCompactionHistory(history)
		resp, err = invoke(n.model, pruned)

		for range maxCompactionTrimAttempts {
			if !tooLarge(err, pruned) {
				break
			}

			pruned = trimCompactionHistory(pruned)
			if len(pruned) == 0 {
				break
			}
			resp, err = invoke(n.model, pruned)
		}
	}

	if err != nil {
		return nil, fmt.Errorf("harness: invoke compaction llm: %w", err)
	}

	summaryText := ""
	if resp != nil {
		summaryText = strings.TrimSpace(resp.GetContent().Text())
	}

	if summaryText == "" {
		return nil, fmt.Errorf("harness: compaction returned empty summary")
	}

	hasTrailing := len(trailing) > 0
	summaryMsg := buildContextSummaryMessage(userRequests, state.Todos, summaryText, trigger, focus, hasTrailing)
	summaryMsg.SetID(compactID)

	return graph.Update[State](func(s State) State {
		s.clearStaleCeiling(n.modelInfo.ID.String())
		s.Messages = slices.Clone(trailing)
		s = s.PrependMessage(summaryMsg, MessageUpdateOptions{SkipContextRecalculation: true})
		s = s.ApplyCompaction(n.static, n.limits)

		afterTokens := s.Context.UsedTokens
		durationMs := time.Since(startTime).Milliseconds()

		emit(ctx, CompactionCompleted{
			ID:           compactID,
			Trigger:      trigger,
			Focus:        focus,
			Summary:      summaryText,
			BeforeTokens: beforeTokens,
			AfterTokens:  afterTokens,
			DurationMs:   durationMs,
		})
		emit(ctx, api.ContextUpdatedEvent{
			Context: s.Context,
		})

		return s
	}), nil
}
