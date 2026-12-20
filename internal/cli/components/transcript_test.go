package components

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/geom"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func mountTranscript(t *testing.T, node kx.Node, b backend.Backend) *trail.Instance {
	t.Helper()

	inst, err := trail.New(node, trail.WithBackend(b))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Unmount)

	return inst
}

func TestTranscriptRendersHeaderAndRemountsOnReset(t *testing.T) {
	st := testStore(t)

	st.AppendHeader(state.HeaderData{
		Version:   "1.0.0",
		Model:     "TestModel",
		Thinking:  "medium",
		Workspace: "/workspace/initial",
	})
	st.FreezeTranscript()

	b := headless.New(80, 24)
	inst := mountTranscript(t, controller.Provider(st, Transcript()), b)

	// Wait for header to be committed to InsertedAbove static scrollback
	inst.Frame()
	initialText := testutils.ScrollbackText(b)

	for _, want := range []string{
		"TaskSmith v1.0.0",
		"█▜▛█",
		"TestModel with medium effort",
		"/workspace/initial",
	} {
		if !strings.Contains(initialText, want) {
			t.Fatalf("static scrollback missing %q, got:\n%s", want, initialText)
		}
	}

	// Reset transcript with a new header, which increments Epoch
	st.Transcript.Update(kites.Bind((*state.TranscriptState).ResetItems, []state.TranscriptItem{{
		ID:   "header",
		Kind: state.TranscriptKindHeader,
		Data: state.HeaderData{
			Version:   "2.0.0",
			Model:     "NewModel",
			Thinking:  "high",
			Workspace: "/workspace/reset",
		},
	}}))

	// Wait for new header to be rendered and committed on remount
	inst.Frame()
	postResetText := testutils.ScrollbackText(b)

	for _, want := range []string{
		"TaskSmith v2.0.0",
		"NewModel with high effort",
		"/workspace/reset",
	} {
		if !strings.Contains(postResetText, want) {
			t.Fatalf("static scrollback missing reset item %q, got:\n%s", want, postResetText)
		}
	}
}

func TestTranscriptFreezesMascotInReadyPose(t *testing.T) {
	st := testStore(t)

	app := testutils.NewApp(t, controller.Provider(st, Transcript()), 80, 24)
	if text := app.Text(); !strings.Contains(text, "◥██████████◣") {
		t.Fatalf("missing live startup T:\n%s", text)
	}

	st.FreezeTranscript()
	app.Frame()

	got := testutils.ScrollbackText(app.Backend)
	if strings.Count(got, "█▜▛█") != 1 || strings.Contains(got, "◥██████████◣") {
		t.Fatalf("expected exactly one static mascot and no startup T in scrollback:\n%s", got)
	}

	if text := app.Text(); strings.Contains(text, "▜████████▛") {
		t.Fatalf("mascot still visible in the live region after freeze:\n%s", text)
	}
}

func TestTranscriptRendersOneNoticeForTrimmedItems(t *testing.T) {
	st := testStore(t)
	st.FreezeTranscript()

	st.Transcript.Update(kites.Bind((*state.TranscriptState).ResetItems, []state.TranscriptItem{
		{ID: "header", Kind: state.TranscriptKindHeader, Data: state.HeaderData{Version: "1.0.0"}},
		{ID: "old-1", Kind: state.TranscriptKindTrimmed},
		{ID: "old-2", Kind: state.TranscriptKindTrimmed, Data: state.TrimmedData{Count: 2}},
		{ID: "new-1", Kind: state.TranscriptKindNotice, Data: state.NoticeData{Text: "latest notice"}},
	}))

	b := headless.New(100, 24)
	inst := mountTranscript(t, controller.Provider(st, Transcript()), b)
	inst.Frame()

	got := testutils.ScrollbackText(b)
	notice := "2 earlier transcript items not shown to limit memory use"

	if strings.Count(got, notice) != 1 || !strings.Contains(got, "latest notice") {
		t.Fatalf("want one trimmed notice followed by retained items, got:\n%s", got)
	}

	if strings.Index(got, notice) > strings.Index(got, "latest notice") {
		t.Fatalf("trimmed notice printed after retained items:\n%s", got)
	}
}

