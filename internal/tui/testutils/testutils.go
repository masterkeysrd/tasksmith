// Package testutils renders TaskSmith's terminal UI inside tests.
//
// Two rendering strategies exist because components have different needs:
//
//   - [Render] and [NewEnv] run headlessly through kitextest.
//     This is the default: fast, deterministic, and enough for anything that only
//     reads props and kitex state.
//   - [NewApp] boots a real trail runtime on a mock backend. Use it when the
//     component needs trail.UseApp, trail.UseInput, Static output, or anything else
//     that only exists inside a running instance.
//
// Both return rendered text rather than a node tree, so assertions read what a
// user would actually see. Widths are always explicit: a test should state the
// terminal size it assumes instead of inheriting a default that can change under it.
package testutils

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/backend"
	"github.com/masterkeysrd/kite/backend/mock"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/kitex/kitextest"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/extras/wind"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/kite/testenv"
)

// DefaultWaitTimeout bounds [App.WaitFor] when no other timeout is set.
const DefaultWaitTimeout = 2 * time.Second

// waitInterval is how often WaitFor re-renders while polling for a condition.
const waitInterval = 5 * time.Millisecond

// Env is a headless terminal with a mounted container, for tests that render the
// same component more than once or drive it with input.
//
// Rendering the same container repeatedly reconciles against the previous tree,
// which is what you want when asserting that a state change updated the screen.
type Env struct {
	t *testing.T
	*kitextest.Harness
	rawEnvironment
	queryClient *wind.Client
}

// NewEnv returns a headless environment of the given size, closed with the test.
//
// Closing also unmounts and destroys the mounted tree, so nothing this test
// rendered leaks into the next one via kitex's process-global component state.
func NewEnv(t *testing.T, width, height int) *Env {
	t.Helper()
	queryClient := wind.NewClient()
	t.Cleanup(queryClient.Close)

	h := kitextest.Render(t, nil, kitextest.WithSize(width, height))

	return &Env{
		t:              t,
		Harness:        h,
		rawEnvironment: rawEnvironment{h.Env},
		queryClient:    queryClient,
	}
}

type rawEnvironment struct{ *testenv.Environment }

// Rerender reconciles node inside the environment's wind.Provider and flushes.
func (e *Env) Rerender(node kitex.Node) {
	e.t.Helper()
	e.Harness.Rerender(wind.Provider(wind.ProviderProps{Client: e.queryClient}, node))
}

// Render mounts or updates node in this environment and returns the visible text.
//
// The result is the terminal dump with surrounding whitespace removed, matching
// what the repo's tests have always asserted against: interior lines keep their
// right padding, so column-aligned output still lines up. Use [TrimmedLinesText]
// when trailing padding gets in the way instead.
func (e *Env) Render(node kitex.Node) string {
	e.t.Helper()
	e.Rerender(node)

	return e.Text()
}

// Text returns the current visible text without rendering.
func (e *Env) Text() string {
	e.t.Helper()
	return strings.TrimSpace(e.DumpText())
}

// Press delivers one key, flushes pending work, and returns the resulting text.
// Flushing is not optional in practice: rendering is scheduled, so an assertion
// right after a key press would otherwise read the pre-key frame.
func (e *Env) Press(k key.Key) string {
	e.t.Helper()
	e.SendKey(k)
	e.Flush()

	return e.Text()
}

// Type types text, flushes, and returns the resulting text.
func (e *Env) Type(text string) string {
	e.t.Helper()
	// Qualified because this method's name shadows the embedded one.
	e.Harness.Type(text)

	return e.Text()
}

// KeyPress delivers a named key such as "esc", flushes, and returns the text.
func (e *Env) KeyPress(keyOrChar string, mods ...key.Mod) string {
	e.t.Helper()
	// Qualified because this method's name shadows the embedded one.
	e.Harness.KeyPress(keyOrChar, mods...)

	return e.Text()
}

// Render mounts node in a fresh headless terminal of the given size and returns
// the visible text. Use [NewEnv] instead when a test renders more than once.
func Render(t *testing.T, node kitex.Node, width, height int) string {
	t.Helper()
	return NewEnv(t, width, height).Render(node)
}

// App is a running trail instance on a mock backend, for components that need the
// real runtime (trail.UseApp, trail.UseInput, Static).
//
// Instance is nil for an app started with [StartApp], whose loop paints frames on
// its own; guard before using it.
type App struct {
	t *testing.T
	*trail.Instance
	Backend *mock.Backend
	stop    func()
}

