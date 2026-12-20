package components

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

// statusBackend starts TerminalStatus on a mock backend whose capabilities
// advertise title, progress bar, and program status support, since the engine
// silently drops every one of those writes when the caps say otherwise.
func statusBackend(t *testing.T, st *controller.Controller) (*headless.Backend, *trail.Instance) {
	t.Helper()
	b := headless.NewWithCaps(80, 12, backend.Caps{
		Title:         true,
		Bell:          true,
		ProgressBar:   true,
		ProgramStatus: true,
		ProgramResume: true,
	})

	inst, err := trail.New(controller.Provider(st, TerminalStatus()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	return b, inst
}

// waitForStatus pumps frames until cond accepts the current program status or
// the deadline passes, then hands back the last status seen. Status writes
// land through macrotasks, which Frame drains, so pumping frames is how the
// test gives effects time to run.
func waitForStatus(
	b *headless.Backend,
	inst *trail.Instance,
	cond func(*term.ProgramStatus) bool,
) *term.ProgramStatus {
	var last *term.ProgramStatus
	testutil.WaitUntil(time.Second, func() bool {
		inst.Frame()
		last = b.CurrentProgramStatus()

		return cond(last)
	})

	return last
}

func TestTerminalTitleText(t *testing.T) {
	tests := []struct {
		name      string
		title     string
		workspace string
		want      string
	}{
		{
			"session title wins",
			"Fix the flaky status line test",
			"/workspace/tasksmith",
			"Fix the flaky status line test",
		},
		{"workspace basename fallback", "", "/workspace/tasksmith", "tasksmith"},
		{"control characters collapse", "bad\n\ttitle\b", "/w", "bad title"},
		{"empty everything", "", "", "TaskSmith"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalTitleText(tc.title, tc.workspace); got != tc.want {
				t.Errorf("terminalTitleText(%q, %q) = %q, want %q", tc.title, tc.workspace, got, tc.want)
			}
		})
	}
}

func TestTerminalTitleTruncatesLongSessionTitle(t *testing.T) {
	got := terminalTitleText(strings.Repeat("x", 200), "/w")
	if len(got) > terminalTitleMaxCells+len("…") {
		t.Fatalf("title not truncated to the cell budget: %d bytes: %q", len(got), got)
	}

	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated title should end with the ellipsis, got %q", got)
	}
}

func TestTerminalStatusIdleWritesTitleAndIdleRecord(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/workspace/tasksmith")

	b, inst := statusBackend(t, st)

	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

	if got := b.Title(); got != "tasksmith" {
		t.Errorf("expected workspace title, got %q", got)
	}

	ps := b.CurrentProgramStatus()
	if ps == nil {
		t.Fatalf("expected an idle program status record, got none\noutput: %q", b.Output.String())
	}

	if ps.State != term.ProgramStateIdle || ps.App != "tasksmith" {
		t.Errorf("expected idle record for app tasksmith, got %+v", ps)
	}

	if !strings.Contains(b.Output.String(), "\x1b]9;4;0\x07") {
		t.Errorf("expected a hidden progress bar write, got output %q", b.Output.String())
	}
}

func TestTerminalStatusResumeFollowsSessionAndWorkspace(t *testing.T) {
	st := testStore(t)

	workspace := t.TempDir()
	uistate.SetHeaderMeta(st.App, "", "  "+workspace+"/./  ")
	b, inst := statusBackend(t, st)

	assertResume := func(id, dir string) {
		t.Helper()
		inst.Frame()

		got := b.CurrentProgramResume()
		if id == "" {
			if got != nil {
				t.Fatalf("draft resume = %+v, want nil", got)
			}

			return
		}

		args := []string{"tasksmith", "--session", id}
		if got == nil || !slices.Equal(got.Args, args) || got.Dir != dir {
			t.Fatalf("resume = %+v, want args %q and dir %q", got, args, dir)
		}
	}

	assertResume("", "")
	st.SetSession(&api.Session{ID: "first"})
	assertResume("first", workspace)

	writes := strings.Count(b.Output.String(), "\x1b]7577;")
	st.SetSession(&api.Session{ID: "first", Title: "Updated Title", Activity: "Editing files"})
	inst.Frame()

	if got := strings.Count(b.Output.String(), "\x1b]7577;"); got != writes {
		t.Fatalf("unrelated session metadata update re-emitted OSC 7577: got %d writes, want %d", got, writes)
	}

	st.SetSession(&api.Session{ID: "second"})
	assertResume("second", workspace)
	uistate.SetHeaderMeta(st.App, "", "relative/workspace")
	assertResume("second", "")
	st.ResetSession()
	assertResume("", "")
}

