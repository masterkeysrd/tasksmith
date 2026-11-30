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
	ResetApp()
	defer ResetApp()

	if GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after ResetApp")
	}

	if GetApp().Hint != DefaultHint {
		t.Fatalf("expected Hint to be %q after ResetApp, got %q", DefaultHint, GetApp().Hint)
	}

	SetCtrlCPending(true)

	if !GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be true after SetCtrlCPending(true)")
	}

	SetCtrlCPending(false)

	if GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after SetCtrlCPending(false)")
	}

	SetHint("custom hint")

	if GetApp().Hint != "custom hint" {
		t.Fatalf("expected Hint to be %q, got %q", "custom hint", GetApp().Hint)
	}

	SetCtrlCPending(true)
	ResetApp()

	if GetApp().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false after ResetApp")
	}

	if GetApp().Hint != DefaultHint {
		t.Fatalf("expected Hint to reset to %q, got %q", DefaultHint, GetApp().Hint)
	}
}

func TestHeaderWorkspaceBranch(t *testing.T) {
	old := GetApp()
	t.Cleanup(func() { defaultStore.app.Set(func(AppState) AppState { return old }) })

	dir := t.TempDir()

	cmd := exec.CommandContext(t.Context(), "git", "init", "--initial-branch=main", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	SetHeaderMeta("test", dir)
	ResetApp()

	if got := CurrentHeaderData().Branch; got != "main" {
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
	SetHeaderMeta("test", dir)

	if got := CurrentHeaderData().Branch; !strings.HasPrefix(got, "HEAD@") || len(got) != len("HEAD@")+7 {
		t.Fatalf("detached HEAD branch = %q, want HEAD@<7-char>", got)
	}

	SetHeaderMeta("test", t.TempDir())

	if got := CurrentHeaderData().Branch; got != "" {
		t.Fatalf("non-Git workspace kept branch %q", got)
	}
}

func TestStoreAppWarnings(t *testing.T) {
	SetWorkspaceWarnings(nil)
	ResetApp()

	defer func() {
		SetWorkspaceWarnings(nil)
		ResetApp()
	}()

	if GetApp().Warnings != nil || len(CurrentHeaderData().Warnings) != 0 {
		t.Fatal("expected both warning projections to be empty initially")
	}

	const routine = "provider not configured"
	const sandbox = "sandbox enforcement unavailable"
	SetWorkspaceWarnings([]string{routine, sandbox, routine}, sandbox, sandbox)
	assertWarnings := func() {
		t.Helper()

		if got := GetApp().Warnings; got == nil || !slices.Equal(*got, []string{routine, sandbox}) {
			t.Fatalf("expected both workspace warnings once, got %v", got)
		}

		if got := CurrentHeaderData().Warnings; !slices.Equal(got, []string{sandbox}) {
			t.Fatalf("expected only the sandbox warning once in the header, got %q", got)
		}
	}
	assertWarnings()

	ResetApp()
	assertWarnings()

	SetWorkspaceWarnings([]string{routine})

	if got := CurrentHeaderData().Warnings; len(got) != 0 {
		t.Fatalf("routine-only refresh left header warnings: %q", got)
	}

	SetWorkspaceWarnings(nil)

	if GetApp().Warnings != nil {
		t.Fatal("expected Warnings to be nil after SetWorkspaceWarnings(nil)")
	}
}

func TestStoreAppAgents(t *testing.T) {
	ResetApp()
	defer ResetApp()

	if GetApp().Agents != nil {
		t.Fatal("expected Agents to be nil initially")
	}

	SetWorkspaceAgents([]api.Agent{{Name: "main"}, {Name: "reviewer"}})

	app := GetApp()
	if app.Agents == nil || len(*app.Agents) != 2 || (*app.Agents)[0].Name != "main" ||
		(*app.Agents)[1].Name != "reviewer" {
		t.Fatalf("unexpected agents: %v", app.Agents)
	}

	// ResetApp clears the agents cache (like commands and skills)
	ResetApp()

	if GetApp().Agents != nil {
		t.Fatalf("expected Agents to be cleared after ResetApp: %v", GetApp().Agents)
	}

	// SetWorkspaceAgents(nil) clears agents
	SetWorkspaceAgents([]api.Agent{{Name: "main"}})
	SetWorkspaceAgents(nil)

	if GetApp().Agents != nil {
		t.Fatal("expected Agents to be nil after SetWorkspaceAgents(nil)")
	}
}

func TestStoreAppDefaultAgent(t *testing.T) {
	ResetApp()
	defer ResetApp()

	if GetApp().DefaultAgent != "" {
		t.Fatalf("expected DefaultAgent to be empty initially, got %q", GetApp().DefaultAgent)
	}
	SetDefaultAgent("main")

	if GetApp().DefaultAgent != "main" {
		t.Errorf("DefaultAgent = %q, want main", GetApp().DefaultAgent)
	}
}

func TestUseHintMountUnmount(t *testing.T) {
	ResetApp()
	defer ResetApp()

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
	env.Render(Parent())

	if GetApp().Hint != "child hint" {
		t.Fatalf("expected hint to be %q while child mounted, got %q", "child hint", GetApp().Hint)
	}

	// Trigger unmount of child by changing CtrlCPending
	SetCtrlCPending(true)
	env.Flush()

	if GetApp().Hint != DefaultHint {
		t.Fatalf("expected hint to be restored to %q on child unmount, got %q", DefaultHint, GetApp().Hint)
	}
}

func TestSetWorkspaceMCPServersReplacesCachedRoster(t *testing.T) {
	SetWorkspaceMCPServers(nil)
	t.Cleanup(func() { SetWorkspaceMCPServers(nil) })

	auth := api.MCPServer{Name: "notes", Status: api.MCPStatusAuthRequired}
	broken := api.MCPServer{Name: "search", Status: api.MCPStatusError, Error: "connection refused"}

	connected := api.MCPServer{Name: "notes", Status: api.MCPStatusConnected}
	for _, listing := range [][]api.MCPServer{{auth, broken}, {connected}, nil, {broken}} {
		SetWorkspaceMCPServers(listing)

		cached := GetApp().MCPServers
		if listing == nil {
			if cached != nil {
				t.Fatalf("empty roster did not clear the cache: %+v", *cached)
			}

			continue
		}

		if cached == nil {
			t.Fatalf("missing cached roster for %+v", listing)
		}

		if !reflect.DeepEqual(*cached, listing) {
			t.Fatalf("cached roster = %+v, want %+v", *cached, listing)
		}
	}
}

func transcriptWarnings(t *testing.T) []string {
	t.Helper()
	var warnings []string

	state := GetTranscript()
	if state.Items == nil {
		return nil
	}

	for _, item := range *state.Items {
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