// NewApp boots node in a trail instance of the given size, renders one frame, and
// unmounts with the test.
func NewApp(t *testing.T, node kitex.Node, width, height int) *App {
	t.Helper()
	b := mock.New(width, height)
	queryClient := wind.NewClient()
	t.Cleanup(queryClient.Close)

	root := wind.Provider(wind.ProviderProps{Client: queryClient}, node)

	inst, err := trail.New(root, trail.WithBackend(b))
	if err != nil {
		t.Fatalf("testutils.NewApp: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	return &App{t: t, Instance: inst, Backend: b}
}

// Text renders a frame and returns it as text with trailing whitespace removed,
// matching the shape [Env.Text] returns so assertions read the same either way.
func (a *App) Text() string {
	a.t.Helper()

	if a.Instance != nil {
		a.Frame()
	}

	return strings.TrimSpace(SurfaceText(a.Backend))
}

// Press delivers one key and returns the resulting text. On a [NewApp] instance it
// also renders a frame, since nothing else drives the loop.
func (a *App) Press(k key.Key) string {
	a.t.Helper()

	event := &backend.RawKeyEvent{Key: k}
	if a.Instance != nil {
		a.Instance.Engine().ProcessRawEvent(event)
		return a.Text()
	}
	// A running loop consumes events from the backend's queue.
	a.Backend.PostEvent(event)

	return a.Text()
}

// Type delivers one printable-key event per rune, then returns the resulting
// text, mirroring [Env.Type] for apps that drive an inline input field.
func (a *App) Type(text string) string {
	a.t.Helper()

	out := ""
	for _, r := range text {
		out = a.Press(key.Key{Code: r, Text: string(r)})
	}

	return out
}

// StartApp boots node with a running trail loop in a background goroutine, which is
// what [trail.Run] does. Prefer [NewApp] unless the component depends on the loop
// actually running (timers, scheduled macro tasks, Static output).
//
// It returns immediately; the first frame may not be painted yet. Use [App.AwaitFrame]
// or [App.WaitUntil] before asserting.
func StartApp(t *testing.T, node kitex.Node, width, height int) *App {
	t.Helper()
	b := mock.New(width, height)
	queryClient := wind.NewClient()
	t.Cleanup(queryClient.Close)

	root := wind.Provider(wind.ProviderProps{Client: queryClient}, node)
	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = trail.Run(ctx, root, trail.WithBackend(b))
	}()
	app := &App{
		t:       t,
		Backend: b,
		stop: func() {
			cancel()
			<-done
		},
	}
	t.Cleanup(app.Stop)

	return app
}

// Stop tears down a [StartApp] runtime. Call it when the helper returns so the
// engine's goroutine does not outlive the render, which keeps a single test from
// running several live engines at once. Safe to call more than once; a [NewApp]
// instance is unmounted by the test cleanup and does not need this.
func (a *App) Stop() {
	if a.stop != nil {
		a.stop()
	}
}

// HasFrame reports whether the backend has painted a frame yet.
func (a *App) HasFrame() bool {
	return a.Backend.LastFrame().Surface != nil
}

// AwaitFrame waits up to timeout for the first painted frame and returns its text.
func (a *App) AwaitFrame(timeout time.Duration) string {
	a.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if a.HasFrame() {
			return SurfaceText(a.Backend)
		}
		time.Sleep(waitInterval)
	}

	return SurfaceText(a.Backend)
}

// WaitUntil polls frames until cond accepts the text or the timeout elapses, then
// returns the last text seen. It never fails the test, so callers can assert with
// their own message. Use [App.WaitFor] to fail fast with the last frame included.
func (a *App) WaitUntil(cond func(string) bool, timeout time.Duration) string {
	frameText := func() string {
		if a.Instance != nil {
			a.Frame()
		}

		return SurfaceText(a.Backend)
	}
	deadline := time.Now().Add(timeout)
	text := frameText()
	for time.Now().Before(deadline) {
		if cond(text) {
			return text
		}
		time.Sleep(waitInterval)
		text = frameText()
	}

	return text
}

// WaitFor renders frames until cond accepts the text, failing the test with the
// last frame if the timeout elapses first. Use it for work that lands
// asynchronously, such as a timer-driven update; prefer [App.Press] when a key
// press causes the change. To assert that something does *not* happen, use
// [App.Press] and assert on the text it returns instead.
func (a *App) WaitFor(cond func(string) bool) string {
	a.t.Helper()

	text := a.WaitUntil(cond, DefaultWaitTimeout)
	if !cond(text) {
		a.t.Fatalf("condition not met within %v, last frame:\n%s", DefaultWaitTimeout, text)
	}

	return text
}

// SurfaceText renders a mock frame as text with trailing spaces stripped and
// blank lines omitted, which is what most assertions want to read.
func SurfaceText(b *mock.Backend) string {
	frame := b.LastFrame().Surface
	if frame == nil {
		return ""
	}
	var sb strings.Builder
	for y := 0; y < frame.Height; y++ {
		line := strings.TrimRight(surfaceLine(frame, y), " ")
		if line == "" {
			continue
		}
		sb.WriteString(line)
		sb.WriteString("\n")
	}

	return sb.String()
}