func TestTranscriptPlaceholderKinds(t *testing.T) {
	st := testStore(t)

	// Append other kinds; should not panic and return valid nodes
	st.AppendTimelineEntry(api.TimelineEntry{ID: "tl-1"})
	st.AppendNotice("notice text")
	st.AppendError("err title", "err msg")
	st.AppendCommandOutput("/cmd", "output")

	b := headless.New(80, 24)
	inst := mountTranscript(t, controller.Provider(st, Transcript()), b)

	inst.Frame()

	// Verify nothing broke and surface is clean
	if b.LastFrame().Surface == nil {
		t.Fatal("expected rendered surface")
	}
}

func TestTranscriptClearReprintHeader(t *testing.T) {
	st := testStore(t)

	state.SetHeaderMeta(st.App, "1.0.0", "/workspace/clear-test")
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "TestModel",
		Thinking: "medium",
	}))
	st.FreezeTranscript()
	st.AppendWarning("old message that should be cleared")

	b := headless.New(80, 24)
	inst := mountTranscript(t, controller.Provider(st, Transcript()), b)

	// Wait for initial header and notice to be committed to scrollback
	inst.Frame()
	initialText := testutils.ScrollbackText(b)

	if !strings.Contains(initialText, "TaskSmith v1.0.0") ||
		!strings.Contains(initialText, "old message that should be cleared") {
		t.Fatalf("expected initial header and notice in scrollback, got:\n%s", initialText)
	}

	// Trigger ClearScreen on frozen dirty transcript
	st.ClearScreen()

	// Wait for clear to take effect and snapshot header to be reprinted in scrollback
	inst.Frame()
	postClearText := testutils.AllText(b)

	if testutils.ClearCount(b) < 1 {
		t.Fatalf("expected backend Clear() to have been called at least once, got %d", testutils.ClearCount(b))
	}

	if !strings.Contains(postClearText, "TaskSmith v1.0.0") {
		t.Fatalf("expected Header after clear on screen, got:\n%s", postClearText)
	}

	if strings.Contains(postClearText, "old message that should be cleared") {
		t.Fatalf("expected old messages to be cleared from scrollback, got:\n%s", postClearText)
	}
}

func TestTranscriptLiveDraftAndFreezeOnSubmit(t *testing.T) {
	st := testStore(t)

	state.SetHeaderMeta(st.App, "1.0.0", "/workspace/live-test")
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "model-alpha",
		Thinking: "low",
	}))

	b := headless.New(80, 24)
	inst := mountTranscript(t, controller.Provider(st, Transcript()), b)

	// 1. Initial render: Header is live on surface, scrollback (InsertedAbove) is empty
	inst.Frame()

	if !strings.Contains(testutils.SurfaceText(b), "model-alpha with low effort") {
		t.Fatalf("expected live header on surface, got:\n%s", testutils.SurfaceText(b))
	}

	if b.InsertedAboveCount() != 0 {
		t.Fatalf("expected InsertedAbove to be empty in draft mode, got %d buffers", b.InsertedAboveCount())
	}

	// 2. Append command output in draft mode: remains live on surface, NOT in InsertedAbove
	st.AppendCommandOutput("/model model-alpha", "Model set to model-alpha")

	inst.Frame()

	if !strings.Contains(testutils.SurfaceText(b), "Model set to model-alpha") {
		t.Fatalf("expected command output live on surface, got:\n%s", testutils.SurfaceText(b))
	}

	if b.InsertedAboveCount() != 0 {
		t.Fatalf("expected InsertedAbove to remain empty while in draft mode, got %d buffers", b.InsertedAboveCount())
	}

	// 3. Reactively update model info in place: live header updates even after command outputs
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "model-beta",
		Thinking: "high",
	}))

	inst.Frame()

	if !strings.Contains(testutils.SurfaceText(b), "model-beta with high effort") {
		t.Fatalf("expected live header to update model info in place, got:\n%s", testutils.SurfaceText(b))
	}

	if b.InsertedAboveCount() != 0 {
		t.Fatalf("expected InsertedAbove to remain empty after model update, got %d buffers", b.InsertedAboveCount())
	}

	// 4. Freeze transcript (e.g. on first prompt send): freezes snapshot header and draft items into InsertedAbove
	st.FreezeTranscript()

	inst.Frame()

	aboveText := testutils.ScrollbackText(b)
	if !strings.Contains(aboveText, "model-beta with high effort") {
		t.Fatalf("expected frozen header in InsertedAbove after FreezeTranscript, got:\n%s", aboveText)
	}

	if !strings.Contains(aboveText, "Model set to model-alpha") {
		t.Fatalf("expected command output in InsertedAbove after FreezeTranscript, got:\n%s", aboveText)
	}
}

