package components_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	views "github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func mountFullscreen(
	t *testing.T,
	st *controller.Controller,
	h int,
) (*term.App, *termtest.Environment, *headless.Backend) {
	t.Helper()

	const w = 80
	b := headless.New(w, h)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(controller.Provider(st, ui.Box.Style(
		style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Cells(w)).
			Height(style.Cells(h)),
		views.ScrollTranscript(),
	)))
	env.Flush()

	return app, env, b
}

func TestScrollTranscriptRendersAndScrollsWithoutStaticFlush(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	state.SetHeaderMeta(st.App, "1.0.0", "/workspace/demo")

	for i := range 30 {
		st.AppendNotice(fmt.Sprintf("Notice line %02d", i))
	}

	_, env, b := mountFullscreen(t, st, 12)

	// FollowTail scrolls to the bottom of the transcript without flushing to scrollback.
	if out := env.DumpText(); !strings.Contains(out, "Notice line 29") {
		t.Fatalf("expected latest line visible at bottom in fullscreen transcript:\n%s", out)
	}

	if sb := testutils.ScrollbackText(b); sb != "" {
		t.Fatalf("expected zero scrollback writes in ScrollTranscript, got %q", sb)
	}

	// Home scrolls up to the top item; End returns to the tail.
	env.SendKey(key.Key{Code: key.KeyHome})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "Notice line 00") {
		t.Fatalf("expected Home to scroll to top:\n%s", out)
	}

	env.SendKey(key.Key{Code: key.KeyEnd})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "Notice line 29") {
		t.Fatalf("expected End to scroll to bottom:\n%s", out)
	}
}

func TestScrollTranscriptAllowsTypingG(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	for i := range 25 {
		st.AppendNotice(fmt.Sprintf("Entry %02d", i))
	}

	_, env, _ := mountFullscreen(t, st, 10)

	if out := env.DumpText(); !strings.Contains(out, "Entry 24") {
		t.Fatalf("expected bottom entry visible:\n%s", out)
	}

	// Bare 'g' must not jump to the top (so typing 'g' in the composer stays unaffected).
	env.SendKey(key.Key{Code: 'g', Text: "g"})
	env.Flush()

	if out := env.DumpText(); strings.Contains(out, "Entry 00") {
		t.Fatalf("bare 'g' unexpectedly scrolled transcript to top:\n%s", out)
	}
}

func TestScrollTranscriptMouseWheelPausesAndResumesFollowTail(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	for i := range 30 {
		st.AppendNotice(fmt.Sprintf("Item %02d", i))
	}

	app, env, _ := mountFullscreen(t, st, 10)

	if out := env.DumpText(); !strings.Contains(out, "Item 29") {
		t.Fatalf("expected initial tail item visible:\n%s", out)
	}

	// Scroll up with the mouse wheel; new transcript items must not snap back to the tail.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      10,
		Y:      5,
		Action: mouse.ActionWheel,
		DeltaY: -10,
	})
	env.Flush()

	before := env.DumpText()
	if strings.Contains(before, "Item 29") {
		t.Fatalf("expected wheel up to scroll away from tail:\n%s", before)
	}

	st.AppendNotice("Item 30")
	env.Flush()

	afterAppend := env.DumpText()
	if strings.Contains(afterAppend, "Item 30") {
		t.Fatalf("expected follow-tail paused after wheel up:\n%s", afterAppend)
	}

	// Wheel down to the bottom; follow-tail must resume for subsequent items.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      10,
		Y:      5,
		Action: mouse.ActionWheel,
		DeltaY: 100,
	})
	env.Flush()

	st.AppendNotice("Item 31")
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "Item 31") {
		t.Fatalf("expected follow-tail resumed after scrolling to bottom:\n%s", out)
	}
}

