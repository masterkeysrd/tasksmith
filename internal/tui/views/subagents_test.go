package components

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func TestPlanReviewAlert(t *testing.T) {
	st := testStore(t)

	st.Session.Update(
		kites.Bind((*state.SessionState).UpsertSubagent, api.Session{ID: "child", Status: api.StatusWaitingPlanReview}),
	)

	out := testutils.Render(t, controller.Provider(st, SubagentAlert()), 100, 24)
	if !strings.Contains(out, "needs a plan review") || !strings.Contains(out, "ctrl+g") {
		t.Fatal(out)
	}
}

func TestInvokeAgentToolWidget(t *testing.T) {
	call := &api.ToolCall{
		Name: "invoke_agent",
		Args: map[string]any{
			"agent":     "explore",
			"title":     "Find auth middleware",
			"workspace": "inherit",
			"model":     "@fast",
		},
	}
	response := &api.Message{
		Name: "invoke_agent",
		StructuredContent: []byte(
			`{"session_id":"sess-sub-1","agent":"explore","title":"Find auth middleware",` +
				`"status":"running","model":"test/fast-v2","model_label":"Fast v2"}`,
		),
	}
	failure := &api.Message{
		Name:    "invoke_agent",
		IsError: true,
		Content: []api.Block{{Type: api.BlockText, Text: "unknown agent persona\nline 2"}},
	}

	render := renderComponent(t, testStore(t), 100)

	// 1. Spawning
	got := render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: call, Status: state.ToolRunning},
	}))
	if !strings.Contains(got, "Spawning") || !strings.Contains(got, "@explore") ||
		!strings.Contains(got, "Find auth middleware") {
		t.Fatalf("expected spawning @explore, got %q", got)
	}

	// 2. Spawned with SessionID
	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: call, Response: response, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "Spawned") || !strings.Contains(got, "(sess-sub-1)") ||
		!strings.Contains(got, "[Fast v2]") ||
		strings.Contains(got, "@fast") {
		t.Fatalf("expected spawned with sess-sub-1 and resolved model, got %q", got)
	}

	// 3. Worktree suffix
	callWorktree := &api.ToolCall{
		Name: "invoke_agent",
		Args: map[string]any{
			"agent":     "general",
			"title":     "Refactor parser",
			"workspace": "worktree",
		},
	}
	responseWorktree := &api.Message{
		Name: "invoke_agent",
		StructuredContent: []byte(
			`{"session_id":"sess-sub-2","agent":"general","title":"Refactor parser","status":"running"}`,
		),
	}

	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: callWorktree, Response: responseWorktree, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "(sess-sub-2, worktree)") || strings.Contains(got, "[]") {
		t.Fatalf("expected legacy worktree result without a model badge, got %q", got)
	}

	// 4. Failed
	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: call, Response: failure, Status: state.ToolFailed},
	}))
	if !strings.Contains(got, "Spawned") || !strings.Contains(got, "unknown agent persona") {
		t.Fatalf("expected failure message, got %q", got)
	}
}

func TestManageAgentsToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// List
	listCall := &api.ToolCall{
		Name: "manage_agents",
		Args: map[string]any{"action": "list"},
	}
	listResp := &api.Message{
		Name:              "manage_agents",
		StructuredContent: []byte(`{"agents":[{"session_id":"s1"},{"session_id":"s2"}]}`),
	}

	got := render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: listCall, Response: listResp, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "Listed agents") || !strings.Contains(got, "(2 agents)") {
		t.Fatalf("expected listed 2 agents, got %q", got)
	}

	// Status
	statusCall := &api.ToolCall{
		Name: "manage_agents",
		Args: map[string]any{"action": "status", "session_id": "sub-123"},
	}
	statusResp := &api.Message{
		Name:              "manage_agents",
		StructuredContent: []byte(`{"status":"executing"}`),
	}

	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: statusCall, Response: statusResp, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "Checked agent") || !strings.Contains(got, "sub-123") ||
		!strings.Contains(got, "(executing)") {
		t.Fatalf("expected checked agent sub-123 (executing), got %q", got)
	}

	// Send
	sendCall := &api.ToolCall{
		Name: "manage_agents",
		Args: map[string]any{"action": "send", "session_id": "sub-123", "message": "hello"},
	}
	sendResp := &api.Message{
		Name:              "manage_agents",
		StructuredContent: []byte(`{"status":"thinking"}`),
	}

	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: sendCall, Response: sendResp, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "Messaged agent") || !strings.Contains(got, "sub-123") ||
		!strings.Contains(got, "(thinking)") {
		t.Fatalf("expected messaged agent sub-123 (thinking), got %q", got)
	}

	// Kill
	killCall := &api.ToolCall{
		Name: "manage_agents",
		Args: map[string]any{"action": "kill", "session_id": "sub-123"},
	}
	killResp := &api.Message{
		Name:              "manage_agents",
		StructuredContent: []byte(`{"status":"idle"}`),
	}

	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: killCall, Response: killResp, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "Killed agent") || !strings.Contains(got, "sub-123") || !strings.Contains(got, "(idle)") {
		t.Fatalf("expected killed agent sub-123 (idle), got %q", got)
	}

	// Models listing
	modelsCall := &api.ToolCall{
		Name: "manage_agents",
		Args: map[string]any{"action": "models"},
	}
	modelsResp := &api.Message{
		Name: "manage_agents",
		StructuredContent: []byte(
			`{"models":[{"id":"alpha/alpha-fast","provider":"alpha"},{"id":"beta/beta-fast","provider":"beta"}]}`,
		),
	}

	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: modelsCall, Response: modelsResp, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, "Listed models") || !strings.Contains(got, "(2 models)") {
		t.Fatalf("expected listed 2 models, got %q", got)
	}

	// Models search with query
	searchCall := &api.ToolCall{
		Name: "manage_agents",
		Args: map[string]any{"action": "models", "query": "qwen"},
	}
	searchResp := &api.Message{
		Name:              "manage_agents",
		StructuredContent: []byte(`{"models":[{"id":"ollama/qwen3","provider":"ollama"}]}`),
	}

	got = render(MessageTool(MessageToolProps{
		Tool: state.ToolPart{Call: searchCall, Response: searchResp, Status: state.ToolSucceeded},
	}))
	if !strings.Contains(got, `Searched models "qwen"`) || !strings.Contains(got, "(1 model)") {
		t.Fatalf("expected searched models qwen (1 model), got %q", got)
	}
}

func TestTasksComponentUnifiedSubagentsAndTasks(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	// Subagent running with activity
	sub := api.Session{
		ID:        "sub-1",
		Title:     "Audit auth middleware",
		Status:    api.StatusExecuting,
		Activity:  "Searching codebase",
		CreatedAt: time.Now().Add(-10 * time.Second),
		Config:    api.SessionConfig{Agent: "explore", Model: "test/fast-v2"},
		Model:     &api.Model{ID: "test/fast-v2", Label: "Fast v2"},
	}
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, sub))

	// Task running
	task := api.Task{
		ID:        "t-1",
		Command:   "npm test",
		Status:    api.TaskStatusRunning,
		StartedAt: time.Now().Add(-5 * time.Second),
	}
	st.Session.Update(kites.Bind((*state.SessionState).UpsertTask, task))

	got := render(Tasks())
	if !strings.Contains(got, "Agent(explore: Audit auth middleware) [Fast v2]") {
		t.Fatalf("expected running subagent with resolved model, got %q", got)
	}

	if !strings.Contains(got, "Searching codebase") {
		t.Fatalf("expected activity Searching codebase, got %q", got)
	}

	if !strings.Contains(got, "npm test") {
		t.Fatalf("expected task npm test, got %q", got)
	}

	sub.Title = strings.Repeat("Long title ", 12)
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, sub))

	if got := renderComponent(t, st, 48)(Tasks()); !strings.Contains(got, "[Fast v2]") {
		t.Fatalf("expected resolved model on a narrow activity row, got %q", got)
	}
}