type fakeResizeTimer struct {
	fn      func()
	stopped atomic.Bool
}

type fakeResizeClock struct {
	mu     sync.Mutex
	timers []*fakeResizeTimer
}

func (c *fakeResizeClock) schedule(_ time.Duration, fn func()) func() {
	timer := &fakeResizeTimer{fn: fn}
	c.mu.Lock()
	c.timers = append(c.timers, timer)
	c.mu.Unlock()

	return func() { timer.stopped.Store(true) }
}

func (c *fakeResizeClock) snapshot() []*fakeResizeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*fakeResizeTimer, len(c.timers))
	copy(out, c.timers)

	return out
}

func TestTranscriptResize(t *testing.T) {
	checkFrame := func(t *testing.T, inst *trail.Instance, b *headless.Backend, ready func() bool) {
		t.Helper()
		inst.Frame()

		if !ready() {
			t.Fatalf("unexpected transcript frame:\n%s", testutils.AllText(b))
		}
	}

	for _, tc := range []struct {
		name                string
		widths              []int
		draft, empty, reset bool
		wantTimers          int
		clears              int
	}{
		{name: "mount"},
		{name: "height only", widths: []int{80}},
		{name: "draft", widths: []int{50}, draft: true},
		{name: "empty frozen", widths: []int{50}, empty: true},
		{name: "width", widths: []int{50}, wantTimers: 1, clears: 1},
		{name: "drag", widths: []int{70, 60, 50}, wantTimers: 3, clears: 1},
		{name: "return", widths: []int{60, 80}, wantTimers: 1},
		{name: "session reset", widths: []int{60}, reset: true, wantTimers: 1, clears: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)
			clock := &fakeResizeClock{}
			old := afterTranscriptResize
			afterTranscriptResize = clock.schedule
			t.Cleanup(func() { afterTranscriptResize = old })

			state.SetHeaderMeta(st.App, "resize", "workspace")
			wide := strings.Repeat("123456789 ", 6) + "end"
			st.AppendNotice(wide)

			if !tc.draft {
				st.FreezeTranscript()
			}

			if tc.empty {
				st.Transcript.Update(kites.Bind((*state.TranscriptState).ResetItems, nil))
			}
			b := headless.New(80, 24)
			inst := mountTranscript(t, controller.Provider(st, Transcript()), b)

			checkFrame(t, inst, b, func() bool {
				return b.FrameCount() > 0 && (tc.empty || strings.Contains(testutils.AllText(b), wide))
			})

			for i, w := range tc.widths {
				size := geom.CellSize{Width: w, Height: 25 + i}
				frames := b.FrameCount()
				b.Resize(size)
				inst.App().ProcessRawEvent(&backend.RawResizeEvent{Width: w, Height: size.Height})
				checkFrame(t, inst, b, func() bool {
					return b.FrameCount() > frames && b.LastFrame().Surface.Width == w
				})
				inst.Frame()
			}

			if got := testutils.ClearCount(b); got != 0 {
				t.Fatalf("cleared before debounce settled: %d", got)
			}

			if tc.reset {
				st.ResetForSessionSwitch()
				checkFrame(t, inst, b, func() bool {
					return testutils.ClearCount(b) == 1
				})
				inst.Frame()
			}

			timers := clock.snapshot()
			if len(timers) != tc.wantTimers {
				t.Fatalf("scheduled timers = %d, want %d", len(timers), tc.wantTimers)
			}

			// Every superseded timer (or all timers when returning to original width / resetting)
			// must have been stopped by cleanup, and firing stale callbacks must be a no-op.
			for i, timer := range timers {
				isLastActive := !tc.reset && tc.clears == 1 && i == len(timers)-1
				if !isLastActive {
					if !timer.stopped.Load() {
						t.Fatalf("timer %d was not stopped", i)
					}
					timer.fn()
					inst.Frame()
				}
			}

			if !tc.reset && tc.clears == 1 {
				last := timers[len(timers)-1]
				if last.stopped.Load() {
					t.Fatal("active resize timer was unexpectedly stopped")
				}
				wrapped := strings.TrimSpace(strings.Repeat("123456789 ", 5)) + "\n123456789 end"
				last.fn()
				checkFrame(t, inst, b, func() bool {
					return testutils.ClearCount(b) == 1 &&
						strings.Contains(testutils.ScrollbackText(b), "TaskSmith vresize") &&
						strings.Contains(testutils.ScrollbackText(b), wrapped)
				})
			}

			inst.Frame()

			if got := testutils.ClearCount(b); got != tc.clears {
				t.Fatalf("got %d clears, want %d:\n%s", got, tc.clears, testutils.AllText(b))
			}
		})
	}

	t.Run("unmount keeps engine alive and ignores stale callback", func(t *testing.T) {
		st := testStore(t)
		clock := &fakeResizeClock{}
		old := afterTranscriptResize
		afterTranscriptResize = clock.schedule
		t.Cleanup(func() { afterTranscriptResize = old })

		st.Transcript.Reset()

		state.SetHeaderMeta(st.App, "resize", "workspace")
		st.AppendNotice("hello")
		st.FreezeTranscript()

		var setShow func(bool)
		host := kx.FC("ResizeHost", func(_ kx.NoProps) kx.Node {
			show, update := kx.UseState(true)
			setShow = update

			if !show() {
				return kx.Text("unmounted")
			}

			return Transcript()
		})

		b := headless.New(80, 24)
		inst := mountTranscript(t, controller.Provider(st, host()), b)

		checkFrame(t, inst, b, func() bool {
			return b.FrameCount() > 0 && strings.Contains(testutils.AllText(b), "hello")
		})

		frames := b.FrameCount()
		b.Resize(geom.CellSize{Width: 60, Height: 24})
		inst.App().ProcessRawEvent(&backend.RawResizeEvent{Width: 60, Height: 24})
		checkFrame(t, inst, b, func() bool {
			return b.FrameCount() > frames && b.LastFrame().Surface.Width == 60
		})
		inst.Frame()

		timers := clock.snapshot()
		if len(timers) != 1 {
			t.Fatalf("scheduled timers = %d, want 1", len(timers))
		}

		// Unmount Transcript while keeping the engine running.
		inst.App().Post(func() { setShow(false) })
		checkFrame(t, inst, b, func() bool {
			return strings.Contains(testutils.SurfaceText(b), "unmounted")
		})
		inst.Frame()

		if !timers[0].stopped.Load() {
			t.Fatal("pending resize timer was not stopped on unmount")
		}
		// Fire the stale callback while the engine is still running; it must be a no-op.
		timers[0].fn()
		inst.Frame()

		if got := testutils.ClearCount(b); got != 0 {
			t.Fatalf("stale callback after unmount triggered %d clears", got)
		}
	})
}

func TestTranscriptSessionSwitch(t *testing.T) {
	st := testStore(t)

	state.SetHeaderMeta(st.App, "1.0.0", "/workspace/resumed")
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "resumed-model",
		Thinking: "high",
	}))

	b := headless.New(80, 24)
	inst := mountTranscript(t, controller.Provider(st, Transcript()), b)

	// Switch session: snapshot header and enter frozen mode
	st.ResetForSessionSwitch()
	st.AppendTimelineEntry(api.TimelineEntry{
		ID:        "tl-entry-1",
		SessionID: "s-resumed",
	})

	inst.Frame()

	aboveText := testutils.ScrollbackText(b)
	if !strings.Contains(aboveText, "TaskSmith v1.0.0") ||
		!strings.Contains(aboveText, "resumed-model with high effort") {
		t.Fatalf("expected resumed session header in InsertedAbove, got:\n%s", aboveText)
	}
}
