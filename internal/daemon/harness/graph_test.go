package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/warp"
)

func TestToolBindingHonorsModelCapability(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tools *bool
		want  bool
	}{
		{"unknown", nil, true},
		{"supported", new(true), true},
		{"unsupported", new(false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, reg, perms := newTestToolsRegistry(t)
			provider := &fakeProvider{handler: func(_ context.Context, req *llm.Request) ([]string, string, error) {
				if got := len(req.Tools) > 0; got != tc.want {
					t.Errorf("request includes tools = %v, want %v", got, tc.want)
				}

				return []string{"response"}, "response", nil
			}}
			opts := harness.NodeOptions{
				Model:     newTestModel(t, provider),
				ModelInfo: models.Model{Capabilities: models.Capabilities{Tools: tc.tools}},
				Tools:     reg,
			}
			state := harness.State{Messages: message.MessageList{message.NewUserText("hello")}}
			agent := harness.NewAgentNode(harness.AgentNodeConfig{Permissions: perms, Logger: log.Default()})
			agent.Configure(opts)

			if _, err := agent.Execute(t.Context(), state); err != nil {
				t.Fatalf("chat: %v", err)
			}

			compaction := harness.NewCompactionNode(harness.CompactionNodeConfig{Logger: log.Default()})
			compaction.Configure(opts)

			if _, err := compaction.Execute(t.Context(), state); err != nil {
				t.Fatalf("compaction: %v", err)
			}
		})
	}
}

func TestReactiveOverflow(t *testing.T) {
	failure := errors.New(`stream error: received error while streaming: ` +
		`{"message":"Your input exceeds the context window of this model. Please adjust your input and try again.",` +
		`"type":"invalid_request_error","param":"input","code":"context_length_exceeded"}`)

	for _, name := range []string{"recover", "retry cap"} {
		t.Run(name, func(t *testing.T) {
			_, reg, perms := newTestToolsRegistry(t)
			provider := &fakeProvider{
				stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
					if turn == 2 || (turn == 4 && name == "retry cap") {
						return nil, failure
					}

					return []message.AssistantChunk{
						{Content: message.Content{&message.TextBlock{Text: "answer"}}, Done: true},
					}, nil
				},
			}
			h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)

			opts := harness.NodeOptions{
				Model:     newTestModel(t, provider),
				ModelInfo: models.Model{ID: "test/first"},
				Limits:    models.Limits{Context: 128000, Output: 2048},
				Static:    harness.StaticContext{SystemPrompt: 40000},
				Tools:     reg,
			}
			if err := h.Configure(opts); err != nil {
				t.Fatal(err)
			}

			if _, _, err := drainStream(t.Context(), h, message.NewUserText("original request")); err != nil {
				t.Fatal(err)
			}

			var events []string
			var streamErr error

			for ev, err := range h.Stream(t.Context(), harness.Input{Message: message.NewUserText("next request")}) {
				switch ev.(type) {
				case api.CompactionStartedEvent:
					events = append(events, "started")
				case harness.CompactionCompleted:
					events = append(events, "completed")
				}
				streamErr = err
			}

			if !slices.Equal(events, []string{"started", "completed"}) {
				t.Fatalf("compaction events: %v", events)
			}

			turns := provider.recordedTurns()
			if len(turns) != 4 {
				t.Fatalf("got %d model calls, want 4", len(turns))
			}

			retry := turns[3].messages
			if len(retry) < 2 || !strings.HasPrefix(msgText(retry[0]), "<context_summary>") ||
				msgText(retry[1]) != "next request" {
				t.Fatalf("unexpected retry messages: %v", retry)
			}

			if name == "retry cap" {
				if !errors.Is(streamErr, failure) {
					t.Fatalf("retry error: %v", streamErr)
				}

				return
			}

			if streamErr != nil {
				t.Fatal(streamErr)
			}

			state, err := h.LoadState(t.Context())
			if err != nil || state.EffectiveMaxModel != "test/first" || state.EffectiveMaxTokens < 40000 ||
				state.Context.TriggerTokens >= state.EffectiveMaxTokens ||
				state.Context.MaxTokens != opts.Limits.Context {
				t.Fatalf("learned ceiling: %+v, %v", state, err)
			}

			opts.ModelInfo.ID = "test/second"
			if err := h.Configure(opts); err != nil {
				t.Fatal(err)
			}

			if _, _, err := drainStream(t.Context(), h, message.NewUserText("switch")); err != nil {
				t.Fatal(err)
			}

			state, err = h.LoadState(t.Context())

			_, trigger := harness.CompactionTriggerTokens(opts.Limits)
			if err != nil || state.EffectiveMaxTokens != 0 || state.EffectiveMaxModel != "" ||
				state.Context.TriggerTokens != trigger ||
				state.Context.Compactions != 1 {
				t.Fatalf("stale ceiling on new model: %+v, %v", state, err)
			}
		})
	}
}

func permissionRequestIDs(reqs []api.PermissionRequest) []string {
	ids := make([]string, len(reqs))
	for i, req := range reqs {
		ids[i] = req.ID
	}

	return ids
}

func questionRequestIDs(reqs []api.QuestionRequest) []string {
	ids := make([]string, len(reqs))
	for i, req := range reqs {
		ids[i] = req.ID
	}

	return ids
}

func assertRetainedPendingState(
	t *testing.T,
	got harness.State,
	wantPermIDs []string,
	wantQuestionIDs []string,
	wantMsgCount int,
) {
	t.Helper()

	if !slices.Equal(permissionRequestIDs(got.PendingPermissions), wantPermIDs) {
		t.Fatalf(
			"pending permission IDs = %v, want %v",
			permissionRequestIDs(got.PendingPermissions),
			wantPermIDs,
		)
	}

	if !slices.Equal(questionRequestIDs(got.PendingQuestions), wantQuestionIDs) {
		t.Fatalf(
			"pending question IDs = %v, want %v",
			questionRequestIDs(got.PendingQuestions),
			wantQuestionIDs,
		)
	}

	if len(got.Messages) != wantMsgCount || msgText(got.Messages[0]) != "start" {
		t.Fatalf("retained messages = %+v, want %d messages starting with \"start\"", got.Messages, wantMsgCount)
	}

	var wantCalls []string
	if len(wantPermIDs) > 0 {
		wantCalls = append(wantCalls, "write")
	}

	if len(wantQuestionIDs) > 0 {
		wantCalls = append(wantCalls, "ask")
	}

	var calls []string

	for _, block := range got.Messages[1].GetContent() {
		if call, ok := block.(*message.ToolCall); ok {
			calls = append(calls, call.ID)
		}
	}

	if got.Messages[1].Role() != message.RoleAssistant || !slices.Equal(calls, wantCalls) {
		t.Fatalf("retained %s calls %q, want assistant calls %q", got.Messages[1].Role(), calls, wantCalls)
	}

	if got.Context.Compactions != 0 || got.PendingCompaction != nil {
		t.Fatalf(
			"compaction state changed while interaction pending: compactions=%d pending=%+v",
			got.Context.Compactions,
			got.PendingCompaction,
		)
	}
}

