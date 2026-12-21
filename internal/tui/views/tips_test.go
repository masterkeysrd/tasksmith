package components_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/tui/views"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/tips"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestController(t *testing.T) *controller.Controller {
	t.Helper()

	ctrl := controller.New()
	t.Cleanup(ctrl.Close)

	return ctrl
}

func waitForCondition(t *testing.T, check func() bool, desc string) {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for %s", desc)
}

func TestTipBarDraftAndRotation(t *testing.T) {
	st := newTestController(t)
	clock := newFakeClock(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC))

	sel := tips.NewSelector(
		tips.WithCatalog([]tips.Tip{
			{ID: "first", Text: "Run /review for a clean code review."},
			{ID: "second", Text: "Use /grill-me to stress-test your design."},
		}),
		tips.WithRand(func(int) int { return 0 }),
	)

	node := controller.Provider(st, components.TipBar.Props(components.TipBarProps{
		Now:      clock.Now,
		Selector: sel,
	}))

	app := testutils.NewApp(t, node, 100, 5)
	firstOut := app.Text()

	if !strings.Contains(firstOut, "┃ Tip: Run /review for a clean code review.") {
		t.Fatalf("expected thick left-bordered first draft tip, got:\n%s", firstOut)
	}

	// Starting a new draft (/clear) rotates to the next non-repeating tip.
	st.NewDraftSession("")

	waitForCondition(t, func() bool {
		return strings.Contains(app.Text(), "┃ Tip: Use /grill-me to stress-test your design.")
	}, "rotated draft tip after NewDraftSession")

	// Narrow viewport truncates single-line without wrapping.
	narrowOut := testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
		Now: clock.Now,
		Selector: tips.NewSelector(tips.WithCatalog([]tips.Tip{
			{ID: "long", Text: "A very long tip that must truncate cleanly inside a narrow terminal viewport."},
		})),
	})), 30, 5)

	lines := testutils.TrimmedLines(narrowOut)
	if len(lines) != 1 {
		t.Fatalf("expected single truncated line, got %d lines:\n%s", len(lines), narrowOut)
	}

	if !strings.HasPrefix(lines[0], "┃ Tip: ") {
		t.Fatalf("expected Tip prefix on narrow tip, got %q", lines[0])
	}

	if ansi.StringWidth(lines[0]) > 30 || !strings.HasSuffix(lines[0], "…") {
		t.Fatalf("expected truncated line <= 30 cells ending with ellipsis, got %q", lines[0])
	}
}

func TestTipBarIdleThresholdsAndResumedSessions(t *testing.T) {
	base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	t.Run("idle under 3m stays hidden", func(t *testing.T) {
		st := newTestController(t)
		st.SetSession(&api.Session{
			ID:        "sess-fresh",
			UpdatedAt: base.Add(-2 * time.Minute),
		})
		st.FreezeTranscript()

		out := testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
			Now: func() time.Time { return base },
		})), 120, 5)

		if strings.TrimSpace(out) != "" {
			t.Fatalf("expected no tip when idle < 3m, got:\n%s", out)
		}
	})

	t.Run("resumed session idle over 3m immediately shows /compact tip", func(t *testing.T) {
		st := newTestController(t)
		st.SetSession(&api.Session{
			ID:        "sess-3m",
			UpdatedAt: base.Add(-10 * time.Minute),
		})
		st.FreezeTranscript()

		out := testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
			Now: func() time.Time { return base },
		})), 120, 5)

		if !strings.Contains(out, "/compact") {
			t.Fatalf("expected /compact tip on resumed >3m idle session, got:\n%s", out)
		}
	})

	t.Run("resumed session idle over 1h immediately shows /clear tip", func(t *testing.T) {
		st := newTestController(t)
		st.SetSession(&api.Session{
			ID:        "sess-1h",
			UpdatedAt: base.Add(-2 * time.Hour),
		})
		st.FreezeTranscript()

		out := testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
			Now: func() time.Time { return base },
		})), 120, 5)

		if !strings.Contains(out, "/clear") || strings.Contains(out, "/compact") {
			t.Fatalf("expected /clear tip superseding /compact on >1h idle session, got:\n%s", out)
		}
	})
}

