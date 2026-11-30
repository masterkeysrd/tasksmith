package store

import (
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestStoreApp(t *testing.T) {
	st := testStore(t)

	st.ResetApp()

	if st.GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after ResetApp")
	}

	if st.GetApp().Hint != DefaultHint {
		t.Fatalf("expected Hint to be %q after ResetApp, got %q", DefaultHint, st.GetApp().Hint)
	}

	st.SetCtrlCPending(true)

	if !st.GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be true after SetCtrlCPending(true)")
	}

	st.SetCtrlCPending(false)

	if st.GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after SetCtrlCPending(false)")
	}

	st.SetHint("custom hint")

	if st.GetApp().Hint != "custom hint" {
		t.Fatalf("expected Hint to be %q, got %q", "custom hint", st.GetApp().Hint)
	}

	st.SetCtrlCPending(true)
	st.ResetApp()

	if st.GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after ResetApp")
	}

	if st.GetApp().Hint != DefaultHint {
		t.Fatalf("expected Hint to reset to %q, got %q", DefaultHint, st.GetApp().Hint)
	}
}

func TestHeaderWorkspaceBranch(t *testing.T) {
	st := testStore(t)

	dir := t.TempDir()

	cmd := exec.CommandContext(t.Context(), "git", "init", "--initial-branch=main", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	st.SetHeaderMeta("test", dir)
	st.ResetApp()

	if got := st.CurrentHeaderData().Branch; got != "main" {
		t.Fatalf("branch after reset = %q, want main", got)
	}

	for _, args := range [][]string{
		{
			"-C",
			dir,
			"-c",
			"user.name=Test",
			"-c",
			"user.email=test@example.com",
			"-c",
			"commit.gpgsign=false",
			"commit",
			"--allow-empty",
			"-m",
			"init",
		},
		{"-C", dir, "checkout", "--detach", "HEAD"},
	} {
		c := exec.CommandContext(t.Context(), "git", args...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	st.SetHeaderMeta("test", dir)

	if got := st.CurrentHeaderData().Branch; !strings.HasPrefix(got, "HEAD@") || len(got) != len("HEAD@")+7 {
		t.Fatalf("detached HEAD branch = %q, want HEAD@<7-char>", got)
	}

	st.SetHeaderMeta("test", t.TempDir())

	if got := st.CurrentHeaderData().Branch; got != "" {
		t.Fatalf("non-Git workspace kept branch %q", got)
	}
}

func TestStoreAppWarnings(t *testing.T) {
	st := testStore(t)

	if st.GetWorkspace().Warnings != nil || len(st.CurrentHeaderData().Warnings) != 0 {
		t.Fatal("expected both warning projections to be empty initially")
	}

	const routine = "provider not configured"
	const sandbox = "sandbox enforcement unavailable"
	st.SetWorkspaceWarnings([]string{routine, sandbox, routine}, sandbox, sandbox)
	assertWarnings := func() {
		t.Helper()

		if got := st.GetWorkspace().Warnings; got == nil || !slices.Equal(got, []string{routine, sandbox}) {
			t.Fatalf("expected both workspace warnings once, got %v", got)
		}

		if got := st.CurrentHeaderData().Warnings; !slices.Equal(got, []string{sandbox}) {
			t.Fatalf("expected only the sandbox warning once in the header, got %q", got)
		}
	}
	assertWarnings()

	st.ResetApp()
	assertWarnings()

	st.SetWorkspaceWarnings([]string{routine})

	if got := st.CurrentHeaderData().Warnings; len(got) != 0 {
		t.Fatalf("routine-only refresh left header warnings: %q", got)
	}

	st.SetWorkspaceWarnings(nil)

	if st.GetWorkspace().Warnings != nil {
		t.Fatal("expected Warnings to be nil after SetWorkspaceWarnings(nil)")
	}
}

func TestStoreAppAgents(t *testing.T) {
	st := testStore(t)

	if st.GetWorkspace().Agents != nil {
		t.Fatal("expected Agents to be nil initially")
	}

	st.SetWorkspaceAgents([]api.Agent{{Name: "main"}, {Name: "reviewer"}})

	app := st.GetWorkspace()
	if len(app.Agents) != 2 || app.Agents[0].Name != "main" ||
		app.Agents[1].Name != "reviewer" {
		t.Fatalf("unexpected agents: %v", app.Agents)
	}

	st.ResetApp()

	if !reflect.DeepEqual(st.GetWorkspace().Agents, app.Agents) {
		t.Fatalf("expected Agents to survive ResetApp: %v", st.GetWorkspace().Agents)
	}

	// SetWorkspaceAgents(nil) clears agents
	st.SetWorkspaceAgents([]api.Agent{{Name: "main"}})
	st.SetWorkspaceAgents(nil)

	if st.GetWorkspace().Agents != nil {
		t.Fatal("expected Agents to be nil after SetWorkspaceAgents(nil)")
	}
}

func TestStoreAppDefaultAgent(t *testing.T) {
	st := testStore(t)

	if st.GetWorkspace().DefaultAgent != "" {
		t.Fatalf("expected DefaultAgent to be empty initially, got %q", st.GetWorkspace().DefaultAgent)
	}
	st.SetDefaultAgent("main")

	if st.GetWorkspace().DefaultAgent != "main" {
		t.Errorf("DefaultAgent = %q, want main", st.GetWorkspace().DefaultAgent)
	}
}

func TestUseHintMountUnmount(t *testing.T) {
	st := testStore(t)

	Child := kitex.FC("Child", func(_ kitex.NoProps) kitex.Node {
		UseHint("child hint")
		return kitex.Text("child")
	})

	Parent := kitex.FC("Parent", func(_ kitex.NoProps) kitex.Node {
		ctrlC := UseApp(func(s AppState) bool {
			return s.CtrlCPending
		})
		if !ctrlC {
			return Child()
		}

		return kitex.Text("no child")
	})

	env := testutils.NewEnv(t, 80, 24)
	env.Render(Provider(st, Parent()))

	if st.GetApp().Hint != "child hint" {
		t.Fatalf("expected hint to be %q while child mounted, got %q", "child hint", st.GetApp().Hint)
	}

	// Trigger unmount of child by changing CtrlCPending
	st.SetCtrlCPending(true)
	env.Flush()

	if st.GetApp().Hint != DefaultHint {
		t.Fatalf("expected hint to be restored to %q on child unmount, got %q", DefaultHint, st.GetApp().Hint)
	}
}

func TestSetWorkspaceMCPServersReplacesCachedRoster(t *testing.T) {
	st := testStore(t)

	st.SetWorkspaceMCPServers(nil)
	t.Cleanup(func() { st.SetWorkspaceMCPServers(nil) })

	auth := api.MCPServer{Name: "notes", Status: api.MCPStatusAuthRequired}
	broken := api.MCPServer{Name: "search", Status: api.MCPStatusError, Error: "connection refused"}

	connected := api.MCPServer{Name: "notes", Status: api.MCPStatusConnected}
	for _, listing := range [][]api.MCPServer{{auth, broken}, {connected}, nil, {broken}} {
		st.SetWorkspaceMCPServers(listing)

		cached := st.GetWorkspace().MCPServers
		if listing == nil {
			if cached != nil {
				t.Fatalf("empty roster did not clear the cache: %+v", cached)
			}

			continue
		}

		if cached == nil {
			t.Fatalf("missing cached roster for %+v", listing)
		}

		if !reflect.DeepEqual(cached, listing) {
			t.Fatalf("cached roster = %+v, want %+v", cached, listing)
		}
	}
}

func transcriptWarnings(t *testing.T, st *Store) []string {
	t.Helper()
	var warnings []string

	state := st.GetTranscript()
	if state.Items == nil {
		return nil
	}

	for _, item := range state.Items {
		if item.Kind != TranscriptKindNotice {
			continue
		}

		notice, ok := item.Data.(NoticeData)
		if !ok || notice.Severity != NoticeSeverityWarning {
			continue
		}
		warnings = append(warnings, notice.Text)
	}

	return warnings
}

func TestFetchedEmptyCaches(t *testing.T) {
	st := testStore(t)
	st.SetWorkspaceAgents([]api.Agent{})
	st.SetWorkspaceCommands([]api.Command{})
	st.SetWorkspaceSkills([]api.Skill{})
	st.SetWorkspaceWarnings([]string{})
	st.SetWorkspaceMCPServers([]api.MCPServer{})
	st.SetDefaultAgent("main")

	ws := st.GetWorkspace()
	if ws.Agents == nil ||
		ws.Commands == nil ||
		ws.Skills == nil ||
		ws.Warnings == nil ||
		ws.MCPServers == nil {
		t.Fatal("fetched-empty cache became unfetched")
	}
}

func testStore(t testing.TB) *Store {
	t.Helper()
	st := New()
	t.Cleanup(st.Close)

	return st
}
