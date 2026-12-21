package components_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/core/mouse"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestUseScrollPageOnlyAndFollowTail(t *testing.T) {
	type ScrollHarnessProps struct{ PageOnly bool }

	ScrollHarness := kx.FC("ScrollHarness", func(p ScrollHarnessProps) kx.Node {
		pageOnly := p.PageOnly

		scroll := components.UseScroll(components.ScrollOptions{
			FollowTail: true,
			PageOnly:   pageOnly,
		})
		trail.UseInput(func(input string, k event.KeyEvent) {
			scroll.HandleKey(input, k)
		})

		return ui.Box.Style(style.S().FlexDirection(style.FlexColumn),
			kx.Textf("pos=%d auto=%v", scroll.Pos, scroll.AutoScroll),
			ui.Box(ui.BoxProps{
				Ref: scroll.Ref,
				Style: style.S().
					MaxHeight(style.Cells(5)).
					OverflowY(style.OverflowAuto),
			}, kx.Text("line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8")),
		)
	})

	env := testutils.NewEnv(t, 60, 12)

	out := env.Render(ScrollHarness.Props(ScrollHarnessProps{PageOnly: true}))
	if !strings.Contains(out, "pos=3 auto=true") {
		t.Fatalf("expected initial FollowTail state, got:\n%s", out)
	}

	// PageOnly ignores j/k/up/down so embedded menus keep them.
	out = env.Press(key.Key{Code: 'j', Text: "j"})
	if !strings.Contains(out, "pos=3 auto=true") {
		t.Fatalf("PageOnly should ignore 'j', got:\n%s", out)
	}

	// 'g' jumps to top and detaches autoScroll; 'G' re-attaches FollowTail.
	out = env.Press(key.Key{Code: 'g', Text: "g"})
	if !strings.Contains(out, "pos=0 auto=false") {
		t.Fatalf("expected 'g' to set auto=false, got:\n%s", out)
	}

	out = env.Press(key.Key{Code: 'g', Text: "G", Mod: key.ModShift})
	if !strings.Contains(out, "pos=3 auto=true") {
		t.Fatalf("expected 'G' to jump to bottom and re-attach auto=true, got:\n%s", out)
	}

	// PgUp detaches autoScroll and moves toward 0.
	out = env.Press(key.Key{Code: key.KeyPgUp})
	if !strings.Contains(out, "pos=0 auto=false") {
		t.Fatalf("expected pgup to subtract page step and detach auto, got:\n%s", out)
	}
}

func TestScrollViewerMarkdownScrollingActionsAndEmptyState(t *testing.T) {
	// Empty state renders EmptyText.
	emptyOut := testutils.Render(t, components.ScrollViewer.Props(components.ScrollViewerProps{
		Header:    []kx.Node{kx.Text("Inspector")},
		EmptyText: "(nothing to display)",
	}), 80, 20)
	if !strings.Contains(emptyOut, "Inspector") || !strings.Contains(emptyOut, "(nothing to display)") {
		t.Fatalf("expected header and empty text, got:\n%s", emptyOut)
	}

	var lines []string
	for i := 1; i <= 40; i++ {
		lines = append(lines, fmt.Sprintf("Line %02d: content", i))
	}
	var closed, actionFired int
	var scrollPositions []int

	env := testutils.NewEnv(t, 80, 20)
	env.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
		Header:             []kx.Node{kx.Text("Doc Viewer")},
		HeaderMarginBottom: 1,
		Meta:               []kx.Node{kx.Text("Meta: v1")},
		Markdown:           strings.Join(lines, "\n\n"),
		OnScroll: func(pos int) {
			scrollPositions = append(scrollPositions, pos)
		},
		OnClose: func() { closed++ },
		Actions: []components.ScrollViewerAction{
			{Keys: []string{"e"}, Handler: func() { actionFired++ }},
		},
		Bindings: []components.KeyBinding{
			{Key: "e", Label: "Edit"},
			{Key: "esc", Label: "Close"},
		},
	}))

	out := env.Text()
	for _, want := range []string{"Doc Viewer", "Meta: v1", "Line 01: content", "e Edit", "esc Close"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	// Scroll down via j and PgDn; header should show "line +N".
	out = env.Press(key.Key{Code: 'j', Text: "j"})
	if !strings.Contains(out, "line +1") {
		t.Fatalf("expected 'line +1' after j, got:\n%s", out)
	}

	out = env.Press(key.Key{Code: key.KeyPgDown})
	if !strings.Contains(out, "line +9") {
		t.Fatalf("expected 'line +9' after pgdn, got:\n%s", out)
	}

	// Shift+G jumps to bottom, 'g' jumps back to top (hiding line +N).
	out = env.Press(key.Key{Code: 'G', Text: "G", Mod: key.ModShift})
	if !strings.Contains(out, "line +65 ") || !strings.Contains(out, "Line 40: content") {
		t.Fatalf("expected bottom scroll on G, got:\n%s", out)
	}

	out = env.Press(key.Key{Code: 'g', Text: "g"})
	if strings.Contains(out, "line +") {
		t.Fatalf("expected line indicator cleared at top on g, got:\n%s", out)
	}

	// Custom action fires before OnClose/scroll.
	env.Press(key.Key{Code: 'e', Text: "e"})

	if actionFired != 1 {
		t.Fatalf("expected actionFired=1, got %d", actionFired)
	}

	// Escape fires OnClose.
	env.Press(key.Key{Code: key.KeyEscape})

	if closed != 1 {
		t.Fatalf("expected closed=1, got %d", closed)
	}

	if len(scrollPositions) == 0 {
		t.Fatalf("expected OnScroll callbacks to fire")
	}
}

