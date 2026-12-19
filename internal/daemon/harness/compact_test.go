package harness_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
)

func TestCompactionOverflowFallbacks(t *testing.T) {
	for _, name := range []string{"prune", "trim"} {
		t.Run(name, func(t *testing.T) {
			_, reg, _ := newTestToolsRegistry(t)
			first := message.NewUserText("old request")
			first.Content = append(
				first.Content,
				&message.ImageBlock{},
				&message.AudioBlock{},
				&message.DocumentBlock{},
			)
			call := &message.Assistant{Content: message.Content{&message.ToolCall{ID: "id", Name: "view"}}}
			large := strings.Repeat("北", 1200) + strings.Repeat("南", 1200)
			result := &message.Tool{
				ToolCallID:        "id",
				Name:              "view",
				Content:           message.Content{&message.TextBlock{Text: large}},
				StructuredContent: map[string]any{"value": large},
			}
			state := harness.State{
				Messages: message.MessageList{
					first,
					call,
					result,
					message.NewUserText("new request"),
					message.NewAssistantText("ok"),
				},
				PendingCompaction: &api.CompactRequest{},
			}
			calls := 0
			provider := &fakeProvider{handler: func(_ context.Context, req *llm.Request) ([]string, string, error) {
				calls++
				switch calls {
				case 1:
					if len(req.Tools) == 0 || msgText(req.Messages[3]) != large {
						t.Error("first attempt did not include tools and full tool output")
					}

					return nil, "", errors.New("context_length_exceeded")
				case 2:
					want := strings.Repeat("北", 500) + "\n[... omitted for compaction ...]\n" + strings.Repeat("南", 500)

					tool := req.Messages[3].(*message.Tool)
					if len(req.Tools) != 0 || msgText(tool) != want || tool.StructuredContent != nil ||
						strings.Count(msgText(req.Messages[1]), "[media omitted for compaction]") != 3 {
						t.Error("pruned request retained heavy payloads or lost head/tail")
					}

					if name == "trim" {
						return nil, "", errors.New("context_length_exceeded")
					}
				case 3:
					if len(req.Tools) != 0 || msgText(req.Messages[1]) != "new request" || len(req.Messages) != 4 {
						t.Error("trim did not remove oldest user and complete tool group")
					}
				default:
					t.Errorf("unexpected attempt %d", calls)
				}

				return []string{"summary"}, "summary", nil
			}}
			node := harness.NewCompactionNode(harness.CompactionNodeConfig{Logger: log.Default()})
			node.Configure(harness.NodeOptions{
				Tools:        reg,
				Model:        newTestModel(t, provider),
				SystemPrompt: "system",
			})

			cmd, err := node.Execute(t.Context(), state)
			if err != nil {
				t.Fatal(err)
			}

			summary := msgText(cmd.Apply(state).Messages[0])
			if !strings.Contains(summary, "1. old request\n2. new request") || msgText(result) != large {
				t.Fatalf("fallback changed original history or lost user requests: %s", summary)
			}
		})
	}
}

func TestCompactionTrimsSingleToolChain(t *testing.T) {
	_, reg, _ := newTestToolsRegistry(t)
	user := message.NewUserText("inspect these files")
	user.Content = append(user.Content,
		&message.ToolReferenceBlock{ToolName: "view"},
		&message.ToolDefinitionBlock{Name: "view"},
	)
	history := message.MessageList{user}

	for _, id := range []string{"one", "two", "three"} {
		call := &message.ToolCall{ID: id, Name: "view"}
		history = append(history, &message.Assistant{Content: message.Content{call}}, &message.Tool{
			ToolCallID:        id,
			Name:              "view",
			StructuredContent: map[string]any{"value": strings.Repeat("北", 2400)},
		})
	}

	failure := errors.New("context_length_exceeded")
	provider := &fakeProvider{handler: func(context.Context, *llm.Request) ([]string, string, error) {
		return nil, "", failure
	}}
	node := harness.NewCompactionNode(harness.CompactionNodeConfig{Logger: log.Default()})
	node.Configure(harness.NodeOptions{Tools: reg, Model: newTestModel(t, provider)})

	_, err := node.Execute(t.Context(), harness.State{Messages: history})
	if !errors.Is(err, failure) {
		t.Fatalf("exhausted trim: %v", err)
	}

	turns := provider.recordedTurns()
	if len(turns) != 4 {
		t.Fatalf("expected full, pruned and two shrinking retries; got %d", len(turns))
	}

	pruned := turns[1].messages
	if strings.Count(msgText(pruned[0]), "[tool definition omitted for compaction]") != 2 {
		t.Fatalf("tool schema or reference not replaced: %v", pruned[0])
	}

	result := pruned[2].(*message.Tool)

	preview := `{"value":"` + strings.Repeat(
		"北",
		490,
	) + "\n[... omitted for compaction ...]\n" + strings.Repeat(
		"北",
		498,
	) + `"}`
	if result.StructuredContent != nil || msgText(result) != preview {
		t.Fatalf("unexpected structured result preview: %q", msgText(result))
	}

	for i, turn := range turns[2:] {
		msgs := turn.messages[:len(turn.messages)-1]
		if _, ok := msgs[0].(*message.User); !ok || len(msgs) != 5-2*i {
			t.Fatalf("trim %d: malformed first message or group count: %v", i, msgs)
		}

		for j := 1; j < len(msgs); j += 2 {
			assistant, ok := msgs[j].(*message.Assistant)

			tool, paired := msgs[j+1].(*message.Tool)
			if !ok || !paired || assistant.Content[0].(*message.ToolCall).ID != tool.ToolCallID {
				t.Fatalf("trim %d: unpaired messages at %d: %v", i, j, msgs)
			}
		}
	}
}