func TestPendingInteractionBlocksCompactionAndQueue(t *testing.T) {
	for _, kind := range []string{"permission", "question", "mixed"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			_, registry, perms := newTestToolsRegistry(t)
			queue := &fakeQueue{}
			bash := &fakeBashRunner{}
			provider := &fakeProvider{
				stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
					if turn != 1 {
						return []message.AssistantChunk{
							{Content: []message.Block{&message.TextBlock{Text: "done"}}, Done: true},
						}, nil
					}

					var blocks []message.Block
					if kind != "question" {
						blocks = append(
							blocks,
							&message.ToolCall{
								ID:   "write",
								Name: "write",
								Args: map[string]any{"path": "file.txt", "content": "text"},
							},
						)
					}

					if kind != "permission" {
						blocks = append(
							blocks,
							&message.ToolCall{
								ID:   "ask",
								Name: "ask_question",
								Args: map[string]any{
									"questions": []any{
										map[string]any{
											"type":        "text",
											"question":    "Why?",
											"description": "Explain.",
										},
									},
								},
							},
						)
					}

					return []message.AssistantChunk{{Content: blocks, Done: true}}, nil
				},
			}

			h, err := harness.New(
				harness.Config{
					ID:          "pending-" + kind,
					DB:          openTestSQLite(t),
					Bash:        bash,
					Spiller:     newTestSpiller(t),
					Permissions: perms,
					Queue:       queue,
					Logger:      log.Default(),
				},
			)
			if err != nil {
				t.Fatal(err)
			}

			if err := h.Configure(harness.NodeOptions{
				Model: newTestModel(t, provider),
				Tools: registry,
			}); err != nil {
				t.Fatal(err)
			}

			var interrupted *harness.Interrupted

			for ev, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("start")}) {
				if err != nil {
					t.Fatal(err)
				}

				if intr, ok := ev.(harness.Interrupted); ok {
					interrupted = &intr
				}
			}

			if interrupted == nil {
				t.Fatal("expected Interrupted event during initial turn")
			}

			before, err := h.LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}

			wantPerms := 0
			if kind != "question" {
				wantPerms = 1
			}

			wantQuestions := 0
			if kind != "permission" {
				wantQuestions = 1
			}

			if len(before.PendingPermissions) != wantPerms ||
				(wantPerms == 1 &&
					(before.PendingPermissions[0].ID == "" ||
						before.PendingPermissions[0].ToolCallID != "write")) {
				t.Fatalf("unexpected pending permissions: %+v", before.PendingPermissions)
			}

			if len(before.PendingQuestions) != wantQuestions ||
				(wantQuestions == 1 &&
					(before.PendingQuestions[0].ID == "" ||
						before.PendingQuestions[0].ToolCallID != "ask")) {
				t.Fatalf("unexpected pending questions: %+v", before.PendingQuestions)
			}

			wantPermIDs := permissionRequestIDs(before.PendingPermissions)
			wantQuestionIDs := questionRequestIDs(before.PendingQuestions)
			assertRetainedPendingState(t, before, wantPermIDs, wantQuestionIDs, 2)

			want := harness.ErrPendingPermissionsUnresolved
			if kind == "question" {
				want = harness.ErrPendingQuestionsUnresolved
			}

			for _, input := range []harness.Input{{Compact: &api.CompactRequest{Focus: "focus"}}, {}} {
				var got error
				for _, err := range h.Stream(ctx, input) {
					got = err
				}

				if !errors.Is(got, want) {
					t.Fatalf("input %+v: got %v, want %v", input, got, want)
				}

				after, err := h.LoadState(ctx)
				if err != nil {
					t.Fatal(err)
				}

				assertRetainedPendingState(t, after, wantPermIDs, wantQuestionIDs, len(before.Messages))
			}

			queue.items = append(queue.items, fakeQueueItem{
				id:      "cmd-1",
				isCmd:   true,
				command: "show status",
			})

			var got error
			for _, err := range h.Stream(ctx, harness.Input{}) {
				got = err
			}

			if !errors.Is(got, want) || len(queue.items) != 1 || len(bash.executed) != 0 {
				t.Fatalf(
					"queued input ran prematurely: error=%v queue=%+v executed=%+v",
					got,
					queue.items,
					bash.executed,
				)
			}

			afterQueueAttempt, err := h.LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}

			assertRetainedPendingState(t, afterQueueAttempt, wantPermIDs, wantQuestionIDs, len(before.Messages))

			decisions := map[string]api.PermissionDecision{}
			answers := map[string]api.QuestionResponse{}

			for _, p := range afterQueueAttempt.PendingPermissions {
				decisions[p.ID] = api.PermissionDecision{Kind: api.DecisionReject}
			}

			for _, q := range afterQueueAttempt.PendingQuestions {
				answers[q.ID] = api.QuestionResponse{
					Answers: []api.QuestionAnswer{{Question: "Why?", Text: "Reason"}},
				}
			}

			var completedCmds []harness.CommandCompleted

			for ev, err := range h.Stream(ctx, harness.Input{Decisions: decisions, Answers: answers}) {
				if err != nil {
					t.Fatal(err)
				}

				if cmdEv, ok := ev.(harness.CommandCompleted); ok {
					completedCmds = append(completedCmds, cmdEv)
				}
			}

			if len(queue.items) != 0 {
				t.Fatalf("queued command not drained after resume: %+v", queue.items)
			}

			if len(bash.executed) != 1 || bash.executed[0].Command != "show status" {
				t.Fatalf("queued command bash execution = %+v, want single \"show status\"", bash.executed)
			}

			if len(completedCmds) != 1 || completedCmds[0].Command != "show status" {
				t.Fatalf("CommandCompleted events = %+v, want single \"show status\"", completedCmds)
			}

			resumed, err := h.LoadState(ctx)
			if err != nil {
				t.Fatal(err)
			}

			if len(resumed.PendingPermissions) != 0 || len(resumed.PendingQuestions) != 0 {
				t.Fatalf(
					"pending interactions remained after resume: perms=%+v questions=%+v",
					resumed.PendingPermissions,
					resumed.PendingQuestions,
				)
			}

			if len(resumed.Messages) < len(before.Messages) || msgText(resumed.Messages[0]) != "start" {
				t.Fatalf("retained history lost after resume: %+v", resumed.Messages)
			}
		})
	}
}

