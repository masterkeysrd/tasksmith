package components_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func TestScopedEditorShellScopeTabsErrorAndClose(t *testing.T) {
	var closed, cleared int

	app := testutils.NewApp(t, components.ScopedEditorShell.Props(components.ScopedEditorShellProps{
		Title:        "Settings",
		Saving:       true,
		ErrorMessage: "save failed",
		OnClearError: func() { cleared++ },
		OnClose:      func() { closed++ },
		Tabs: []components.ScopedTab{
			{
				Label: "General",
				Content: func(ctx components.ScopedEditorContext) kx.Node {
					uicomponents.UseTabChrome(uicomponents.TabChrome{
						Actions: []uicomponents.KeyAction{
							{Keys: []string{"s"}, Label: "Scope", OnPress: ctx.SwitchScope},
						},
					})

					return kx.Fragment(
						components.ScopedFileHeader("~/.config/tasksmith/settings.json", ctx.Width),
						kx.Textf("active=%s", ctx.Scope),
					)
				},
			},
			{
				Label:     "Effective",
				HideScope: true,
				Content: func(ctx components.ScopedEditorContext) kx.Node {
					return kx.Textf("effective-view:%s", ctx.ScopeTitle)
				},
			},
		},
	}), 100, 20)

	out := app.Text()

	for _, want := range []string{
		"Settings",
		"[1 General]",
		"2 Effective",
		"scope: [Project] · Global  · saving…",
		"File: ~/.config/tasksmith/settings.json",
		"active=project",
		"save failed",
		"esc Close",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	// Switch scope with 's'.
	app.Press(key.Key{Code: 's', Text: "s"})
	out = app.Text()

	if !strings.Contains(out, "scope: Project · [Global]") || !strings.Contains(out, "active=global") {
		t.Fatalf("expected Global scope after 's':\n%s", out)
	}

	if cleared != 1 {
		t.Fatalf("expected OnClearError called once on scope switch, got %d", cleared)
	}

	// Switch to HideScope tab -> omits "scope:" meta, preserves Global scope.
	app.Press(key.Key{Code: '2', Text: "2"})
	out = app.Text()

	if strings.Contains(out, "scope:") || !strings.Contains(out, "saving…") ||
		!strings.Contains(out, "effective-view:Global") {
		t.Fatalf("unexpected Effective tab render:\n%s", out)
	}

	app.Press(key.Key{Code: key.KeyEscape})

	if closed != 1 {
		t.Fatalf("expected OnClose called once, got %d", closed)
	}
}