func TestFlagshipEffectiveContextHeadroom(t *testing.T) {
	limits := models.Limits{Context: 1_000_000, Output: 128_000}
	static := harness.StaticContext{SystemPrompt: 24_000}

	for _, observed := range []int{36_000, 250_000} {
		state := harness.State{EffectiveMaxTokens: observed}
		state = state.AppendMessage(
			message.NewUserText("continue"),
			harness.MessageUpdateOptions{Static: static, Limits: limits},
		)

		trigger := state.Context.TriggerTokens
		if trigger <= static.Total() || trigger >= observed || state.ShouldAutoCompact() {
			t.Fatalf("observed %d: trigger %d, static %d", observed, trigger, static.Total())
		}

		if trigger+state.Context.ReserveTokens != observed || state.Context.MaxTokens != limits.Context {
			t.Fatalf("inconsistent effective reserve or declared window: %+v", state.Context)
		}
	}
}

func TestStaticContext(t *testing.T) {
	sc := harness.StaticContext{
		SystemPrompt: 100,
		ContextFiles: 200,
		SystemTools:  300,
		CustomTools:  50,
		MCPTools:     25,
		Skills:       15,
		Subagents:    10,
	}

	if got := sc.Total(); got != 700 {
		t.Errorf("sc.Total() = %d, want 700", got)
	}

	bd := sc.Breakdown()
	if bd.SystemPrompt != 100 || bd.ContextFiles != 200 || bd.SystemTools != 300 ||
		bd.CustomTools != 50 || bd.MCPTools != 25 || bd.Skills != 15 || bd.Subagents != 10 {
		t.Errorf("sc.Breakdown() = %+v, unexpected fields", bd)
	}

	roundtrip := harness.StaticContextFromBreakdown(bd)
	if roundtrip != sc {
		t.Errorf("StaticContextFromBreakdown roundtrip = %+v, want %+v", roundtrip, sc)
	}
}

func contextFor(static harness.StaticContext, state harness.State, limits models.Limits) api.ContextState {
	fresh := harness.State{Context: state.Context}
	return fresh.AppendMessages(state.Messages, harness.MessageUpdateOptions{Static: static, Limits: limits}).Context
}

func messageCost(msg message.Message) int {
	return harness.State{}.AppendMessage(msg, harness.MessageUpdateOptions{}).Context.UsedTokens
}

func TestCompactionFitsOversizedHistoryWithoutOverflowSignal(t *testing.T) {
	_, reg, _ := newTestToolsRegistry(t)
	filler := strings.Repeat("a", 18000)

	var history message.MessageList
	for range 10 {
		history = append(history, message.NewUserText(filler), message.NewAssistantText(filler))
	}

	history = append(history, message.NewUserText("last request"), message.NewAssistantText("ok"))

	limits := models.Limits{Context: 50000, Output: 4000}
	hardLimit := limits.Context - limits.Output

	calls := 0
	provider := &fakeProvider{handler: func(_ context.Context, req *llm.Request) ([]string, string, error) {
		calls++

		size := 0
		for _, msg := range req.Messages {
			size += len(msgText(msg))
		}

		if size/3 > hardLimit {
			return nil, "", errors.New("Request exceeds the model's prompt budget")
		}

		return []string{"summary"}, "summary", nil
	}}

	node := harness.NewCompactionNode(harness.CompactionNodeConfig{Logger: log.Default()})
	node.Configure(harness.NodeOptions{
		Tools:  reg,
		Model:  newTestModel(t, provider),
		Limits: limits,
	})

	state := harness.State{
		Messages:          history,
		PendingCompaction: &api.CompactRequest{},
	}

	cmd, err := node.Execute(t.Context(), state)
	if err != nil {
		t.Fatalf("compaction of oversized history: %v", err)
	}

	if calls < 2 {
		t.Fatalf("provider calls = %d, want the full history rejected and a shrunken retry accepted", calls)
	}

	if got := msgText(cmd.Apply(state).Messages[0]); !strings.Contains(got, "last request") {
		t.Fatalf("summary lost the latest user request: %s", got)
	}
}

func compactHistory(t *testing.T, state harness.State, summary string) message.Message {
	t.Helper()
	_, registry, _ := newTestToolsRegistry(t)
	provider := &fakeProvider{handler: func(context.Context, *llm.Request) ([]string, string, error) {
		return []string{summary}, "summary", nil
	}}
	node := harness.NewCompactionNode(harness.CompactionNodeConfig{Logger: log.Default()})
	node.Configure(harness.NodeOptions{Model: newTestModel(t, provider), Tools: registry})

	cmd, err := node.Execute(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}

	return cmd.Apply(state).Messages[0]
}

func summaryFor(t *testing.T, requests []string, todos []api.TodoItem, summary, trigger, focus string) message.Message {
	t.Helper()

	state := harness.State{Todos: todos}
	for _, request := range requests {
		state.Messages = append(state.Messages, message.NewUserText(request))
	}

	if trigger == "manual" {
		state.PendingCompaction = &api.CompactRequest{Focus: focus}
	}

	return compactHistory(t, state, summary)
}

func compactedRequests(t *testing.T, msgs message.MessageList) []string {
	t.Helper()
	summary := compactHistory(t, harness.State{Messages: msgs, PendingCompaction: &api.CompactRequest{}}, "summary")

	got, ok := summary.GetMetadata()[harness.MetaCompactionRequests].([]string)
	if !ok {
		t.Fatalf("unexpected summary metadata: %+v", summary.GetMetadata())
	}

	return got
}

type contentReadCounter struct {
	*message.Assistant
	reads int
}

func (m *contentReadCounter) GetContent() message.Content {
	m.reads++

	return m.Assistant.GetContent()
}

func TestContextEstimateReusesAnnotatedText(t *testing.T) {
	citation := &message.Citation{
		URL:   "https://example.com",
		Title: "Example",
		Span:  &message.CitationSpan{StartByte: 0, EndByte: 5},
	}
	block := &message.TextBlock{
		Text:        "Hello",
		Annotations: message.Annotations{citation},
	}
	assistant := &message.Assistant{Content: message.Content{block}}
	msg := &contentReadCounter{Assistant: assistant}
	opts := harness.MessageUpdateOptions{}
	state := harness.State{}.AppendMessage(msg, opts)

	msg.reads = 0
	cached := state.AppendMessages(nil, opts)

	if msg.reads != 1 {
		t.Fatalf("unchanged message content read %d times, want one cache comparison", msg.reads)
	}

	if cached.Context.UsedTokens != state.Context.UsedTokens {
		t.Fatalf("cached estimate = %d, initial estimate = %d", cached.Context.UsedTokens, state.Context.UsedTokens)
	}

	citation.Span.EndByte = 4
	msg.reads = 0
	cached.AppendMessages(nil, opts)

	if msg.reads <= 1 {
		t.Fatal("changing the original citation span did not invalidate the cached estimate")
	}
}

