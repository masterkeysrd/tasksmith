package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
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