func TestTerminalStatusWorkingWhileStreaming(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")
	st.SetSession(&api.Session{ID: "s-1", Activity: "Reading\n\tfiles\x07 in internal/"})
	b, inst := statusBackend(t, st)

	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "Working on it"}}},
		},
	})

	ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateWorking
	})
	if ps == nil || ps.State != term.ProgramStateWorking {
		t.Fatalf("expected working program status while streaming, got %+v", ps)
	}

	if ps.Message != "Reading files in internal/" {
		t.Errorf("activity message should be sanitized onto one line, got %q", ps.Message)
	}

	if !strings.Contains(b.Output.String(), "\x1b]9;4;3\x07") {
		t.Errorf("expected indeterminate progress bar write, got output %q", b.Output.String())
	}
}

func TestTerminalStatusBlockedOnPermission(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")
	b, inst := statusBackend(t, st)

	st.ApplyEvent(api.Event{
		Type: api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{Permissions: []api.PermissionRequest{
			{
				ID:         "p1",
				ToolCallID: "t1",
				ToolName:   "bash",
				Action:     api.ActionExec,
				Safety:     api.SafetyUnsafe,
				Summary:    "run rm",
			},
		}},
	})

	ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateBlocked
	})
	if ps == nil || ps.State != term.ProgramStateBlocked {
		t.Fatalf("expected blocked program status, got %+v", ps)
	}

	if ps.Kind != term.ProgramStatusKindPermission {
		t.Errorf("expected blocked kind permission, got %q", ps.Kind)
	}

	if !strings.Contains(b.Output.String(), "\x1b]9;4;4;0\x07") {
		t.Errorf("expected paused progress bar write, got output %q", b.Output.String())
	}
}

func TestTerminalStatusBlockedOnAuthDuringOnboarding(t *testing.T) {
	st := testStore(t)

	st.StartOnboarding("/workspace/tasksmith", api.WorkspaceStatus{NeedsOnboarding: true}, false)

	b, inst := statusBackend(t, st)

	ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateBlocked
	})
	if ps == nil || ps.State != term.ProgramStateBlocked {
		t.Fatalf("expected blocked program status during onboarding, got %+v", ps)
	}

	if ps.Kind != term.ProgramStatusKindAuth {
		t.Errorf("expected blocked kind auth, got %q", ps.Kind)
	}
}

func TestTerminalStatusDoneAfterTurnCompletes(t *testing.T) {
	st := testStore(t)

	prevHold := statusHold
	statusHold = 40 * time.Millisecond
	t.Cleanup(func() { statusHold = prevHold })

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")
	b, inst := statusBackend(t, st)

	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "done"}}},
		},
	})

	if ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateWorking
	}); ps == nil {
		t.Fatalf("expected working status before completion, got %+v", ps)
	}

	st.ApplyEvent(api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{}})

	ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateDone
	})
	if ps == nil || ps.State != term.ProgramStateDone {
		t.Fatalf("expected done program status after completion, got %+v", ps)
	}

	ps = waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateIdle
	})
	if ps == nil || ps.State != term.ProgramStateIdle {
		t.Fatalf("expected the done hold to expire back to idle, got %+v", ps)
	}
}

func TestTerminalStatusErrorAfterTurnFails(t *testing.T) {
	st := testStore(t)

	prevHold := statusHold
	statusHold = 40 * time.Millisecond
	t.Cleanup(func() { statusHold = prevHold })

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")
	b, inst := statusBackend(t, st)

	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "partial"}}},
		},
	})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateWorking
	})

	st.ApplyEvent(api.Event{Type: api.EventError, Payload: api.ErrorEvent{Error: "provider exploded"}})

	ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateError
	})
	if ps == nil || ps.State != term.ProgramStateError {
		t.Fatalf("expected error program status after a failed turn, got %+v", ps)
	}

	if !strings.Contains(b.Output.String(), "\x1b]9;4;2;0\x07") {
		t.Errorf("expected error progress bar write, got output %q", b.Output.String())
	}

	ps = waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateIdle
	})
	if ps == nil || ps.State != term.ProgramStateIdle {
		t.Fatalf("expected the error hold to expire back to idle, got %+v", ps)
	}
}

func TestTerminalStatusTitleFollowsSessionTitle(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/workspace/tasksmith")
	b, inst := statusBackend(t, st)

	st.SetSession(&api.Session{ID: "s-1", Title: "Refactor the gateway"})
	inst.Frame()

	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

	if got := b.Title(); got != "Refactor the gateway" {
		t.Errorf("expected title to follow the session title, got %q", got)
	}
}

