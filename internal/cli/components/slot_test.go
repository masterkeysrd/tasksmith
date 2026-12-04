package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestSlotRender(t *testing.T) {
	// When no active slot item, Slot node is instantiated
	node := Slot()
	if node == nil {
		t.Fatal("expected Slot() component node to not be nil")
	}

	kinds := []state.SlotKind{
		state.SlotKindPermission,
		state.SlotKindQuestion,
		state.SlotKindPlanReview,
		state.SlotKindPicker,
		state.SlotKindAutocomplete,
		state.SlotKind("unknown"),
	}

	for _, kind := range kinds {
		t.Run(string(kind), func(t *testing.T) {
			st := testStore(t)
			st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
				ID:   "test-item",
				Kind: kind,
				Data: "data",
			}))

			n := Slot()
			if n == nil {
				t.Fatalf("expected Slot() component node to not be nil for kind %s", kind)
			}
		})
	}
}

func TestSlotCrashRecovery(t *testing.T) {
	for _, action := range []string{"retry", "close"} {
		t.Run(action, func(t *testing.T) {
			recovered := false
			view := kitex.FC("UnstableView", func(_ string) kitex.Node {
				if !recovered {
					panic("view unavailable")
				}

				return kitex.Text("Recovered view")
			})

			st := testStore(t)
			st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
				ID:   "unstable",
				Kind: state.SlotKindPicker,
				Data: SlotComponent(func(id string) kitex.Node { return view.Props(id) }),
			}))

			env := testutils.NewEnv(t, 80, 24)

			out := env.Render(controller.Provider(st, Slot()))
			for _, want := range []string{"View crashed", "view unavailable", "Retry", "Close"} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in fallback:\n%s", want, out)
				}
			}

			if action == "retry" {
				recovered = true

				out := env.KeyPress("r")
				if !strings.Contains(out, "Recovered view") || strings.Contains(out, "View crashed") {
					t.Fatalf("retry did not replace fallback:\n%s", out)
				}
			} else {
				out := env.KeyPress("esc")
				if st.Slot.Get().Active != nil || strings.Contains(out, "View crashed") {
					t.Fatalf("escape did not dismiss slot:\n%s", out)
				}
			}
		})
	}
}

func TestSlotRendersPermissionPrompt(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "p1",
		ToolName:      "bash",
		Target:        "ls -la",
		Summary:       "List directory",
		Action:        api.ActionExec,
		Safety:        api.SafetyOutside,
		GrantPatterns: []string{"bash(ls *)"},
	}

	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "perm-p1",
		Kind: state.SlotKindPermission,
		Data: req,
	}))

	out := testutils.Render(t, controller.Provider(st, Slot()), 80, 24)
	if !strings.Contains(out, "Permission required") {
		t.Errorf("expected 'Permission required' in rendered Slot output, got:\n%s", out)
	}

	if !strings.Contains(out, "bash · ls -la") {
		t.Errorf("expected 'bash · ls -la' in rendered Slot output, got:\n%s", out)
	}

	if !strings.Contains(out, "Yes, allow once") {
		t.Errorf("expected 'Yes, allow once' in rendered Slot output, got:\n%s", out)
	}

	if !strings.Contains(out, "Keyboard:") {
		t.Errorf("expected KeyboardHint in rendered Slot output, got:\n%s", out)
	}
}

func TestSlotAcceptEditsOption(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mode   api.PermissionMode
		action api.ActionType
		safety api.SafetyLevel
		bypass bool
		want   bool
	}{
		{"default", api.ModeDefault, api.ActionWrite, api.SafetySafe, false, true},
		{"plan", api.ModePlan, api.ActionWrite, api.SafetySafe, false, true},
		{"ask outside write", api.ModeAsk, api.ActionWrite, api.SafetyOutside, false, true},
		{"accept edits", api.ModeAcceptEdits, api.ActionWrite, api.SafetySafe, false, false},
		{"auto", api.ModeAuto, api.ActionWrite, api.SafetySafe, false, false},
		{"command", api.ModeDefault, api.ActionExec, api.SafetySafe, false, false},
		{"unsafe write", api.ModeDefault, api.ActionWrite, api.SafetyUnsafe, false, false},
		{"sandbox bypass", api.ModeDefault, api.ActionWrite, api.SafetySafe, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := testStore(t)

			st.Session.Update(kites.Bind((*state.SessionState).SetMode, tt.mode))
			st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
				ID:   "perm-write",
				Kind: state.SlotKindPermission,
				Data: api.PermissionRequest{
					ID:            "write",
					ToolName:      "write",
					Action:        tt.action,
					Safety:        tt.safety,
					BypassSandbox: tt.bypass,
				},
			}))

			out := testutils.Render(t, controller.Provider(st, Slot()), 100, 24)
			for _, text := range []string{"Yes, and switch to accept_edits", "e Accept edits"} {
				if strings.Contains(out, text) != tt.want {
					t.Errorf("want %q present=%t, got:\n%s", text, tt.want, out)
				}
			}
		})
	}
}

func TestSlotRendersPlanReviewPrompt(t *testing.T) {
	st := testStore(t)

	req := samplePlanReviewRequest()
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "plan_review-" + req.ID,
		Kind: state.SlotKindPlanReview,
		Data: req,
	}))

	out := testutils.Render(t, controller.Provider(st, Slot()), 90, 30)
	if !strings.Contains(out, "Plan review · plans/feature.md") ||
		!strings.Contains(out, "Approve & auto-accept edits") {
		t.Errorf("expected PlanReviewPrompt in rendered Slot output, got:\n%s", out)
	}
}
