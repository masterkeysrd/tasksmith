package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func TestTasksComponent(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	// When 0 running tasks, component renders nothing
	got := render(Tasks())
	if got != "" {
		t.Fatalf("expected empty string when no tasks running, got %q", got)
	}

	// When 1 running task
	st.Session.Update(kites.Bind((*state.SessionState).UpsertTask, api.Task{
		ID:      "t-1",
		Command: "sleep 10",
		Status:  api.TaskStatusRunning,
	}))

	got = render(Tasks())
	if !strings.Contains(got, "●") || !strings.Contains(got, "sleep 10") || !strings.Contains(got, "running") {
		t.Fatalf("expected dot, sleep 10, and running status, got %q", got)
	}

	// When 2 running tasks (one with Title and Command)
	st.Session.Update(kites.Bind((*state.SessionState).UpsertTask, api.Task{
		ID:      "t-2",
		Title:   "Run Unit Tests",
		Command: "go test ./...",
		Status:  api.TaskStatusPending,
	}))

	got = render(Tasks())
	if !strings.Contains(got, "sleep 10") || !strings.Contains(got, "Run Unit Tests · go test ./...") ||
		!strings.Contains(got, "pending") {
		t.Fatalf("expected both tasks in list, got %q", got)
	}

	// When a slot is active, Tasks hides to avoid clutter
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{Kind: state.SlotKindPicker}))

	got = render(Tasks())
	if got != "" {
		t.Fatalf("expected empty string when slot is active, got %q", got)
	}
	st.Slot.Reset()

	// When tasks are completed, indicator disappears
	st.Session.Update(kites.Bind((*state.SessionState).UpsertTask, api.Task{
		ID:      "t-1",
		Command: "sleep 10",
		Status:  api.TaskStatusCompleted,
	}))
	st.Session.Update(kites.Bind((*state.SessionState).UpsertTask, api.Task{
		ID:      "t-2",
		Command: "go test ./...",
		Status:  api.TaskStatusFailed,
	}))

	got = render(Tasks())
	if got != "" {
		t.Fatalf("expected empty string when tasks are finished, got %q", got)
	}

	// Subagent row includes spacing after closing parenthesis before activity
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:       "sub-1",
		Title:    "Check in-progress changes",
		Status:   api.StatusExecuting,
		Activity: "Reading files",
		Config:   api.SessionConfig{Agent: "explore"},
	}))

	got = render(Tasks())
	if !strings.Contains(got, "Agent(explore: Check in-progress changes)  Reading files") {
		t.Fatalf("expected spacing between Agent(...) and activity, got %q", got)
	}
}

