package components

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
)

func TestActiveStreamNilWhenIdle(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	got := render(ActiveStream())
	if got != "" {
		t.Fatalf("expected empty string when stream is idle, got %q", got)
	}
}

func TestActiveStreamStreamingAndHint(t *testing.T) {
	st := testStore(t)

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected DefaultHint initially, got %q", st.App.Get().Hint)
	}

	render := renderComponent(t, st, 80)

	// Rendering with nothing in flight leaves the default hint alone.
	render(ActiveStream())

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected DefaultHint while stream idle, got %q", st.App.Get().Hint)
	}

	// Trigger streaming prompt via chunk event
	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{
				ID: "asst-1",
				Content: []api.Block{
					{Type: api.BlockText, Text: "Explain goroutines"},
				},
			},
		},
	})

	// Re-rendering reconciles the tree, which mounts StreamingHint and updates
	// the store hint.
	txt := render(ActiveStream())

	if st.App.Get().Hint != "streaming • esc to cancel" {
		t.Fatalf("expected streaming hint, got %q", st.App.Get().Hint)
	}

	if !strings.Contains(txt, "Explain goroutines") {
		t.Fatalf("expected message in frame, got: %q", txt)
	}

	if !strings.Contains(txt, "Generating...") {
		t.Fatalf("expected spinner text in frame, got: %q", txt)
	}

	// Complete turn
	st.ApplyEvent(api.Event{
		Type:    api.EventCompleted,
		Payload: api.CompletedEvent{},
	})
	render(ActiveStream())

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected DefaultHint restored after streaming reset, got %q", st.App.Get().Hint)
	}
}

func TestActiveStreamWaitingPermissionHidesSpinner(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 80)

	// Trigger streaming prompt via chunk event
	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{
				ID: "asst-1",
				Content: []api.Block{
					{Type: api.BlockText, Text: "Checking permissions..."},
				},
			},
		},
	})

	txt := render(ActiveStream())
	if !strings.Contains(txt, "Generating...") {
		t.Fatalf("expected Generating... while streaming, got %q", txt)
	}

	// Trigger EventPermissionRequested -> WaitingPermission becomes true
	st.ApplyEvent(api.Event{
		Type: api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{
			Permissions: []api.PermissionRequest{
				{
					ID:         "req-1",
					ToolCallID: "tc-1",
					ToolName:   "bash",
					Action:     api.ActionExec,
				},
			},
		},
	})

	txt = render(ActiveStream())
	if strings.Contains(txt, "Generating...") {
		t.Fatalf("expected Generating... spinner to be hidden when WaitingPermission is true, got %q", txt)
	}

	if !strings.Contains(txt, "Checking permissions...") {
		t.Fatalf("expected message to remain rendered, got %q", txt)
	}
}

func TestActiveStreamSpinnerStates(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 80)

	// 1. Initial chunk with reasoning block -> StatusThinking -> "Thinking..."
	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{
				ID: "asst-1",
				Content: []api.Block{
					{Type: api.BlockReasoning, Text: "Analyzing problem..."},
				},
			},
		},
	})

	txt := render(ActiveStream())
	if !strings.Contains(txt, "Thinking...") {
		t.Fatalf("expected Thinking... spinner, got %q", txt)
	}

	// 2. Chunk with text -> StatusGenerating -> "Generating..."
	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{
				ID: "asst-1",
				Content: []api.Block{
					{Type: api.BlockText, Text: "Here is the plan."},
				},
			},
		},
	})

	txt = render(ActiveStream())
	if !strings.Contains(txt, "Generating...") {
		t.Fatalf("expected Generating... spinner, got %q", txt)
	}

	// 3. StatusChangedEvent -> StatusExecuting -> "Executing..."
	st.ApplyEvent(api.Event{
		Type: api.EventStatusChanged,
		Payload: api.StatusChangedEvent{
			Status: api.StatusExecuting,
		},
	})

	txt = render(ActiveStream())
	if !strings.Contains(txt, "Executing...") {
		t.Fatalf("expected Executing... spinner, got %q", txt)
	}

	// 4. StatusChangedEvent -> StatusThinking -> "Thinking..."
	st.ApplyEvent(api.Event{
		Type: api.EventStatusChanged,
		Payload: api.StatusChangedEvent{
			Status: api.StatusThinking,
		},
	})

	txt = render(ActiveStream())
	if !strings.Contains(txt, "Thinking...") {
		t.Fatalf("expected Thinking... spinner after tool completion, got %q", txt)
	}
}