func TestTerminalStatusUnsupportedTerminalsSeeNoWrites(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")

	b := headless.New(80, 12)

	inst, err := trail.New(controller.Provider(st, TerminalStatus()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "hi"}}},
		},
	})
	inst.Frame()

	if out := b.Output.String(); strings.Contains(out, "\x1b]2;") || strings.Contains(out, "\x1b]9;4;") {
		t.Errorf("capability-gated writes leaked on a terminal without caps: %q", out)
	}
}

func TestTerminalStatusReportsAfterSupportProbe(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")

	// A terminal that has not answered the Program Status probe yet: the
	// engine drops OSC 7501 writes until the confirmation event arrives.
	b := headless.NewWithCaps(80, 12, backend.Caps{Title: true, ProgressBar: true})

	inst, err := trail.New(controller.Provider(st, TerminalStatus()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	if ps := b.CurrentProgramStatus(); ps != nil {
		t.Fatalf("no program status should be written before support is confirmed, got %+v", ps)
	}

	inst.App().ProcessRawEvent(&backend.RawProgramStatusSupportEvent{})
	ps := waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

	if ps == nil || ps.State != term.ProgramStateIdle {
		t.Fatalf("expected the idle record to be re-reported after the support probe, got %+v", ps)
	}
}

func TestTerminalStatusClearsOnEngineStop(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")

	b, inst := statusBackend(t, st)
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

	if b.Title() == "" {
		t.Fatalf("expected a title before exit")
	}

	inst.App().Stop()

	if got := b.Title(); got != "" {
		t.Errorf("expected the title to be cleared on exit, got %q", got)
	}

	if ps := b.CurrentProgramStatus(); ps != nil {
		t.Errorf("expected the program status to be cleared on exit, got %+v", ps)
	}

	out := b.Output.String()
	if !strings.Contains(out, "\x1b]2;\x07") {
		t.Errorf("expected an empty-title write on exit, output ends %q", out[max(0, len(out)-80):])
	}
}

// countBells counts standalone BEL bytes while skipping BEL terminators inside
// OSC escape sequences (ESC ] ... BEL or ESC \).
func countBells(out string) int {
	bells := 0

	for i := 0; i < len(out); i++ {
		if out[i] == '\x1b' && i+1 < len(out) && out[i+1] == ']' {
			for i += 2; i < len(out); i++ {
				if out[i] == '\x07' {
					break
				}

				if out[i] == '\x1b' && i+1 < len(out) && out[i+1] == '\\' {
					i++
					break
				}
			}

			continue
		}

		if out[i] == '\x07' {
			bells++
		}
	}

	return bells
}

func TestTerminalStatusRingsBellOnlyWhenUnfocused(t *testing.T) {
	st := testStore(t)

	prevHold := statusHold
	statusHold = 40 * time.Millisecond
	t.Cleanup(func() { statusHold = prevHold })

	uistate.SetHeaderMeta(st.App, "1.2.3", "/workspace/tasksmith")
	b, inst := statusBackend(t, st)
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

	// Completing a turn while focused must not ring the bell.
	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "hi"}}},
		},
	})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateWorking
	})
	st.ApplyEvent(api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{}})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateDone
	})

	if got := countBells(b.Output.String()); got != 0 {
		t.Fatalf("expected no bell while focused, got %d", got)
	}

	// Losing focus while already in done must not retroactively ring.
	inst.App().ProcessRawEvent(&backend.RawFocusEvent{Focused: false})
	inst.Frame()

	if got := countBells(b.Output.String()); got != 0 {
		t.Fatalf("expected no bell merely from losing focus, got %d", got)
	}

	// Entering blocked while unfocused rings once.
	st.ApplyEvent(api.Event{
		Type: api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{Permissions: []api.PermissionRequest{
			{
				ID:         "p1",
				ToolCallID: "t1",
				ToolName:   "bash",
				Action:     api.ActionExec,
				Safety:     api.SafetyUnsafe,
				Summary:    "run ls",
			},
		}},
	})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateBlocked
	})

	if got := countBells(b.Output.String()); got != 1 {
		t.Fatalf("expected 1 bell on blocked transition while unfocused, got %d", got)
	}

	// Metadata updates while staying blocked must not ring again.
	st.SetSession(&api.Session{ID: "s-1", Title: "Updated title"})
	inst.Frame()

	if got := countBells(b.Output.String()); got != 1 {
		t.Fatalf("expected no duplicate bell while still blocked, got %d", got)
	}

	// A failed turn while unfocused rings again.
	st.ApplyEvent(api.Event{Type: api.EventError, Payload: api.ErrorEvent{Error: "boom"}})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateError
	})

	if got := countBells(b.Output.String()); got != 2 {
		t.Fatalf("expected 2 bells after error transition while unfocused, got %d", got)
	}

	// Wait for the error hold to settle back to idle.
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateIdle
	})

	// Completing a turn while unfocused rings once.
	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-done", Content: []api.Block{{Type: api.BlockText, Text: "finished"}}},
		},
	})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateWorking
	})
	st.ApplyEvent(api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{}})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateDone
	})

	if got := countBells(b.Output.String()); got != 3 {
		t.Fatalf("expected 3 bells after done transition while unfocused, got %d", got)
	}

	// Refocusing suppresses bells on subsequent transitions.
	inst.App().ProcessRawEvent(&backend.RawFocusEvent{Focused: true})
	inst.Frame()

	st.ApplyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			Chunk: api.Chunk{ID: "asst-2", Content: []api.Block{{Type: api.BlockText, Text: "again"}}},
		},
	})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateWorking
	})
	st.ApplyEvent(api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{}})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateDone
	})

	if got := countBells(b.Output.String()); got != 3 {
		t.Fatalf("expected no bell after refocusing, got %d", got)
	}
}

