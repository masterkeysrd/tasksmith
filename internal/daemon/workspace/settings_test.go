package workspace_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestSettingsAttributionDefaultAndDualScopeMerge(t *testing.T) {
	testutils.SetupXDG(t, "settings-attribution")
	rootDir := t.TempDir()

	// 1. Default without any settings.json is disabled on both surfaces.
	got, err := workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (empty): %v", err)
	}

	if got.Commit != "" || got.PR != "" {
		t.Fatalf("expected disabled default attribution, got %+v", got)
	}

	// 2. Updating global settings persists to $XDG_CONFIG_HOME/tasksmith/settings.json.
	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	info, err := os.Stat(globalPath)
	if err != nil {
		t.Fatalf("stat global settings.json: %v", err)
	}

	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("global settings.json mode = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read raw global settings.json: %v", err)
	}

	if !strings.Contains(string(raw), api.DefaultCommitAttribution) || strings.Contains(string(raw), `\u003c`) {
		t.Fatalf("expected unescaped angle brackets in settings.json, got:\n%s", raw)
	}

	globalCfg, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings: %v", err)
	}

	if globalCfg.Attribution == nil || !globalCfg.Attribution.IsEnabled() {
		t.Fatalf("expected enabled global attribution, got %+v", globalCfg.Attribution)
	}

	got, err = workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (global): %v", err)
	}

	if got.Commit != api.DefaultCommitAttribution || got.PR != api.DefaultPRAttribution {
		t.Fatalf("global effective attribution = %+v, want defaults", got)
	}

	// 3. Project override can disable commit while inheriting global PR.
	projectPath, err := workspace.ProjectSettingsPath(rootDir)
	if err != nil {
		t.Fatalf("ProjectSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(projectPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(projectPath, []byte(`{"attribution":{"commit":""}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (project disable commit): %v", err)
	}

	if got.Commit != "" || got.PR != api.DefaultPRAttribution {
		t.Fatalf("project override (disable commit) = %+v, want empty commit and global PR", got)
	}

	// 4. Project override can customize commit and disable PR independently.
	customProject := `{"attribution":{"commit":"Assisted-by: TaskSmith","pr":""}}`
	if err := os.WriteFile(projectPath, []byte(customProject), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (project custom): %v", err)
	}

	if got.Commit != "Assisted-by: TaskSmith" || got.PR != "" {
		t.Fatalf("project override (custom) = %+v, want Assisted-by commit and empty PR", got)
	}

	// 5. Global disable writes explicit empty strings.
	if err := workspace.UpdateGlobalAttribution(api.DisabledAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution (disabled): %v", err)
	}

	globalCfg, err = workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings (disabled): %v", err)
	}

	if globalCfg.Attribution == nil || globalCfg.Attribution.IsEnabled() {
		t.Fatalf("expected explicitly disabled global attribution, got %+v", globalCfg.Attribution)
	}

	if globalCfg.Attribution.Commit == nil || *globalCfg.Attribution.Commit != "" ||
		globalCfg.Attribution.PR == nil || *globalCfg.Attribution.PR != "" {
		t.Fatalf("expected non-nil empty strings for disabled attribution, got %+v", globalCfg.Attribution)
	}
}

func TestWorkspaceLoadsAttributionAndDegradesOnMalformedSettings(t *testing.T) {
	testutils.SetupXDG(t, "workspace-attribution")
	dir := t.TempDir()

	if err := workspace.UpdateGlobalAttribution(&api.AttributionSettings{
		Commit: new("  Co-Authored-By: Custom Bot <bot@example.com>  "),
		PR:     new("  Custom PR Footer  "),
	}); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	catAttr := ws.Catalog().Attribution()
	if catAttr.Commit != "Co-Authored-By: Custom Bot <bot@example.com>" || catAttr.PR != "Custom PR Footer" {
		t.Fatalf("Catalog.Attribution() = %+v", catAttr)
	}

	resolved, err := ws.Catalog().ResolveAgent(workspace.AgentNameMain)
	if err != nil {
		t.Fatalf("ResolveAgent: %v", err)
	}

	globals := ws.Catalog().AgentRenderGlobals(resolved)

	attrVal, ok := globals["Attribution"].(workspace.Attribution)
	if !ok || attrVal != catAttr {
		t.Fatalf("AgentRenderGlobals Attribution = %#v, want %+v", globals["Attribution"], catAttr)
	}

	// Live edits to settings.json are reflected immediately by ws.Attribution().
	if err := workspace.UpdateGlobalAttribution(api.DisabledAttributionSettings()); err != nil {
		t.Fatal(err)
	}

	liveAttr := ws.Attribution()
	if liveAttr.Commit != "" || liveAttr.PR != "" {
		t.Fatalf("ws.Attribution() after live update = %+v, want empty", liveAttr)
	}

	// Malformed settings.json must not prevent workspace.Open from succeeding.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	wsMalformed, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open failed on malformed settings.json: %v", err)
	}

	if attr := wsMalformed.Catalog().Attribution(); attr.Commit != "" || attr.PR != "" {
		t.Fatalf("expected disabled fallback on malformed settings.json, got %+v", attr)
	}
}

func TestUpdateGlobalAttributionPreservesCLISettings(t *testing.T) {
	testutils.SetupXDG(t, "settings-preserve-cli")

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	seed := "{\n  \"cli\": {\n    \"tips\": false\n  },\n  \"extra\": \"keep-me\"\n}\n"
	if err := os.WriteFile(globalPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	loaded, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings: %v", err)
	}

	if loaded.CLI == nil || loaded.CLI.TipsEnabled() {
		t.Fatalf("expected cli.tips=false preserved, got %+v", loaded.CLI)
	}

	if loaded.Attribution == nil || !loaded.Attribution.IsEnabled() {
		t.Fatalf("expected enabled attribution, got %+v", loaded.Attribution)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content := string(raw)
	if !strings.Contains(content, `"extra": "keep-me"`) {
		t.Fatalf("expected unknown top-level key preserved, got:\n%s", content)
	}

	if !strings.Contains(content, api.DefaultCommitAttribution) || strings.Contains(content, `\u003c`) {
		t.Fatalf("expected unescaped angle brackets in settings.json, got:\n%s", content)
	}
}