func TestEstimateTokens(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{"", 0},
		{"a", 1},
		{"abcd", 2},
		{"abcde", 2},
		{"12345678", 3},
		{"123456789", 3},
	}
	for _, tc := range tests {
		if got := messageCost(message.NewUserText(tc.input)); got != tc.want {
			t.Errorf("estimateTokens(%q) = %d, want %d", tc.input, got, tc.want)
		}
	}

	// estimateBlockTokens
	if got := messageCost(message.NewUser(nil)); got != 0 {
		t.Errorf("messageCost(message.NewUser(nil)) = %d, want 0", got)
	}

	tb := &message.TextBlock{Text: "12345678"}
	if got := messageCost(message.NewUser(tb)); got != 3 {
		t.Errorf("estimateBlockTokens(TextBlock) = %d, want 3", got)
	}

	thb := &message.ThinkingBlock{Thinking: "1234"}
	if got := messageCost(message.NewUser(thb)); got != 2 {
		t.Errorf("estimateBlockTokens(ThinkingBlock) = %d, want 2", got)
	}

	tcb := &message.ToolCall{Name: "bash", Args: map[string]any{"cmd": "ls"}}
	if got := messageCost(message.NewUser(tcb)); got <= 0 {
		t.Errorf("estimateBlockTokens(ToolCall) = %d, want > 0", got)
	}

	video := &message.VideoBlock{MIMEType: "video/mp4", Data: []byte("v")}
	if got := messageCost(message.NewUser(video)); got < 1024 {
		t.Errorf("estimateBlockTokens(VideoBlock) = %d, want a fixed media estimate", got)
	}

	silent := &message.AudioBlock{MIMEType: "audio/wav"}
	spoken := &message.AudioBlock{MIMEType: "audio/wav", Transcript: strings.Repeat("word ", 200)}

	if messageCost(message.NewUser(spoken)) <= messageCost(message.NewUser(silent)) {
		t.Error("estimateBlockTokens(AudioBlock) must include transcript tokens")
	}

	// estimateMessageTokens
	if got := messageCost(nil); got != 0 {
		t.Errorf("messageCost(nil) = %d, want 0", got)
	}

	u := message.NewUserText("Hello world!")
	if got := messageCost(u); got <= 0 {
		t.Errorf("messageCost(User) = %d, want > 0", got)
	}

	toolMsg := &message.Tool{
		ID:                "tool-1",
		ToolCallID:        "call-1",
		Name:              "read_file",
		Content:           message.Content{&message.TextBlock{Text: "file contents"}},
		StructuredContent: map[string]any{"lines": 10},
	}
	if got := messageCost(toolMsg); got <= 0 {
		t.Errorf("messageCost(Tool) = %d, want > 0", got)
	}
}

func TestCompactionTriggerTokens(t *testing.T) {
	tests := []struct {
		name        string
		limits      models.Limits
		wantReserve int
		wantTrigger int
	}{
		{
			name:        "128k context with 16k output",
			limits:      models.Limits{Context: 128000, Output: 16384},
			wantReserve: 16384 + 8000, // min(16384, 32000) + max(8000, min(32000, 128000*0.03=3840->8000)) = 24384
			wantTrigger: 128000 - 24384,
		},
		{
			name:        "200k context with 16k output",
			limits:      models.Limits{Context: 200000, Output: 16384},
			wantReserve: 16384 + 8000, // 200k * 0.03 = 6000 -> clamped to 8000
			wantTrigger: 200000 - 24384,
		},
		{
			name:        "400k context with 64k output",
			limits:      models.Limits{Context: 400000, Output: 64000},
			wantReserve: 32000 + 12000, // min(64000, 32000)=32000 + (400000*0.03=12000) = 44000
			wantTrigger: 400000 - 44000,
		},
		{
			name:        "1M context with 64k output",
			limits:      models.Limits{Context: 1000000, Output: 64000},
			wantReserve: 32000 + 30000, // 32000 + (1000000*0.03=30000) = 62000
			wantTrigger: 1000000 - 62000,
		},
		{
			name:        "2M context with 64k output (safety margin clamped to 32k)",
			limits:      models.Limits{Context: 2000000, Output: 64000},
			wantReserve: 32000 + 32000, // 32000 + clamp(60000, 8000, 32000) = 64000
			wantTrigger: 2000000 - 64000,
		},
		{
			name:        "zero values default to 128k context and 16k output",
			limits:      models.Limits{Context: 0, Output: 0},
			wantReserve: 16384 + 8000,
			wantTrigger: 128000 - 24384,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reserve, trigger := harness.CompactionTriggerTokens(tc.limits)
			if reserve != tc.wantReserve {
				t.Errorf("reserve = %d, want %d", reserve, tc.wantReserve)
			}

			if trigger != tc.wantTrigger {
				t.Errorf("trigger = %d, want %d", trigger, tc.wantTrigger)
			}
		})
	}
}