func TestSubagentAlertCompactsLongCommand(t *testing.T) {
	st := testStore(t)

	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:        "sub-long",
		Title:     "Write script",
		Status:    api.StatusWaitingPermission,
		CreatedAt: time.Now(),
		Config:    api.SessionConfig{Agent: "general"},
		PendingPermissions: []api.PermissionRequest{
			{
				ID:       "req-long",
				ToolName: "bash",
				Target:   "cat <<'EOF'\nfirst line\n" + strings.Repeat("payload ", 40) + "\nTAILMARKER\nEOF",
			},
		},
	}))

	got := renderComponent(t, st, 100)(SubagentAlert())
	if !strings.Contains(got, "bash · cat <<'EOF' first line") || !strings.Contains(got, "…") {
		t.Fatalf("expected a compact single-line command, got %q", got)
	}

	if strings.Contains(got, "TAILMARKER") {
		t.Fatalf("expected the command tail to be hidden, got %q", got)
	}
}

func TestSubagentAlert(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	// No waiting subagents -> returns empty
	if got := render(SubagentAlert()); got != "" {
		t.Fatalf("expected empty alert when no waiting subagents, got %q", got)
	}

	// Subagent waiting for permission
	subPerm := api.Session{
		ID:        "sub-perm",
		Title:     "Install dependencies",
		Status:    api.StatusWaitingPermission,
		CreatedAt: time.Now(),
		Config:    api.SessionConfig{Agent: "explore"},
		PendingPermissions: []api.PermissionRequest{
			{
				ID:       "req-1",
				ToolName: "bash",
				Target:   "npm install express",
			},
		},
	}
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, subPerm))

	got := render(SubagentAlert())
	if !strings.Contains(got, "┃ 󰀦 Subagent @explore (Install dependencies) requires permission") {
		t.Fatalf("expected permission warning line with thick left border, got %q", got)
	}

	if !strings.Contains(got, "┃ bash · npm install express") {
		t.Fatalf("expected tool and target line with thick left border, got %q", got)
	}

	if !strings.Contains(got, "┃ ctrl+y allow once • ctrl+g manage subagent") {
		t.Fatalf("expected action hints with thick left border, got %q", got)
	}

	// Active slot hides the alert
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{Kind: state.SlotKindPicker}))

	if got := render(SubagentAlert()); got != "" {
		t.Fatalf("expected alert hidden when slot active, got %q", got)
	}
	st.Slot.Reset()

	// Subagent waiting for question
	st.ResetSession()
	subQuestion := api.Session{
		ID:        "sub-quest",
		Title:     "Configure database",
		Status:    api.StatusWaitingQuestion,
		CreatedAt: time.Now(),
		Config:    api.SessionConfig{Agent: "general"},
		PendingQuestions: []api.QuestionRequest{
			{
				ID: "q-1",
				Questions: []api.Question{
					{Question: "Use postgres or sqlite?"},
				},
			},
		},
	}
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, subQuestion))

	got = render(SubagentAlert())
	if !strings.Contains(got, "󰀦 Subagent @general (Configure database) is waiting for an answer") {
		t.Fatalf("expected question warning line, got %q", got)
	}

	if !strings.Contains(got, "ctrl+g manage subagent") {
		t.Fatalf("expected manage hint, got %q", got)
	}
}

