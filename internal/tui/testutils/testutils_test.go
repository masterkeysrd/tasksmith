package testutils_test

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/backend"
	"github.com/masterkeysrd/kite/backend/mock"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/kite/terminal"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

type labelProps struct{ Text string }

var label = kitex.FC("Label", func(props labelProps) kitex.Node {
	return kitex.Span(kitex.SpanProps{
		Style: style.S().WhiteSpace(style.WhiteSpacePre),
	}, kitex.Text(props.Text))
})

type keyProps struct {
	onX func()
}

var keyEcho = kitex.FC("KeyEcho", func(props keyProps) kitex.Node {
	text, setText := kitex.UseState("idle")
	trail.UseInput(func(_ string, k event.KeyEvent) {
		if k.MatchString("x") {
			if props.onX != nil {
				props.onX()
			}
			setText("pressed")
		}
	})

	return label.Props(labelProps{text()})
})

func TestRenderShowsComponentText(t *testing.T) {
	got := testutils.Render(t, label.Props(labelProps{"hello"}), 40, 5)
	if got != "hello" {
		t.Fatalf("testutils.Render() = %q, want %q", got, "hello")
	}
}

func TestEnvReRendersSameContainer(t *testing.T) {
	env := testutils.NewEnv(t, 40, 5)
	if got := env.Render(label.Props(labelProps{"first"})); got != "first" {
		t.Fatalf("first render = %q", got)
	}

	if got := env.Render(label.Props(labelProps{"second"})); got != "second" {
		t.Fatalf("second render = %q, want the container updated in place", got)
	}
}

func TestEnvWithClipboard(t *testing.T) {
	cb := &struct{ terminal.Clipboard }{}
	env := testutils.NewEnv(t, 40, 5, testutils.WithClipboard(cb))

	if env.Document().Terminal().Clipboard() != cb {
		t.Fatal("terminal did not expose the supplied clipboard")
	}
}

func TestScrollbackTextSinceClear(t *testing.T) {
	b := mock.New(10, 5)
	b.InsertAbove(drawFrame(t, "before").LastFrame().Surface)

	if got := testutils.ScrollbackText(b); got != "before\n" {
		t.Fatalf("before clear: got %q", got)
	}

	b.Clear()
	b.InsertAbove(drawFrame(t, "after").LastFrame().Surface)

	if got := testutils.ScrollbackText(b); got != "after\n" {
		t.Fatalf("after clear: got %q", got)
	}
}

func TestEnvHarnessQueries(t *testing.T) {
	env := testutils.NewEnv(t, 40, 5)
	env.Render(label.Props(labelProps{"ready"}))
	env.Expect(env.GetByText("ready")).ToHaveTextContent("ready")
	env.ExpectScreen().ToContainText("ready")
}

func TestEnvPressFlushesBeforeReturning(t *testing.T) {
	var fired int

	env := testutils.NewEnv(t, 40, 5)
	if got := env.Render(keyEcho.Props(keyProps{onX: func() { fired++ }})); got != "idle" {
		t.Fatalf("initial render = %q, want %q", got, "idle")
	}

	if got := env.Press(key.Key{Code: 'x', Text: "x"}); got != "pressed" {
		t.Fatalf("after Press = %q, want the post-key frame %q", got, "pressed")
	}

	if fired != 1 {
		t.Fatalf("handler fired %d times, want 1", fired)
	}
}

func TestEnvPressIgnoresUnboundKey(t *testing.T) {
	var fired int
	env := testutils.NewEnv(t, 40, 5)
	env.Render(keyEcho.Props(keyProps{onX: func() { fired++ }}))

	if got := env.Press(key.Key{Code: 'z', Text: "z"}); got != "idle" {
		t.Fatalf("after unbound key = %q, want %q", got, "idle")
	}

	if fired != 0 {
		t.Fatalf("handler fired %d times for an unbound key, want 0", fired)
	}
}

func TestAppRendersAndAcceptsKeys(t *testing.T) {
	var fired int

	app := testutils.NewApp(t, keyEcho.Props(keyProps{onX: func() { fired++ }}), 40, 5)
	if got := app.Text(); got != "idle" {
		t.Fatalf("App.Text() = %q, want %q", got, "idle")
	}

	if got := app.Press(key.Key{Code: 'x', Text: "x"}); !strings.Contains(got, "pressed") {
		t.Fatalf("after Press = %q, want it to contain %q", got, "pressed")
	}

	if fired != 1 {
		t.Fatalf("handler fired %d times, want 1", fired)
	}
}

func TestAppWaitForResolvesAsynchronousUpdate(t *testing.T) {
	app := testutils.NewApp(t, label.Props(labelProps{"eventually"}), 40, 5)

	got := app.WaitFor(func(text string) bool {
		return strings.Contains(text, "eventually")
	})
	if !strings.Contains(got, "eventually") {
		t.Fatalf("WaitFor returned %q", got)
	}
}

func TestAppWaitForPumpsFramesOnNewApp(t *testing.T) {
	asyncLabel := kitex.FC("AsyncLabel", func(_ kitex.NoProps) kitex.Node {
		text, setText := kitex.UseState("pending")
		kitex.UseEffect(func() {
			go func() {
				time.Sleep(15 * time.Millisecond)
				setText("ready")
			}()
		})

		return label.Props(labelProps{text()})
	})

	app := testutils.NewApp(t, asyncLabel(), 40, 5)
	if got := app.Text(); !strings.Contains(got, "pending") {
		t.Fatalf("initial Text() = %q, want pending", got)
	}

	got := app.WaitFor(func(text string) bool {
		return strings.Contains(text, "ready")
	})
	if !strings.Contains(got, "ready") {
		t.Fatalf("WaitFor returned %q, want ready", got)
	}
}