func TestTipBarIdleTimerTransitions(t *testing.T) {
	st := newTestController(t)
	start := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	clock := newFakeClock(start)

	st.SetSession(&api.Session{
		ID:        "sess-timer",
		UpdatedAt: start.Add(-1 * time.Minute),
	})
	st.FreezeTranscript()

	app := testutils.NewApp(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
		Now:      clock.Now,
		Interval: 10 * time.Millisecond,
	})), 120, 5)

	if strings.TrimSpace(app.Text()) != "" {
		t.Fatalf("expected hidden tip at 1m idle, got:\n%s", app.Text())
	}

	// Advance past 3m -> /compact tip appears via interval tick.
	clock.Advance(3 * time.Minute)
	waitForCondition(t, func() bool {
		return strings.Contains(app.Text(), "/compact")
	}, "/compact idle tip after 3m")

	// Advance past 1h -> /clear tip supersedes /compact via interval tick.
	clock.Advance(60 * time.Minute)
	waitForCondition(t, func() bool {
		text := app.Text()
		return strings.Contains(text, "/clear") && !strings.Contains(text, "/compact")
	}, "/clear idle tip after 1h")
}

func TestTipBarStreamingDelayAndStability(t *testing.T) {
	st := newTestController(t)
	start := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	clock := newFakeClock(start)

	sel := tips.NewSelector(
		tips.WithCatalog([]tips.Tip{
			{ID: "turn-1", Text: "Use /grill-me before writing code."},
			{ID: "turn-2", Text: "Run /review for read-only code reviews."},
		}),
		tips.WithRand(func(int) int { return 0 }),
	)

	st.FreezeTranscript()
	st.Stream.Set(func(s state.StreamState) state.StreamState {
		s.Streaming = true
		s.Status = api.StatusThinking
		s.TurnStartedAt = start

		return s
	})

	app := testutils.NewApp(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
		Now:      clock.Now,
		Selector: sel,
		Interval: 10 * time.Millisecond,
	})), 120, 5)

	// Hidden during first 5s.
	if strings.TrimSpace(app.Text()) != "" {
		t.Fatalf("expected streaming tip hidden before 5s, got:\n%s", app.Text())
	}

	// Visible once elapsed >= 5s.
	clock.Advance(6 * time.Second)
	waitForCondition(t, func() bool {
		return strings.Contains(app.Text(), "Use /grill-me before writing code.")
	}, "streaming tip after 5s")

	// Remains stable mid-turn on subsequent ticks without flickering.
	clock.Advance(10 * time.Second)
	time.Sleep(30 * time.Millisecond)

	if !strings.Contains(app.Text(), "Use /grill-me before writing code.") {
		t.Fatalf("expected streaming tip to remain stable mid-turn, got:\n%s", app.Text())
	}
}

func TestTipBarHiddenWhenDisabledSlotOpenOrWaitingPrompt(t *testing.T) {
	base := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	sel := tips.NewSelector(tips.WithCatalog([]tips.Tip{
		{ID: "only", Text: "Run /review for code reviews."},
	}))

	render := func(st *controller.Controller) string {
		return testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
			Now:      func() time.Time { return base },
			Selector: sel,
		})), 100, 5)
	}

	// Disabled via cli.tips=false.
	stDisabled := newTestController(t)
	stDisabled.App.Update(kites.Bind((*state.AppState).SetTipsEnabled, false))

	if out := render(stDisabled); strings.TrimSpace(out) != "" {
		t.Fatalf("expected tip hidden when TipsEnabled=false, got:\n%s", out)
	}

	// Hidden when a /command slot is open.
	stSlot := newTestController(t)
	stSlot.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "test-picker",
		Kind: state.SlotKindPicker,
	}))

	if out := render(stSlot); strings.TrimSpace(out) != "" {
		t.Fatalf("expected tip hidden when slot is open, got:\n%s", out)
	}

	// Hidden when waiting on permission/question/plan review prompt.
	stPrompt := newTestController(t)
	stPrompt.SetSession(&api.Session{
		ID:        "sess-prompt",
		UpdatedAt: base.Add(-2 * time.Hour),
	})
	stPrompt.FreezeTranscript()
	stPrompt.Stream.Set(func(s state.StreamState) state.StreamState {
		s.WaitingPermission = true
		s.Status = api.StatusWaitingPermission

		return s
	})

	if out := render(stPrompt); strings.TrimSpace(out) != "" {
		t.Fatalf("expected tip hidden while waiting on permission prompt, got:\n%s", out)
	}
}

