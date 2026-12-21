package components_test

import (
	"strings"
	"testing"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func TestPanel(t *testing.T) {
	env := testutils.NewEnv(t, 40, 12)
	out := env.Render(components.Panel.Props(components.PanelProps{
		Title: "Daemon", Subtitle: "local", Notice: "checking", Error: "failed",
		Bindings: []components.KeyBinding{{Key: "esc", Label: "Close"}},
	}, kx.Text("body")))

	if got := strings.Fields(out); len(got) == 0 ||
		strings.Join(got[1:], " ") != "Daemon local body checking failed Keyboard: esc Close" {
		t.Fatalf("unexpected panel:\n%s", out)
	}

	borderCell := env.Backend.LastFrame().Surface.CellAt(0, 0)
	wantBorder := theme.Get().Color.Border.Focus

	if borderCell.Content != "─" || borderCell.Fg != wantBorder {
		t.Fatalf("top border cell = (%q, %v), want (\"─\", %v)", borderCell.Content, borderCell.Fg, wantBorder)
	}

	plain := style.S().FlexDirection(style.FlexColumn)

	out = testutils.Render(t, components.Panel.Props(components.PanelProps{
		Title: "hidden", Header: kx.Text("custom"), OuterStyle: &plain,
	}), 40, 8)
	if out != "custom" {
		t.Fatalf("unexpected custom panel: %q", out)
	}

	// Subtitle-only header must not shift right by a stray gap, and indented
	// multi-line notices must preserve leading spaces and newlines.
	out = testutils.Render(t, components.Panel.Props(components.PanelProps{
		Subtitle:   "only-sub",
		Notice:     "  line 1\n  line 2",
		OuterStyle: &plain,
	}), 40, 8)

	lines := strings.Split(out, "\n")
	if len(lines) < 4 || strings.TrimRight(lines[0], " ") != "only-sub" {
		t.Fatalf("unexpected subtitle-only header: %q", out)
	}

	if strings.TrimRight(lines[2], " ") != "  line 1" || strings.TrimRight(lines[3], " ") != "  line 2" {
		t.Fatalf("expected notice indentation and newline preserved:\n%q", out)
	}
}
