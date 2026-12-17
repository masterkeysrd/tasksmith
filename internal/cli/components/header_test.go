package components

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func TestNormalizeVersion(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"0.1.0", "v0.1.0"},
		{"v1.2.3", "v1.2.3"},
		{"", "v0.0.0-dev"},
		{"   ", "v0.0.0-dev"},
		{"  v2.0.0  ", "v2.0.0"},
	}
	for _, tt := range tests {
		if got := NormalizeVersion(tt.in); got != tt.want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestHeaderRender(t *testing.T) {
	st := testStore(t)

	env := testutils.NewEnv(t, 80, 24)
	text := env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:   "0.1.0",
		Model:     "Claude 3.7 Sonnet",
		Thinking:  "high",
		Workspace: "/workspace/project"})))

	for _, want := range []string{
		"▜████████▛",
		"█▜▛█",
		"▟▛▀▀▜▙",
		"TaskSmith v0.1.0",
		"Claude 3.7 Sonnet with high effort",
		"/workspace/project",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("header output missing %q, got:\n%s", want, text)
		}
	}
}

func TestHeaderWorkspaceLine(t *testing.T) {
	st := testStore(t)

	tests := []struct {
		name   string
		branch string
		mode   api.SandboxMode
		want   string
	}{
		{"branch and sandbox", "main", api.SandboxNative, "~/repo · main · native sandbox"},
		{"branch only", "main", "", "~/repo · main"},
		{"sandbox only", "", api.SandboxNative, "~/repo · native sandbox"},
		{"workspace only", "", "", "~/repo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := state.HeaderData{
				Workspace:   "~/repo",
				Branch:      tt.branch,
				SandboxMode: tt.mode,
			}

			out := testutils.Render(t, controller.Provider(st, Header.Props(HeaderProps{HeaderData: data})), 80, 12)
			if !strings.HasSuffix(strings.TrimSpace(out), tt.want) {
				t.Errorf("expected workspace line ending in %q, got:\n%s", tt.want, out)
			}
		})
	}
}

func TestHeaderRestricted(t *testing.T) {
	st := testStore(t)

	data := state.HeaderData{Workspace: "repo", SandboxMode: api.SandboxNative, IsRestricted: true}

	out := testutils.Render(t, controller.Provider(st, Header.Props(HeaderProps{HeaderData: data})), 80, 12)
	if !strings.Contains(out, "native sandbox · restricted (read-only)") {
		t.Fatal(out)
	}
}

func TestHeaderResolvedProvider(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{Model: &api.Model{Provider: "antigravity", Label: "Gemini 4 Neon"}})

	out := testutils.Render(
		t,
		controller.Provider(st, Header.Props(HeaderProps{HeaderData: st.CurrentHeaderData()})),
		80,
		12,
	)
	if !strings.Contains(out, "Gemini 4 Neon (antigravity) with default effort") {
		t.Fatalf("unexpected banner:\n%s", out)
	}
}

func TestHeaderDefaults(t *testing.T) {
	st := testStore(t)

	env := testutils.NewEnv(t, 80, 24)
	text := env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Workspace: "/work"})))

	for _, want := range []string{
		"▜████████▛",
		"█▜▛█",
		"▟▛▀▀▜▙",
		"TaskSmith v0.0.0-dev",
		"default with default effort",
		"/work",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("header output missing default %q, got:\n%s", want, text)
		}
	}
}

func TestHeaderWithWarnings(t *testing.T) {
	st := testStore(t)

	env := testutils.NewEnv(t, 90, 24)
	text := env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:   "0.2.0",
		Model:     "Claude 3.7 Sonnet",
		Thinking:  "high",
		Workspace: "/workspace/project",
		Warnings: []string{
			"Kernel sandboxing unavailable\nUsing local isolation. Run 'tasksmith sandbox setup' as Administrator.",
			"Workspace config overrides default model",
		}})))

	for _, want := range []string{
		"TaskSmith v0.2.0",
		"Claude 3.7 Sonnet with high effort",
		"/workspace/project",
		"┃ Kernel sandboxing unavailable",
		"┃ Using local isolation. Run 'tasksmith sandbox setup' as Administrator.",
		"┃ Workspace config overrides default model",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("header output missing %q, got:\n%s", want, text)
		}
	}

	if strings.Contains(text, "⚠") {
		t.Errorf("header warnings should not include warning emoji, got:\n%s", text)
	}

	bannerIdx := strings.Index(text, "TaskSmith v0.2.0")
	warn1Idx := strings.Index(text, "Kernel sandboxing unavailable")
	warn2Idx := strings.Index(text, "Workspace config overrides default model")

	if warn1Idx <= bannerIdx {
		t.Errorf("expected warning 1 to appear after banner (banner=%d, warn1=%d)", bannerIdx, warn1Idx)
	}

	if warn2Idx <= warn1Idx {
		t.Errorf("expected warning 2 to appear after warning 1 (warn1=%d, warn2=%d)", warn1Idx, warn2Idx)
	}

	frame := env.Backend.LastFrame().Surface
	if frame == nil {
		t.Fatal("expected rendered surface")
	}

	scheme := theme.Get()

	var foundBorder bool
	for y := 0; y < frame.Height; y++ {
		c := frame.CellAt(0, y)
		if c.Content == "┃" {
			foundBorder = true

			if c.Fg != scheme.Color.Border.Warning {
				t.Errorf("expected alert border color %v, got %v", scheme.Color.Border.Warning, c.Fg)
			}

			textCell := frame.CellAt(2, y)
			if textCell.Fg == scheme.Color.Text.Warning {
				t.Errorf("expected neutral alert text color, got warning fg %v", textCell.Fg)
			}

			break
		}
	}

	if !foundBorder {
		t.Errorf("expected warning Alert left border '┃' in header:\n%s", text)
	}
}

