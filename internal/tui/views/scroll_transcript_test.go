package components_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	views "github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func mountFullscreen(t *testing.T, st *controller.Controller, w, h int) (*termtest.Environment, *headless.Backend) {
	t.Helper()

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

	return env, b
}

func TestScrollTranscriptRendersAndScrollsWithoutStaticFlush(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	state.SetHeaderMeta(st.App, "1.0.0", "/workspace/demo")

	for i := range 30 {
		st.AppendNotice(fmt.Sprintf("Notice line %02d", i))
	}

	env, b := mountFullscreen(t, st, 80, 12)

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

	env, _ := mountFullscreen(t, st, 80, 10)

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