func TestScrollTranscriptFollowsLiveActiveStreamAndShowsIndicator(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	for i := range 10 {
		st.AppendNotice(fmt.Sprintf("History %02d", i))
	}

	app, env, _ := mountFullscreen(t, st, 10)

	streamText := func(lines int) string {
		var sb strings.Builder
		for i := range lines {
			fmt.Fprintf(&sb, "Stream line %02d\n\n", i)
		}

		return sb.String()
	}

	st.Stream.Set(func(s state.StreamState) state.StreamState {
		s.Streaming = true
		s.Status = api.StatusGenerating
		s.Messages = []state.Message{{
			ID:   "s-1",
			Role: api.RoleAssistant,
			Parts: []state.MessagePart{{
				ID:   "sp-1",
				Type: state.PartText,
				Text: &state.TextPart{Text: streamText(20)},
			}},
		}}

		return s
	})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "Stream line 19") {
		t.Fatalf("expected ScrollTranscript to follow live ActiveStream growth:\n%s", out)
	}

	if out := env.DumpText(); strings.Contains(out, "↓ New output") {
		t.Fatalf("unexpected detached indicator while pinned to bottom:\n%s", out)
	}

	// Scroll up with mouse wheel while streaming: indicator appears and tail pauses.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      10,
		Y:      4,
		Action: mouse.ActionWheel,
		DeltaY: -12,
	})
	env.Flush()

	out := env.DumpText()
	if !strings.Contains(out, "↓ New output") || !strings.Contains(out, "lines below") {
		t.Fatalf("expected detached indicator with lines below count:\n%s", out)
	}

	if strings.Contains(out, "Stream line 19") {
		t.Fatalf("expected scroll-up to move away from bottom:\n%s", out)
	}

	st.Stream.Set(func(s state.StreamState) state.StreamState {
		s.Messages[0].Parts[0].Text = &state.TextPart{Text: streamText(25)}
		return s
	})
	env.Flush()

	if out := env.DumpText(); strings.Contains(out, "Stream line 24") {
		t.Fatalf("expected live streaming to stay paused while detached:\n%s", out)
	}

	// Pressing End jumps back to bottom, hides indicator, and resumes pinning.
	env.SendKey(key.Key{Code: key.KeyEnd})
	env.Flush()

	out = env.DumpText()
	if strings.Contains(out, "↓ New output") {
		t.Fatalf("expected indicator hidden after End:\n%s", out)
	}

	if !strings.Contains(out, "Stream line 24") {
		t.Fatalf("expected End to jump to latest streamed line:\n%s", out)
	}

	// Detach again and click the indicator row to jump back to bottom.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      10,
		Y:      4,
		Action: mouse.ActionWheel,
		DeltaY: -12,
	})
	env.Flush()

	clickY := -1

	for i, line := range strings.Split(env.DumpText(), "\n") {
		if strings.Contains(line, "↓ New output") {
			clickY = i
			break
		}
	}

	if clickY < 0 {
		t.Fatalf("missing clickable indicator row in:\n%s", env.DumpText())
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      40,
		Y:      clickY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      40,
		Y:      clickY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	out = env.DumpText()
	if strings.Contains(out, "↓ New output") || !strings.Contains(out, "Stream line 24") {
		t.Fatalf("expected clicking indicator to jump to bottom and clear indicator:\n%s", out)
	}
}

