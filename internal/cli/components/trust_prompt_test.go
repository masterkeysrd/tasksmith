package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestInlineTrustFailureAndRestrictedChoice(t *testing.T) {
	st := testStore(t)

	st.Workspace.Update(func(w *state.WorkspaceState) { w.SetRestricted(true) })

	c, err := client.New("missing.sock")
	if err != nil {
		t.Fatal(err)
	}
	st.SetClient(c)
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue,
		state.SlotItem{ID: "workspace-trust", Kind: state.SlotKindTrust, Data: api.WorkspaceStatus{Path: "repo"}},
	))
	app := testutils.NewApp(t, controller.Provider(st, Slot()), 100, 32)

	app.Press(key.Key{Code: key.KeyEnter})
	app.WaitFor(func(out string) bool {
		return strings.Contains(out, "Could not trust workspace:")
	})

	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyEnter})

	if st.Slot.Get().Active != nil || !st.Workspace.Get().IsRestricted {
		t.Fatal("choosing restricted must dismiss only the prompt")
	}
}

func TestTrustPromptRendersDecisionsExecutableLine(t *testing.T) {
	st := testStore(t)

	out := testutils.Render(t, controller.Provider(st, TrustPrompt.Props(TrustPromptProps{
		Status: api.TrustStatus{
			Path: "/workspace/repo",
			Executables: api.ExecutableConfigSummary{
				Decisions: []string{".agents/decisions/permission-reviewer.decision.md"},
			},
		},
	})), 100, 24)

	for _, want := range []string{
		"/workspace/repo",
		"This project ships executable configuration:",
		"▸ 1 decision(s)",
		".agents/decisions/permission-reviewer.decision.md",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in TrustPrompt output:\n%s", want, out)
		}
	}
}
