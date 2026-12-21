package components_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	views "github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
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
	if !strings.Contains(out, "↓ New output") {
		t.Fatalf("expected detached indicator when scrolled up while streaming:\n%s", out)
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