func TestScrollTranscriptClicksKeepComposerFocusAndAllowSelection(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	st.AppendNotice("Hello transcript")

	clip := clipboard.NewMemory(clipboard.AllFormats)
	b := headless.New(80, 12)
	app := term.New(b, term.WithMouseMode(term.MouseModeTrack), term.WithClipboard(clip))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	harness := kx.FC("FocusSelectionHarness", func(_ kx.NoProps) kx.Node {
		composerRef := kx.UseRef[dom.Element](nil)
		composerHold, _ := kx.UseStateFunc(func() *kites.Store[bool] {
			return kites.Create(false)
		})
		focus := views.ComposerFocus{
			Ref:  composerRef,
			Hold: composerHold(),
		}

		return controller.Provider(
			st,
			wind.Provider(
				wind.ProviderProps{Client: wind.NewClient()},
				views.ComposerFocusRefCtx.Provider(focus, ui.Box.Style(
					style.S().
						Display(style.DisplayFlex).
						FlexDirection(style.FlexColumn).
						Width(style.Cells(80)).
						Height(style.Cells(12)),
					views.ScrollTranscript(),
					views.Composer.Props(views.ComposerProps{InputRef: composerRef}),
				)),
			),
		)
	})

	root.Render(harness())
	env.Flush()

	composerBorderFG := func() any {
		for i, line := range strings.Split(env.DumpText(), "\n") {
			if strings.Contains(line, "> ") && i > 0 {
				return b.LastFrame().Surface.CellAt(5, i-1).Fg
			}
		}

		t.Fatalf("missing composer border row in:\n%s", env.DumpText())

		return nil
	}

	focusedBorderFG := composerBorderFG()

	textY := -1

	for i, line := range strings.Split(env.DumpText(), "\n") {
		if strings.Contains(line, "Hello transcript") {
			textY = i
			break
		}
	}

	if textY < 0 {
		t.Fatalf("missing notice line in:\n%s", env.DumpText())
	}

	// Plain click inside the transcript viewport keeps the focused border (no flicker),
	// restores composer focus, and keeps the caret visible.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      2,
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	env.Flush()

	if got := composerBorderFG(); got != focusedBorderFG {
		t.Fatalf("expected border FG to stay focused %v on mousedown, got %v", focusedBorderFG, got)
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      2,
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if got := composerBorderFG(); got != focusedBorderFG {
		t.Fatalf("expected border FG to stay focused %v after click, got %v", focusedBorderFG, got)
	}

	if !b.CursorState().Visible {
		t.Fatal("expected composer hardware cursor visible after clicking transcript")
	}

	env.SendKey(key.Key{Code: 'x', Text: "x"})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "> x") {
		t.Fatalf("expected composer to retain focus after clicking transcript, got:\n%s", out)
	}

	// Dragging across transcript text releases the focus hold (border turns unfocused)
	// and selects the text instead of being blocked.
	startX := strings.Index(strings.Split(env.DumpText(), "\n")[textY], "Hello")
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      startX,
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      startX + len("Hello transcript"),
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionMove,
	})
	env.Flush()

	if got := composerBorderFG(); got == focusedBorderFG {
		t.Fatalf("expected border FG to switch to unfocused during drag selection (stayed %v)", focusedBorderFG)
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      startX + len("Hello transcript"),
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if got := app.Document().Selection().String(); !strings.Contains(got, "Hello") {
		t.Fatalf("expected drag selection to contain 'Hello', got %q", got)
	}

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()

		items := clip.RawItems()

		return len(items) == 1 && strings.Contains(string(items[0]["text/plain"]), "Hello")
	}) {
		t.Fatalf("timed out waiting for copy-on-select clipboard write; items = %v", clip.RawItems())
	}

	if notice := st.App.Get().SelectCopyNotice().Text; !strings.Contains(notice, "to clipboard") {
		t.Fatalf("expected copy notice after drag release, got %q", notice)
	}

	// Disabling CopyOnSelect prevents drag release from writing to the clipboard.
	st.App.Update(kites.Bind((*state.AppState).SetCopyOnSelect, false))
	st.App.Update(func(s *state.AppState) {
		s.ClearCopyNotice(s.CopyNoticeSeq)
	})
	env.Flush()

	countBefore := len(clip.RawItems())

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      startX,
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      startX + len("Hello transcript"),
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionMove,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      startX + len("Hello transcript"),
		Y:      textY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if got := len(clip.RawItems()); got != countBefore {
		t.Fatalf("expected clipboard unchanged when CopyOnSelect=false, count %d != %d", got, countBefore)
	}

	if notice := st.App.Get().SelectCopyNotice().Text; notice != "" {
		t.Fatalf("expected no copy notice when CopyOnSelect=false, got %q", notice)
	}

	st.App.Update(kites.Bind((*state.AppState).SetCopyOnSelect, true))

	cell := b.LastFrame().Surface.CellAt(startX, textY)
	if cell.Style&backend.CellReverse == 0 {
		t.Fatalf("expected selected cell (%d,%d) %q to have CellReverse set, style=%v bg=%v fg=%v",
			startX, textY, cell.Content, cell.Style, cell.Bg, cell.Fg)
	}

	// Also verify drag selection works across separate frames when scrolled.
	for i := range 25 {
		st.AppendNotice(fmt.Sprintf("Scroll line %02d hello", i))
	}
	env.Flush()

	dragY := -1

	for i, line := range strings.Split(env.DumpText(), "\n") {
		if strings.Contains(line, "Scroll line 24 hello") {
			dragY = i
			break
		}
	}

	if dragY < 0 {
		t.Fatalf("missing scrolled line in:\n%s", env.DumpText())
	}

	sx := strings.Index(strings.Split(env.DumpText(), "\n")[dragY], "Scroll")
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      sx,
		Y:      dragY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	env.Flush()
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      sx + 12,
		Y:      dragY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionMove,
	})
	env.Flush()
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      sx + 12,
		Y:      dragY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if got := app.Document().Selection().String(); !strings.Contains(got, "Scroll line") {
		t.Fatalf("expected scrolled drag selection to contain 'Scroll line', got %q", got)
	}

	if c := b.LastFrame().Surface.CellAt(sx, dragY); c.Style&backend.CellReverse == 0 {
		t.Fatalf("expected scrolled selected cell (%d,%d) to have CellReverse, style=%v", sx, dragY, c.Style)
	}

	// Verify drag selection survives ActionMove with ButtonNone while left button is held.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      sx,
		Y:      dragY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	env.Flush()
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      sx + 12,
		Y:      dragY,
		Button: mouse.ButtonNone,
		Action: mouse.ActionMove,
	})
	env.Flush()
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      sx + 12,
		Y:      dragY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if got := app.Document().Selection().String(); !strings.Contains(got, "Scroll line") {
		t.Fatalf("expected drag selection with ButtonNone ActionMove to contain 'Scroll line', got %q", got)
	}
}