func TestScrollViewerLongDocumentEnd(t *testing.T) {
	env := testutils.NewEnv(t, 40, 10)
	body := ui.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kx.Text(strings.Repeat("x\n", 10010)+"end"))
	env.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
		Header:    []kx.Node{kx.Text("Header")},
		MaxHeight: 5,
	}, body))

	env.KeyPress("end")
	env.ExpectScreen().ToContainText("line +10006").ToContainText("end")
}

func TestScrollViewerShortContentClampsAtTop(t *testing.T) {
	env := testutils.NewEnv(t, 40, 10)
	env.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
		Header:   []kx.Node{kx.Text("Header")},
		Markdown: "Short",
	}))

	for _, k := range []string{"end", "pgdown", "j"} {
		env.KeyPress(k)
		env.ExpectScreen().ToContainText("Short").ToNotContainText("line +")
	}
}

func TestScrollViewerDisabledIgnoresInput(t *testing.T) {
	var closed, actionFired int
	env := testutils.NewEnv(t, 80, 16)
	env.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
		Header:   []kx.Node{kx.Text("Locked")},
		Markdown: "Line 1\n\nLine 2\n\nLine 3",
		Disabled: true,
		OnClose:  func() { closed++ },
		Actions: []components.ScrollViewerAction{
			{Keys: []string{"p"}, Handler: func() { actionFired++ }},
		},
	}))

	out := env.Press(key.Key{Code: 'j', Text: "j"})
	env.Press(key.Key{Code: 'p', Text: "p"})
	env.Press(key.Key{Code: key.KeyEscape})

	if closed != 0 || actionFired != 0 || strings.Contains(out, "line +") {
		t.Fatalf("expected disabled ScrollViewer to ignore all input, closed=%d action=%d\n%s",
			closed, actionFired, out)
	}
}

func TestScrollViewerCustomChildren(t *testing.T) {
	out := testutils.Render(t, components.ScrollViewer.Props(components.ScrollViewerProps{
		Header: []kx.Node{kx.Text("Custom Body")},
	},
		ui.Box.Style(style.S().FlexDirection(style.FlexRow), kx.Text("Child row 1")),
		ui.Box.Style(style.S().FlexDirection(style.FlexRow), kx.Text("Child row 2")),
	), 80, 16)

	for _, want := range []string{"Custom Body", "Child row 1", "Child row 2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestScrollViewerReclampsOnShrinkAndFollowsTailOnGrowth(t *testing.T) {
	pre := style.S().WhiteSpace(style.WhiteSpacePre)

	t.Run("shrink re-clamps stale offset", func(t *testing.T) {
		env := testutils.NewEnv(t, 40, 10)
		longBody := ui.Span.Style(pre, kx.Text(strings.Repeat("x\n", 20)+"end"))
		env.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
			Header:    []kx.Node{kx.Text("Header")},
			MaxHeight: 5,
		}, longBody))

		env.KeyPress("end")
		env.ExpectScreen().ToContainText("line +16")

		shortBody := ui.Span.Style(pre, kx.Text("short"))
		env.Rerender(components.ScrollViewer.Props(components.ScrollViewerProps{
			Header:    []kx.Node{kx.Text("Header")},
			MaxHeight: 5,
		}, shortBody))

		env.ExpectScreen().ToContainText("short").ToNotContainText("line +")
	})

	t.Run("follow-tail tracks growth without ExtraDeps", func(t *testing.T) {
		env := testutils.NewEnv(t, 40, 10)
		first := ui.Span.Style(pre, kx.Text(strings.Repeat("a\n", 8)+"tail-1"))
		env.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
			Header:     []kx.Node{kx.Text("Log")},
			MaxHeight:  4,
			FollowTail: true,
		}, first))
		env.ExpectScreen().ToContainText("tail-1")

		grown := ui.Span.Style(pre, kx.Text(strings.Repeat("a\n", 14)+"tail-2"))
		env.Rerender(components.ScrollViewer.Props(components.ScrollViewerProps{
			Header:     []kx.Node{kx.Text("Log")},
			MaxHeight:  4,
			FollowTail: true,
		}, grown))
		env.ExpectScreen().ToContainText("tail-2")
	})
}