func TestActiveStreamPinnedChecklistWhileIdle(t *testing.T) {
	st := testStore(t)

	// 1. Seed todos with incomplete items
	st.SeedTodos([]api.TodoItem{
		{
			Content:    "Implement todos tool",
			ActiveText: "Implementing todos tool",
			Status:     "in_progress",
		},
		{
			Content:    "Run unit tests",
			ActiveText: "Running unit tests",
			Status:     "pending",
		},
	})

	render := renderComponent(t, st, 100)

	got := render(ActiveStream())
	if got == "" {
		t.Fatal("expected ActiveStream to render pinned checklist when incomplete todos exist")
	}

	if !strings.Contains(got, "2 todos (0 done, 1 in progress, 1 pending)") {
		t.Fatalf("expected header with count, got %q", got)
	}

	if !strings.Contains(got, "  ⎿ 󰄮 Implement todos tool") {
		t.Fatalf("expected row 1 with single-space ⎿ prefix and in_progress marker, got %q", got)
	}

	if !strings.Contains(got, "\n    󰄱 Run unit tests") {
		t.Fatalf("expected row 2 aligned with 4-space indent and pending marker, got %q", got)
	}

	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	// Completed + in_progress + pending icons adapt across icon modes
	st.SeedTodos([]api.TodoItem{
		{Content: "Done task", Status: "completed"},
		{Content: "Active task", Status: "in_progress"},
		{Content: "Pending task", Status: "pending"},
	})

	icon.SetMode(icon.ModeUnicode)

	got = render(ActiveStream())
	if !strings.Contains(got, "✓ Done task") ||
		!strings.Contains(got, "■ Active task") ||
		!strings.Contains(got, "□ Pending task") {
		t.Fatalf("expected unicode checklist icons, got %q", got)
	}

	icon.SetMode(icon.ModeASCII)

	got = render(ActiveStream())
	if !strings.Contains(got, "+ Done task") ||
		!strings.Contains(got, "* Active task") ||
		!strings.Contains(got, "- Pending task") {
		t.Fatalf("expected ascii checklist icons, got %q", got)
	}

	icon.SetMode(icon.ModeNerd)

	// 2. Mark all as completed -> pinned checklist hides automatically
	st.SeedTodos([]api.TodoItem{
		{
			Content:    "Implement todos tool",
			ActiveText: "Implementing todos tool",
			Status:     "completed",
		},
		{
			Content:    "Run unit tests",
			ActiveText: "Running unit tests",
			Status:     "completed",
		},
	})

	got = render(ActiveStream())
	if got != "" {
		t.Fatalf("expected ActiveStream to be empty when all todos completed, got %q", got)
	}
}

func TestActiveStreamClearsChecklistOnNewDraft(t *testing.T) {
	st := testStore(t)

	st.SeedTodos([]api.TodoItem{{Content: "Previous task", Status: "pending"}})

	render := renderComponent(t, st, 100)
	if got := render(ActiveStream()); !strings.Contains(got, "Previous task") {
		t.Fatalf("expected previous checklist, got %q", got)
	}
	st.NewDraftSession("")

	if got := render(ActiveStream()); strings.Contains(got, "Previous task") || strings.Contains(got, "todos") {
		t.Fatalf("checklist remained after new draft: %q", got)
	}
}

func TestActiveStreamStreamingSpinnerWithActiveTextAndChecklist(t *testing.T) {
	st := testStore(t)

	// Seed todos
	st.SeedTodos([]api.TodoItem{
		{
			Content:    "Implement todos tool",
			ActiveText: "Implementing todos tool",
			Status:     "in_progress",
		},
		{
			Content:    "Run unit tests",
			ActiveText: "Running unit tests",
			Status:     "pending",
		},
	})

	// Trigger streaming status
	st.ApplyEvent(api.Event{
		Type: api.EventStatusChanged,
		Payload: api.StatusChangedEvent{
			Status: api.StatusThinking,
		},
	})

	render := renderComponent(t, st, 100)

	got := render(ActiveStream())
	if !strings.Contains(got, "Thinking (Implementing todos tool)...") {
		t.Fatalf("expected spinner with active text 'Thinking (Implementing todos tool)...', got %q", got)
	}

	if !strings.Contains(got, "  ⎿ 󰄮 Implement todos tool") {
		t.Fatalf("expected checklist row 1 underneath spinner with single-space ⎿ prefix, got %q", got)
	}

	if !strings.Contains(got, "\n    󰄱 Run unit tests") {
		t.Fatalf("expected checklist row 2 aligned underneath spinner, got %q", got)
	}
}

