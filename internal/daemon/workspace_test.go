package daemon_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestGetWorkspaceExcludesMCPWarnings(t *testing.T) {
	d, dir := setupPolicyWorkspace(t)
	ctx := t.Context()

	if _, err := d.RestartMCP(ctx, dir, "github"); err == nil {
		t.Fatal("missing MCP executable unexpectedly started")
	}

	servers, err := d.ListMCPs(ctx, dir)
	if err != nil || len(servers) != 1 || servers[0].Status != api.MCPStatusError || servers[0].Error == "" {
		t.Fatalf("expected server health error: %+v, %v", servers, err)
	}

	ws, err := d.GetWorkspace(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, warning := range ws.Warnings {
		if strings.Contains(warning, "github") || strings.Contains(warning, servers[0].Error) {
			t.Errorf("MCP health leaked into workspace warnings: %q", warning)
		}
	}
}

func TestResidentWorkspaceTrustTransitions(t *testing.T) {
	testutils.SetupXDG(t, "resident-trust")
	root := t.TempDir()

	child := filepath.Join(root, "subproject")
	if err := os.WriteFile(filepath.Join(root, "WORKSPACE.md"), []byte("# Workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newTestDaemon(t)
	var residents []string

	for _, dir := range []string{filepath.Join(root, "sibling"), child} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := d.GetWorkspace(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		residents = append(residents, dir)
	}
	check := func(want bool) {
		t.Helper()

		for _, dir := range residents {
			ws, err := d.GetWorkspace(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}

			if ws.IsRestricted != want {
				t.Fatalf("%s restricted: want %v", dir, want)
			}
		}
	}
	trust := func() {
		t.Helper()

		if err := d.TrustWorkspace(
			t.Context(),
			api.TrustFolderRequest{Path: root, Scope: api.TrustScopeParent},
		); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	trust()
	check(false)

	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("TEST=changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := d.ReloadWorkspace(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	check(true)
	trust()
	check(false)

	if err := d.RevokeTrust(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestTrustWorkspaceRollsBackTrustOnReloadFailure(t *testing.T) {
	testutils.SetupXDG(t, "trust-rollback")

	dir := t.TempDir()

	d := newTestDaemon(t)
	if _, err := d.GetWorkspace(t.Context(), dir); err != nil {
		t.Fatal(err)
	}

	// A syntactically invalid .env hashes fine in TrustFolder but fails PrepareReload.
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("BROKEN=\"unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := d.TrustWorkspace(
		t.Context(),
		api.TrustFolderRequest{Path: dir, Scope: api.TrustScopeFolder},
	); err == nil {
		t.Fatal("expected TrustWorkspace to fail when reload fails on invalid .env")
	}

	trusted, _, err := workspace.IsTrusted(dir)
	if err != nil {
		t.Fatalf("IsTrusted: %v", err)
	}

	if trusted {
		t.Fatal("workspace remained persisted as trusted after failed TrustWorkspace reload")
	}

	var apiErr *errs.Error

	err = d.TrustWorkspace(t.Context(), api.TrustFolderRequest{Path: dir, Scope: api.TrustScope("invalid")})
	if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Fatalf("invalid trust scope: got %v, want 400 APIError", err)
	}
}

func TestTrustWorkspaceParentRollbackRestrictsResidentSibling(t *testing.T) {
	testutils.SetupXDG(t, "parent-trust-rollback")
	parent := t.TempDir()
	d := newTestDaemon(t)
	openChild := func(name string) string {
		t.Helper()

		dir := filepath.Join(parent, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}

		_, err := d.GetWorkspace(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}

		return dir
	}
	good := openChild("good")

	broken := openChild("broken")
	if err := os.WriteFile(filepath.Join(broken, ".env"), []byte("BROKEN=\"unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := api.TrustFolderRequest{Path: parent, Scope: api.TrustScopeParent}
	if err := d.TrustWorkspace(t.Context(), req); err == nil {
		t.Fatal("expected parent trust to fail on broken workspace reload")
	}

	if _, found, err := workspace.LookupTrustEntry(parent); err != nil || found {
		t.Errorf("persisted parent trust: found=%v err=%v, want false and nil", found, err)
	}

	ws, err := d.GetWorkspace(t.Context(), good)
	if err != nil {
		t.Fatal(err)
	}

	if !ws.IsRestricted {
		t.Error("healthy resident sibling remained unrestricted after rollback")
	}
}

func TestScanGlobalMCPsIncludesHomeAgents(t *testing.T) {
	home := t.TempDir()
	xdgCfg := filepath.Join(home, "xdg-config")
	t.Cleanup(xdg.ClearCache)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)
	t.Setenv("TASKSMITH_APPNAME", "tasksmith")
	xdg.ClearCache()

	xdgMCPDir := filepath.Join(xdgCfg, "tasksmith", "agents", "mcps")

	homeMCPDir := filepath.Join(home, ".agents", "mcps")
	for _, dir := range []string{xdgMCPDir, homeMCPDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range []string{
		filepath.Join(xdgMCPDir, "alpha.mcp.yaml"),
		filepath.Join(xdgMCPDir, "shared.mcp.yaml"),
		filepath.Join(homeMCPDir, "shared.mcp.yaml"),
		filepath.Join(homeMCPDir, "beta.yaml"),
	} {
		if err := os.WriteFile(path, []byte("name: test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	status, err := newTestDaemon(t).GetWorkspaceStatus(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got := status.GlobalMCPs

	want := []string{"alpha", "beta", "shared"}
	if !slices.Equal(got, want) {
		t.Fatalf("scanGlobalMCPs() = %v, want %v", got, want)
	}
}

func TestInitWorkspacePersistsAttributionSettings(t *testing.T) {
	testutils.SetupXDG(t, "init-attribution")
	ctx := t.Context()
	dir := t.TempDir()
	d := newTestDaemon(t)

	// 1. Fresh status reports nil attribution (unconfigured -> disabled at runtime).
	status, err := d.GetWorkspaceStatus(ctx, dir)
	if err != nil {
		t.Fatalf("GetWorkspaceStatus (initial): %v", err)
	}

	if status.Attribution != nil {
		t.Fatalf("expected nil initial attribution, got %+v", status.Attribution)
	}

	// 2. InitWorkspace with enabled attribution persists to global settings.json
	//    without creating any settings file inside the workspace root directory.
	_, err = d.InitWorkspace(ctx, api.InitWorkspaceRequest{
		CWD:         dir,
		Scope:       "user",
		Provider:    "ollama",
		DefaultMode: api.ModeDefault,
		Attribution: api.DefaultAttributionSettings(),
	})
	if err != nil {
		t.Fatalf("InitWorkspace (enable): %v", err)
	}

	if _, statErr := os.Stat(filepath.Join(dir, "settings.json")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("unexpected settings.json inside workspace root: %v", statErr)
	}

	status, err = d.GetWorkspaceStatus(ctx, dir)
	if err != nil {
		t.Fatalf("GetWorkspaceStatus (after enable): %v", err)
	}

	if status.Attribution == nil || !status.Attribution.IsEnabled() {
		t.Fatalf("expected enabled attribution in workspace status, got %+v", status.Attribution)
	}

	eff, err := workspace.LoadEffectiveAttribution(dir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution: %v", err)
	}

	if eff.Commit != api.DefaultCommitAttribution || eff.PR != api.DefaultPRAttribution {
		t.Fatalf("effective attribution = %+v, want defaults", eff)
	}

	// 3. Re-running InitWorkspace with disabled attribution writes explicit empty strings.
	_, err = d.InitWorkspace(ctx, api.InitWorkspaceRequest{
		CWD:         dir,
		Scope:       "user",
		Provider:    "ollama",
		DefaultMode: api.ModeDefault,
		Attribution: api.DisabledAttributionSettings(),
	})
	if err != nil {
		t.Fatalf("InitWorkspace (disable): %v", err)
	}

	status, err = d.GetWorkspaceStatus(ctx, dir)
	if err != nil {
		t.Fatalf("GetWorkspaceStatus (after disable): %v", err)
	}

	if status.Attribution == nil || status.Attribution.IsEnabled() {
		t.Fatalf("expected disabled attribution in workspace status, got %+v", status.Attribution)
	}
}