func TestComputeContextState(t *testing.T) {
	static := harness.StaticContext{
		SystemPrompt: 500,
		ContextFiles: 500,
		SystemTools:  1000,
	}
	limits := models.Limits{Context: 100000, Output: 10000}
	// reserve = 10000 + 8000 = 18000. trigger = 82000.

	// Case 1: Without Assistant token metrics (fallback to byte estimation)
	userMsg := message.NewUserText("User question 12345678")         // 22 chars -> 6 tokens
	asstMsg := message.NewAssistantText("Assistant answer 12345678") // 26 chars -> 7 tokens

	state := harness.State{
		Messages: message.MessageList{userMsg, asstMsg},
	}

	ctxState := contextFor(static, state, limits)
	if ctxState.MaxTokens != 100000 {
		t.Errorf("MaxTokens = %d, want 100000", ctxState.MaxTokens)
	}

	if ctxState.TriggerTokens != 82000 {
		t.Errorf("TriggerTokens = %d, want 82000", ctxState.TriggerTokens)
	}

	if ctxState.UsedTokens != static.Total()+ctxState.Breakdown.UserMessages+ctxState.Breakdown.AgentResponses {
		t.Errorf("UsedTokens = %d, unexpected calculation", ctxState.UsedTokens)
	}

	if ctxState.FreeTokens != 82000-ctxState.UsedTokens {
		t.Errorf("FreeTokens = %d, want %d", ctxState.FreeTokens, 82000-ctxState.UsedTokens)
	}

	// Case 2: With Assistant token metrics from provider
	asstWithMetrics := message.NewAssistantText("Calibrated answer")
	asstWithMetrics.Metrics = &message.TokenMetrics{
		TotalTokens: 5000,
		Tokens: message.TokenDetails{
			Input:     4500,
			Output:    500,
			CacheRead: 3000,
		},
	}
	trailingUser := message.NewUserText("Follow-up") // 9 chars -> 3 tokens
	stateWithMetrics := harness.State{
		Messages: message.MessageList{userMsg, asstWithMetrics, trailingUser},
	}

	ctxState2 := contextFor(static, stateWithMetrics, limits)

	expectedUsed := 5000 + messageCost(trailingUser)
	if ctxState2.UsedTokens != expectedUsed {
		t.Errorf("ctxState2.UsedTokens = %d, want %d", ctxState2.UsedTokens, expectedUsed)
	}

	if ctxState2.InputTokens != 4500 || ctxState2.OutputTokens != 500 || ctxState2.CachedTokens != 3000 {
		t.Errorf("ctxState2 metrics mismatch: %+v", ctxState2)
	}
}

func TestShouldAutoCompact(t *testing.T) {
	limits := models.Limits{Context: 100000, Output: 10000}
	_, trigger := harness.CompactionTriggerTokens(limits)

	u1 := message.NewUserText("User 1")
	a1 := message.NewAssistantText("Assistant 1")

	// 1. Used tokens below trigger -> false
	state := harness.State{
		Messages: message.MessageList{u1, a1},
		Context: api.ContextState{
			UsedTokens:    trigger - 100,
			TriggerTokens: trigger,
		},
	}
	if state.ShouldAutoCompact() {
		t.Error("shouldAutoCompact returned true when UsedTokens < TriggerTokens")
	}

	// 2. Used tokens >= trigger, but pending tool calls -> false
	aWithPendingTool := &message.Assistant{
		Content: message.Content{
			&message.TextBlock{Text: "Tool call"},
			&message.ToolCall{ID: "call-1", Name: "bash"},
		},
	}

	stateTool := harness.State{
		Messages: message.MessageList{u1, aWithPendingTool},
		Context: api.ContextState{
			UsedTokens:    trigger + 10,
			TriggerTokens: trigger,
		},
	}
	if stateTool.ShouldAutoCompact() {
		t.Error("shouldAutoCompact returned true with pending tool calls")
	}

	// 3. Used tokens >= trigger, fewer than 2 messages -> false
	stateFewMsgs := harness.State{
		Messages: message.MessageList{u1},
		Context: api.ContextState{
			UsedTokens:    trigger + 10,
			TriggerTokens: trigger,
		},
	}
	if stateFewMsgs.ShouldAutoCompact() {
		t.Error("shouldAutoCompact returned true with < 2 messages")
	}

	// 4. Used tokens >= trigger, but last message is already a compaction message -> false
	compactMsg := message.NewUserTextMeta("<context_summary>...</context_summary>", map[string]any{
		harness.MetaSystemKind: harness.SystemKindCompaction,
	})

	stateAlreadyCompacted := harness.State{
		Messages: message.MessageList{u1, compactMsg},
		Context: api.ContextState{
			UsedTokens:    trigger + 10,
			TriggerTokens: trigger,
		},
	}
	if stateAlreadyCompacted.ShouldAutoCompact() {
		t.Error("shouldAutoCompact returned true when last message is compaction")
	}

	// 5. Normal qualification -> true
	stateValid := harness.State{
		Messages: message.MessageList{u1, a1},
		Context: api.ContextState{
			UsedTokens:    trigger,
			TriggerTokens: trigger,
		},
	}
	if !stateValid.ShouldAutoCompact() {
		t.Error("shouldAutoCompact returned false on valid candidate")
	}
}

func TestExtractUserRequests(t *testing.T) {
	// History with earlier compaction message and several turns
	earlierCompaction := message.NewUserTextMeta(
		"<context_summary>\n# User Requests (Chronological)\n1. First task\n2. Second task\n\n"+
			"# Active Todos\n- (none)\n</context_summary>",
		map[string]any{
			harness.MetaSystemKind:         harness.SystemKindCompaction,
			harness.MetaCompactionRequests: []string{"First task", "Second task"},
		},
	)
	u3 := message.NewUserText("Third task")
	a3 := message.NewAssistantText("Working on it")
	cmdResult := message.NewUserTextMeta("command executed", map[string]any{
		harness.MetaSystemKind: "command",
	})
	u4 := message.NewUserText("Fourth task")

	msgs := message.MessageList{earlierCompaction, u3, a3, cmdResult, u4}
	requests := compactedRequests(t, msgs)

	want := []string{"First task", "Second task", "Third task", "Fourth task"}
	if len(requests) != len(want) {
		t.Fatalf("extractUserRequests returned %d items, want %d: %v", len(requests), len(want), requests)
	}

	for i, req := range requests {
		if req != want[i] {
			t.Errorf("requests[%d] = %q, want %q", i, req, want[i])
		}
	}

	// Test truncation to last 10 requests
	var longMsgs message.MessageList
	for i := 1; i <= 15; i++ {
		longMsgs = append(longMsgs, message.NewUserText(strings.Repeat("req", 1)+"-"+string(rune('A'+i-1))))
	}

	truncated := compactedRequests(t, longMsgs)
	if len(truncated) != 10 {
		t.Fatalf("expected 10 truncated requests, got %d", len(truncated))
	}
	// Last one should be req-O
	if !strings.HasSuffix(truncated[9], "-O") {
		t.Errorf("truncated[9] = %q, want suffix -O", truncated[9])
	}
}

