package components

import (
	"image/color"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func TestShellSurfaces(t *testing.T) {
	st := testStore(t)

	const cmd = "rm -rf build"
	c := theme.Get().Color

	widget := func(cmd string) kx.Node {
		return MessageTool(
			MessageToolProps{
				Tool: state.ToolPart{
					Call: &api.ToolCall{Name: "bash", Args: map[string]any{"command": cmd, "description": "Clean"}},
				},
			},
		)
	}
	for _, tc := range []struct {
		name string
		node kx.Node
		base color.Color
	}{
		{
			"permission",
			PermissionPrompt.Props(PermissionPromptProps{
				Request: api.PermissionRequest{ToolName: "bash", Target: cmd},
			}),
			c.Text.Primary,
		},
		{"transcript", BashCommand.Props(api.CommandRecord{Command: cmd}), c.Text.Primary},
		{"widget", widget(cmd), c.Text.Secondary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testutils.NewEnv(t, 80, 20)
			env.Render(controller.Provider(st, tc.node))

			for text, want := range map[string]color.Color{
				"rm -rf": c.Syntax.Function,
				"-rf":    c.Syntax.Type,
				"build":  tc.base,
			} {
				cell, _ := questionCell(t, env.Backend, text)
				if cell.Fg != want {
					t.Errorf("%q foreground = %v, want %v", text, cell.Fg, want)
				}
			}
		})
	}
	t.Run("narrow", func(t *testing.T) {
		out := testutils.Render(t, controller.Provider(st, widget("rm -rf "+strings.Repeat("界", 30)+"TAIL")), 24, 8)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 2 || !strings.Contains(out, "rm -rf 界") || !strings.Contains(out, "…") ||
			strings.Contains(out, "TAIL") ||
			strings.ContainsRune(out, '\uFFFD') {
			t.Fatalf("unexpected narrow preview:\n%s", out)
		}
	})
	t.Run("narrow container and tabs stay single line", func(t *testing.T) {
		boxed := ui.Box.Style(
			style.S().Width(style.Cells(28)),
			widget("git commit -m \"hello\t"+strings.Repeat("world ", 10)+"\""),
		)
		out := testutils.Render(t, controller.Provider(st, boxed), 80, 8)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 2 || !strings.Contains(lines[1], "…") {
			t.Fatalf("expected single truncated command line in narrower box, got %d lines:\n%s", len(lines), out)
		}
	})
}

func TestShellSurfacesPowerShellFlavor(t *testing.T) {
	st := testStore(t)
	st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetShellFlavor, "powershell"))

	const cmd = `$env:GOOS = 'linux'; Get-ChildItem -Recurse src`
	c := theme.Get().Color

	widget := MessageTool(MessageToolProps{
		Tool: state.ToolPart{
			Call: &api.ToolCall{
				Name: "bash",
				Args: map[string]any{"command": cmd, "description": "List files"},
			},
		},
	})

	for _, tc := range []struct {
		name string
		node kx.Node
		base color.Color
	}{
		{
			name: "permission",
			node: PermissionPrompt.Props(PermissionPromptProps{
				Request: api.PermissionRequest{ToolName: "bash", Target: cmd},
			}),
			base: c.Text.Primary,
		},
		{
			name: "permission_part",
			node: PermissionPartHighlight.Props(PermissionPartHighlightProps{
				ToolName: "bash",
				Command:  cmd,
			}),
			base: c.Text.Primary,
		},
		{
			name: "transcript",
			node: BashCommand.Props(api.CommandRecord{Command: cmd}),
			base: c.Text.Primary,
		},
		{
			name: "widget",
			node: widget,
			base: c.Text.Secondary,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testutils.NewEnv(t, 100, 20)
			env.Render(controller.Provider(st, tc.node))

			for text, want := range map[string]color.Color{
				"$env:GOOS":     c.Syntax.Variable,
				"'linux'":       c.Syntax.String,
				"Get-ChildItem": c.Syntax.Function,
				"-Recurse":      c.Syntax.Type,
				"src":           tc.base,
			} {
				cell, _ := questionCell(t, env.Backend, text)
				if cell.Fg != want {
					t.Errorf("%q foreground = %v, want %v", text, cell.Fg, want)
				}
			}
		})
	}
}