func TestModeTransitionRemindersAndCachePreservation(t *testing.T) {
	ctx := context.Background()
	_, reg, perm := newTestToolsRegistry(t)
	plansDir := filepath.Join(t.TempDir(), "plans")

	var capturedPrompts []string
	var capturedUserMsgs [][]string
	prov := &fakeProvider{
		stepHandler: func(_ context.Context, req *llm.Request, _ int) ([]message.AssistantChunk, error) {
			var sys string
			var users []string

			for _, m := range req.Messages {
				if s, ok := m.(*message.System); ok {
					sys = s.Content.Text()
				}

				if u, ok := m.(*message.User); ok {
					users = append(users, u.Content.Text())
				}
			}
			capturedPrompts = append(capturedPrompts, sys)
			capturedUserMsgs = append(capturedUserMsgs, users)

			return []message.AssistantChunk{{
				ID:      "asst",
				Content: []message.Block{&message.TextBlock{Text: "ok"}},
				Done:    true,
			}}, nil
		},
	}

	h, err := harness.New(harness.Config{
		ID:          "thread-mode-reminders",
		DB:          openTestSQLite(t),
		Bash:        &fakeBashRunner{},
		Spiller:     newTestSpiller(t),
		Permissions: perm,
		Queue:       &fakeQueue{},
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model:        newTestModel(t, prov),
		Tools:        reg,
		SystemPrompt: "STATIC_SYSTEM_PROMPT",
		PlansDir:     plansDir,
	}); err != nil {
		t.Fatal(err)
	}

	runTurn := func(text string) {
		for _, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText(text)}) {
			if err != nil {
				t.Fatalf("Stream(%q): %v", text, err)
			}
		}
	}

	// 1. Turn 1 in ModeDefault: silent (zero reminder injected)
	perm.SetMode(api.ModeDefault)
	runTurn("hello default")

	// 2. Switch to ModeAcceptEdits then ModeAuto: zero reminder injected
	perm.SetMode(api.ModeAcceptEdits)
	runTurn("hello accept_edits")
	perm.SetMode(api.ModeAuto)
	runTurn("hello auto")

	st, err := h.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if st.Mode != api.ModeAuto {
		t.Fatalf("state.Mode = %q, want %q", st.Mode, api.ModeAuto)
	}

	for _, m := range st.Messages {
		if harness.SystemKindOf(m) == harness.SystemKindReminder {
			t.Fatalf("unexpected reminder during act-mode transitions: %q", msgText(m))
		}
	}

	// 3. Enter ModePlan: reminder injected with plansDir
	perm.SetMode(api.ModePlan)
	runTurn("plan this feature")

	st, _ = h.LoadState(ctx)
	if st.Mode != api.ModePlan {
		t.Fatalf("state.Mode = %q, want %q", st.Mode, api.ModePlan)
	}
	lastUsers := capturedUserMsgs[len(capturedUserMsgs)-1]

	lastReminder := lastUsers[len(lastUsers)-1]
	if !strings.Contains(lastReminder, "<system_reminders>") || !strings.Contains(lastReminder, plansDir) {
		t.Fatalf("expected plan reminder with plansDir, got %q", lastReminder)
	}

	// 4. Switch ModePlan -> ModeAsk: ask reminder injected
	perm.SetMode(api.ModeAsk)
	runTurn("why does this work?")
	lastUsers = capturedUserMsgs[len(capturedUserMsgs)-1]

	lastReminder = lastUsers[len(lastUsers)-1]
	if !strings.Contains(lastReminder, "**ask** mode") {
		t.Fatalf("expected ask reminder, got %q", lastReminder)
	}

	// 5. Exit ModeAsk -> ModeDefault: exit reminder injected
	perm.SetMode(api.ModeDefault)
	runTurn("now implement it")
	lastUsers = capturedUserMsgs[len(capturedUserMsgs)-1]

	lastReminder = lastUsers[len(lastUsers)-1]
	if !strings.Contains(lastReminder, "exited **ask** mode") || !strings.Contains(lastReminder, "**default** mode") {
		t.Fatalf("expected exit reminder, got %q", lastReminder)
	}

	// Static system prompt remained completely unchanged across all mode switches.
	for i, p := range capturedPrompts {
		if p != "STATIC_SYSTEM_PROMPT" {
			t.Fatalf("turn %d system prompt mutated: %q", i, p)
		}
	}

	// ApplyCompaction resets Mode (so plan/ask re-reminds after compaction) while keeping PlanPath.
	st.Mode = api.ModePlan
	st.PlanPath = "PLAN.md"

	compacted := st.ApplyCompaction(harness.StaticContext{}, models.Limits{Context: 100000})
	if compacted.Mode != "" || compacted.PlanPath != "PLAN.md" {
		t.Fatalf("ApplyCompaction Mode=%q PlanPath=%q", compacted.Mode, compacted.PlanPath)
	}
}

type planReviewTool struct {
	tools.Container
	outcome tools.PlanReviewOutcome
}

func (p *planReviewTool) Prepare(_ context.Context, call *message.ToolCall) (*tools.Plan, error) {
	return &tools.Plan{
		ToolCallID: call.ID,
		ToolName:   call.Name,
		Safety:     api.SafetySafe,
		Action:     api.ActionRead,
		PlanReview: &api.PlanReviewRequest{Path: "plans/feature.md", Content: "# Plan\n"},
	}, nil
}

func (p *planReviewTool) Execute(ctx context.Context, call *message.ToolCall) (*message.Tool, error) {
	outcome, ok := tools.PlanReviewOutcomeFromContext(ctx)
	if !ok {
		return nil, errors.New("missing review outcome")
	}
	p.outcome = outcome

	return &message.Tool{
		ToolCallID: call.ID,
		Name:       call.Name,
		StructuredContent: api.ExitPlanModeOutput{
			Approved: outcome.Approved,
			Mode:     string(outcome.Mode),
			PlanPath: "PLAN.md",
		},
	}, nil
}

func TestExitPlanModeInterruptAndResume(t *testing.T) {
	_, reg, perms := newTestToolsRegistry(t)
	if err := perms.AddAllow("exit_plan_mode(*)"); err != nil {
		t.Fatal(err)
	}
	tool := &planReviewTool{Container: reg}
	node := harness.NewToolsNode(harness.ToolsNodeConfig{Permissions: perms, Logger: log.Default()})
	node.Configure(harness.NodeOptions{Tools: tool})
	call := &message.ToolCall{ID: "tc-exit-1", Name: "exit_plan_mode"}
	state := harness.State{
		Messages: message.MessageList{&message.Assistant{Content: message.Content{call}}},
		Mode:     api.ModePlan,
	}

	cmd, err := node.Execute(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}

	pending := cmd.Apply(state)
	if len(pending.PendingPlanReviews) != 1 {
		t.Fatal(pending)
	}

	req := pending.PendingPlanReviews[0]
	if req.ID == "" || req.ToolCallID != call.ID || req.Path != "plans/feature.md" || req.Content != "# Plan\n" {
		t.Fatal(req)
	}

	for _, tc := range []struct {
		decision api.PlanReviewDecision
		outcome  tools.PlanReviewOutcome
		mode     api.PermissionMode
	}{
		{
			decision: api.PlanReviewDecision{Approved: true, Mode: api.ModeAcceptEdits},
			outcome:  tools.PlanReviewOutcome{Approved: true, Mode: api.ModeAcceptEdits},
			mode:     api.ModeAcceptEdits,
		},
		{
			decision: api.PlanReviewDecision{Approved: true, Mode: api.ModeAuto},
			outcome:  tools.PlanReviewOutcome{Approved: true, Mode: api.ModeAuto},
			mode:     api.ModeAuto,
		},
		{
			decision: api.PlanReviewDecision{Feedback: "  Needs tests  "},
			outcome:  tools.PlanReviewOutcome{Feedback: "Needs tests"},
			mode:     api.ModePlan,
		},
		{
			decision: api.PlanReviewDecision{Approved: true, Canceled: true},
			outcome:  tools.PlanReviewOutcome{},
			mode:     api.ModePlan,
		},
	} {
		s := pending.Copy()
		s.PlanReviewDecisions = map[string]api.PlanReviewDecision{req.ID: tc.decision}

		cmd, err := node.Execute(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}

		result := cmd.Apply(s)
		if tool.outcome != tc.outcome || result.Mode != tc.mode || result.PlanPath != "PLAN.md" {
			t.Fatalf("outcome=%+v state=%+v", tool.outcome, result)
		}
	}
}

