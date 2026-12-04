package components_test

import (
	"strings"
	"testing"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func TestTabsLifecycle(t *testing.T) {
	env := testutils.NewEnv(t, 100, 20)
	var calls, mounts, exits [2]int
	var closes int
	type LifecycleTabProps struct{ Index int }

	LifecycleTab := kx.FC("LifecycleTab", func(p LifecycleTabProps) kx.Node {
		i := p.Index

		locked, setLocked := kx.UseState(false)
		kx.UseLayoutEffectCleanup(func() func() { mounts[i]++; return func() { exits[i]++ } })
		components.UseKeyMap(
			[]components.KeyAction{{Keys: []string{"u"}, OnPress: func() { setLocked(false) }}},
			locked(),
		)

		chrome := components.TabChrome{
			Actions: []components.KeyAction{
				{Keys: []string{"x"}, Label: "Edit", OnPress: func() { calls[i]++; setLocked(true) }},
			},
			LockKeys:         locked(),
			OverrideBindings: []components.KeyBinding{{Key: "u", Label: "Unlock"}},
		}
		if i == 0 {
			chrome.Notice = "notice A"
			chrome.Error = "error A"
		}
		components.UseTabChrome(chrome)

		return kx.Textf("body %d", i)
	})
	factories := [2]int{}

	p := components.TabsProps{
		ArrowKeys:     true,
		FooterActions: []components.KeyAction{{Keys: []string{"q"}, Label: "Close", OnPress: func() { closes++ }}},
	}
	for i, label := range []string{"A", "B"} {
		p.Tabs = append(p.Tabs, components.Tab{
			Label: label,
			Content: func() kx.Node {
				factories[i]++

				return LifecycleTab.Props(LifecycleTabProps{Index: i})
			},
		})
	}

	out := env.Render(components.Tabs.Props(p))
	if factories[1] != 0 || mounts != [2]int{1, 0} || !strings.Contains(out, "x Edit") ||
		!strings.Contains(out, "notice A") ||
		!strings.Contains(out, "error A") {
		t.Fatalf("initial factories %v mounts %v:\n%s", factories, mounts, out)
	}

	out = env.KeyPress("x")
	if !strings.Contains(out, "u Unlock") || strings.Contains(out, "q Close") {
		t.Fatal(out)
	}
	env.KeyPress("q")
	env.KeyPress("2")
	env.KeyPress("x")

	if closes != 0 || factories[1] != 0 || calls != [2]int{1, 0} {
		t.Fatal("locked keys fired")
	}
	env.KeyPress("u")

	for _, k := range []string{"tab", "shift+tab", "right", "h", "l", "left", "2"} {
		if k == "shift+tab" {
			out = env.KeyPress("tab", key.ModShift)
		} else {
			out = env.KeyPress(k)
		}
	}

	if !strings.Contains(out, "body 1") || strings.Contains(out, "notice A") || strings.Contains(out, "error A") ||
		exits[0] != 4 {
		t.Fatalf("exits %v:\n%s", exits, out)
	}
	env.KeyPress("q")
	env.KeyPress("x")

	if calls != [2]int{1, 1} || closes != 1 {
		t.Fatalf("calls %v closes %d", calls, closes)
	}
}

func TestTabsControlledSelection(t *testing.T) {
	env := testutils.NewEnv(t, 80, 12)
	active, requested := 1, -1
	p := components.TabsProps{
		Active:        &active,
		DefaultActive: 0,
		OnChange:      func(i int) { requested = i },
		MetaNode:      kx.Text("shared metadata"),
		Tabs: []components.Tab{
			{Label: "One", Meta: "first metadata"},
			{Label: "Two", Content: func() kx.Node {
				components.UseTabChrome(
					components.TabChrome{
						LockKeys:         true,
						OverrideBindings: []components.KeyBinding{{Key: "esc", Label: "Cancel"}},
					},
				)

				return kx.Text("input")
			}},
		},
	}
	env.Render(components.Tabs.Props(p))

	if out := env.KeyPress("1"); requested != -1 || !strings.Contains(out, "esc Cancel") {
		t.Fatalf("locked tab requested %d: %s", requested, out)
	}
	active = 0

	out := env.Render(components.Tabs.Props(p))
	if !strings.Contains(out, "first metadata") || strings.Contains(out, "shared metadata") ||
		strings.Contains(out, "Cancel") {
		t.Fatal(out)
	}

	if out = env.KeyPress("2"); requested != 1 || !strings.Contains(out, "[One]") {
		t.Fatalf("requested %d: %s", requested, out)
	}
}

func TestUseTabChromeOutsideTabs(t *testing.T) {
	hits := 0
	StandaloneTab := kx.FC("StandaloneTab", func(kx.NoProps) kx.Node {
		components.UseTabChrome(components.TabChrome{
			Actions: []components.KeyAction{{Keys: []string{"r"}, Label: "Refresh", OnPress: func() { hits++ }}},
			Notice:  "Standalone notice",
		})

		return kx.Text("standalone body")
	})

	app := testutils.NewApp(t, StandaloneTab(), 60, 6)
	if out := app.Text(); !strings.Contains(out, "standalone body") {
		t.Fatalf("unexpected render: %s", out)
	}

	app.Type("r")

	if hits != 1 {
		t.Fatalf("expected standalone action to fire once, got %d", hits)
	}
}