func TestScrollViewerMouseWheelSyncsState(t *testing.T) {
	b := headless.New(60, 14)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	var scrollPositions []int

	var body strings.Builder
	for i := range 30 {
		fmt.Fprintf(&body, "Row %02d\n", i)
	}

	render := func() {
		root.Render(components.ScrollViewer.Props(components.ScrollViewerProps{
			Header:    []kx.Node{kx.Text("Wheel Test")},
			MaxHeight: 6,
			OnScroll: func(pos int) {
				scrollPositions = append(scrollPositions, pos)
			},
		}, ui.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kx.Text(body.String()))))
		env.Flush()
	}

	render()

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      10,
		Y:      3,
		Action: mouse.ActionWheel,
		DeltaY: 3,
	})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "line +3") {
		t.Fatalf("expected header to reflect wheel scroll 'line +3', got:\n%s", out)
	}

	if len(scrollPositions) == 0 || scrollPositions[len(scrollPositions)-1] != 3 {
		t.Fatalf("expected OnScroll(3) from wheel event, got %v", scrollPositions)
	}

	// Re-rendering must preserve the wheel-scrolled offset instead of snapping back to 0.
	render()

	if out := env.DumpText(); !strings.Contains(out, "line +3") {
		t.Fatalf("expected wheel scroll offset to survive rerender, got:\n%s", out)
	}
}

func TestUseScrollRefOnlyAvoidsRerendersOnWheel(t *testing.T) {
	var renders int

	type harnessProps struct {
		Lines int
	}

	harness := kx.FC("RefOnlyScrollHarness", func(p harnessProps) kx.Node {
		renders++

		scroll := components.UseScroll(components.ScrollOptions{
			FollowTail: true,
			PageOnly:   true,
			RefOnly:    true,
		})

		trail.UseInput(func(input string, k event.KeyEvent) {
			scroll.HandleKey(input, k)
		})

		var body strings.Builder
		for i := range p.Lines {
			fmt.Fprintf(&body, "Line %02d\n", i)
		}

		return ui.Box(ui.BoxProps{
			Ref:      scroll.Ref,
			OnScroll: scroll.OnScroll,
			Style: style.S().
				Width(style.Cells(40)).
				Height(style.Cells(6)).
				OverflowY(style.OverflowAuto),
		}, ui.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kx.Text(body.String())))
	})

	b := headless.New(40, 6)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(harness.Props(harnessProps{Lines: 25}))
	env.Flush()

	if renders != 1 {
		t.Fatalf("expected 1 initial render, got %d", renders)
	}

	if out := env.DumpText(); !strings.Contains(out, "Line 24") {
		t.Fatalf("expected FollowTail bottom line visible:\n%s", out)
	}

	// Wheel up and keyboard paging must scroll the viewport without re-rendering.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      5,
		Y:      2,
		Action: mouse.ActionWheel,
		DeltaY: -8,
	})
	env.Flush()

	if renders != 1 {
		t.Fatalf("expected wheel scroll to trigger 0 rerenders, got %d total", renders)
	}

	if out := env.DumpText(); strings.Contains(out, "Line 24") {
		t.Fatalf("expected wheel up to scroll away from tail:\n%s", out)
	}

	env.SendKey(key.Key{Code: key.KeyHome})
	env.Flush()

	if renders != 1 {
		t.Fatalf("expected Home key to trigger 0 rerenders, got %d total", renders)
	}

	if out := env.DumpText(); !strings.Contains(out, "Line 00") {
		t.Fatalf("expected Home key to scroll to top:\n%s", out)
	}

	// New content while paused must not snap back to the tail.
	root.Render(harness.Props(harnessProps{Lines: 28}))
	env.Flush()

	if out := env.DumpText(); strings.Contains(out, "Line 27") {
		t.Fatalf("expected paused scroll position kept after growth:\n%s", out)
	}

	// Wheeling back to the bottom resumes FollowTail without extra rerenders.
	beforeWheel := renders

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      5,
		Y:      2,
		Action: mouse.ActionWheel,
		DeltaY: 100,
	})
	env.Flush()

	if renders != beforeWheel {
		t.Fatalf("expected wheel down to trigger 0 rerenders, got %d -> %d", beforeWheel, renders)
	}

	root.Render(harness.Props(harnessProps{Lines: 30}))
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "Line 29") {
		t.Fatalf("expected FollowTail resumed after wheeling to bottom:\n%s", out)
	}
}