func TestCompactionRequestsSurviveCheckpoint(t *testing.T) {
	ctx := context.Background()
	_, registry, permissions := newTestToolsRegistry(t)
	cfg := harness.Config{
		ID: "compaction-requests", DB: openTestSQLite(t),
		Permissions: permissions, Queue: &fakeQueue{}, Bash: &fakeBashRunner{},
		Spiller: newTestSpiller(t), Logger: log.Default(),
	}

	h, err := harness.New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model: newTestModel(t, nil),
		Tools: registry,
	}); err != nil {
		t.Fatal(err)
	}
	run := func(input harness.Input) {
		t.Helper()

		for _, err := range h.Stream(ctx, input) {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	first := "Implement these changes:\n1. First item\n2. Second item\n# Details\nKeep all lines."
	second := "Another request\nwith multiple lines"
	run(harness.Input{Message: message.NewUserText(first)})
	run(harness.Input{Compact: &api.CompactRequest{}})

	h, err = harness.New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model: newTestModel(t, nil),
		Tools: registry,
	}); err != nil {
		t.Fatal(err)
	}

	state, err := h.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if got := compactedRequests(t, state.Messages); !slices.Equal(got, []string{first}) {
		t.Fatalf("requests after checkpoint = %q, want %q", got, []string{first})
	}
	run(harness.Input{Message: message.NewUserText(second)})
	run(harness.Input{Compact: &api.CompactRequest{}})
	run(harness.Input{Compact: &api.CompactRequest{}})

	state, err = h.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if got := compactedRequests(t, state.Messages); !slices.Equal(got, []string{first, second}) {
		t.Fatalf("requests after repeated compactions = %q, want %q", got, []string{first, second})
	}
}

func TestCompactionRequestMetadataIsolation(t *testing.T) {
	requests := []string{"first\n1. nested", "second\n# heading"}
	summary := summaryFor(t, requests, nil, "summary", "manual", "")
	requests[0] = "modified"

	if got := compactedRequests(t,
		message.MessageList{summary},
	); !slices.Equal(
		got,
		[]string{"first\n1. nested", "second\n# heading"},
	) {
		t.Fatalf("metadata requests = %q", got)
	}

	values := make([]any, 0, 11)
	for i := range 11 {
		values = append(values, string(rune('A'+i)))
	}
	restored := message.NewUserTextMeta(
		"summary",
		map[string]any{harness.MetaSystemKind: harness.SystemKindCompaction, harness.MetaCompactionRequests: values},
	)
	got := compactedRequests(t, message.MessageList{restored, message.NewUserText("latest")})

	want := []string{"C", "D", "E", "F", "G", "H", "I", "J", "K", "latest"}
	if !slices.Equal(got, want) {
		t.Fatalf("truncated requests = %q, want %q", got, want)
	}
}

func TestExtractUserRequestsIgnoresLegacySummaryText(t *testing.T) {
	old := message.NewUserTextMeta(
		"<context_summary>\n# User Requests (Chronological)\n1. Old request\n</context_summary>",
		map[string]any{harness.MetaSystemKind: harness.SystemKindCompaction},
	)

	got := compactedRequests(t, message.MessageList{old, message.NewUserText("New request")})
	if !slices.Equal(got, []string{"New request"}) {
		t.Fatalf("requests = %q, want only the new request", got)
	}
}

func TestFormatTodos(t *testing.T) {
	if got := summaryFor(t, nil, nil, "summary", "manual", "").GetContent().Text(); !strings.Contains(got, "- (none)") {
		t.Errorf("formatTodos(nil) = %q, want %q", got, "- (none)")
	}
	todos := []api.TodoItem{
		{Content: "Task 1", Status: "in_progress"},
		{Content: "Task 2", Status: "completed"},
	}

	want := "- [in_progress] Task 1\n- [completed] Task 2"
	if got := summaryFor(t, nil, todos, "summary", "manual", "").GetContent().Text(); !strings.Contains(got, want) {
		t.Errorf("formatTodos(todos) = %q, want %q", got, want)
	}
}

func TestBuildContextSummaryMessage(t *testing.T) {
	userRequests := []string{"Fix issue A", "Add feature B"}
	todos := []api.TodoItem{{Content: "Refactor engine", Status: "in_progress"}}
	summary := "Refactored the core logic and verified test suite."

	// Auto trigger should include continuation directive
	msgAuto := summaryFor(t, userRequests, todos, summary, "auto", "")
	textAuto := msgAuto.GetContent().Text()

	if !strings.Contains(textAuto, "<context_summary>") || !strings.Contains(textAuto, "</context_summary>") {
		t.Errorf("msgAuto missing <context_summary> tags: %s", textAuto)
	}

	if !strings.Contains(textAuto, "1. Fix issue A\n2. Add feature B") {
		t.Errorf("msgAuto missing user requests: %s", textAuto)
	}

	if !strings.Contains(textAuto, "- [in_progress] Refactor engine") {
		t.Errorf("msgAuto missing active todos: %s", textAuto)
	}

	if !strings.Contains(textAuto, summary) {
		t.Errorf("msgAuto missing summary text: %s", textAuto)
	}

	if !strings.Contains(textAuto, "Continue working on the latest user request above") {
		t.Errorf("msgAuto missing auto continuation directive: %s", textAuto)
	}

	if harness.SystemKindOf(msgAuto) != harness.SystemKindCompaction {
		t.Errorf("msgAuto SystemKindOf = %q, want %q", harness.SystemKindOf(msgAuto), harness.SystemKindCompaction)
	}

	if msgAuto.GetMetadata()[harness.MetaCompactionTrigger] != "auto" {
		t.Errorf("msgAuto MetaCompactionTrigger = %v, want auto", msgAuto.GetMetadata()[harness.MetaCompactionTrigger])
	}

	// Manual trigger with focus
	msgManual := summaryFor(t, userRequests, todos, summary, "manual", "memory optimization")

	textManual := msgManual.GetContent().Text()
	if strings.Contains(textManual, "Continue working on the latest user request above") {
		t.Errorf("msgManual should not have auto continuation directive: %s", textManual)
	}

	if msgManual.GetMetadata()[harness.MetaCompactionFocus] != "memory optimization" {
		t.Errorf(
			"msgManual MetaCompactionFocus = %v, want 'memory optimization'",
			msgManual.GetMetadata()[harness.MetaCompactionFocus],
		)
	}
}