func TestDelegatedSpinnerText(t *testing.T) {
	running := api.Session{
		ID:       "sub-1",
		Status:   api.StatusThinking,
		Activity: "Staging changes",
		Config:   api.SessionConfig{Agent: "main"},
	}
	noActivity := api.Session{ID: "sub-2", Status: api.StatusThinking, Config: api.SessionConfig{Agent: "explore"}}
	awaiting := api.Session{
		ID:     "sub-3",
		Status: api.StatusWaitingPermission,
		Config: api.SessionConfig{Agent: "general"},
	}

	tests := []struct {
		name       string
		subagents  []api.Session
		activeText string
		want       string
	}{
		{
			name:      "activity wins",
			subagents: []api.Session{running},
			want:      "Waiting on subagent (main: Staging changes)",
		},
		{
			name:       "active todo fills a quiet child",
			subagents:  []api.Session{noActivity},
			activeText: "Running unit tests",
			want:       "Waiting on subagent (explore: Running unit tests)",
		},
		{
			name:      "status is the last resort",
			subagents: []api.Session{awaiting},
			want:      "Waiting on subagent (general: Waiting for permission)",
		},
		{
			name:      "multiple children count",
			subagents: []api.Session{running, noActivity},
			want:      "Waiting on 2 subagents (main: Staging changes)",
		},
		{
			name: "bare status is the fallback",
			subagents: []api.Session{
				{ID: "sub-4", Status: api.StatusExecuting, Config: api.SessionConfig{Agent: "worker"}},
			},
			want: "Waiting on subagent (worker: Executing)",
		},
		{
			name:      "unknown persona still reads naturally",
			subagents: []api.Session{{ID: "sub-5", Status: api.StatusExecuting}},
			want:      "Waiting on subagent (subagent: Executing)",
		},
		{
			name:      "no children",
			subagents: nil,
			want:      "Waiting on subagent...",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := delegatedSpinnerText(tc.subagents, tc.activeText); got != tc.want {
				t.Fatalf("delegatedSpinnerText() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestActiveStreamHintWording(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 80)

	st.ApplyEvent(api.Event{
		Type:    api.EventStatusChanged,
		Payload: api.StatusChangedEvent{Status: api.StatusThinking},
	})
	render(ActiveStream())

	if got := st.App.Get().Hint; got != "streaming • esc to cancel" {
		t.Fatalf("expected streaming hint, got %q", got)
	}

	st.ResetStream()
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:       "sub-1",
		ParentID: "sess-1",
		Title:    "/commit",
		Status:   api.StatusThinking,
		Config:   api.SessionConfig{Agent: "main"},
	}))
	st.ApplyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "cmd-msg-1",
					Role:      api.RoleUser,
					CreatedAt: time.Now().UTC(),
					Content:   []api.Block{{Type: api.BlockText, Text: "/commit"}},
				},
			},
		},
	})
	render(ActiveStream())

	if got := st.App.Get().Hint; got != "subagent running • esc to cancel" {
		t.Fatalf("expected delegated hint, got %q", got)
	}
}

// A delegated command must not render as the main agent thinking. In production
// the daemon records the invocation on the parent timeline and starts no parent
// turn, so a user timeline entry plus a running child is the real state.
func TestActiveStreamDelegatedSpinnerLabel(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:       "sub-1",
		ParentID: "sess-1",
		Title:    "/commit",
		Status:   api.StatusThinking,
		Activity: "Staging changes",
		Config:   api.SessionConfig{Agent: "main"},
	}))

	st.ApplyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "cmd-msg-1",
					Role:      api.RoleUser,
					CreatedAt: time.Now().UTC(),
					Content:   []api.Block{{Type: api.BlockText, Text: "/commit"}},
				},
			},
		},
	})

	txt := render(ActiveStream())
	if !strings.Contains(txt, "Waiting on subagent (main: Staging changes)") {
		t.Fatalf("expected delegated spinner label in frame, got: %q", txt)
	}

	if strings.Contains(txt, "Thinking...") {
		t.Fatalf("delegated turn must not render as local thinking, got: %q", txt)
	}
}

func TestActiveStreamDirectCommandHidesUnrelatedTodoActiveText(t *testing.T) {
	st := testStore(t)
	render := renderComponent(t, st, 100)

	st.SeedTodos([]api.TodoItem{
		{Content: "Task 43A", ActiveText: "Waiting for task 43A agent", Status: "in_progress"},
	})
	st.ApplyEvent(api.Event{
		Type: api.EventCommandStarted,
		Payload: api.CommandStartedEvent{
			ID:      "cmd-1",
			Command: "go test ./...",
		},
	})

	txt := render(ActiveStream())
	if !strings.Contains(txt, "! go test ./...") || !strings.Contains(txt, "Executing...") {
		t.Fatalf("expected direct command and Executing... spinner, got:\n%s", txt)
	}

	if strings.Contains(txt, "Waiting for task 43A agent") {
		t.Fatalf("direct command spinner must not show unrelated agent todo active_text, got:\n%s", txt)
	}
}
