package state

import (
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestProviderScopesLookups(t *testing.T) {
	outer := NewSession()
	inner := NewSession()
	inner.Update(func(s *SessionState) {
		s.Subagents = []api.Session{{ID: "child", Title: "Scout"}}
	})

	StateProbe := kx.FC("StateProbe", func(expectFound bool) kx.Node {
		child := UseSession(kites.Select(SessionState.SubagentByID, "child"))
		if !expectFound {
			if child.ID != "" {
				t.Fatal("inner data leaked into the outer provider")
			}

			return nil
		}

		if child.ID != "child" || child.Title != "Scout" {
			t.Fatalf("missing inner provider data: %+v", child)
		}

		return kx.Textf("%s %s", child.ID, child.Title)
	})

	tree := SessionCtx.Provider(outer, StateProbe.Props(false), SessionCtx.Provider(inner, StateProbe.Props(true)))
	if got := testutils.Render(t, tree, 40, 5); got != "child Scout" {
		t.Fatalf("selected record: %q", got)
	}
}

func TestSubagentByIDSkipsUnrelatedRerenders(t *testing.T) {
	sess := NewSession()
	sess.Update(func(s *SessionState) {
		s.Subagents = []api.Session{{ID: "child", Title: "Scout"}}
	})

	renders := 0
	SubagentProbe := kx.FC("SubagentProbe", func(kx.NoProps) kx.Node {
		renders++
		child := UseSession(kites.Select(SessionState.SubagentByID, "child"))

		return kx.Text(child.Title)
	})

	app := testutils.NewApp(t, SessionCtx.Provider(sess, SubagentProbe()), 40, 5)
	if renders != 1 {
		t.Fatalf("initial renders = %d, want 1", renders)
	}

	sess.Update(func(s *SessionState) {
		s.ModelLabel = "other"
		s.Tasks = []api.Task{{ID: "t1"}}
	})
	_ = app.Text()

	if renders != 1 {
		t.Fatalf("unrelated SessionState update triggered re-render: renders = %d, want 1", renders)
	}

	sess.Update(func(s *SessionState) {
		s.Subagents[0].Title = "Updated"
	})

	if got := app.Text(); got != "Updated" || renders != 2 {
		t.Fatalf("after subagent update: text=%q renders=%d, want Updated and 2", got, renders)
	}
}