func TestCompactionNodeExecute(t *testing.T) {
	ctx := context.Background()
	_, reg, _ := newTestToolsRegistry(t)

	// Case 1: Manual compaction with focus popped from queue
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Generated compaction summary text"}, "comp-reply-1", nil
		},
	}
	model := newTestModel(t, prov)
	limits := models.Limits{Context: 128000, Output: 16384}
	static := harness.StaticContext{SystemPrompt: 100, SystemTools: 500}

	node := harness.NewCompactionNode(harness.CompactionNodeConfig{
		Logger: log.Default(),
	})
	node.Configure(harness.NodeOptions{
		Model:        model,
		Tools:        reg,
		SystemPrompt: "You are a test agent",
		Limits:       limits,
		Static:       static,
	})

	initState := harness.State{
		PendingCompaction: &api.CompactRequest{
			Focus: "database migrations",
		},
		Messages: message.MessageList{
			message.NewUserText("User question 1"),
			message.NewAssistantText("Assistant answer 1"),
		},
		Context: api.ContextState{
			UsedTokens:    50000,
			TriggerTokens: 100000,
		},
	}

	cmd, err := node.Execute(ctx, initState)
	if err != nil {
		t.Fatalf("node.Execute error: %v", err)
	}

	newState := cmd.Apply(initState)
	if len(newState.Messages) != 1 {
		t.Fatalf("expected 1 message after compaction, got %d", len(newState.Messages))
	}

	compMsg := newState.Messages[0]
	if harness.SystemKindOf(compMsg) != harness.SystemKindCompaction {
		t.Errorf("compMsg SystemKindOf = %q, want %q", harness.SystemKindOf(compMsg), harness.SystemKindCompaction)
	}

	if compMsg.GetMetadata()[harness.MetaCompactionTrigger] != "manual" {
		t.Errorf("compMsg trigger = %v, want manual", compMsg.GetMetadata()[harness.MetaCompactionTrigger])
	}

	if compMsg.GetMetadata()[harness.MetaCompactionFocus] != "database migrations" {
		t.Errorf("compMsg focus = %v, want 'database migrations'", compMsg.GetMetadata()[harness.MetaCompactionFocus])
	}

	if newState.Context.Compactions != 1 {
		t.Errorf("Context.Compactions = %d, want 1", newState.Context.Compactions)
	}

	// Verify model was called with summarization prompt containing the focus
	turns := prov.recordedTurns()
	if len(turns) != 1 {
		t.Fatalf("expected 1 model turn, got %d", len(turns))
	}

	lastTurnMsg := turns[0].messages[len(turns[0].messages)-1]
	if !strings.Contains(lastTurnMsg.GetContent().Text(), "Additional focus requested by user: database migrations") {
		t.Errorf("summarization prompt missing focus: %s", lastTurnMsg.GetContent().Text())
	}

	providerErr := errors.New("provider failure")
	provErr := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return nil, "", providerErr
		},
	}
	nodeErr := harness.NewCompactionNode(harness.CompactionNodeConfig{
		Logger: log.Default(),
	})
	nodeErr.Configure(harness.NodeOptions{
		Model:  newTestModel(t, provErr),
		Tools:  reg,
		Limits: limits,
		Static: static,
	})

	cmdErr, err := nodeErr.Execute(ctx, initState)
	if !errors.Is(err, providerErr) || cmdErr != nil {
		t.Fatalf("expected provider failure and no update, got command=%v error=%v", cmdErr, err)
	}

	if initState.PendingCompaction == nil || len(initState.Messages) != 2 {
		t.Fatalf("compaction mutated the input state: %+v", initState)
	}
}

func TestStateMethodsAndMutators(t *testing.T) {
	static := harness.StaticContext{SystemPrompt: 100}
	limits := models.Limits{Context: 128000, Output: 16384}
	opts := harness.MessageUpdateOptions{Static: static, Limits: limits}

	s := harness.State{}
	if s.HasLeadingCompact() {
		t.Errorf("empty state HasLeadingCompact should be false")
	}

	s.PendingCompaction = &api.CompactRequest{Focus: "test focus"}
	if !s.HasLeadingCompact() {
		t.Errorf("state with PendingCompaction HasLeadingCompact should be true")
	}

	if s.IsAutoCompacted() {
		t.Errorf("state with no messages IsAutoCompacted should be false")
	}

	u1 := message.NewUserText("User prompt 1")
	u1.SetID("user-1")

	s = s.AppendMessage(u1, opts)
	if s.LastUserMessageID() != "user-1" {
		t.Errorf("LastUserMessageID = %q, want user-1", s.LastUserMessageID())
	}

	if !s.ShouldWakeAgent() {
		t.Errorf("ShouldWakeAgent with user message should be true")
	}

	asst1 := message.NewAssistantText("Asst reply")
	asst1.SetID("asst-1")

	s = s.AppendMessage(asst1, opts)
	if s.ShouldWakeAgent() {
		t.Errorf("ShouldWakeAgent with assistant message should be false")
	}

	cmdMsg := message.NewUserTextMeta("cmd output", map[string]any{harness.MetaSystemKind: harness.SystemKindCommand})

	s = s.AppendMessage(cmdMsg, opts)
	if s.ShouldWakeAgent() {
		t.Errorf("ShouldWakeAgent with command message should be false")
	}

	u2 := message.NewUserText("User prompt 2")
	u2.SetID("user-2")

	s = s.AppendMessages(message.MessageList{u2}, opts)
	if s.LastUserMessageID() != "user-2" {
		t.Errorf("LastUserMessageID = %q, want user-2", s.LastUserMessageID())
	}

	// ApplyCompaction
	summary := summaryFor(t,
		[]string{"User prompt 1", "User prompt 2"},
		nil,
		"Summary text",
		"auto",
		"",
	)
	s.Messages = nil
	s = s.PrependMessage(summary, harness.MessageUpdateOptions{SkipContextRecalculation: true})

	s = s.ApplyCompaction(static, limits)
	if len(s.Messages) != 1 {
		t.Fatalf("expected 1 message after compaction, got %d", len(s.Messages))
	}

	if s.PendingCompaction != nil {
		t.Errorf("ApplyCompaction should clear PendingCompaction")
	}

	if !s.IsAutoCompacted() {
		t.Errorf("IsAutoCompacted should be true for auto summary")
	}

	if s.Context.Compactions != 1 {
		t.Errorf("Compactions = %d, want 1", s.Context.Compactions)
	}
}

