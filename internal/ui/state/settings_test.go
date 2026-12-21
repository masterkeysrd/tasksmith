package state_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func TestCLISettingsTipsRoundTripPreservesAttribution(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-tips")

	app := state.NewApp()
	if !app.Get().TipsEnabled {
		t.Fatal("expected TipsEnabled default to be true")
	}

	if !state.LoadTipsEnabled() {
		t.Fatal("expected LoadTipsEnabled default to be true when settings.json is absent")
	}

	// Seed settings.json via daemon UpdateGlobalAttribution with angle brackets
	// and verify prompts survive CLI updates too.
	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	rawSeed, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read seeded settings.json: %v", err)
	}

	injected := strings.Replace(
		string(rawSeed),
		"\n}",
		",\n  \"prompts\": {\n    \"features\": {\n      \"mermaid\": false\n    }\n  }\n}",
		1,
	)
	if err := os.WriteFile(globalPath, []byte(injected), 0o600); err != nil {
		t.Fatalf("write seeded prompts: %v", err)
	}

	// Disable tips from CLI and verify attribution + unescaped angle brackets survive.
	if err := state.SaveTipsEnabled(app, false); err != nil {
		t.Fatalf("SaveTipsEnabled(false): %v", err)
	}

	if app.Get().TipsEnabled {
		t.Fatal("expected reactive AppState.TipsEnabled to become false")
	}

	if state.LoadTipsEnabled() {
		t.Fatal("expected LoadTipsEnabled() to return false after save")
	}

	globalPath, err = workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	info, err := os.Stat(globalPath)
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}

	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Errorf("settings.json mode = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}

	content := string(raw)
	if !strings.Contains(content, api.DefaultCommitAttribution) || strings.Contains(content, `\u003c`) {
		t.Fatalf("expected unescaped attribution angle brackets after CLI write, got:\n%s", content)
	}

	wsSettings, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("workspace.LoadGlobalSettings: %v", err)
	}

	if wsSettings.Attribution == nil ||
		wsSettings.Attribution.Commit == nil ||
		*wsSettings.Attribution.Commit != api.DefaultCommitAttribution {
		t.Fatalf("expected attribution preserved, got %+v", wsSettings.Attribution)
	}

	if wsSettings.CLI == nil || wsSettings.CLI.TipsEnabled() {
		t.Fatalf("expected cli.tips=false in workspace settings, got %+v", wsSettings.CLI)
	}

	if wsSettings.Prompts == nil || wsSettings.Prompts.Features["mermaid"] {
		t.Fatalf("expected prompts.features.mermaid=false preserved after SaveTipsEnabled, got %+v", wsSettings.Prompts)
	}

	// Now update attribution from daemon side and verify cli.tips=false survives.
	if err := workspace.UpdateGlobalAttribution(api.DisabledAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution(disabled): %v", err)
	}

	if state.LoadTipsEnabled() {
		t.Fatal("expected cli.tips=false to survive daemon attribution update")
	}

	// LoadCLISettings populates a fresh AppStore from disk.
	fresh := state.NewApp()
	state.LoadCLISettings(fresh)

	if fresh.Get().TipsEnabled {
		t.Fatal("expected LoadCLISettings to load false from disk")
	}

	// Re-enabling tips preserves disabled attribution and updates store.
	if err := state.SaveTipsEnabled(fresh, true); err != nil {
		t.Fatalf("SaveTipsEnabled(true): %v", err)
	}

	if !fresh.Get().TipsEnabled || !state.LoadTipsEnabled() {
		t.Fatal("expected tips to be re-enabled")
	}

	wsSettings, err = workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("workspace.LoadGlobalSettings after re-enable: %v", err)
	}

	if wsSettings.Attribution == nil || wsSettings.Attribution.Commit == nil || *wsSettings.Attribution.Commit != "" {
		t.Fatalf("expected disabled attribution preserved after re-enabling tips, got %+v", wsSettings.Attribution)
	}
}

func TestCLISettingsBellLoadAndDefault(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-bell")

	if got := state.LoadBellMode(); got != api.DefaultBellMode {
		t.Fatalf("LoadBellMode() when absent = %q, want %q", got, api.DefaultBellMode)
	}

	app := state.NewApp()
	state.LoadCLISettings(app)

	if got := app.Get().SelectBellMode(); got != api.DefaultBellMode {
		t.Fatalf("SelectBellMode() default = %q, want %q", got, api.DefaultBellMode)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte(`{"cli":{"bell":"always"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := state.LoadBellMode(); got != string(api.BellModeAlways) {
		t.Fatalf("LoadBellMode() = %q, want always", got)
	}

	state.LoadCLISettings(app)

	if got := app.Get().SelectBellMode(); got != string(api.BellModeAlways) {
		t.Fatalf("SelectBellMode() after load = %q, want always", got)
	}
}

func TestCLISettingsCopyOnSelectLoadAndDefault(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-copy-on-select")

	if !state.LoadCopyOnSelect() {
		t.Fatal("LoadCopyOnSelect() when absent = false, want true")
	}

	app := state.NewApp()
	state.LoadCLISettings(app)

	if !app.Get().SelectCopyOnSelect() {
		t.Fatal("SelectCopyOnSelect() default = false, want true")
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte(`{"cli":{"copy_on_select":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if state.LoadCopyOnSelect() {
		t.Fatal("LoadCopyOnSelect() = true, want false")
	}

	state.LoadCLISettings(app)

	if app.Get().SelectCopyOnSelect() {
		t.Fatal("SelectCopyOnSelect() after load = true, want false")
	}

	app.Update(func(s *state.AppState) {
		s.SetCopyNotice("copied 5 chars to clipboard")
	})
	first := app.Get().SelectCopyNotice()
	app.Update(func(s *state.AppState) {
		s.SetCopyNotice("copied 5 chars to clipboard")
	})
	second := app.Get().SelectCopyNotice()

	if second.Seq <= first.Seq {
		t.Fatalf("expected monotonic CopyNotice seq, got %d <= %d", second.Seq, first.Seq)
	}

	app.Update(func(s *state.AppState) {
		s.ClearCopyNotice(first.Seq)
	})

	if got := app.Get().SelectCopyNotice().Text; got == "" {
		t.Fatal("expected stale ClearCopyNotice seq to keep active notice")
	}

	app.Update(func(s *state.AppState) {
		s.ClearCopyNotice(second.Seq)
	})

	if got := app.Get().SelectCopyNotice().Text; got != "" {
		t.Fatalf("expected ClearCopyNotice(current seq) to clear notice, got %q", got)
	}
}