func TestTipBarNoIdleNudgeWithoutActiveSession(t *testing.T) {
	base := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)

	t.Run("failed pre-session send does not arm idle tip", func(t *testing.T) {
		st := newTestController(t)
		st.Send("hello with no client")

		out := testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
			Now: func() time.Time { return base.Add(2 * time.Hour) },
		})), 120, 5)

		if strings.Contains(out, "/compact") || strings.Contains(out, "/clear") || strings.TrimSpace(out) != "" {
			t.Fatalf("expected no idle tip after failed pre-session send, got:\n%s", out)
		}
	})

	t.Run("frozen draft with Session nil hides idle tips even with timestamp", func(t *testing.T) {
		st := newTestController(t)
		st.FreezeTranscript()
		st.Session.Update(kites.Bind((*state.SessionState).SetLastActivityAt, base.Add(-2*time.Hour)))

		out := testutils.Render(t, controller.Provider(st, components.TipBar.Props(components.TipBarProps{
			Now: func() time.Time { return base },
		})), 120, 5)

		if strings.Contains(out, "/compact") || strings.Contains(out, "/clear") || strings.TrimSpace(out) != "" {
			t.Fatalf("expected no idle tip when Session is nil, got:\n%s", out)
		}
	})
}

func TestTipBarCopyNoticeLayoutAndAutoClear(t *testing.T) {
	if got := components.FormatCopyNotice("a"); got != "copied 1 char to clipboard" {
		t.Fatalf("FormatCopyNotice(single) = %q", got)
	}

	if got := components.FormatCopyNotice("héllo"); got != "copied 5 chars to clipboard" {
		t.Fatalf("FormatCopyNotice(multibyte) = %q", got)
	}

	sel := tips.NewSelector(
		tips.WithCatalog([]tips.Tip{
			{ID: "first", Text: "Run /review for a clean code review."},
		}),
		tips.WithRand(func(int) int { return 0 }),
	)

	// Alongside tip: tip stays on the left, copy notice aligns on the right.
	st := newTestController(t)
	st.App.Update(kites.Bind((*state.AppState).SetCopyNotice, components.FormatCopyNotice("hello world")))

	node := controller.Provider(st, components.TipBar.Props(components.TipBarProps{
		Selector:           sel,
		CopyNoticeDuration: 80 * time.Millisecond,
	}))

	app := testutils.NewApp(t, node, 80, 5)
	out := app.Text()

	lines := testutils.TrimmedLines(out)
	if len(lines) != 1 {
		t.Fatalf("expected single line with tip + copy notice, got:\n%s", out)
	}

	if !strings.Contains(lines[0], "┃ Tip: Run /review") ||
		!strings.HasSuffix(lines[0], "copied 11 chars to clipboard") {
		t.Fatalf("expected left tip and right-aligned copy notice, got %q", lines[0])
	}

	// Auto-clears after CopyNoticeDuration.
	waitForCondition(t, func() bool {
		return !strings.Contains(app.Text(), "copied 11 chars to clipboard")
	}, "copy notice auto-clear")

	// Still shows copy notice right-aligned when tips are disabled.
	stDisabled := newTestController(t)
	stDisabled.App.Update(kites.Bind((*state.AppState).SetTipsEnabled, false))
	stDisabled.App.Update(kites.Bind((*state.AppState).SetCopyNotice, components.FormatCopyNotice("abc")))

	disabledOut := testutils.Render(t, controller.Provider(stDisabled, components.TipBar.Props(components.TipBarProps{
		Selector: sel,
	})), 60, 5)

	disabledLines := testutils.TrimmedLines(disabledOut)
	if len(disabledLines) != 1 ||
		strings.Contains(disabledLines[0], "Tip:") ||
		!strings.HasSuffix(disabledLines[0], "copied 3 chars to clipboard") {
		t.Fatalf("expected notice-only right-aligned line when tips disabled, got:\n%s", disabledOut)
	}

	// On narrow terminals, copy notice takes priority over Tip:.
	narrowOut := testutils.Render(t, controller.Provider(stDisabled, components.TipBar.Props(components.TipBarProps{
		Selector: sel,
	})), 32, 5)

	if strings.Contains(narrowOut, "Tip:") || !strings.Contains(narrowOut, "copied 3 chars to clipboard") {
		t.Fatalf("expected narrow terminal to prioritize copy notice, got:\n%s", narrowOut)
	}
}
