package command_test

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/command"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestChildPlanReviewPrompt(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent,
		api.Session{
			ID:                 "child",
			Status:             api.StatusWaitingPlanReview,
			PendingPlanReviews: []api.PlanReviewRequest{{ID: "review", Path: "plans/update.md"}},
		},
	))

	out := testutils.Render(
		t,
		controller.Provider(st, command.SubagentViewer.Props(command.SubagentViewerProps{SubagentID: "child"})),
		100,
		30,
	)
	if !strings.Contains(out, "plans/update.md") || !strings.Contains(out, "Keep planning") {
		t.Fatal(out)
	}

	if strings.Contains(out, "Kill subagent") || strings.Contains(out, "Return") {
		t.Fatalf("expected SubagentViewer hint bar hidden while PlanReviewPrompt owns keys:\n%s", out)
	}
}

func TestSubagentCommandRegistration(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	reg := command.NewRegistry(st)

	cmd, ok := reg.Lookup("/subagents")
	if !ok {
		t.Fatal("expected /subagents command to be registered")
	}

	if cmd.Name != "subagents" {
		t.Fatalf("expected name subagents, got %s", cmd.Name)
	}

	aliasCmd, ok := reg.Lookup("/subagent")
	if !ok {
		t.Fatal("expected /subagent alias to be registered")
	}

	if aliasCmd.Name != "subagents" {
		t.Fatalf("expected alias to resolve to subagents, got %s", aliasCmd.Name)
	}
}

func TestHandleSubagentsEnqueuesSlot(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	err := command.NewRegistry(st).Execute("/subagents")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	active := st.Slot.Get().Active
	if active == nil {
		t.Fatal("expected active slot item after handleSubagents")
	}

	if active.Kind != state.SlotKindPicker {
		t.Fatalf("expected SlotKindPicker, got %s", active.Kind)
	}

	env := testutils.NewEnv(t, 100, 30)

	out := env.Render(controller.Provider(st, components.Slot()))
	if !strings.Contains(out, "Subagents") || !strings.Contains(out, "No subagents.") {
		t.Fatalf("expected the empty subagents browser:\n%s", out)
	}

	env.Press(key.Key{Code: key.KeyEscape})

	if st.Slot.Get().Active != nil {
		t.Fatal("Escape did not close the browser")
	}
}

func TestOpenSubagentEnqueuesViewerSlot(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)
	command.NewRegistry(st)

	child := api.Session{
		ID:     "test-sub-1",
		Title:  "Review changes",
		Status: api.StatusExecuting,
	}
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, child))
	st.OpenSubagent(child.ID)

	active := st.Slot.Get().Active
	if active == nil {
		t.Fatal("expected active slot item after OpenSubagent")
	}

	if active.Kind != state.SlotKindPicker {
		t.Fatalf("expected SlotKindPicker, got %s", active.Kind)
	}

	if !strings.Contains(active.ID, "subagent-viewer-test-sub-1") {
		t.Fatalf("expected active.ID to contain subagent-viewer-test-sub-1, got %s", active.ID)
	}

	env := testutils.NewEnv(t, 100, 30)

	out := env.Render(controller.Provider(st, components.Slot()))
	if !strings.Contains(out, child.Title) || !strings.Contains(out, "esc Return") {
		t.Fatalf("expected the viewer for %s:\n%s", child.ID, out)
	}

	env.Press(key.Key{Code: key.KeyEscape})

	if st.Slot.Get().Active != nil {
		t.Fatal("Escape did not close the viewer")
	}
}

