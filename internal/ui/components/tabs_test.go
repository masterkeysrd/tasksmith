package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestTabsLifecycle(t *testing.T) {
	env := testutils.NewEnv(t, 100, 20)
	var calls, mounts, exits [2]int
	var closes int
	tab := kitex.FC("LifecycleTab", func(i int) kitex.Node {
		locked, setLocked := kitex.UseState(false)
		kitex.UseLayoutEffectCleanup(func() func() { mounts[i]++; return func() { exits[i]++ } })
		UseKeyMap([]KeyAction{{Keys: []string{"u"}, OnPress: func() { setLocked(false) }}}, locked())

		chrome := TabChrome{
			Actions: []KeyAction{
				{Keys: []string{"x"}, Label: "Edit", OnPress: func() { calls[i]++; setLocked(true) }},
			},
			LockKeys:         locked(),
			OverrideBindings: []KeyBinding{{Key: "u", Label: "Unlock"}},
		}
		if i == 0 {
			chrome.Notice = "notice A"
			chrome.Error = "error A"
		}
		UseTabChrome(chrome)

		return kitex.Textf("body %d", i)
	})
	factories := [2]int{}

	p := TabsProps{
		ArrowKeys:     true,
		FooterActions: []KeyAction{{Keys: []string{"q"}, Label: "Close", OnPress: func() { closes++ }}},
	}
	for i, label := range []string{"A", "B"} {
		p.Tabs = append(p.Tabs, Tab{Label: label, Content: func() kitex.Node { factories[i]++; return tab.Props(i) }})
	}

	out := env.Render(Tabs(p))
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
	p := TabsProps{
		Active:        &active,
		DefaultActive: 0,
		OnChange:      func(i int) { requested = i },
		MetaNode:      kitex.Text("shared metadata"),
		Tabs: []Tab{
			{Label: "One", Meta: "first metadata"},
			{Label: "Two", Content: func() kitex.Node {
				UseTabChrome(TabChrome{LockKeys: true, OverrideBindings: []KeyBinding{{Key: "esc", Label: "Cancel"}}})
				return kitex.Text("input")
			}},
		},
	}
	env.Render(Tabs(p))

	if out := env.KeyPress("1"); requested != -1 || !strings.Contains(out, "esc Cancel") {
		t.Fatalf("locked tab requested %d: %s", requested, out)
	}
	active = 0

	out := env.Render(Tabs(p))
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
	standalone := kitex.FC("StandaloneTab", func(kitex.NoProps) kitex.Node {
		UseTabChrome(TabChrome{
			Actions: []KeyAction{{Keys: []string{"r"}, Label: "Refresh", OnPress: func() { hits++ }}},
			Notice:  "Standalone notice",
		})

		return kitex.Text("standalone body")
	})

	app := testutils.NewApp(t, standalone(), 60, 6)
	if out := app.Text(); !strings.Contains(out, "standalone body") {
		t.Fatalf("unexpected render: %s", out)
	}

	app.Type("r")

	if hits != 1 {
		t.Fatalf("expected standalone action to fire once, got %d", hits)
	}
}