func TestQuestionPermissionEvaluation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deny     bool
		policy   bool
		decision api.DecisionKind
	}{
		{name: "deny rule", deny: true},
		{name: "workspace policy", deny: true, policy: true},
		{name: "allow once", decision: api.DecisionAllowOnce},
		{name: "allow session", decision: api.DecisionAllowSession},
		{name: "reject", decision: api.DecisionReject},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			_, registry, perms := newTestToolsRegistry(t)

			switch {
			case tc.policy:
				perms.SetPolicies(&warp.Policies{Tools: &warp.ToolPolicies{Exclude: []string{"ask_question"}}})
			case tc.deny:
				if err := perms.AddDeny("ask_question(*)"); err != nil {
					t.Fatal(err)
				}
			default:
				perms.SetPolicies(&warp.Policies{Tools: &warp.ToolPolicies{Ask: []string{"ask_question"}}})
			}
			provider := &fakeProvider{
				stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
					if turn == 1 {
						return []message.AssistantChunk{
							{
								Content: []message.Block{
									&message.ToolCall{
										ID:   "ask",
										Name: "ask_question",
										Args: map[string]any{
											"questions": []any{
												map[string]any{
													"type":        "confirm",
													"question":    "Proceed?",
													"description": "Confirm.",
												},
											},
										},
									},
								},
								Done: true,
							},
						}, nil
					}

					return []message.AssistantChunk{
						{Content: []message.Block{&message.TextBlock{Text: "done"}}, Done: true},
					}, nil
				}}

			h, err := harness.New(
				harness.Config{
					ID:          "question-permission",
					DB:          openTestSQLite(t),
					Bash:        &fakeBashRunner{},
					Spiller:     newTestSpiller(t),
					Permissions: perms,
					Queue:       &fakeQueue{},
					Logger:      log.Default(),
				},
			)
			if err != nil {
				t.Fatal(err)
			}

			if err := h.Configure(harness.NodeOptions{
				Model: newTestModel(t, provider),
				Tools: registry,
			}); err != nil {
				t.Fatal(err)
			}
			var permission api.PermissionRequest
			var result *message.Tool

			for event, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("start")}) {
				if err != nil {
					t.Fatal(err)
				}

				if inter, ok := event.(harness.Interrupted); ok {
					if len(inter.Questions) != 0 || len(inter.Permissions) != 1 {
						t.Fatalf("expected permission only, got %+v", event)
					}
					permission = inter.Permissions[0]
				}

				if msg, ok := event.(*message.Tool); ok {
					result = msg
				}
			}

			if tc.deny {
				if permission.ID != "" || result == nil ||
					!strings.Contains(result.Content.Text(), tools.ErrPermissionDenied.Error()) {
					t.Fatalf("expected denied result without prompt: permission=%+v result=%+v", permission, result)
				}

				return
			}

			if permission.ID == "" || permission.ToolCallID != "ask" {
				t.Fatalf("missing permission: %+v", permission)
			}
			var question api.QuestionRequest

			for event, err := range h.Stream(ctx, harness.Input{
				Decisions: map[string]api.PermissionDecision{permission.ID: {Kind: tc.decision}},
			}) {
				if err != nil {
					t.Fatal(err)
				}

				if inter, ok := event.(harness.Interrupted); ok && len(inter.Questions) == 1 &&
					len(inter.Permissions) == 0 {
					question = inter.Questions[0]
				}

				if msg, ok := event.(*message.Tool); ok {
					result = msg
				}
			}

			if tc.decision == api.DecisionReject {
				if question.ID != "" || result == nil ||
					!strings.Contains(result.Content.Text(), tools.ErrPermissionDenied.Error()) {
					t.Fatalf("expected rejected result without question: question=%+v result=%+v", question, result)
				}

				return
			}

			if question.ID == "" || question.ToolCallID != "ask" || result != nil {
				t.Fatalf("expected question after approval: question=%+v result=%+v", question, result)
			}

			for event, err := range h.Stream(ctx, harness.Input{
				Answers: map[string]api.QuestionResponse{
					question.ID: {Answers: []api.QuestionAnswer{{Question: "Proceed?", Confirmed: new(true)}}},
				},
			}) {
				if err != nil {
					t.Fatal(err)
				}

				if msg, ok := event.(*message.Tool); ok {
					result = msg
				}
			}

			if result == nil || !strings.Contains(result.Content.Text(), `"confirmed":true`) {
				t.Fatalf("missing answer result: %+v", result)
			}
		})
	}
}