func TestUseScrollPageDownReengagesFollowTail(t *testing.T) {
	var followingHistory []bool

	type harnessProps struct {
		Lines int
	}

	harness := kx.FC("PageDownFollowHarness", func(p harnessProps) kx.Node {
		scroll := components.UseScroll(components.ScrollOptions{
			FollowTail: true,
			PageOnly:   true,
			RefOnly:    true,
			OnFollowChange: func(following bool) {
				followingHistory = append(followingHistory, following)
			},
		})

		trail.UseInput(func(input string, k event.KeyEvent) {
			scroll.HandleKey(input, k)
		})

		var body strings.Builder
		for i := range p.Lines {
			fmt.Fprintf(&body, "Line %02d\n", i)
		}

		return ui.Box(ui.BoxProps{
			Ref:      scroll.Ref,
			OnScroll: scroll.OnScroll,
			Style: style.S().
				Width(style.Cells(40)).
				Height(style.Cells(6)).
				OverflowY(style.OverflowAuto),
		}, ui.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kx.Text(body.String())))
	})

	b := headless.New(40, 6)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(harness.Props(harnessProps{Lines: 12}))
	env.Flush()

	env.SendKey(key.Key{Code: key.KeyPgUp})
	env.Flush()

	env.SendKey(key.Key{Code: key.KeyPgDown})
	env.Flush()

	if len(followingHistory) < 2 || followingHistory[0] != false || followingHistory[len(followingHistory)-1] != true {
		t.Fatalf("expected FollowTail false then true on pgup/pgdown, got %v", followingHistory)
	}

	root.Render(harness.Props(harnessProps{Lines: 18}))
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "Line 17") {
		t.Fatalf("expected FollowTail active after PageDown reached bottom:\n%s", out)
	}
}

func TestScrollViewerExpandsHeightInFullscreen(t *testing.T) {
	var body strings.Builder
	for i := range 45 {
		fmt.Fprintf(&body, "Row %02d\n", i)
	}

	inlineOut := testutils.Render(t, components.ScrollViewer.Props(components.ScrollViewerProps{
		Header: []kx.Node{kx.Text("Header")},
	}, ui.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kx.Text(body.String()))), 40, 50)

	if strings.Contains(inlineOut, "Row 28") {
		t.Fatalf("expected inline ScrollViewer capped at 28 rows, got:\n%s", inlineOut)
	}

	fullscreenOut := testutils.Render(
		t,
		components.FullscreenCtx.Provider(true, components.ScrollViewer.Props(components.ScrollViewerProps{
			Header: []kx.Node{kx.Text("Header")},
		}, ui.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kx.Text(body.String())))),
		40,
		50,
	)

	if !strings.Contains(fullscreenOut, "Row 34") {
		t.Fatalf("expected fullscreen ScrollViewer at 50 rows to show 35 rows, got:\n%s", fullscreenOut)
	}

	if strings.Contains(fullscreenOut, "Row 35") {
		t.Fatalf("expected fullscreen ScrollViewer at 50 rows capped at 35 rows, got:\n%s", fullscreenOut)
	}
}
