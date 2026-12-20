package components_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
)

func TestCLISettingsIconsApplyAndFallbackFlag(t *testing.T) {
	testutils.SetupXDG(t, "cli-settings-icons")
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	if got := state.LoadIconsMode(); got != api.DefaultIconsMode {
		t.Fatalf("LoadIconsMode() when absent = %q, want %q", got, api.DefaultIconsMode)
	}

	// 1. Auto mode with SSH fallback sets UsingIconFallback=true and ModeUnicode.
	t.Setenv("SSH_CONNECTION", "10.0.0.1 22 10.0.0.2 22")
	t.Setenv("TERM_PROGRAM", "ghostty")

	app := state.NewApp()
	state.LoadCLISettings(app)
	components.ApplyIconMode(app, state.LoadIconsMode())

	st := app.Get()
	if st.IconMode != string(icon.ModeAuto) ||
		st.ResolvedIconMode != string(icon.ModeUnicode) ||
		!st.UsingIconFallback {
		t.Fatalf("expected auto+SSH fallback state, got %+v", st)
	}

	if icon.ResolvedMode() != icon.ModeUnicode {
		t.Fatalf("icon.ResolvedMode() = %q, want %q", icon.ResolvedMode(), icon.ModeUnicode)
	}

	// 2. Explicit "unicode" sets ModeUnicode with UsingIconFallback=false.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte(`{"cli":{"icons":"unicode"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := state.LoadIconsMode(); got != string(icon.ModeUnicode) {
		t.Fatalf("LoadIconsMode() = %q, want unicode", got)
	}

	state.LoadCLISettings(app)
	components.ApplyIconMode(app, state.LoadIconsMode())

	st = app.Get()
	if st.IconMode != string(icon.ModeUnicode) ||
		st.ResolvedIconMode != string(icon.ModeUnicode) ||
		st.UsingIconFallback {
		t.Fatalf("expected explicit unicode with UsingIconFallback=false, got %+v", st)
	}

	// 3. Explicit "ascii" sets ModeASCII with UsingIconFallback=false.
	components.ApplyIconMode(app, string(icon.ModeASCII))

	st = app.Get()
	if st.IconMode != string(icon.ModeASCII) ||
		st.ResolvedIconMode != string(icon.ModeASCII) ||
		st.UsingIconFallback ||
		icon.ResolvedMode() != icon.ModeASCII {
		t.Fatalf("expected ascii state without fallback flag, got %+v (resolved=%q)", st, icon.ResolvedMode())
	}

	// 4. Auto mode under Ghostty (non-SSH) detects Nerd Font with UsingIconFallback=false.
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TERM_PROGRAM", "ghostty")

	components.ApplyIconMode(app, string(icon.ModeAuto))

	st = app.Get()
	if st.IconMode != string(icon.ModeAuto) ||
		st.ResolvedIconMode != string(icon.ModeNerd) ||
		st.UsingIconFallback ||
		icon.ResolvedMode() != icon.ModeNerd {
		t.Fatalf("expected auto+ghostty nerd without fallback flag, got %+v", st)
	}
}