func TestSubagentsBrowserRendering(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	// 1. When no subagents at all
	env := testutils.NewEnv(t, 100, 24)
	browser := controller.Provider(st, command.SubagentsBrowser.Props(command.SlotProps{SlotID: "slot-1"}))

	got := env.Render(browser)
	if !strings.Contains(got, "Subagents") || !strings.Contains(got, "No subagents.") {
		t.Fatalf("expected empty subagents message, got %q", got)
	}

	// 2. When only idle subagents exist
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:        "sub-idle",
		Title:     "Old completed task",
		Status:    api.StatusIdle,
		CreatedAt: time.Now().Add(-1 * time.Hour),
		UpdatedAt: time.Now().Add(-50 * time.Minute),
		Config:    api.SessionConfig{Agent: "explore"},
	}))

	got = env.Render(browser)
	if !strings.Contains(got, "No running subagents.") {
		t.Fatalf("expected 'No running subagents.' message, got %q", got)
	}

	// 3. When active subagent exists
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:        "sub-active",
		Title:     "Audit auth middleware",
		Status:    api.StatusExecuting,
		CreatedAt: time.Now().Add(-2 * time.Minute),
		Config:    api.SessionConfig{Agent: "explore", Model: "test/fast-v2"},
		Model:     &api.Model{ID: "test/fast-v2", Label: "Fast v2"},
	}))

	got = env.Render(browser)
	if !strings.Contains(got, "@explore") || !strings.Contains(got, "Audit auth middleware") ||
		!strings.Contains(got, "executing") ||
		!strings.Contains(got, "[Fast v2]") {
		t.Fatalf("expected active subagent in browser, got %q", got)
	}

	// 4. Waiting permission status formats without raw underscore
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, api.Session{
		ID:        "sub-perm",
		Title:     "Run ollama ls",
		Status:    api.StatusWaitingPermission,
		CreatedAt: time.Now().Add(-20 * time.Second),
		Config:    api.SessionConfig{Agent: "general"},
	}))

	got = env.Render(browser)
	if !strings.Contains(got, "Waiting Permission") || strings.Contains(got, "waiting_permission") {
		t.Fatalf("expected 'waiting permission' without raw underscore, got %q", got)
	}
}

func TestSubagentsBrowserNavigation(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	st.Session.Update(
		kites.Bind((*state.SessionState).UpsertSubagent, api.Session{ID: "idle", Status: api.StatusIdle}),
	)

	app := testutils.NewEnv(t, 100, 30)
	app.Render(controller.Provider(st, command.SubagentsBrowser.Props(command.SlotProps{SlotID: "subagents"})))

	if out := app.Type("a"); !strings.Contains(out, "Subagents (all)") {
		t.Fatal(out)
	}

	if out := app.Press(key.Key{Code: key.KeyEnter}); !strings.Contains(out, "esc Return") {
		t.Fatal(out)
	}

	if out := app.Press(key.Key{Code: key.KeyEscape}); !strings.Contains(out, "Subagents (all)") {
		t.Fatal(out)
	}
}

func TestSubagentViewerRendering(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	sub := api.Session{
		ID:        "sub-view-1",
		Title:     "Audit auth middleware",
		Status:    api.StatusExecuting,
		CreatedAt: time.Now().Add(-5 * time.Minute),
		Config:    api.SessionConfig{Agent: "explore", Model: "test/fast-v2"},
		PendingPermissions: []api.PermissionRequest{
			{
				ID:       "req-1",
				ToolName: "bash",
				Target:   "git diff",
			},
		},
	}
	st.Session.Update(kites.Bind((*state.SessionState).UpsertSubagent, sub))

	viewer := command.SubagentViewer.Props(command.SubagentViewerProps{SubagentID: sub.ID})
	got := testutils.Render(t, controller.Provider(st, viewer), 100, 24)

	// Header
	if !strings.Contains(got, "@explore [fast-v2]") || !strings.Contains(got, "Audit auth middleware") ||
		!strings.Contains(got, "executing") {
		t.Fatalf("expected subagent header with short model ID, got %q", got)
	}

	// Permission prompt rendered inline
	if !strings.Contains(got, "bash") || !strings.Contains(got, "git diff") {
		t.Fatalf("expected inline permission prompt for bash, got %q", got)
	}

	// Keyboard hint
	if !strings.Contains(got, "Return") {
		t.Fatalf("expected Return keyboard hint, got %q", got)
	}
}