func TestApprovedQuestionWithOtherToolCalls(t *testing.T) {
	ctx := context.Background()
	_, registry, perms := newTestToolsRegistry(t)
	perms.SetPolicies(&warp.Policies{Tools: &warp.ToolPolicies{Ask: []string{"ask_question"}}})
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
			if turn == 1 {
				return []message.AssistantChunk{{Content: []message.Block{
					&message.ToolCall{
						ID:   "ask",
						Name: "ask_question",
						Args: map[string]any{
							"questions": []any{
								map[string]any{"type": "confirm", "question": "Proceed?", "description": "Confirm."},
							},
						},
					},
					&message.ToolCall{
						ID:   "write",
						Name: "write",
						Args: map[string]any{"path": "mixed.txt", "content": "data"},
					},
				}, Done: true}}, nil
			}

			return []message.AssistantChunk{
				{Content: []message.Block{&message.TextBlock{Text: "done"}}, Done: true},
			}, nil
		},
	}

	h, err := harness.New(
		harness.Config{
			ID:          "question-permission-mixed",
			DB:          openTestSQLite(t),
			Bash:        &fakeBashRunner{},
			Spiller:     newTestSpiller(t),
			Permissions: perms,
			Queue:       &fakeQueue{},
			Logger:      log.Default(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model: newTestModel(t, provider),
		Tools: registry,
	}); err != nil {
		t.Fatal(err)
	}
	decisions := map[string]api.PermissionDecision{}

	for event, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("start")}) {
		if err != nil {
			t.Fatal(err)
		}

		if inter, ok := event.(harness.Interrupted); ok {
			if len(inter.Permissions) != 2 || len(inter.Questions) != 0 {
				t.Fatalf("expected two permission requests: %+v", event)
			}

			for _, req := range inter.Permissions {
				kind := api.DecisionReject
				if req.ToolCallID == "ask" {
					kind = api.DecisionAllowOnce
				}
				decisions[req.ID] = api.PermissionDecision{Kind: kind}
			}
		}
	}

	if len(decisions) != 2 {
		t.Fatalf("missing permission requests: %+v", decisions)
	}
	var question api.QuestionRequest
	var writes int

	for event, err := range h.Stream(ctx, harness.Input{Decisions: decisions}) {
		if err != nil {
			t.Fatal(err)
		}

		if inter, ok := event.(harness.Interrupted); ok && len(inter.Questions) == 1 && len(inter.Permissions) == 0 {
			question = inter.Questions[0]
		}

		if msg, ok := event.(*message.Tool); ok && msg.ToolCallID == "write" {
			writes++

			if !strings.Contains(msg.Content.Text(), tools.ErrPermissionDenied.Error()) {
				t.Fatalf("unexpected write result: %+v", msg)
			}
		}
	}

	if question.ID == "" || writes != 1 {
		t.Fatalf("expected question and one write result: question=%+v writes=%d", question, writes)
	}

	for event, err := range h.Stream(ctx, harness.Input{
		Answers: map[string]api.QuestionResponse{
			question.ID: {Answers: []api.QuestionAnswer{{Question: "Proceed?", Confirmed: new(true)}}},
		},
	}) {
		if err != nil {
			t.Fatal(err)
		}

		if msg, ok := event.(*message.Tool); ok && msg.ToolCallID == "write" {
			writes++
		}
	}

	if writes != 1 || len(provider.recordedTurns()) != 2 {
		t.Fatalf("unexpected repeated work: write results=%d model calls=%d", writes, len(provider.recordedTurns()))
	}
}

func TestQuestionInterruptResume(t *testing.T) {
	ctx := context.Background()
	_, registry, perms := newTestToolsRegistry(t)
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
			if turn == 1 {
				return []message.AssistantChunk{
					{
						ID: "question-turn",
						Content: []message.Block{
							&message.ToolCall{
								ID:   "ask-1",
								Name: "ask_question",
								Args: map[string]any{
									"questions": []any{
										map[string]any{
											"type":        "confirm",
											"question":    "Proceed?",
											"description": "Confirm the operation.",
										},
									},
								},
							},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:      "final",
					Content: []message.Block{&message.TextBlock{Text: "done"}},
					Done:    true,
				},
			}, nil
		},
	}

	h, err := harness.New(
		harness.Config{
			ID:          "question-test",
			DB:          openTestSQLite(t),
			Bash:        &fakeBashRunner{},
			Spiller:     newTestSpiller(t),
			Permissions: perms,
			Queue:       &fakeQueue{},
			Logger:      log.Default(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model: newTestModel(t, provider),
		Tools: registry,
	}); err != nil {
		t.Fatal(err)
	}
	var req api.QuestionRequest

	for event, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("start")}) {
		if err != nil {
			t.Fatal(err)
		}

		if inter, ok := event.(harness.Interrupted); ok && len(inter.Questions) == 1 {
			req = inter.Questions[0]
		}
	}

	if req.ID == "" || req.ToolCallID != "ask-1" {
		t.Fatalf("missing question: %+v", req)
	}

	state, err := h.LoadState(ctx)
	if err != nil || len(state.PendingQuestions) != 1 {
		t.Fatalf("checkpoint: %+v, %v", state, err)
	}

	for _, err := range h.Stream(ctx, harness.Input{Answers: map[string]api.QuestionResponse{}}) {
		if !errors.Is(err, harness.ErrPendingQuestionsUnresolved) {
			t.Fatalf("missing response: %v", err)
		}
	}
	var result *message.Tool

	for event, err := range h.Stream(ctx, harness.Input{
		Answers: map[string]api.QuestionResponse{
			req.ID: {Answers: []api.QuestionAnswer{{Question: "Proceed?", Confirmed: new(true)}}},
		},
	}) {
		if err != nil {
			t.Fatal(err)
		}

		if msg, ok := event.(*message.Tool); ok {
			result = msg
		}
	}

	if result == nil || !strings.Contains(result.Content.Text(), `"confirmed":true`) {
		t.Fatalf("missing answer tool result: %+v", result)
	}
}

func TestMixedQuestionAndPermission(t *testing.T) {
	ctx := context.Background()
	_, registry, perms := newTestToolsRegistry(t)
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
			if turn == 1 {
				return []message.AssistantChunk{{ID: "mixed", Content: []message.Block{
					&message.ToolCall{
						ID:   "ask",
						Name: "ask_question",
						Args: map[string]any{
							"questions": []any{
								map[string]any{"type": "confirm", "question": "Proceed?", "description": "Confirm."},
							},
						},
					},
					&message.ToolCall{
						ID:   "write",
						Name: "write",
						Args: map[string]any{"path": "mixed.txt", "content": "data"},
					},
				}, Done: true}}, nil
			}

			return []message.AssistantChunk{
				{
					ID:      "done",
					Content: []message.Block{&message.TextBlock{Text: "done"}},
					Done:    true,
				},
			}, nil
		},
	}

	h, err := harness.New(
		harness.Config{
			ID:          "mixed",
			DB:          openTestSQLite(t),
			Bash:        &fakeBashRunner{},
			Spiller:     newTestSpiller(t),
			Permissions: perms,
			Queue:       &fakeQueue{},
			Logger:      log.Default(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model: newTestModel(t, provider),
		Tools: registry,
	}); err != nil {
		t.Fatal(err)
	}
	var q api.QuestionRequest
	var p api.PermissionRequest

	for event, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("start")}) {
		if err != nil {
			t.Fatal(err)
		}

		if inter, ok := event.(harness.Interrupted); ok && len(inter.Questions) == 1 && len(inter.Permissions) == 1 {
			q, p = inter.Questions[0], inter.Permissions[0]
		}
	}

	if q.ID == "" || p.ID == "" {
		t.Fatalf("missing mixed requests: %+v %+v", q, p)
	}

	decisions := map[string]api.PermissionDecision{p.ID: {Kind: api.DecisionReject}}
	for _, err := range h.Stream(ctx, harness.Input{Decisions: decisions}) {
		if !errors.Is(err, harness.ErrPendingQuestionsUnresolved) {
			t.Fatalf("missing answer error: %v", err)
		}
	}
	var result *message.Tool

	for event, err := range h.Stream(ctx, harness.Input{
		Decisions: decisions,
		Answers: map[string]api.QuestionResponse{
			q.ID: {Answers: []api.QuestionAnswer{{Question: "Proceed?", Confirmed: new(false)}}},
		},
	}) {
		if err != nil {
			t.Fatal(err)
		}

		if msg, ok := event.(*message.Tool); ok && msg.ToolCallID == "ask" {
			result = msg
		}
	}

	if result == nil || !strings.Contains(result.Content.Text(), `"confirmed":false`) {
		t.Fatalf("missing no answer: %+v", result)
	}
}