func TestSubagentCompletedTimelineRendering(t *testing.T) {
	st := testStore(t)
	render := renderComponent(t, st, 120)

	t.Run("completed with model and duration", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-sub-ok",
			Kind: api.TimelineKindSubagentCompleted,
			SubagentCompleted: &api.SubagentCompletedRecord{
				SessionID:  "sub-1",
				Agent:      "explore",
				Title:      "Inspect auth flow",
				Model:      "anthropic/claude-sonnet-4",
				ModelLabel: "Sonnet 4",
				Status:     api.SubagentStatusCompleted,
				DurationMs: 14000,
			},
		}))

		if !strings.Contains(got, "● @explore [Sonnet 4] Inspect auth flow (completed, 14s)") {
			t.Fatalf("unexpected completed subagent output:\n%s", got)
		}

		if strings.Contains(got, "⎿") {
			t.Fatalf("completed subagent should not render a preview subline:\n%s", got)
		}
	})

	t.Run("failed renders error subline", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-sub-fail",
			Kind: api.TimelineKindSubagentCompleted,
			SubagentCompleted: &api.SubagentCompletedRecord{
				SessionID:  "sub-2",
				Agent:      "code-reviewer",
				Title:      "Review provider changes",
				Status:     api.SubagentStatusFailed,
				DurationMs: 8000,
				Error:      "provider returned 429 rate limit exceeded",
			},
		}))

		if !strings.Contains(got, "● @code-reviewer Review provider changes (failed, 8.0s)") {
			t.Fatalf("unexpected failed subagent header:\n%s", got)
		}

		if !strings.Contains(got, "⎿  ✗ provider returned 429 rate limit exceeded") {
			t.Fatalf("expected failed subagent error subline:\n%s", got)
		}
	})

	t.Run("canceled renders dim circle and falls back to session id when untitled", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-sub-cancel",
			Kind: api.TimelineKindSubagentCompleted,
			SubagentCompleted: &api.SubagentCompletedRecord{
				SessionID:  "sub-3",
				Agent:      "general",
				Status:     api.SubagentStatusCanceled,
				DurationMs: 3000,
			},
		}))

		if !strings.Contains(got, "○ @general sub-3 (canceled, 3.0s)") {
			t.Fatalf("unexpected canceled subagent output:\n%s", got)
		}

		if strings.Contains(got, "⎿") {
			t.Fatalf("canceled subagent should not render sublines:\n%s", got)
		}
	})

	t.Run("completed with output shows preview and expands on click", func(t *testing.T) {
		entry := api.TimelineEntry{
			ID:   "tl-sub-out",
			Kind: api.TimelineKindSubagentCompleted,
			SubagentCompleted: &api.SubagentCompletedRecord{
				SessionID:  "sub-4",
				Agent:      "explore",
				Title:      "Map routes",
				Status:     api.SubagentStatusCompleted,
				DurationMs: 5000,
				Output:     "Summary line one\nDetailed finding two",
			},
		}

		b := headless.New(100, 16)
		app := term.New(b, term.WithMouseMode(term.MouseModeTrack))
		env := termtest.Bind(t, app, b)
		root := ui.CreateRoot(app.Document().Body())
		t.Cleanup(root.Unmount)

		root.Render(TranscriptInteractiveCtx.Provider(true, TimelineEvent.Props(entry)))
		env.Flush()

		out := env.DumpText()
		if !strings.Contains(out, "⎿  Summary line one") {
			t.Fatalf("expected preview subline when collapsed, got:\n%s", out)
		}

		if strings.Contains(out, "Detailed finding two") {
			t.Fatalf("expected second line hidden when collapsed, got:\n%s", out)
		}

		click := func() {
			app.ProcessRawEvent(&backend.RawMouseEvent{
				X:      4,
				Y:      0,
				Button: mouse.ButtonLeft,
				Action: mouse.ActionDown,
			})
			app.ProcessRawEvent(&backend.RawMouseEvent{
				X:      4,
				Y:      0,
				Button: mouse.ButtonLeft,
				Action: mouse.ActionUp,
			})
			env.Flush()
		}

		click()

		out = env.DumpText()
		if !strings.Contains(out, "Summary line one") || !strings.Contains(out, "Detailed finding two") {
			t.Fatalf("expected full subagent output when expanded, got:\n%s", out)
		}

		click()

		out = env.DumpText()
		if strings.Contains(out, "Detailed finding two") {
			t.Fatalf("expected subagent output collapsed on second click, got:\n%s", out)
		}
	})
}