// TestApplyCompactionRecomputesUsedTokens guards the compaction reporting bug
// where the timeline showed "Context compacted (222.8k -> 222.8k)". After
// compaction only the summary message remains and no assistant message carries
// token metrics, so UsedTokens must be recomputed from the surviving messages
// instead of being held at the pre-compaction value.
func TestApplyCompactionRecomputesUsedTokens(t *testing.T) {
	static := harness.StaticContext{SystemPrompt: 100, SystemTools: 500}
	limits := models.Limits{Context: 128000, Output: 16384}

	before := 50000
	s := harness.State{
		Messages: message.MessageList{
			message.NewUserText("long conversation that filled the window"),
			message.NewAssistantText("long reply that filled the window"),
		},
		Context: api.ContextState{UsedTokens: before, CachedTokens: before - 1000},
	}

	summary := summaryFor(t, []string{"prompt one"}, nil, "Summary text", "auto", "")
	s.Messages = message.MessageList{}
	s = s.PrependMessage(summary, harness.MessageUpdateOptions{SkipContextRecalculation: true})
	s = s.ApplyCompaction(static, limits)

	want := static.Total() + messageCost(summary)
	if s.Context.UsedTokens != want {
		t.Errorf(
			"UsedTokens after compaction = %d, want %d (static %d + summary estimate); stale "+
				"pre-compaction count leaked in",
			s.Context.UsedTokens,
			want,
			static.Total(),
		)
	}

	if s.Context.UsedTokens >= before {
		t.Errorf("UsedTokens (%d) did not drop below pre-compaction %d; compaction would report no savings",
			s.Context.UsedTokens, before)
	}

	if s.Context.CachedTokens != 0 {
		t.Errorf("CachedTokens = %d, want 0 after compaction", s.Context.CachedTokens)
	}
}

func TestStateCopyPreservesAssistantMetricsAndCompactionTrigger(t *testing.T) {
	limits := models.Limits{Context: 262144, Output: 32768}
	_, trigger := harness.CompactionTriggerTokens(limits) // 222144

	u1 := message.NewUserText("Please edit files")
	asst := &message.Assistant{
		ID: "asst-1",
		Content: message.Content{
			&message.TextBlock{Text: "Editing file"},
			&message.ToolCall{ID: "call-1", Name: "edit", Args: map[string]any{"path": "file.go"}},
		},
		Metrics: &message.TokenMetrics{
			TotalTokens: trigger + 500,
			Tokens: message.TokenDetails{
				Input:     trigger + 400,
				Output:    100,
				CacheRead: trigger + 300,
			},
		},
		Done:       true,
		DoneReason: "tool_calls",
	}

	state := harness.State{
		Messages: message.MessageList{u1, asst},
	}

	// 1. Verify State.Copy() preserves Metrics, Done, and DoneReason.
	cloned := state.Copy()

	clonedAsst, ok := cloned.Messages[1].(*message.Assistant)
	if !ok || clonedAsst.Metrics == nil {
		t.Fatalf("cloned Assistant missing Metrics: %+v", cloned.Messages[1])
	}

	if clonedAsst.Metrics.TotalTokens != trigger+500 {
		t.Errorf("cloned TotalTokens = %d, want %d", clonedAsst.Metrics.TotalTokens, trigger+500)
	}

	if !clonedAsst.Done || clonedAsst.DoneReason != "tool_calls" {
		t.Errorf("cloned Done/DoneReason mismatch: Done=%v, DoneReason=%s", clonedAsst.Done, clonedAsst.DoneReason)
	}

	// 2. Simulate tools node executing tool and appending tool message to cloned state.
	toolMsg := &message.Tool{
		ToolCallID: "call-1",
		Name:       "edit",
		Content:    message.Content{&message.TextBlock{Text: "ok"}},
	}
	static := harness.StaticContext{}
	updated := cloned.AppendMessage(toolMsg, harness.MessageUpdateOptions{Static: static, Limits: limits})

	// 3. Verify that UsedTokens is calibrated using Assistant metrics and exceeds trigger tokens.
	if updated.Context.UsedTokens < trigger {
		t.Fatalf(
			"UsedTokens (%d) < TriggerTokens (%d); failed to preserve calibration across node copy",
			updated.Context.UsedTokens,
			trigger,
		)
	}

	// 4. Verify ShouldAutoCompact evaluates to true now that all tools are fulfilled.
	if !updated.ShouldAutoCompact() {
		t.Fatalf(
			"ShouldAutoCompact() returned false when UsedTokens (%d) >= TriggerTokens (%d)",
			updated.Context.UsedTokens,
			trigger,
		)
	}
}

func TestContextEstimateMutationAndCompaction(t *testing.T) {
	tool := &message.Tool{Name: "view", StructuredContent: map[string]any{"result": "old"}}
	s := harness.State{}.AppendMessage(tool, harness.MessageUpdateOptions{})
	tool.StructuredContent.(map[string]any)["result"] = strings.Repeat("changed", 100)
	s = s.AppendMessage(message.NewUserText("next"), harness.MessageUpdateOptions{})

	want := messageCost(tool) + messageCost(s.Messages[1])
	if s.Context.UsedTokens != want {
		t.Fatalf("tokens=%d, want %d", s.Context.UsedTokens, want)
	}
	s = s.Copy()
	s.Messages = message.MessageList{message.NewUserText("summary")}

	s = s.ApplyCompaction(harness.StaticContext{}, models.Limits{})
	if s.Context.UsedTokens != messageCost(s.Messages[0]) {
		t.Fatal(s.Context)
	}
}