func TestQuestionOutputOmitsUnrelatedConfirmation(t *testing.T) {
	ctx := context.Background()
	_, registry, perms := newTestToolsRegistry(t)
	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
			if turn == 1 {
				return []message.AssistantChunk{
					{
						ID: "ask",
						Content: []message.Block{
							&message.ToolCall{ID: "ask", Name: "ask_question", Args: map[string]any{"questions": []any{
								map[string]any{
									"type":        "single",
									"question":    "Choice?",
									"description": "Choose.",
									"options": []any{
										map[string]any{"id": "a", "label": "A"},
										map[string]any{"id": "b", "label": "B"},
									},
								},
								map[string]any{
									"type":        "multi",
									"question":    "Choices?",
									"description": "Choose.",
									"options": []any{
										map[string]any{"id": "a", "label": "A"},
										map[string]any{"id": "b", "label": "B"},
									},
								},
								map[string]any{"type": "text", "question": "Why?", "description": "Explain."},
								map[string]any{"type": "confirm", "question": "Yes?", "description": "Confirm."},
								map[string]any{"type": "confirm", "question": "No?", "description": "Confirm."},
							}}},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:      "done",
					Content: []message.Block{&message.TextBlock{Text: "done"}},
					Done:    true,
				},
			}, nil
		},
	}

	h, err := harness.New(
		harness.Config{
			ID:          "question-output",
			DB:          openTestSQLite(t),
			Bash:        &fakeBashRunner{},
			Spiller:     newTestSpiller(t),
			Permissions: perms,
			Queue:       &fakeQueue{},
			Logger:      log.Default(),
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	if err := h.Configure(harness.NodeOptions{
		Model: newTestModel(t, provider),
		Tools: registry,
	}); err != nil {
		t.Fatal(err)
	}
	var req api.QuestionRequest

	for event, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("start")}) {
		if err != nil {
			t.Fatal(err)
		}

		if inter, ok := event.(harness.Interrupted); ok && len(inter.Questions) == 1 {
			req = inter.Questions[0]
		}
	}

	if req.ID == "" {
		t.Fatal("missing question request")
	}
	answers := []api.QuestionAnswer{
		{Question: "No?", Confirmed: new(false)},
		{Question: "Choices?", Selected: []string{"b"}},
		{Question: "Yes?", Confirmed: new(true)},
		{Question: "Choice?", Selected: []string{"a"}},
		{Question: "Why?", Text: "Reason"},
	}
	var result *message.Tool

	input := harness.Input{Answers: map[string]api.QuestionResponse{req.ID: {Answers: answers}}}

	for event, err := range h.Stream(ctx, input) {
		if err != nil {
			t.Fatal(err)
		}

		if msg, ok := event.(*message.Tool); ok {
			result = msg
		}
	}

	if result == nil {
		t.Fatal("missing tool response")
	}

	var decoded struct {
		Answers []map[string]any `json:"answers"`
	}
	if err := json.Unmarshal([]byte(result.Content.Text()), &decoded); err != nil {
		t.Fatal(err)
	}

	if len(decoded.Answers) != 5 {
		t.Fatalf("unexpected output: %+v", decoded)
	}

	for i, question := range []string{"Choice?", "Choices?", "Why?", "Yes?", "No?"} {
		if decoded.Answers[i]["question"] != question {
			t.Fatalf("answer %d associated with wrong question: %+v", i, decoded.Answers)
		}
	}

	for i := range 3 {
		if _, ok := decoded.Answers[i]["confirmed"]; ok {
			t.Fatalf("unexpected confirmation: %+v", decoded.Answers[i])
		}
	}

	if decoded.Answers[3]["confirmed"] != true || decoded.Answers[4]["confirmed"] != false {
		t.Fatalf("confirmation lost: %+v", decoded.Answers)
	}
}

func TestQuestionResumeDuplicateText(t *testing.T) {
	call := &message.ToolCall{ID: "call", Name: "ask_question"}
	request := api.QuestionRequest{ID: "request", ToolCallID: call.ID, Questions: []api.Question{
		{Type: "text", Question: "Same?"},
		{Type: "confirm", Question: "Same?"},
		{Type: "text", Question: "Other?"},
	}}
	answers := api.QuestionResponse{Answers: []api.QuestionAnswer{
		{Question: "Same?", Text: "reason"},
		{Question: "Same?", Confirmed: new(false)},
		{Question: "Other?", Text: "detail"},
	}}
	node := harness.NewToolsNode(harness.ToolsNodeConfig{Logger: log.Default()})
	initial := harness.State{
		Messages:          message.MessageList{&message.Assistant{Content: message.Content{call}}},
		PendingQuestions:  []api.QuestionRequest{request},
		QuestionResponses: map[string]api.QuestionResponse{request.ID: answers},
	}

	cmd, err := node.Execute(t.Context(), initial)
	if err != nil {
		t.Fatal(err)
	}

	state := cmd.Apply(initial)
	if len(state.Messages) != 2 {
		t.Fatalf("messages = %+v", state.Messages)
	}

	result, ok := state.Messages[1].(*message.Tool)
	if !ok {
		t.Fatalf("unexpected message: %+v", state.Messages[0])
	}

	output, ok := result.StructuredContent.(api.AskQuestionOutput)
	if !ok || len(output.Answers) != 3 || output.Answers[0].Text != "reason" || output.Answers[0].Confirmed != nil ||
		output.Answers[1].Confirmed == nil ||
		*output.Answers[1].Confirmed ||
		output.Answers[2].Text != "detail" {
		t.Fatalf("unexpected answer associations: %+v", result.StructuredContent)
	}
}

func TestQuestionStateCopy(t *testing.T) {
	state := harness.State{
		PendingQuestions: []api.QuestionRequest{
			{ID: "q", Questions: []api.Question{{Options: []api.QuestionOption{{ID: "a"}}}}},
		},
		QuestionResponses: map[string]api.QuestionResponse{
			"q": {Answers: []api.QuestionAnswer{{Selected: []string{"a"}}}},
		},
	}
	copy := state.Copy()
	copy.PendingQuestions[0].Questions[0].Options[0].ID = "changed"

	copy.QuestionResponses["q"].Answers[0].Selected[0] = "changed"
	if state.PendingQuestions[0].Questions[0].Options[0].ID != "a" ||
		state.QuestionResponses["q"].Answers[0].Selected[0] != "a" {
		t.Fatal("question state copy aliases original")
	}
}