func TestScrollTranscriptKeepsTurnSummaryVisibleWhenTipBarAppears(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	st.FreezeTranscript()

	for i := range 15 {
		st.AppendNotice(fmt.Sprintf("Line %02d", i))
	}

	b := headless.New(80, 12)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	st.App.Update(kites.Bind((*state.AppState).SetTipsEnabled, false))
	st.SetSession(&api.Session{ID: "sess-tip"})
	st.Session.Update(kites.Bind((*state.SessionState).SetLastActivityAt, time.Now().Add(-5*time.Minute)))

	harness := kx.FC("TipBarShrinkHarness", func(_ kx.NoProps) kx.Node {
		followRef := kx.UseRef[func()](nil)

		return controller.Provider(
			st,
			wind.Provider(
				wind.ProviderProps{Client: wind.NewClient()},
				views.TranscriptFollowCtx.Provider(
					followRef,
					ui.Box.Style(
						style.S().
							Display(style.DisplayFlex).
							FlexDirection(style.FlexColumn).
							Width(style.Cells(80)).
							Height(style.Cells(12)),
						views.ScrollTranscript(),
						views.TipBar.Props(views.TipBarProps{}),
						ui.Span(ui.SpanProps{}, kx.Text("> ")),
					),
				),
			),
		)
	})

	root.Render(harness())
	env.Flush()

	st.AppendTimelineEntry(api.TimelineEntry{
		ID:   "tc-1",
		Kind: api.TimelineKindTurnCompleted,
		TurnCompleted: &api.TurnCompletedRecord{
			TurnID:    "t1",
			Status:    api.TurnStatusDone,
			ElapsedMs: 42000,
		},
	})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "for 42s") {
		t.Fatalf("expected turn summary visible before tip appears, got:\n%s", out)
	}

	st.App.Update(kites.Bind((*state.AppState).SetTipsEnabled, true))
	env.Flush()

	out := env.DumpText()
	if !strings.Contains(out, "Tip:") || !strings.Contains(out, "for 42s") {
		t.Fatalf("expected both tip and turn summary visible after tip shrinks viewport, got:\n%s", out)
	}

	lines := strings.Split(out, "\n")
	summaryIdx, tipIdx := -1, -1

	for i, line := range lines {
		if strings.Contains(line, "for 42s") {
			summaryIdx = i
		}

		if strings.Contains(line, "Tip:") {
			tipIdx = i
		}
	}

	if summaryIdx < 0 || tipIdx != summaryIdx+2 {
		t.Fatalf("expected 1 blank row between turn summary (row %d) and tip (row %d):\n%s", summaryIdx, tipIdx, out)
	}
}