func TestCompactionNodeFailureCases(t *testing.T) {
	_, reg, _ := newTestToolsRegistry(t)
	state := harness.State{
		PendingCompaction: &api.CompactRequest{Focus: "focus"},
		Messages:          message.MessageList{message.NewUserText("request")},
	}
	provider := &fakeProvider{handler: func(context.Context, *llm.Request) ([]string, string, error) {
		return []string{"  \n "}, "response", nil
	}}
	node := harness.NewCompactionNode(harness.CompactionNodeConfig{Logger: log.Default()})
	node.Configure(harness.NodeOptions{Model: newTestModel(t, provider), Tools: reg})

	cmd, err := node.Execute(context.Background(), state)
	if cmd != nil || err == nil || !strings.Contains(err.Error(), "compaction returned empty summary") {
		t.Fatalf("empty summary: command=%v error=%v", cmd, err)
	}

	if state.PendingCompaction == nil || len(state.Messages) != 1 {
		t.Fatalf("state changed after empty summary: %+v", state)
	}

	turns := provider.recordedTurns()
	if len(turns) != 1 || len(turns[0].messages) != 2 {
		t.Fatalf("unexpected compaction request: %+v", turns)
	}

	prompt := msgText(turns[0].messages[1])
	if msgText(turns[0].messages[0]) != "request" || !strings.Contains(prompt, "## Current State") ||
		!strings.Contains(prompt, "Additional focus requested by user: focus") {
		t.Fatalf("unexpected rendered compaction prompt: %q", prompt)
	}
}

func TestCompactionFailurePreservesCheckpointAndResumes(t *testing.T) {
	for _, auto := range []bool{false, true} {
		name := "manual"
		if auto {
			name = "auto"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			_, reg, perm := newTestToolsRegistry(t)
			failure := errors.New("summary provider unavailable")
			provider := &fakeProvider{
				stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
					switch turn {
					case 1:
						return []message.AssistantChunk{
							{
								Content: []message.Block{&message.TextBlock{Text: strings.Repeat("a", 4000)}},
								Metrics: &message.TokenMetrics{TotalTokens: 1000},
								Done:    true,
							},
						}, nil
					case 2:
						return nil, failure
					case 3:
						return []message.AssistantChunk{
							{Content: []message.Block{&message.TextBlock{Text: "recovered summary"}}, Done: true},
						}, nil
					default:
						return []message.AssistantChunk{
							{Content: []message.Block{&message.TextBlock{Text: "answer"}}, Done: true},
						}, nil
					}
				},
			}

			h, err := harness.New(
				harness.Config{
					ID:          "compact-failure-" + name,
					DB:          openTestSQLite(t),
					Permissions: perm,
					Queue:       &fakeQueue{},
					Bash:        &fakeBashRunner{},
					Spiller:     newTestSpiller(t),
					Logger:      log.Default(),
				},
			)
			if err != nil {
				t.Fatal(err)
			}

			if err := h.Configure(harness.NodeOptions{
				Model: newTestModel(t, provider),
				Tools: reg,
				Limits: models.Limits{
					Context: 10000,
					Output:  1000,
				},
			}); err != nil {
				t.Fatal(err)
			}

			for _, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("first request")}) {
				if err != nil {
					t.Fatal(err)
				}
			}

			input := harness.Input{Compact: &api.CompactRequest{Focus: "focus"}}
			if auto {
				input = harness.Input{Message: message.NewUserText("new request")}
			}
			var streamErr error
			var events []any

			for ev, err := range h.Stream(ctx, input) {
				if err != nil {
					streamErr = err
				} else {
					events = append(events, ev)
				}
			}

			if !errors.Is(streamErr, failure) {
				t.Fatalf("expected provider error, got %v", streamErr)
			}

			for _, ev := range events {
				switch ev.(type) {
				case harness.Completed, harness.CompactionCompleted:
					t.Fatalf("unexpected completion after failure: %+v", ev)
				}
			}

			if len(provider.recordedTurns()) != 2 {
				t.Fatalf("agent ran after failure: calls=%d", len(provider.recordedTurns()))
			}

			state, err := h.LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}

			wantHistory := []string{"first request", strings.Repeat("a", 4000)}
			if auto {
				wantHistory = append(wantHistory, "new request")
			}

			if state.Context.Compactions != 0 || len(state.Messages) != len(wantHistory) {
				t.Fatalf("history changed after failure: %+v", state)
			}

			for i, want := range wantHistory {
				if got := msgText(state.Messages[i]); got != want {
					t.Fatalf("history[%d] = %q, want %q", i, got, want)
				}
			}

			retry := input
			if auto {
				retry = harness.Input{}
			} else if state.PendingCompaction == nil || state.PendingCompaction.Focus != "focus" {
				t.Fatalf("manual request lost: %+v", state.PendingCompaction)
			}

			var summaries []string

			for ev, err := range h.Stream(ctx, retry) {
				if err != nil {
					t.Fatal(err)
				}

				if compacted, ok := ev.(harness.CompactionCompleted); ok {
					summaries = append(summaries, compacted.Summary)
				}
			}

			if !slices.Equal(summaries, []string{"recovered summary"}) {
				t.Fatalf("retry emitted summaries %q", summaries)
			}

			resumed, err := h.LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}

			if resumed.Context.Compactions != 1 ||
				len(resumed.Messages) == 0 ||
				harness.SystemKindOf(resumed.Messages[0]) != harness.SystemKindCompaction {
				t.Fatalf("resume did not compact: %+v", resumed)
			}

			wantCalls := 3
			if auto {
				wantCalls = 4
			}

			if len(provider.recordedTurns()) != wantCalls {
				t.Fatalf("unexpected resumed model calls: got %d want %d", len(provider.recordedTurns()), wantCalls)
			}
			var idleErr error

			for event, err := range h.Stream(ctx, harness.Input{}) {
				if event != nil {
					t.Fatalf("idle stream produced event %+v", event)
				}
				idleErr = err
			}

			if !errors.Is(idleErr, harness.ErrNilMessage) || len(provider.recordedTurns()) != wantCalls {
				t.Fatalf("idle stream: error=%v calls=%d", idleErr, len(provider.recordedTurns()))
			}
		})
	}
}