func TestAbnormalDoneReasonHandling(t *testing.T) {
	t.Run("recitation recovers on retry with system reminder", func(t *testing.T) {
		_, reg, perms := newTestToolsRegistry(t)

		var seenReminder bool

		provider := &fakeProvider{
			stepHandler: func(_ context.Context, req *llm.Request, turn int) ([]message.AssistantChunk, error) {
				if turn == 1 {
					return []message.AssistantChunk{{
						Content:    message.Content{&message.TextBlock{Text: "Updating LICENSE..."}},
						Done:       true,
						DoneReason: "RECITATION",
					}}, nil
				}

				for _, m := range req.Messages {
					if u, ok := m.(*message.User); ok &&
						strings.Contains(u.Content.Text(), `<generation_interrupted reason="RECITATION">`) {
						seenReminder = true
					}
				}

				return []message.AssistantChunk{{
					Content:    message.Content{&message.TextBlock{Text: "Done without verbatim license."}},
					Done:       true,
					DoneReason: "STOP",
				}}, nil
			},
		}

		h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)
		if err := h.Configure(harness.NodeOptions{
			Model:     newTestModel(t, provider),
			ModelInfo: models.Model{ID: "test/gemini"},
			Limits:    models.Limits{Context: 128000, Output: 2048},
			Tools:     reg,
		}); err != nil {
			t.Fatal(err)
		}

		_, completed, err := drainStream(t.Context(), h, message.NewUserText("Update LICENSE to BSD-3"))
		if err != nil {
			t.Fatalf("expected recovery after RECITATION, got err=%v", err)
		}

		if !seenReminder {
			t.Fatal(`expected <generation_interrupted reason="RECITATION"> reminder on retry turn`)
		}

		if completed == nil || !strings.Contains(completed.Content.Text(), "Done without verbatim license.") {
			t.Fatalf("unexpected completed message: %+v", completed)
		}
	})

	t.Run("recitation fails cleanly after retry cap", func(t *testing.T) {
		_, reg, perms := newTestToolsRegistry(t)
		calls := 0

		provider := &fakeProvider{
			stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
				calls++

				return []message.AssistantChunk{{
					Content:    message.Content{&message.TextBlock{Text: "Applying license..."}},
					Done:       true,
					DoneReason: "RECITATION",
				}}, nil
			},
		}

		h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)
		if err := h.Configure(harness.NodeOptions{
			Model:     newTestModel(t, provider),
			ModelInfo: models.Model{ID: "test/gemini"},
			Limits:    models.Limits{Context: 128000, Output: 2048},
			Tools:     reg,
		}); err != nil {
			t.Fatal(err)
		}

		_, _, err := drainStream(t.Context(), h, message.NewUserText("Update LICENSE"))
		if !errors.Is(err, harness.ErrAbnormalFinish) {
			t.Fatalf("expected ErrAbnormalFinish, got %v", err)
		}

		if !strings.Contains(err.Error(), "RECITATION") {
			t.Fatalf("expected error to mention RECITATION, got %v", err)
		}

		if calls != 2 {
			t.Fatalf("expected 2 LLM calls (initial + 1 retry), got %d", calls)
		}
	})

	for _, reason := range []string{"MALFORMED_FUNCTION_CALL", "MAX_TOKENS", "length"} {
		t.Run(reason+" recovers on retry", func(t *testing.T) {
			_, reg, perms := newTestToolsRegistry(t)
			calls := 0

			provider := &fakeProvider{
				stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
					calls++

					if turn == 1 {
						return []message.AssistantChunk{{
							Content:    message.Content{&message.TextBlock{Text: "partial"}},
							Done:       true,
							DoneReason: reason,
						}}, nil
					}

					return []message.AssistantChunk{{
						Content:    message.Content{&message.TextBlock{Text: "recovered"}},
						Done:       true,
						DoneReason: "stop",
					}}, nil
				},
			}

			h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)
			if err := h.Configure(harness.NodeOptions{
				Model:     newTestModel(t, provider),
				ModelInfo: models.Model{ID: "test/model"},
				Limits:    models.Limits{Context: 128000, Output: 2048},
				Tools:     reg,
			}); err != nil {
				t.Fatal(err)
			}

			_, completed, err := drainStream(t.Context(), h, message.NewUserText("do work"))
			if err != nil {
				t.Fatalf("expected recovery after %s, got err=%v", reason, err)
			}

			if calls != 2 || completed == nil || completed.Content.Text() != "recovered" {
				t.Fatalf("unexpected recovery result: calls=%d completed=%+v", calls, completed)
			}
		})
	}

	t.Run("safety fails immediately without retry", func(t *testing.T) {
		_, reg, perms := newTestToolsRegistry(t)
		calls := 0

		provider := &fakeProvider{
			stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
				calls++

				return []message.AssistantChunk{{
					Content:    message.Content{&message.TextBlock{Text: "blocked"}},
					Done:       true,
					DoneReason: "SAFETY",
				}}, nil
			},
		}

		h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)
		if err := h.Configure(harness.NodeOptions{
			Model:     newTestModel(t, provider),
			ModelInfo: models.Model{ID: "test/gemini"},
			Limits:    models.Limits{Context: 128000, Output: 2048},
			Tools:     reg,
		}); err != nil {
			t.Fatal(err)
		}

		_, _, err := drainStream(t.Context(), h, message.NewUserText("blocked prompt"))
		if !errors.Is(err, harness.ErrAbnormalFinish) {
			t.Fatalf("expected ErrAbnormalFinish, got %v", err)
		}

		if calls != 1 {
			t.Fatalf("expected 1 LLM call (no retry on SAFETY), got %d", calls)
		}
	})

	t.Run("abnormal stop with partial tool call fails without executing tool", func(t *testing.T) {
		_, reg, perms := newTestToolsRegistry(t)

		provider := &fakeProvider{
			stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
				return []message.AssistantChunk{{
					Content: message.Content{
						&message.ToolCall{ID: "tc-1", Name: "view", Args: map[string]any{"path": "README.md"}},
					},
					Done:       true,
					DoneReason: "RECITATION",
				}}, nil
			},
		}

		h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)
		if err := h.Configure(harness.NodeOptions{
			Model:     newTestModel(t, provider),
			ModelInfo: models.Model{ID: "test/gemini"},
			Limits:    models.Limits{Context: 128000, Output: 2048},
			Tools:     reg,
		}); err != nil {
			t.Fatal(err)
		}

		_, _, err := drainStream(t.Context(), h, message.NewUserText("edit file"))
		if !errors.Is(err, harness.ErrAbnormalFinish) {
			t.Fatalf("expected ErrAbnormalFinish, got %v", err)
		}
	})

	for _, reason := range []string{"", "STOP", "stop", "end_turn", "completed", "stop_sequence", "pause_turn"} {
		t.Run("normal finish reason "+reason, func(t *testing.T) {
			_, reg, perms := newTestToolsRegistry(t)
			calls := 0

			provider := &fakeProvider{
				stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
					calls++

					return []message.AssistantChunk{{
						Content:    message.Content{&message.TextBlock{Text: "ok"}},
						Done:       true,
						DoneReason: reason,
					}}, nil
				},
			}

			h := newStreamHarness(t, openTestSQLite(t), reg, perms, provider)
			if err := h.Configure(harness.NodeOptions{
				Model:     newTestModel(t, provider),
				ModelInfo: models.Model{ID: "test/model"},
				Limits:    models.Limits{Context: 128000, Output: 2048},
				Tools:     reg,
			}); err != nil {
				t.Fatal(err)
			}

			_, completed, err := drainStream(t.Context(), h, message.NewUserText("hello"))
			if err != nil {
				t.Fatalf("unexpected error for normal reason %q: %v", reason, err)
			}

			if calls != 1 || completed == nil || completed.Content.Text() != "ok" {
				t.Fatalf("unexpected result for %q: calls=%d completed=%+v", reason, calls, completed)
			}
		})
	}
}