func TestHeaderSandboxModeSuffix(t *testing.T) {
	st := testStore(t)

	env := testutils.NewEnv(t, 80, 24)
	text := env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:     "0.3.0",
		Model:       "Claude 3.7 Sonnet",
		Thinking:    "high",
		Workspace:   "/workspace/project",
		SandboxMode: "native"})))

	if !strings.Contains(text, "/workspace/project · native sandbox") {
		t.Errorf("expected workspace line with native sandbox suffix, got:\n%s", text)
	}

	if env.Backend.LastFrame().Surface == nil {
		t.Fatal("expected rendered surface")
	}

	env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:     "0.3.0",
		Model:       "Claude 3.7 Sonnet",
		Thinking:    "high",
		Workspace:   "/workspace/project",
		SandboxMode: "local"})))

	text = env.Text()
	if !strings.Contains(text, "/workspace/project · local sandbox") {
		t.Errorf("expected workspace line with local sandbox suffix, got:\n%s", text)
	}

	env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:   "0.3.0",
		Model:     "Claude 3.7 Sonnet",
		Thinking:  "high",
		Workspace: "/workspace/project"})))

	text = env.Text()
	if strings.Contains(text, "sandbox") {
		t.Errorf("expected no sandbox suffix before a session exists, got:\n%s", text)
	}
}

func TestHeaderThemeSwitching(t *testing.T) {
	st := testStore(t)

	testHeaderThemeSwitching(t, st)
}

func TestHeaderThemeReactivity(t *testing.T) {
	st := testStore(t)

	testHeaderThemeSwitching(t, st)
}

func testHeaderThemeSwitching(t *testing.T, st *controller.Controller) {
	coretestutils.SetupXDG(t, "tasksmith-header-test")

	origTheme := theme.GetName()
	defer func() {
		_ = theme.Set(origTheme)
	}()

	_ = theme.Set("dark")

	env := testutils.NewEnv(t, 80, 24)
	env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:   "1.0.0",
		Model:     "default",
		Thinking:  "auto",
		Workspace: "/ws"})))

	frame := env.Backend.LastFrame().Surface
	if frame == nil {
		t.Fatal("expected rendered surface")
	}

	textX, textY := -1, -1
	var initialFg any
	for y := 0; y < frame.Height; y++ {
		for x := 0; x < frame.Width; x++ {
			c := frame.CellAt(x, y)
			if c.Content == "T" {
				textX, textY = x, y
				initialFg = c.Fg

				break
			}
		}

		if textX != -1 {
			break
		}
	}

	if textX == -1 {
		t.Fatalf("expected 'T' in rendered surface, got surface:\n%s", env.Text())
	}

	// Switching the theme publishes new scheme state, which re-renders on the
	// next flushed frame.
	if err := theme.Set("github-dark"); err != nil {
		t.Fatalf("failed to set theme: %v", err)
	}
	env.Flush()

	frame = env.Backend.LastFrame().Surface
	if frame == nil {
		t.Fatal("expected rendered surface after theme switch")
	}
	updatedFg := frame.CellAt(textX, textY).Fg

	if updatedFg == nil || updatedFg == initialFg {
		t.Fatalf("expected foreground color to change after theme switch, initial=%v, updated=%v", initialFg, updatedFg)
	}
}

func TestHeaderCustomRegisteredTheme(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith-header-test")

	origTheme := theme.GetName()
	defer func() {
		_ = theme.Set(origTheme)
	}()

	dir, err := xdg.SubConfigDir("themes")
	if err != nil {
		t.Fatalf("failed to get themes dir: %v", err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("failed to create themes dir: %v", err)
	}

	customJSON := `{
		"name": "custom-header-test",
		"extends": "dark",
		"colors": {
			"text": {
				"primary": "#123456"
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "custom-header-test.json"), []byte(customJSON), 0o644); err != nil {
		t.Fatalf("failed to write custom theme: %v", err)
	}

	if err := theme.Set("custom-header-test"); err != nil {
		t.Fatalf("failed to set custom theme: %v", err)
	}

	env := testutils.NewEnv(t, 80, 24)
	env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:   "1.0.0",
		Model:     "default",
		Thinking:  "auto",
		Workspace: "/ws"})))

	if env.Backend.LastFrame().Surface == nil {
		t.Fatal("expected rendered surface")
	}
}

func TestHeaderRendersUpdateNotice(t *testing.T) {
	st := testStore(t)
	env := testutils.NewEnv(t, 120, 12)

	notice := "Update available: v0.0.6 → v0.0.7 · run: brew upgrade masterkeysrd/tasksmith/tasksmith"
	env.Render(controller.Provider(st, Header.Props(HeaderProps{
		Version:      "0.0.6",
		Model:        "default",
		Thinking:     "auto",
		Workspace:    "/workspace/project",
		UpdateNotice: notice,
		Warnings:     []string{"Local sandbox active"},
	})))

	text := env.Text()
	if !strings.Contains(text, "ℹ "+notice) {
		t.Fatalf("expected header update notice with info icon, got:\n%s", text)
	}

	if !strings.Contains(text, "Local sandbox active") {
		t.Fatalf("expected workspace warning alongside update notice, got:\n%s", text)
	}
}
