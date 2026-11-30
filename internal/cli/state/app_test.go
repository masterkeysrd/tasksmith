package state

import (
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestStoreApp(t *testing.T) {
	app := NewApp()

	app.Update((*AppState).ResetApp)

	if app.Get().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after ResetApp")
	}

	if app.Get().Hint != DefaultHint {
		t.Fatalf("expected Hint to be %q after ResetApp, got %q", DefaultHint, app.Get().Hint)
	}

	app.Update(kites.Bind((*AppState).SetCtrlCPending, true))

	if !app.Get().CtrlCPending {
		t.Fatal("expected CtrlCPending to be true after SetCtrlCPending(true)")
	}

	app.Update(kites.Bind((*AppState).SetCtrlCPending, false))

	if app.Get().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after SetCtrlCPending(false)")
	}

	app.Update(kites.Bind((*AppState).SetHint, "custom hint"))

	if app.Get().Hint != "custom hint" {
		t.Fatalf("expected Hint to be %q, got %q", "custom hint", app.Get().Hint)
	}

	app.Update(kites.Bind((*AppState).SetCtrlCPending, true))
	app.Update((*AppState).ResetApp)

	if app.Get().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after ResetApp")
	}

	if app.Get().Hint != DefaultHint {
		t.Fatalf("expected Hint to reset to %q, got %q", DefaultHint, app.Get().Hint)
	}
}

func TestHeaderWorkspaceBranch(t *testing.T) {
	app := NewApp()

	dir := t.TempDir()

	cmd := exec.CommandContext(t.Context(), "git", "init", "--initial-branch=main", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	SetHeaderMeta(app, "test", dir)
	app.Update((*AppState).ResetApp)

	if got := app.Get().Branch; got != "main" {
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
	SetHeaderMeta(app, "test", dir)

	if got := app.Get().Branch; !strings.HasPrefix(got, "HEAD@") || len(got) != len("HEAD@")+7 {
		t.Fatalf("detached HEAD branch = %q, want HEAD@<7-char>", got)
	}

	SetHeaderMeta(app, "test", t.TempDir())

	if got := app.Get().Branch; got != "" {
		t.Fatalf("non-Git workspace kept branch %q", got)
	}
}

func TestStoreAppWarnings(t *testing.T) {
	app := NewApp()
	workspace := NewWorkspace()

	header := func() HeaderData { return BuildHeaderData(app.Get(), workspace.Get(), SessionState{}) }

	if workspace.Get().Warnings != nil || len(header().Warnings) != 0 {
		t.Fatal("expected both warning projections to be empty initially")
	}

	const routine = "provider not configured"
	const sandbox = "sandbox enforcement unavailable"
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{routine, sandbox, routine},
		Sandbox:  []string{sandbox, sandbox},
	}))
	assertWarnings := func() {
		t.Helper()

		if got := workspace.Get().Warnings; got == nil || !slices.Equal(got, []string{routine, sandbox}) {
			t.Fatalf("expected both workspace warnings once, got %v", got)
		}

		if got := header().Warnings; !slices.Equal(got, []string{sandbox}) {
			t.Fatalf("expected only the sandbox warning once in the header, got %q", got)
		}
	}
	assertWarnings()

	app.Update((*AppState).ResetApp)
	assertWarnings()

	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{routine},
	}))

	if got := header().Warnings; len(got) != 0 {
		t.Fatalf("routine-only refresh left header warnings: %q", got)
	}

	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{}))

	if workspace.Get().Warnings != nil {
		t.Fatal("expected Warnings to be nil after SetWorkspaceWarnings(nil)")
	}
}

func TestStoreAppAgents(t *testing.T) {
	app := NewApp()
	workspace := NewWorkspace()

	if workspace.Get().Agents != nil {
		t.Fatal("expected Agents to be nil initially")
	}

	workspace.Update(kites.Bind((*WorkspaceState).SetAgents, []api.Agent{{Name: "main"}, {Name: "reviewer"}}))

	ws := workspace.Get()
	if len(ws.Agents) != 2 || ws.Agents[0].Name != "main" ||
		ws.Agents[1].Name != "reviewer" {
		t.Fatalf("unexpected agents: %v", ws.Agents)
	}

	app.Update((*AppState).ResetApp)

	if !reflect.DeepEqual(workspace.Get().Agents, ws.Agents) {
		t.Fatalf("expected Agents to survive ResetApp: %v", workspace.Get().Agents)
	}

	// SetWorkspaceAgents(nil) clears agents
	workspace.Update(kites.Bind((*WorkspaceState).SetAgents, []api.Agent{{Name: "main"}}))
	workspace.Update(kites.Bind((*WorkspaceState).SetAgents, nil))

	if workspace.Get().Agents != nil {
		t.Fatal("expected Agents to be nil after SetWorkspaceAgents(nil)")
	}
}

func TestStoreAppDefaultAgent(t *testing.T) {
	workspace := NewWorkspace()

	if workspace.Get().DefaultAgent != "" {
		t.Fatalf("expected DefaultAgent to be empty initially, got %q", workspace.Get().DefaultAgent)
	}
	workspace.Update(kites.Bind((*WorkspaceState).SetDefaultAgent, "main"))

	if workspace.Get().DefaultAgent != "main" {
		t.Errorf("DefaultAgent = %q, want main", workspace.Get().DefaultAgent)
	}
}

func TestUseHintMountUnmount(t *testing.T) {
	app := NewApp()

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
	env.Render(AppCtx.Provider(app, Parent()))

	if app.Get().Hint != "child hint" {
		t.Fatalf("expected hint to be %q while child mounted, got %q", "child hint", app.Get().Hint)
	}

	// Trigger unmount of child by changing CtrlCPending
	app.Update(kites.Bind((*AppState).SetCtrlCPending, true))
	env.Flush()

	if app.Get().Hint != DefaultHint {
		t.Fatalf("expected hint to be restored to %q on child unmount, got %q", DefaultHint, app.Get().Hint)
	}
}

func TestSetWorkspaceMCPServersReplacesCachedRoster(t *testing.T) {
	workspace := NewWorkspace()

	workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, nil))
	t.Cleanup(func() { workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, nil)) })

	auth := api.MCPServer{Name: "notes", Status: api.MCPStatusAuthRequired}
	broken := api.MCPServer{Name: "search", Status: api.MCPStatusError, Error: "connection refused"}

	connected := api.MCPServer{Name: "notes", Status: api.MCPStatusConnected}
	for _, listing := range [][]api.MCPServer{{auth, broken}, {connected}, nil, {broken}} {
		workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, listing))

		cached := workspace.Get().MCPServers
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

func transcriptWarnings(t *testing.T, transcript *kites.Store[TranscriptState]) []string {
	t.Helper()
	var warnings []string

	state := transcript.Get()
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
	workspace := NewWorkspace()
	workspace.Update(kites.Bind((*WorkspaceState).SetAgents, []api.Agent{}))
	workspace.Update(kites.Bind((*WorkspaceState).SetCommands, []api.Command{}))
	workspace.Update(kites.Bind((*WorkspaceState).SetSkills, []api.Skill{}))
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{},
	}))
	workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, []api.MCPServer{}))
	workspace.Update(kites.Bind((*WorkspaceState).SetDefaultAgent, "main"))

	ws := workspace.Get()
	if ws.Agents == nil ||
		ws.Commands == nil ||
		ws.Skills == nil ||
		ws.Warnings == nil ||
		ws.MCPServers == nil {
		t.Fatal("fetched-empty cache became unfetched")
	}
}