type probeContainer struct {
	tools.Container
	execFn func(ctx context.Context, tc *message.ToolCall) (*message.Tool, error)
}

func (p *probeContainer) Execute(ctx context.Context, tc *message.ToolCall) (*message.Tool, error) {
	return p.execFn(ctx, tc)
}

func TestToolsNodeBatchesContiguousReadOnlyCallsInOrder(t *testing.T) {
	_, baseReg, perms := newTestToolsRegistry(t)
	perms.SetMode(api.ModeAcceptEdits)

	r1Started := make(chan struct{})
	r2Started := make(chan struct{})

	var r1Done atomic.Bool
	var r2Done atomic.Bool
	var w1Done atomic.Bool
	var mu sync.Mutex
	var events []string

	record := func(s string) {
		mu.Lock()
		events = append(events, s)
		mu.Unlock()
	}

	probe := &probeContainer{
		Container: baseReg,
		execFn: func(ctx context.Context, tc *message.ToolCall) (*message.Tool, error) {
			switch tc.ID {
			case "r1":
				close(r1Started)

				select {
				case <-r2Started:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				time.Sleep(25 * time.Millisecond)
				r1Done.Store(true)
				record("r1-done")
			case "r2":
				select {
				case <-r1Started:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				close(r2Started)
				r2Done.Store(true)
				record("r2-done")
			case "w1":
				if !r1Done.Load() || !r2Done.Load() {
					return nil, errors.New("write barrier started before preceding read batch completed")
				}
				w1Done.Store(true)
				record("w1-done")
			case "r3":
				if !w1Done.Load() {
					return nil, errors.New("trailing read started before write barrier completed")
				}
				record("r3-done")
			}

			return &message.Tool{
				ID:         "resp-" + tc.ID,
				ToolCallID: tc.ID,
				Name:       tc.Name,
				Content:    message.Content{&message.TextBlock{Text: "ok:" + tc.ID}},
			}, nil
		},
	}

	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, turn int) ([]message.AssistantChunk, error) {
			if turn == 1 {
				return []message.AssistantChunk{{
					ID: "batch-turn",
					Content: message.Content{
						&message.ToolCall{ID: "r1", Name: "view", Args: map[string]any{"path": "a.txt"}},
						&message.ToolCall{ID: "r2", Name: "view", Args: map[string]any{"path": "b.txt"}},
						&message.ToolCall{
							ID:   "w1",
							Name: "write",
							Args: map[string]any{"path": "c.txt", "content": "hi"},
						},
						&message.ToolCall{ID: "r3", Name: "view", Args: map[string]any{"path": "c.txt"}},
					},
					Done: true,
				}}, nil
			}

			return []message.AssistantChunk{{
				ID:      "final",
				Content: message.Content{&message.TextBlock{Text: "done"}},
				Done:    true,
			}}, nil
		},
	}

	h := newStreamHarness(t, openTestSQLite(t), probe, perms, provider)
	if err := h.Configure(harness.NodeOptions{
		Model:     newTestModel(t, provider),
		ModelInfo: models.Model{ID: "test/model"},
		Limits:    models.Limits{Context: 128000, Output: 2048},
		Tools:     probe,
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var emittedOrder []string

	for ev, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("run batch")}) {
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}

		if tm, ok := ev.(*message.Tool); ok {
			emittedOrder = append(emittedOrder, tm.ToolCallID)
		}
	}

	wantOrder := []string{"r1", "r2", "w1", "r3"}
	if !slices.Equal(emittedOrder, wantOrder) {
		t.Fatalf("emitted tool order = %v, want %v (exec events=%v)", emittedOrder, wantOrder, events)
	}

	// r2 finishes before r1 even though r1 was emitted first.
	r2Idx := slices.Index(events, "r2-done")
	r1Idx := slices.Index(events, "r1-done")

	if r2Idx < 0 || r1Idx < 0 || r2Idx > r1Idx {
		t.Fatalf("expected r2 to complete concurrently before r1, exec events=%v", events)
	}
}

func TestToolsNodeDefersEmitOnMidBatchCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, reg, perm := newTestToolsRegistry(t)
	perm.SetMode(api.ModeAuto)
	autoPerm := &reviewingPermManager{SessionManager: perm}

	provider := &fakeProvider{
		stepHandler: func(_ context.Context, _ *llm.Request, _ int) ([]message.AssistantChunk, error) {
			return []message.AssistantChunk{{
				ID: "asst-mid-cancel",
				Content: message.Content{
					&message.ToolCall{ID: "r1", Name: "view", Args: map[string]any{"path": "a.txt"}},
					&message.ToolCall{ID: "w2", Name: "write", Args: map[string]any{
						"path": "blocked.txt", "content": "nope",
					}},
				},
				Done: true,
			}}, nil
		},
	}

	reviewer := &blockingReviewer{started: make(chan struct{}), release: make(chan struct{})}
	db := openTestSQLite(t)

	h, err := harness.New(harness.Config{
		ID:          "thread-mid-batch-cancel",
		DB:          db,
		Bash:        &fakeBashRunner{},
		Spiller:     newTestSpiller(t),
		Permissions: autoPerm,
		Queue:       &fakeQueue{},
		Logger:      log.Default(),
		Reviewer:    reviewer,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := h.Configure(harness.NodeOptions{Model: newTestModel(t, provider), Tools: reg}); err != nil {
		t.Fatalf("Configure: %v", err)
	}

	go func() {
		<-reviewer.started
		cancel()
	}()

	var toolEmits int

	for ev, err := range h.Stream(ctx, harness.Input{Message: message.NewUserText("run")}) {
		if err != nil {
			break
		}

		if _, ok := ev.(*message.Tool); ok {
			toolEmits++
		}
	}

	if toolEmits != 0 {
		t.Fatalf("expected 0 premature RoleTool emits when canceled mid-batch, got %d", toolEmits)
	}
}