func TestTaskCompletedTimelineRendering(t *testing.T) {
	st := testStore(t)
	render := renderComponent(t, st, 120)

	t.Run("completed mirrors BashToolWidget with title header and command subline", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-task-ok",
			Kind: api.TimelineKindTaskCompleted,
			TaskCompleted: &api.TaskCompletedRecord{
				TaskID:     "task-1",
				Kind:       "bash",
				Title:      "Run full Go test suite",
				Command:    "go test -count=1 ./...",
				Status:     api.TaskStatusCompleted,
				DurationMs: 12000,
			},
		}))

		if !strings.Contains(got, "● Task Run full Go test suite (completed, 12s)") {
			t.Fatalf("unexpected completed task header:\n%s", got)
		}

		if !strings.Contains(got, "⎿") || !strings.Contains(got, "go test -count=1 ./...") {
			t.Fatalf("expected command subline:\n%s", got)
		}
	})

	t.Run("failed renders exit code, command subline, and error subline", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-task-fail",
			Kind: api.TimelineKindTaskCompleted,
			TaskCompleted: &api.TaskCompletedRecord{
				TaskID:     "task-2",
				Kind:       "bash",
				Title:      "Build release binary",
				Command:    "go build ./cmd/tasksmith",
				Status:     api.TaskStatusFailed,
				ExitCode:   2,
				DurationMs: 4000,
				Error:      "exit status 2",
			},
		}))

		if !strings.Contains(got, "● Task Build release binary (failed, exit 2, 4.0s)") {
			t.Fatalf("unexpected failed task header:\n%s", got)
		}

		if !strings.Contains(got, "├") || !strings.Contains(got, "go build ./cmd/tasksmith") {
			t.Fatalf("expected command mid-subline:\n%s", got)
		}

		if !strings.Contains(got, "⎿  ✗ exit status 2") {
			t.Fatalf("expected error last-subline:\n%s", got)
		}
	})

	t.Run("canceled renders dim circle with command subline and no error subline", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-task-cancel",
			Kind: api.TimelineKindTaskCompleted,
			TaskCompleted: &api.TaskCompletedRecord{
				TaskID:     "task-3",
				Kind:       "bash",
				Title:      "Dev server",
				Command:    "npm run dev",
				Status:     api.TaskStatusCanceled,
				DurationMs: 80000,
				Error:      "context canceled",
			},
		}))

		if !strings.Contains(got, "○ Task Dev server (canceled, 1m 20s)") {
			t.Fatalf("unexpected canceled task header:\n%s", got)
		}

		if !strings.Contains(got, "⎿") || !strings.Contains(got, "npm run dev") {
			t.Fatalf("expected command subline:\n%s", got)
		}

		if strings.Contains(got, "context canceled") {
			t.Fatalf("canceled task must not render error subline:\n%s", got)
		}
	})

	t.Run("untitled shell task promotes command to header without duplicate subline", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-task-untitled",
			Kind: api.TimelineKindTaskCompleted,
			TaskCompleted: &api.TaskCompletedRecord{
				TaskID:     "task-4",
				Kind:       "bash",
				Command:    "sleep 5",
				Status:     api.TaskStatusCompleted,
				DurationMs: 5000,
			},
		}))

		if !strings.Contains(got, "● Task sleep 5 (completed, 5.0s)") {
			t.Fatalf("unexpected untitled task header:\n%s", got)
		}

		if strings.Contains(got, "⎿") {
			t.Fatalf("untitled task should not duplicate command on subline:\n%s", got)
		}
	})

	t.Run("non-shell task omits command subline", func(t *testing.T) {
		got := render(TimelineEvent.Props(api.TimelineEntry{
			ID:   "tl-task-custom",
			Kind: api.TimelineKindTaskCompleted,
			TaskCompleted: &api.TaskCompletedRecord{
				TaskID:     "task-5",
				Kind:       "custom",
				Title:      "Index workspace symbols",
				Status:     api.TaskStatusCompleted,
				DurationMs: 2000,
			},
		}))

		if !strings.Contains(got, "● Task Index workspace symbols (completed, 2.0s)") {
			t.Fatalf("unexpected custom task header:\n%s", got)
		}

		if strings.Contains(got, "⎿") {
			t.Fatalf("non-shell task should not render command subline:\n%s", got)
		}
	})
}

func TestTasksBarClickOpensViews(t *testing.T) {
	st := testStore(t)
	st.Session.Update(kites.Bind((*state.SessionState).UpsertTask, api.Task{
		ID:      "t-1",
		Command: "sleep 10",
		Status:  api.TaskStatusRunning,
	}))
	st.Session.Update(func(s *state.SessionState) {
		s.Subagents = []api.Session{{
			ID:     "sub-1",
			Title:  "Audit code",
			Status: api.StatusGenerating,
			Config: api.SessionConfig{Agent: "explore"},
		}}
	})

	var openedSubs, openedTasks int

	b := headless.New(100, 10)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(controller.Provider(st, TasksActionsCtx.Provider(TasksActions{
		OnOpenSubagents: func() { openedSubs++ },
		OnOpenTasks:     func() { openedTasks++ },
	}, Tasks())))
	env.Flush()

	clickLine := func(needle string) {
		rowY := -1

		for y, line := range strings.Split(env.DumpText(), "\n") {
			if strings.Contains(line, needle) {
				rowY = y
				break
			}
		}

		if rowY < 0 {
			t.Fatalf("missing %q in:\n%s", needle, env.DumpText())
		}

		app.ProcessRawEvent(&backend.RawMouseEvent{
			X:      4,
			Y:      rowY,
			Button: mouse.ButtonLeft,
			Action: mouse.ActionDown,
		})
		app.ProcessRawEvent(&backend.RawMouseEvent{
			X:      4,
			Y:      rowY,
			Button: mouse.ButtonLeft,
			Action: mouse.ActionUp,
		})
		env.Flush()
	}

	clickLine("Audit code")
	clickLine("sleep 10")

	if openedSubs != 1 || openedTasks != 1 {
		t.Fatalf("openedSubs=%d openedTasks=%d, want (1, 1)", openedSubs, openedTasks)
	}
}