// drawFrame writes rows into a mock backend as one completed frame, so the surface
// readers can be tested without depending on how the layout engine positions nodes.
func drawFrame(t *testing.T, rows ...string) *mock.Backend {
	t.Helper()
	height := len(rows)

	width := 1
	for _, r := range rows {
		if len(r) > width {
			width = len(r)
		}
	}
	b := mock.New(width, height)
	surface := b.BeginFrame()

	for y, row := range rows {
		for x, r := range row {
			surface.Set(x, y, backend.Cell{Content: string(r), Width: 1})
		}
	}

	if err := b.EndFrame(); err != nil {
		t.Fatalf("EndFrame: %v", err)
	}

	return b
}

func TestSurfaceTextOnEmptyBackend(t *testing.T) {
	b := mock.New(10, 5)
	if got := testutils.SurfaceText(b); got != "" {
		t.Fatalf("testutils.SurfaceText with no frames = %q, want empty", got)
	}

	if got := testutils.SurfaceTextKeepBlanks(b); got != "" {
		t.Fatalf("testutils.SurfaceTextKeepBlanks with no frames = %q, want empty", got)
	}

	if got := testutils.SurfaceLines(b); len(got) != 0 {
		t.Fatalf("testutils.SurfaceLines with no frames = %q, want empty", got)
	}
}

// TestSurfaceTextVariantsDifferOnBlankLines pins the distinction between the two
// surface readers, since assertions depend on vertical spacing either being
// collapsed or preserved.
func TestSurfaceTextVariantsDifferOnBlankLines(t *testing.T) {
	b := drawFrame(t, "top", "", "bottom")

	collapsed := testutils.SurfaceText(b)
	kept := testutils.SurfaceTextKeepBlanks(b)

	if want := "top\nbottom\n"; collapsed != want {
		t.Errorf("testutils.SurfaceText() = %q, want %q (blank row should be dropped)", collapsed, want)
	}

	if want := "top\n\nbottom\n"; kept != want {
		t.Errorf("testutils.SurfaceTextKeepBlanks() = %q, want %q (blank row should be kept)", kept, want)
	}

	if got := testutils.SurfaceLines(b); len(got) != 2 || got[0] != "top" || got[1] != "bottom" {
		t.Errorf("testutils.SurfaceLines() = %q, want [top bottom]", got)
	}
}

// TestRenderKeepsInteriorPadding pins the exact text shape the repo's tests assert
// against. testenv pads every line to the full terminal width, and the existing
// helpers only TrimSpace the whole dump, so interior lines keep their padding and
// column-aligned output stays aligned. A helper that trimmed each line instead
// would silently change what an existing assertion matches.
func TestRenderKeepsInteriorPadding(t *testing.T) {
	env := testutils.NewEnv(t, 40, 5)
	got := env.Render(label.Props(labelProps{"alpha\nbeta"}))

	if want := "alpha                                   \nbeta"; got != want {
		t.Fatalf("testutils.Render() = %q, want %q", got, want)
	}
	// The per-line trimmed variant is available when trailing padding is unwanted.
	if want := "alpha\nbeta"; testutils.TrimmedLinesText(env.DumpText()) != want {
		t.Fatalf("testutils.TrimmedLinesText() = %q, want %q", testutils.TrimmedLinesText(env.DumpText()), want)
	}
}

func TestLineHelpers(t *testing.T) {
	if got := testutils.TrimmedLines("a  \nb"); len(got) != 2 || got[0] != "a" {
		t.Fatalf("testutils.TrimmedLines = %q", got)
	}

	if got := testutils.TrimmedLinesText("  a  \n  \n"); got != "a" {
		t.Fatalf("testutils.TrimmedLinesText = %q, want %q", got, "a")
	}

	if got := testutils.Lines("a\nb"); len(got) != 2 {
		t.Fatalf("testutils.Lines = %q", got)
	}
}

// TestRenderDoesNotMutateInput guards the helper's contract that text is returned,
// not written anywhere shared.
func TestRenderIsRepeatable(t *testing.T) {
	node := label.Props(labelProps{"same"})
	first := testutils.Render(t, node, 40, 5)

	second := testutils.Render(t, node, 40, 5)
	if first != second {
		t.Fatalf("rendering the same node twice differed: %q vs %q", first, second)
	}
}

func TestEnvRerenderKeepsWindProviderAndHookState(t *testing.T) {
	mounts := 0
	probe := kitex.FC("RerenderProbe", func(text string) kitex.Node {
		if wind.UseClient() == nil {
			t.Fatal("wind client missing inside Env.Rerender")
		}
		kitex.UseEffect(func() { mounts++ })

		return kitex.Text(text)
	})

	env := testutils.NewEnv(t, 40, 5)
	env.Render(probe.Props("first"))
	env.Rerender(probe.Props("second"))

	env.ExpectScreen().ToContainText("second")

	if mounts != 1 {
		t.Fatalf("mounts = %d, want 1 (Rerender should reconcile in place)", mounts)
	}
}