// SurfaceTextKeepBlanks is [SurfaceText] but preserves blank lines, for assertions
// that depend on vertical spacing.
func SurfaceTextKeepBlanks(b *mock.Backend) string {
	frame := b.LastFrame().Surface
	if frame == nil {
		return ""
	}
	var sb strings.Builder
	for y := 0; y < frame.Height; y++ {
		sb.WriteString(strings.TrimRight(surfaceLine(frame, y), " "))
		sb.WriteByte('\n')
	}

	return sb.String()
}

// SurfaceLines returns a mock frame as non-blank lines.
func SurfaceLines(b *mock.Backend) []string {
	text := strings.TrimSuffix(SurfaceText(b), "\n")
	if text == "" {
		return nil
	}

	return Lines(text)
}

// surfaceLine reads one row of a frame as a string.
func surfaceLine(frame *backend.Buffer, y int) string {
	var line strings.Builder
	for x := 0; x < frame.Width; x++ {
		c := frame.CellAt(x, y)
		if c.Content != "" {
			line.WriteString(c.Content)
		} else {
			line.WriteByte(' ')
		}
	}

	return line.String()
}

// ScrollbackSource is the read-only view of a mock backend that the scrollback
// text helpers need. *mock.Backend satisfies it, and so does [ClearingBackend],
// which reports a filtered scrollback.
type ScrollbackSource interface {
	AllInsertedAbove() []*backend.Buffer
}

// ScrollbackText renders buffers committed above the live viewport, oldest
// first. It goes through the backend accessors rather than reading exported
// fields, so it stays race-free while an engine goroutine appends scrollback.
func ScrollbackText(b ScrollbackSource) string {
	var sb strings.Builder

	for _, buf := range b.AllInsertedAbove() {
		if buf == nil {
			continue
		}
		for y := 0; y < buf.Height; y++ {
			if trimmed := strings.TrimRight(surfaceLine(buf, y), " "); trimmed != "" {
				sb.WriteString(trimmed)
				sb.WriteString("\n")
			}
		}
	}

	return sb.String()
}

// AllText returns committed scrollback followed by the last rendered frame,
// which is the full text a user would see in the terminal.
func AllText(b *mock.Backend) string {
	return ScrollbackText(b) + SurfaceText(b)
}

// ClearingBackend wraps a mock backend for apps that call Clear to redraw a
// clean screen. Clear only wipes the live viewport, so scrollback committed
// before it would otherwise leak into later assertions and let a test pass on
// output the app no longer shows. The wrapper records how much scrollback
// existed at each Clear and reports only what was committed after the last one.
//
// Clear runs on the engine goroutine while tests read the counter from the
// test goroutine, so it is guarded separately from the backend's own lock.
type ClearingBackend struct {
	*mock.Backend

	mu      sync.Mutex
	dropped int
}

// NewClearingBackend wraps b so scrollback assertions ignore anything
// committed before the most recent Clear.
func NewClearingBackend(b *mock.Backend) *ClearingBackend {
	return &ClearingBackend{Backend: b}
}

// Clear marks the current scrollback as discarded, then clears the viewport.
func (c *ClearingBackend) Clear() {
	c.mu.Lock()
	c.dropped = c.InsertedAboveCount()
	c.mu.Unlock()
	c.Backend.Clear()
}

// AllInsertedAbove returns the buffers committed since the last Clear.
func (c *ClearingBackend) AllInsertedAbove() []*backend.Buffer {
	c.mu.Lock()
	dropped := c.dropped
	c.mu.Unlock()

	all := c.Backend.AllInsertedAbove()
	if dropped >= len(all) {
		return nil
	}

	return all[dropped:]
}

// ClearCount reports how many times Clear ran.
func (c *ClearingBackend) ClearCount() int {
	_, _, _, clear := c.Counts()
	return clear
}

// ScrollbackText renders the scrollback that survived the last Clear.
func (c *ClearingBackend) ScrollbackText() string {
	return ScrollbackText(c)
}

// AllText returns the surviving scrollback followed by the last rendered frame.
func (c *ClearingBackend) AllText() string {
	return ScrollbackText(c) + SurfaceText(c.Backend)
}

// Lines splits rendered text into lines.
func Lines(text string) []string {
	return strings.Split(text, "\n")
}

// TrimmedLines splits rendered text into lines with trailing spaces removed, so
// assertions can reason about indentation without the terminal's right padding.
func TrimmedLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}

	return lines
}

// TrimmedLinesText trims trailing whitespace per line and the whole block, which
// is the shape most assertions compare against.
func TrimmedLinesText(text string) string {
	return strings.TrimSpace(strings.Join(TrimmedLines(text), "\n"))
}