func TestTerminalStatusBellSkippedWithoutCap(t *testing.T) {
	st := testStore(t)

	uistate.SetHeaderMeta(st.App, "1.2.3", "/w")

	b := headless.NewWithCaps(80, 12, backend.Caps{
		Title:         true,
		ProgressBar:   true,
		ProgramStatus: true,
	})

	inst, err := trail.New(controller.Provider(st, TerminalStatus()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	inst.App().ProcessRawEvent(&backend.RawFocusEvent{Focused: false})
	inst.Frame()

	st.ApplyEvent(api.Event{
		Type: api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{Permissions: []api.PermissionRequest{
			{
				ID:         "p1",
				ToolCallID: "t1",
				ToolName:   "bash",
				Action:     api.ActionExec,
				Safety:     api.SafetyUnsafe,
				Summary:    "run ls",
			},
		}},
	})
	waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
		return ps != nil && ps.State == term.ProgramStateBlocked
	})

	if got := countBells(b.Output.String()); got != 0 {
		t.Fatalf("expected no bell when Caps.Bell is false, got %d", got)
	}
}

func TestTerminalStatusBellModes(t *testing.T) {
	t.Run("always rings while focused", func(t *testing.T) {
		st := testStore(t)
		st.App.Update(func(s *uistate.AppState) { s.SetBellMode(string(api.BellModeAlways)) })

		uistate.SetHeaderMeta(st.App, "1.2.3", "/w")
		b, inst := statusBackend(t, st)
		waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

		st.ApplyEvent(api.Event{
			Type: api.EventChunk,
			Payload: api.ChunkEvent{
				Chunk: api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "done"}}},
			},
		})
		waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
			return ps != nil && ps.State == term.ProgramStateWorking
		})
		st.ApplyEvent(api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{}})
		waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
			return ps != nil && ps.State == term.ProgramStateDone
		})

		if got := countBells(b.Output.String()); got != 1 {
			t.Fatalf("expected 1 bell with cli.bell=always while focused, got %d", got)
		}
	})

	t.Run("off suppresses while unfocused", func(t *testing.T) {
		st := testStore(t)
		st.App.Update(func(s *uistate.AppState) { s.SetBellMode(string(api.BellModeOff)) })

		uistate.SetHeaderMeta(st.App, "1.2.3", "/w")
		b, inst := statusBackend(t, st)
		waitForStatus(b, inst, func(ps *term.ProgramStatus) bool { return ps != nil })

		inst.App().ProcessRawEvent(&backend.RawFocusEvent{Focused: false})
		inst.Frame()

		st.ApplyEvent(api.Event{
			Type: api.EventPermissionRequested,
			Payload: api.PermissionRequestedEvent{Permissions: []api.PermissionRequest{
				{
					ID:         "p1",
					ToolCallID: "t1",
					ToolName:   "bash",
					Action:     api.ActionExec,
					Safety:     api.SafetyUnsafe,
					Summary:    "run ls",
				},
			}},
		})
		waitForStatus(b, inst, func(ps *term.ProgramStatus) bool {
			return ps != nil && ps.State == term.ProgramStateBlocked
		})

		if got := countBells(b.Output.String()); got != 0 {
			t.Fatalf("expected 0 bells with cli.bell=off while unfocused, got %d", got)
		}
	})
}
