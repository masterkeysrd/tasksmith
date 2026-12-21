package components

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func createComposerInstance(
	t *testing.T,
	st *controller.Controller,
	props ComposerProps,
	opts ...trail.Option,
) (*trail.Instance, *headless.Backend) {
	t.Helper()
	b := headless.New(80, 24)
	qc := wind.NewClient()
	app := kx.FC("TestApp", func(_ kx.NoProps) kx.Node {
		return wind.Provider(wind.ProviderProps{Client: qc}, Composer.Props(props))
	})

	inst, err := trail.New(controller.Provider(st, app()), append([]trail.Option{trail.WithBackend(b)}, opts...)...)
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	return inst, b
}

func typeText(inst *trail.Instance, text string) {
	for _, r := range text {
		inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: r, Text: string(r)})
	}
	inst.Frame()
}

func pressKey(inst *trail.Instance, code rune, mod key.Mod) {
	inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: code, Mod: mod})
	inst.Frame()
}

func TestComposerEnterSubmitsAndClears(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	var submitted string
	inst, b := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, _ []api.Attachment) {
			submitted = text
		},
	})

	typeText(inst, "hello world")

	if !strings.Contains(testutils.SurfaceText(b), "> hello world") {
		t.Fatalf("expected typed text on surface, got:\n%s", testutils.SurfaceText(b))
	}

	pressKey(inst, key.KeyEnter, 0)

	if submitted != "hello world" {
		t.Fatalf("expected submitted 'hello world', got %q", submitted)
	}

	if strings.Contains(testutils.SurfaceText(b), "hello world") {
		t.Fatalf("expected input to be cleared after submit, got:\n%s", testutils.SurfaceText(b))
	}
}

func TestComposerShiftEnterInsertsNewline(t *testing.T) {
	st := testStore(t)

	var submitted string
	inst, b := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, _ []api.Attachment) {
			submitted = text
		},
	})

	typeText(inst, "line 1")
	pressKey(inst, key.KeyEnter, key.ModShift)
	typeText(inst, "line 2")

	if submitted != "" {
		t.Fatalf("shift+enter should not submit, got %q", submitted)
	}

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "line 1") || !strings.Contains(out, "line 2") {
		t.Fatalf("expected multiline input on surface, got:\n%s", out)
	}
}

func TestComposerHistoryNavigation(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	var submitted []string
	inst, b := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, _ []api.Attachment) {
			submitted = append(submitted, text)
		},
	})

	// Submit two commands
	typeText(inst, "cmd 1")
	pressKey(inst, key.KeyEnter, 0)

	typeText(inst, "cmd 2")
	pressKey(inst, key.KeyEnter, 0)

	if len(submitted) != 2 {
		t.Fatalf("expected 2 submissions, got %v", submitted)
	}

	// Type an unsent draft
	typeText(inst, "unsent draft")

	// Press Up -> should show "cmd 2"
	pressKey(inst, key.KeyUp, 0)

	if !strings.Contains(testutils.SurfaceText(b), "> cmd 2") {
		t.Fatalf("expected 'cmd 2' on Up, got:\n%s", testutils.SurfaceText(b))
	}

	// Press Up -> should show "cmd 1"
	pressKey(inst, key.KeyUp, 0)

	if !strings.Contains(testutils.SurfaceText(b), "> cmd 1") {
		t.Fatalf("expected 'cmd 1' on second Up, got:\n%s", testutils.SurfaceText(b))
	}

	// Press Down -> should show "cmd 2"
	pressKey(inst, key.KeyDown, 0)

	if !strings.Contains(testutils.SurfaceText(b), "> cmd 2") {
		t.Fatalf("expected 'cmd 2' on Down, got:\n%s", testutils.SurfaceText(b))
	}

	// Press Down -> should restore "unsent draft"
	pressKey(inst, key.KeyDown, 0)

	if !strings.Contains(testutils.SurfaceText(b), "> unsent draft") {
		t.Fatalf("expected 'unsent draft' restored, got:\n%s", testutils.SurfaceText(b))
	}
}

func TestComposerShiftTabCyclesMode(t *testing.T) {
	st := testStore(t)

	// 1. Default cycling via controller.CycleMode
	inst, _ := createComposerInstance(t, st, ComposerProps{})

	if st.Session.Get().Config.Mode != api.ModeDefault {
		t.Fatalf("expected initial ModeDefault, got %q", st.Session.Get().Config.Mode)
	}

	pressKey(inst, key.KeyTab, key.ModShift)

	if st.Session.Get().Config.Mode != api.ModeAcceptEdits {
		t.Fatalf("expected ModeAcceptEdits after Shift+Tab, got %q", st.Session.Get().Config.Mode)
	}

	pressKey(inst, key.KeyTab, key.ModShift)

	if st.Session.Get().Config.Mode != api.ModePlan {
		t.Fatalf("expected ModePlan after Shift+Tab, got %q", st.Session.Get().Config.Mode)
	}

	// 2. Custom OnCycleMode override
	customCalled := false
	inst2, _ := createComposerInstance(t, st, ComposerProps{
		OnCycleMode: func() {
			customCalled = true
		},
	})
	pressKey(inst2, key.KeyTab, key.ModShift)

	if !customCalled {
		t.Fatal("expected custom OnCycleMode to be called")
	}
}

func TestComposerEscCancels(t *testing.T) {
	st := testStore(t)

	canceled := false
	inst, _ := createComposerInstance(t, st, ComposerProps{
		OnCancel: func() {
			canceled = true
		},
	})

	pressKey(inst, key.KeyEsc, 0)

	if !canceled {
		t.Fatal("expected OnCancel to be called on Esc")
	}
}

func TestComposerHidesWhenSlotEnqueuedAndRestoresDraft(t *testing.T) {
	st := testStore(t)

	inst, b := createComposerInstance(t, st, ComposerProps{})

	// Type draft
	typeText(inst, "preserve this draft")

	if !strings.Contains(testutils.SurfaceText(b), "> preserve this draft") {
		t.Fatalf("expected draft on surface, got:\n%s", testutils.SurfaceText(b))
	}

	// Enqueue a slot item that hides the composer (e.g. Permission)
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "perm-1",
		Kind: state.SlotKindPermission,
		Data: "permission data",
	}))
	inst.Frame()

	// Composer should now be hidden (DisplayNone)
	if strings.Contains(testutils.SurfaceText(b), "preserve this draft") {
		t.Fatalf("expected composer to be hidden when slot active, got:\n%s", testutils.SurfaceText(b))
	}

	// Dequeue slot -> Composer should reappear with draft intact
	st.Slot.Update((*state.SlotState).Dequeue)
	inst.Frame()

	if !strings.Contains(testutils.SurfaceText(b), "> preserve this draft") {
		t.Fatalf("expected preserved draft after slot dequeue, got:\n%s", testutils.SurfaceText(b))
	}
}

func TestComposerCtrlCClearsDraft(t *testing.T) {
	st := testStore(t)

	inst, b := createComposerInstance(t, st, ComposerProps{})

	typeText(inst, "abandon this draft")

	if !strings.Contains(testutils.SurfaceText(b), "> abandon this draft") {
		t.Fatalf("expected draft on surface, got:\n%s", testutils.SurfaceText(b))
	}

	// Set CtrlCPending -> clears draft
	st.App.Update(kites.Bind((*state.AppState).SetCtrlCPending, true))
	inst.Frame()

	if strings.Contains(testutils.SurfaceText(b), "abandon this draft") {
		t.Fatalf("expected draft to be cleared on CtrlCPending, got:\n%s", testutils.SurfaceText(b))
	}
}

func TestComposerHistoryPersistsToDisk(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	// Instance 1: submit a prompt which is persisted to disk.
	var submitted []string
	inst1, _ := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, _ []api.Attachment) { submitted = append(submitted, text) },
	})
	typeText(inst1, "persisted prompt")
	pressKey(inst1, key.KeyEnter, 0)

	if len(submitted) != 1 || submitted[0] != "persisted prompt" {
		t.Fatalf("expected submission, got %v", submitted)
	}
	inst1.Unmount()

	// Instance 2: should load "persisted prompt" from disk on mount.
	inst2, b2 := createComposerInstance(t, st, ComposerProps{})
	pressKey(inst2, key.KeyUp, 0)

	if !strings.Contains(testutils.SurfaceText(b2), "persisted prompt") {
		t.Fatalf("expected 'persisted prompt' in new instance, got:\n%s", testutils.SurfaceText(b2))
	}
}

func TestComposerHistoryMultiLineRoundTrip(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	// Instance 1: submit a multi-line prompt via Shift+Enter.
	var submitted string
	inst1, _ := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, _ []api.Attachment) { submitted = text },
	})
	typeText(inst1, "first line")
	pressKey(inst1, key.KeyEnter, key.ModShift)
	typeText(inst1, "second line")
	pressKey(inst1, key.KeyEnter, 0)

	if submitted != "first line\nsecond line" {
		t.Fatalf("expected multi-line submission, got %q", submitted)
	}
	inst1.Unmount()

	// Instance 2: navigate to find the multi-line prompt intact.
	inst2, b2 := createComposerInstance(t, st, ComposerProps{})
	pressKey(inst2, key.KeyUp, 0)

	out := testutils.SurfaceText(b2)
	if !strings.Contains(out, "first line") || !strings.Contains(out, "second line") {
		t.Fatalf("expected multi-line prompt in new instance, got:\n%s", out)
	}
}

func TestComposerHistoryDeduplication(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	// Submit "hello" in instance 1.
	inst1, _ := createComposerInstance(t, st, ComposerProps{})
	typeText(inst1, "hello")
	pressKey(inst1, key.KeyEnter, 0)
	inst1.Unmount()

	// Instance 2 loads "hello" from disk; submitting "hello" again should be deduped.
	inst2, _ := createComposerInstance(t, st, ComposerProps{})
	typeText(inst2, "hello")
	pressKey(inst2, key.KeyEnter, 0)
	inst2.Unmount()

	// Verify only one entry on disk.
	entries := loadHistoryFromFile()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry after dedup, got %d: %v", len(entries), entries)
	}

	if entries[0].Text != "hello" {
		t.Fatalf("expected 'hello', got %q", entries[0].Text)
	}
}

func TestComposerDeletedImageDoesNotReattach(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	cb := &staticMapClipboard{items: map[string][]byte{"image/png": {0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1}}}
	inst, b := createComposerInstance(t, st, ComposerProps{}, trail.WithAppOptions(term.Options{Clipboard: cb}))
	pressKey(inst, 'v', key.ModCtrl)
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(testutils.SurfaceText(b), "Image #1 ·") {
		if time.Now().After(deadline) {
			t.Fatal("image pill did not render")
		}
		inst.Frame()
	}

	if n := st.StagedClipboardBytes(); n != len(cb.items["image/png"]) {
		t.Fatalf("staged %d bytes after paste", n)
	}
	pressKey(inst, key.KeyBackspace, 0)
	pressKey(inst, key.KeyBackspace, 0)

	if n := st.StagedClipboardBytes(); n != 0 {
		t.Fatalf("retained %d bytes after pill deletion", n)
	}
	typeText(inst, "]")

	if out := testutils.SurfaceText(b); !strings.Contains(out, "[Image #1]") || strings.Contains(out, "Image #1 ·") {
		t.Fatalf("typing the deleted label restored the pill:\n%s", out)
	}
}

func TestConcurrentHistoryCompaction(t *testing.T) {
	coretestutils.SetupXDG(t, "tasksmith")

	seed := make([]HistoryEntry, maxHistoryEntries)
	for i := range seed {
		seed[i].Text = fmt.Sprintf("seed-%d", i)
	}

	if err := persistHistory(seed); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 2)

	for writer := range 2 {
		go func() {
			for i := range 8 {
				if _, err := appendHistory(HistoryEntry{Text: fmt.Sprintf("%d:%d", writer, i)}); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}

	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}

	path, err := xdg.HistoryFilePath("repl.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if n := strings.Count(string(data), "\n"); n != maxHistoryEntries {
		t.Fatalf("persisted %d lines, want %d", n, maxHistoryEntries)
	}

	entries := loadHistoryFromFile()
	if entries[0].Text != "seed-16" {
		t.Fatalf("oldest entry: %q", entries[0].Text)
	}

	for writer := range 2 {
		n := 0
		for _, e := range entries[maxHistoryEntries-16:] {
			if e.Text == fmt.Sprintf("%d:%d", writer, n) {
				n++
			}
		}

		if n != 8 {
			t.Fatalf("writer %d: retained %d ordered entries", writer, n)
		}
	}
}

func TestComposerHistoryCap500(t *testing.T) {
	coretestutils.SetupXDG(t, "tasksmith")

	// Write 600 entries directly, then verify loadHistoryFromFile caps at 500.
	entries := make([]HistoryEntry, 0, 600)
	for i := range 600 {
		entries = append(entries, HistoryEntry{Text: fmt.Sprintf("entry-%d", i)})
	}

	if err := persistHistory(entries); err != nil {
		t.Fatalf("persistHistory: %v", err)
	}

	loaded := loadHistoryFromFile()
	if len(loaded) != 500 {
		t.Fatalf("expected 500 entries after cap, got %d", len(loaded))
	}
	// The most recent 500 are entries[100:600].
	if loaded[0].Text != "entry-100" {
		t.Fatalf("expected first entry to be 'entry-100', got %q", loaded[0].Text)
	}

	if loaded[499].Text != "entry-599" {
		t.Fatalf("expected last entry to be 'entry-599', got %q", loaded[499].Text)
	}
}

func TestComposerBashModeActivationAndCancellation(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	inst, b := createComposerInstance(t, st, ComposerProps{})

	// Initially, prompt is ">" and hint is DefaultHint.
	if !strings.Contains(testutils.SurfaceText(b), ">") {
		t.Fatalf("expected initial prompt '>', got:\n%s", testutils.SurfaceText(b))
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint %q, got %q", state.DefaultHint, st.App.Get().Hint)
	}

	// 1. Press '!' on empty draft -> activates bash mode.
	typeText(inst, "!")

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "!") {
		t.Fatalf("expected prompt '!' in bash mode, got:\n%s", out)
	}

	if strings.Contains(out, "! !") {
		t.Fatalf("expected draft to remain empty in bash mode, got:\n%s", out)
	}

	if st.App.Get().Hint != BashModeHint {
		t.Fatalf("expected hint %q in bash mode, got %q", BashModeHint, st.App.Get().Hint)
	}

	// 2. Press backspace on empty draft in bash mode -> exits bash mode.
	pressKey(inst, key.KeyBackspace, 0)

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, ">") {
		t.Fatalf("expected prompt restored to '>', got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint restored to %q, got %q", state.DefaultHint, st.App.Get().Hint)
	}

	// 3. Reactivate with '!' and cancel with esc.
	typeText(inst, "!")

	if st.App.Get().Hint != BashModeHint {
		t.Fatalf("expected hint %q after reactivating bash mode, got %q", BashModeHint, st.App.Get().Hint)
	}
	pressKey(inst, key.KeyEscape, 0)

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, ">") {
		t.Fatalf("expected prompt restored to '>' after esc, got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint restored to %q after esc, got %q", state.DefaultHint, st.App.Get().Hint)
	}
}

func TestComposerBashModeSubmitAndHistory(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	var submitted string
	inst, b := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, _ []api.Attachment) {
			submitted = text
		},
	})

	// Activate bash mode and type command
	typeText(inst, "!")
	typeText(inst, "git status")

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "! git status") {
		t.Fatalf("expected '! git status' on surface in bash mode, got:\n%s", out)
	}

	// Submit via enter
	pressKey(inst, key.KeyEnter, 0)

	if submitted != "!git status" {
		t.Fatalf("expected submitted '!git status', got %q", submitted)
	}

	// Exits bash mode and restores prompt and default hint
	out = testutils.SurfaceText(b)
	if strings.Contains(out, "git status") {
		t.Fatalf("expected input cleared after submit, got:\n%s", out)
	}

	if !strings.Contains(out, ">") {
		t.Fatalf("expected prompt restored to '>', got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint restored to %q, got %q", state.DefaultHint, st.App.Get().Hint)
	}

	// Up arrow should recall "!git status" and put composer back in bash mode
	pressKey(inst, key.KeyUp, 0)

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "! git status") {
		t.Fatalf("expected recalled '! git status' on Up, got:\n%s", out)
	}

	if st.App.Get().Hint != BashModeHint {
		t.Fatalf("expected hint %q when recalling bash command, got %q", BashModeHint, st.App.Get().Hint)
	}
}

func TestComposerHistoryPositionIndicator(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	if err := persistHistory([]HistoryEntry{{Text: "cmd 1"}, {Text: "cmd 2"}}); err != nil {
		t.Fatalf("persistHistory: %v", err)
	}

	inst, b := createComposerInstance(t, st, ComposerProps{})

	// Before browsing, no indicator and the default hint.
	if out := testutils.SurfaceText(b); strings.Contains(out, "history (") {
		t.Fatalf("expected no indicator before browsing, got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint %q, got %q", state.DefaultHint, st.App.Get().Hint)
	}

	// First Up recalls the most recent entry with its position.
	pressKey(inst, key.KeyUp, 0)

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "cmd 2") || !strings.Contains(out, "history (2/2)") {
		t.Fatalf("expected 'cmd 2' with indicator (2/2), got:\n%s", out)
	}

	if !strings.Contains(out, "───── history (2/2) ─────") {
		t.Fatalf("expected rule-style indicator, got:\n%s", out)
	}

	if st.App.Get().Hint != HistoryModeHint {
		t.Fatalf("expected hint %q while browsing, got %q", HistoryModeHint, st.App.Get().Hint)
	}

	// Second Up moves to the oldest entry.
	pressKey(inst, key.KeyUp, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "history (1/2)") {
		t.Fatalf("expected indicator (1/2), got:\n%s", out)
	}

	// Down back to the newest, then Down past the end exits browsing.
	pressKey(inst, key.KeyDown, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "history (2/2)") {
		t.Fatalf("expected indicator (2/2) after Down, got:\n%s", out)
	}
	pressKey(inst, key.KeyDown, 0)

	if out := testutils.SurfaceText(b); strings.Contains(out, "history (") {
		t.Fatalf("expected indicator gone after leaving history, got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint restored to %q, got %q", state.DefaultHint, st.App.Get().Hint)
	}
}

func TestComposerHistoryBrowsingSuppressesAutocomplete(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	// Seed history with entries that would trigger the "@" autocomplete source.
	if err := persistHistory([]HistoryEntry{{Text: "@alpha"}, {Text: "@apex"}}); err != nil {
		t.Fatalf("persistHistory: %v", err)
	}

	engine := autocomplete.New()
	if err := engine.Register(autocomplete.Source{
		Name:    "refs",
		Trigger: "@",
		Complete: autocomplete.Static(
			autocomplete.Candidate{Value: "alpha"},
			autocomplete.Candidate{Value: "alpine"},
			autocomplete.Candidate{Value: "apex"},
		),
	}); err != nil {
		t.Fatal(err)
	}

	var submitted string
	inst, b := createComposerInstance(t, st, ComposerProps{
		Autocomplete: engine,
		OnSubmit:     func(text string, _ []api.Attachment) { submitted = text },
	})

	// Navigate to "@apex": the popup must not steal navigation.
	pressKey(inst, key.KeyUp, 0)
	waitForAutocomplete(t, inst, func() bool {
		out := testutils.SurfaceText(b)
		return strings.Contains(out, "@apex") && strings.Contains(out, "history (2/2)")
	}, "recalled '@apex' with indicator")

	// Give any (incorrectly) triggered completion query time to render.
	for range 10 {
		inst.Frame()
	}

	if out := testutils.SurfaceText(b); strings.Contains(out, "Keyboard:") || strings.Contains(out, "alpine") {
		t.Fatalf("expected autocomplete suppressed while browsing history, got:\n%s", out)
	}

	// Up continues history navigation instead of moving the popup selection.
	pressKey(inst, key.KeyUp, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "history (1/2)") || !strings.Contains(out, "@alpha") {
		t.Fatalf("expected '@alpha' with indicator (1/2), got:\n%s", out)
	}

	// Enter submits the recalled entry rather than accepting a completion.
	pressKey(inst, key.KeyEnter, 0)

	if submitted != "@alpha" {
		t.Fatalf("expected submitted '@alpha', got %q", submitted)
	}
}

func TestComposerHistoryEscRestoresDraft(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	if err := persistHistory([]HistoryEntry{{Text: "cmd 1"}}); err != nil {
		t.Fatalf("persistHistory: %v", err)
	}

	inst, b := createComposerInstance(t, st, ComposerProps{})

	typeText(inst, "wip draft")
	pressKey(inst, key.KeyUp, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "cmd 1") {
		t.Fatalf("expected recalled 'cmd 1', got:\n%s", out)
	}

	// Esc abandons browsing and restores the pre-navigation draft.
	pressKey(inst, key.KeyEsc, 0)

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "wip draft") {
		t.Fatalf("expected draft 'wip draft' restored, got:\n%s", out)
	}

	if strings.Contains(out, "history (") {
		t.Fatalf("expected indicator gone after esc, got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint restored to %q, got %q", state.DefaultHint, st.App.Get().Hint)
	}
}

func TestComposerHistoryEditExitsBrowsing(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	if err := persistHistory([]HistoryEntry{{Text: "first"}, {Text: "second"}}); err != nil {
		t.Fatalf("persistHistory: %v", err)
	}

	inst, b := createComposerInstance(t, st, ComposerProps{})

	pressKey(inst, key.KeyUp, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "second") {
		t.Fatalf("expected recalled 'second', got:\n%s", out)
	}

	// Editing the recalled entry exits browsing mode and keeps the edit.
	typeText(inst, "!")
	inst.Frame()

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "second!") {
		t.Fatalf("expected edited 'second!' to be kept, got:\n%s", out)
	}

	if strings.Contains(out, "history (") {
		t.Fatalf("expected indicator gone after editing, got:\n%s", out)
	}

	if st.App.Get().Hint != state.DefaultHint {
		t.Fatalf("expected hint restored to %q after edit, got %q", state.DefaultHint, st.App.Get().Hint)
	}

	// Up after editing starts a fresh browse from the end of history.
	pressKey(inst, key.KeyUp, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "history (2/2)") {
		t.Fatalf("expected indicator (2/2) on fresh browse, got:\n%s", out)
	}
}

// waitForAutocomplete drives frames until cond holds or the deadline elapses.
func waitForAutocomplete(t *testing.T, inst *trail.Instance, cond func() bool, msg string) {
	t.Helper()

	if !testutil.WaitUntil(3*time.Second, func() bool {
		inst.Frame()
		return cond()
	}) {
		t.Fatalf("timed out waiting for %s", msg)
	}
}

func newAutocompleteComposer(t *testing.T, st *controller.Controller, b *headless.Backend) *trail.Instance {
	t.Helper()

	engine := autocomplete.New()
	if err := engine.Register(autocomplete.Source{
		Name:    "cmds",
		Trigger: "@",
		Complete: autocomplete.Static(
			autocomplete.Candidate{Value: "alpha"},
			autocomplete.Candidate{Value: "alpine"},
			autocomplete.Candidate{Value: "apex"},
		),
	}); err != nil {
		t.Fatal(err)
	}
	qc := wind.NewClient()
	app := kx.FC("AutocompleteComposerTest", func(_ kx.NoProps) kx.Node {
		return wind.Provider(wind.ProviderProps{Client: qc}, Composer.Props(ComposerProps{
			Autocomplete: engine,
		}))
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	t.Cleanup(inst.Unmount)
	inst.Frame()

	return inst
}

func TestComposerAutocompleteShowsKeyboardHintAndCtrlN(t *testing.T) {
	st := testStore(t)

	b := headless.New(80, 24)
	inst := newAutocompleteComposer(t, st, b)

	typeText(inst, "@")
	waitForAutocomplete(t, inst, func() bool {
		out := testutils.SurfaceText(b)
		return strings.Contains(out, "alpha") && strings.Contains(out, "Keyboard:")
	}, "autocomplete menu with keyboard hint")

	// The keyboard hint is rendered in the autocomplete and advertises Ctrl+P/Ctrl+N.
	if out := testutils.SurfaceText(b); !strings.Contains(out, "Ctrl+P/Ctrl+N") {
		t.Fatalf("expected Ctrl+P/Ctrl+N in the keyboard hint, got:\n%s", out)
	}

	// Ctrl+N navigates down to the second candidate; Tab accepts it.
	pressKey(inst, 'n', key.ModCtrl)
	pressKey(inst, key.KeyTab, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "@alpine") {
		t.Fatalf("expected Ctrl+N to move to 'alpine', got:\n%s", out)
	}
}

func TestComposerAutocompleteCtrlPNavigatesUp(t *testing.T) {
	st := testStore(t)

	b := headless.New(80, 24)
	inst := newAutocompleteComposer(t, st, b)

	typeText(inst, "@")
	waitForAutocomplete(t, inst, func() bool {
		out := testutils.SurfaceText(b)
		return strings.Contains(out, "alpha") && strings.Contains(out, "Keyboard:")
	}, "autocomplete menu with keyboard hint")

	// Navigate down twice to "apex", then Ctrl+P back up to "alpine"; Tab accepts it.
	pressKey(inst, 'n', key.ModCtrl)
	pressKey(inst, 'n', key.ModCtrl)
	pressKey(inst, 'p', key.ModCtrl)
	pressKey(inst, key.KeyTab, 0)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "@alpine") {
		t.Fatalf("expected Ctrl+P to move back to 'alpine', got:\n%s", out)
	}
}

func TestComposerHistoryLegacyJSONL(t *testing.T) {
	coretestutils.SetupXDG(t, "tasksmith")

	// Write mixed legacy strings and rich HistoryEntry objects
	p, err := xdg.HistoryFilePath("repl.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}

	content := `"legacy prompt 1"` + "\n" +
		`{"text":"rich prompt 2","attachments":[{"kind":"file","ref":"@app.go",` +
		`"target":"internal/cli/app.go"}]}` + "\n" +
		`"legacy prompt 3"` + "\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded := loadHistoryFromFile()
	if len(loaded) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(loaded))
	}

	if loaded[0].Text != "legacy prompt 1" || len(loaded[0].Attachments) != 0 {
		t.Fatalf("unexpected entry 0: %+v", loaded[0])
	}

	if loaded[1].Text != "rich prompt 2" || len(loaded[1].Attachments) != 1 ||
		loaded[1].Attachments[0].Target != "internal/cli/app.go" {
		t.Fatalf("unexpected entry 1: %+v", loaded[1])
	}

	if loaded[2].Text != "legacy prompt 3" || len(loaded[2].Attachments) != 0 {
		t.Fatalf("unexpected entry 2: %+v", loaded[2])
	}
}

func TestComposerAutocompleteAttachmentTrackingAndHistory(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	engine := autocomplete.New()
	if err := engine.Register(autocomplete.Source{
		Name:    "files",
		Trigger: "@",
		Complete: autocomplete.Static(
			autocomplete.Candidate{
				Value:      "internal/cli/components/composer.go",
				InsertText: "composer.go ",
				Data: api.WorkspaceFile{
					Path:      "internal/cli/components/composer.go",
					ShortPath: "composer.go",
				},
			},
		),
	}); err != nil {
		t.Fatal(err)
	}

	b := headless.New(80, 24)
	var submittedText string
	var submittedAtts []api.Attachment

	qc := wind.NewClient()
	app := kx.FC("ComposerAttachmentTest", func(_ kx.NoProps) kx.Node {
		return wind.Provider(wind.ProviderProps{Client: qc}, Composer.Props(ComposerProps{
			Autocomplete: engine,
			OnSubmit: func(text string, atts []api.Attachment) {
				submittedText = text
				submittedAtts = atts
			},
		}))
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	// Type "@" and accept candidate via Tab
	typeText(inst, "@")
	waitForAutocomplete(t, inst, func() bool {
		out := testutils.SurfaceText(b)
		return strings.Contains(out, "composer.go")
	}, "autocomplete menu with composer.go")

	pressKey(inst, key.KeyTab, 0)
	inst.Frame()

	// Submit via Enter
	pressKey(inst, key.KeyEnter, 0)
	inst.Frame()

	if submittedText != "@composer.go" {
		t.Fatalf("expected submittedText '@composer.go', got %q", submittedText)
	}

	if len(submittedAtts) != 1 {
		t.Fatalf("expected 1 submitted attachment, got %+v", submittedAtts)
	}

	if submittedAtts[0].Kind != api.AttachmentFile || submittedAtts[0].Target != "internal/cli/components/composer.go" {
		t.Fatalf("unexpected attachment: %+v", submittedAtts[0])
	}

	// Press Up to recall from history
	pressKey(inst, key.KeyUp, 0)
	inst.Frame()

	// Submit recalled entry again and verify attachments restored
	submittedText = ""
	submittedAtts = nil
	pressKey(inst, key.KeyEnter, 0)
	inst.Frame()

	if submittedText != "@composer.go" {
		t.Fatalf("expected recalled submittedText '@composer.go', got %q", submittedText)
	}

	if len(submittedAtts) != 1 || submittedAtts[0].Target != "internal/cli/components/composer.go" {
		t.Fatalf("expected restored attachments from history, got %+v", submittedAtts)
	}
}

func TestComposerEnterSubmitsWhileAutocompleteLoading(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	engine := autocomplete.New()
	if err := engine.Register(autocomplete.Source{
		Name:    "commands",
		Trigger: "/",
		Complete: func(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
			select {
			case <-release:
				return []autocomplete.Candidate{{Value: "exit"}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}); err != nil {
		t.Fatal(err)
	}

	b := headless.New(80, 24)
	var submittedText string
	qc := wind.NewClient()
	app := kx.FC("ComposerLoadingSubmitTest", func(_ kx.NoProps) kx.Node {
		return wind.Provider(wind.ProviderProps{Client: qc}, Composer.Props(ComposerProps{
			Autocomplete: engine,
			OnSubmit: func(text string, _ []api.Attachment) {
				submittedText = text
			},
		}))
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	typeText(inst, "/exit")
	waitForAutocomplete(t, inst, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "Completing...")
	}, "loading indicator while completion is in flight")

	pressKey(inst, key.KeyEnter, 0)
	inst.Frame()

	if submittedText != "/exit" {
		t.Fatalf("expected Enter to submit '/exit' while autocomplete is loading, got %q", submittedText)
	}
}

func TestComposerUpRecallsQueuedWhenEmpty(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	// Seed prompt history to verify Up recalls queued item instead of history.
	if _, err := appendHistory(HistoryEntry{Text: "old history prompt"}); err != nil {
		t.Fatal(err)
	}

	st.SeedQueue([]api.QueueItem{
		{
			ID:        "q-1",
			Kind:      api.QueueKindMessage,
			Prompt:    "queued item",
			CreatedAt: time.Now().UTC(),
		},
	})

	recallCalls := 0
	inst, b := createComposerInstance(t, st, ComposerProps{
		OnRecallQueued: func() {
			recallCalls++
		},
	})

	// Empty composer + queued item -> Up and Ctrl+P trigger OnRecallQueued rather than history.
	pressKey(inst, key.KeyUp, 0)

	if recallCalls != 1 {
		t.Fatalf("expected OnRecallQueued to be called once on Up, got %d", recallCalls)
	}

	pressKey(inst, 'p', key.ModCtrl)

	if recallCalls != 2 {
		t.Fatalf("expected OnRecallQueued to be called twice on Ctrl+P, got %d", recallCalls)
	}

	if strings.Contains(testutils.SurfaceText(b), "old history prompt") {
		t.Fatalf("expected queue recall instead of history, got:\n%s", testutils.SurfaceText(b))
	}

	// Non-empty composer -> Up keeps history navigation instead of recalling queue.
	typeText(inst, "draft")
	pressKey(inst, key.KeyUp, 0)

	if recallCalls != 2 {
		t.Fatalf("expected non-empty composer Up not to trigger OnRecallQueued, got %d", recallCalls)
	}

	if !strings.Contains(testutils.SurfaceText(b), "old history prompt") {
		t.Fatalf("expected history prompt on Up when non-empty, got:\n%s", testutils.SurfaceText(b))
	}
}

func TestComposerAppliesRecalledMessageAndCommandDrafts(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")

	var submittedText string
	var submittedAtts []api.Attachment

	inst, b := createComposerInstance(t, st, ComposerProps{
		OnSubmit: func(text string, atts []api.Attachment) {
			submittedText = text
			submittedAtts = atts
		},
	})

	// 1. Recalled QueueKindMessage restores prompt text, file attachment, and media pill.
	imgSHA := strings.Repeat("a", 64)
	recalledAtts := []api.Attachment{
		{Kind: api.AttachmentFile, Ref: "@main.go", Target: "cmd/main.go"},
		{
			Kind:   api.AttachmentMedia,
			Ref:    "[Image #1]",
			Target: imgSHA,
			Media: &api.Media{
				SHA256:      imgSHA,
				MIMEType:    "image/png",
				ByteSize:    2048,
				DisplayName: "shot.png",
			},
		},
	}

	st.App.Update(func(app *state.AppState) {
		app.SetRecalledDraft("check @main.go\nwith [Image #1]", recalledAtts)
	})
	inst.Frame()

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "> check @main.go") || !strings.Contains(out, "with [Image #1]") {
		t.Fatalf("expected recalled multiline prompt text in composer, got:\n%s", out)
	}

	if !strings.Contains(out, "Image #1") {
		t.Fatalf("expected recalled media pill in composer, got:\n%s", out)
	}

	if st.App.Get().RecalledDraft != nil {
		t.Fatal("expected RecalledDraft to be cleared after composer consumed it")
	}

	pressKey(inst, key.KeyEnter, 0)

	if submittedText != "check @main.go\nwith [Image #1]" {
		t.Fatalf("submittedText = %q, want %q", submittedText, "check @main.go\nwith [Image #1]")
	}

	if len(submittedAtts) != 2 {
		t.Fatalf("expected 2 submitted attachments after recall, got %+v", submittedAtts)
	}

	var sawFile, sawMedia bool

	for _, att := range submittedAtts {
		switch {
		case att.Kind == api.AttachmentFile && att.Target == "cmd/main.go":
			sawFile = true
		case att.Kind == api.AttachmentMedia && att.Target == imgSHA:
			sawMedia = true
		}
	}

	if !sawFile || !sawMedia {
		t.Fatalf("unexpected submitted attachments after recall: %+v", submittedAtts)
	}

	// 2. Recalled QueueKindCommand (! prefix) enters bash mode and strips leading "!".
	submittedText = ""
	submittedAtts = nil

	st.App.Update(func(app *state.AppState) {
		app.SetRecalledDraft("!git status", nil)
	})
	inst.Frame()

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "! git status") {
		t.Fatalf("expected bash mode '! git status' in composer, got:\n%s", out)
	}

	pressKey(inst, key.KeyEnter, 0)

	if submittedText != "!git status" {
		t.Fatalf("expected bash submission '!git status', got %q", submittedText)
	}
}

func TestComposerAutocompleteAbovePlacement(t *testing.T) {
	tests := []struct {
		name      string
		above     bool
		wantAbove bool
	}{
		{name: "below by default", above: false, wantAbove: false},
		{name: "above when enabled", above: true, wantAbove: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)
			b := headless.New(80, 24)

			engine := autocomplete.New()
			if err := engine.Register(autocomplete.Source{
				Name:    "cmds",
				Trigger: "@",
				Complete: autocomplete.Static(
					autocomplete.Candidate{Value: "alpha"},
					autocomplete.Candidate{Value: "alpine"},
				),
			}); err != nil {
				t.Fatal(err)
			}

			qc := wind.NewClient()
			app := kx.FC("AutocompletePlacementTest", func(_ kx.NoProps) kx.Node {
				return wind.Provider(
					wind.ProviderProps{Client: qc},
					Composer.Props(ComposerProps{
						Autocomplete:      engine,
						AutocompleteAbove: tc.above,
					}),
				)
			})

			inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
			if err != nil {
				t.Fatalf("trail.New: %v", err)
			}
			t.Cleanup(inst.Unmount)
			inst.Frame()

			if tc.above {
				closedOut := testutils.SurfaceTextKeepBlanks(b)
				closedLines := strings.Split(closedOut, "\n")

				if len(closedLines) == 0 || !strings.Contains(closedLines[0], "─") {
					t.Fatalf("expected no extra top padding while autocomplete is closed, got:\n%s",
						closedOut)
				}
			}

			typeText(inst, "@")
			waitForAutocomplete(t, inst, func() bool {
				return strings.Contains(testutils.SurfaceText(b), "alpha")
			}, "autocomplete menu")

			out := testutils.SurfaceTextKeepBlanks(b)
			lines := strings.Split(out, "\n")
			candLine := -1
			inputLine := -1

			for i, line := range lines {
				if candLine < 0 && strings.Contains(line, "alpha") {
					candLine = i
				}

				if inputLine < 0 && strings.Contains(line, ">") && strings.Contains(line, "@") {
					inputLine = i
				}
			}

			if candLine < 0 || inputLine < 0 {
				t.Fatalf("missing candidate or prompt input line in:\n%s", out)
			}

			if tc.wantAbove && candLine >= inputLine {
				t.Fatalf("expected autocomplete (line %d) above prompt input (line %d):\n%s",
					candLine, inputLine, out)
			}

			if tc.wantAbove && (candLine == 0 || strings.TrimSpace(lines[candLine-1]) != "") {
				t.Fatalf("expected blank top padding row above autocomplete (line %d):\n%s",
					candLine, out)
			}

			if !tc.wantAbove && candLine <= inputLine {
				t.Fatalf("expected autocomplete (line %d) below prompt input (line %d):\n%s",
					candLine, inputLine, out)
			}
		})
	}
}

func TestComposerClickBorderAndPromptFocusesInput(t *testing.T) {
	st := testStore(t)
	b := headless.New(80, 10)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(controller.Provider(
		st,
		wind.Provider(
			wind.ProviderProps{Client: wind.NewClient()},
			ui.Box.Style(
				style.S().
					Display(style.DisplayFlex).
					FlexDirection(style.FlexColumn).
					Width(style.Cells(80)).
					Height(style.Cells(10)),
				ui.Box.Style(style.S().Height(style.Cells(3)), kx.Text("Outside area")),
				Composer.Props(ComposerProps{}),
			),
		),
	))
	env.Flush()

	borderFG := func(y int) any {
		surf := b.LastFrame().Surface
		if surf == nil {
			t.Fatal("missing frame surface")
		}

		return surf.CellAt(5, y).Fg
	}

	click := func(x, y int) {
		app.ProcessRawEvent(&backend.RawMouseEvent{
			X:      x,
			Y:      y,
			Button: mouse.ButtonLeft,
			Action: mouse.ActionDown,
		})
		app.ProcessRawEvent(&backend.RawMouseEvent{
			X:      x,
			Y:      y,
			Button: mouse.ButtonLeft,
			Action: mouse.ActionUp,
		})
		env.Flush()
	}

	// Row 3 is the composer top border, row 4 is "> <textarea>", row 5 is the bottom border.
	focusedFG := borderFG(3)

	// Clicking outside blurs the composer and changes the border color.
	click(5, 0)

	blurredFG := borderFG(3)
	if blurredFG == focusedFG {
		t.Fatalf("expected border FG to change after clicking outside (stayed %v)", blurredFG)
	}

	// Clicking the top border refocuses on the first click and accepts typing.
	click(5, 3)

	if got := borderFG(3); got != focusedFG {
		t.Fatalf("after clicking top border FG = %v, want focused %v", got, focusedFG)
	}

	env.SendKey(key.Key{Code: 'a', Text: "a"})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "> a") {
		t.Fatalf("expected typing after border click to land in composer, got:\n%s", out)
	}

	// Blur again and verify clicking the ">" prompt cell refocuses on the first click.
	click(5, 0)

	if got := borderFG(3); got != blurredFG {
		t.Fatalf("expected unfocused border %v after second blur, got %v", blurredFG, got)
	}

	click(0, 4)

	if got := borderFG(3); got != focusedFG {
		t.Fatalf("after clicking '>' prompt FG = %v, want focused %v", got, focusedFG)
	}

	env.SendKey(key.Key{Code: 'b', Text: "b"})
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "ab") && !strings.Contains(out, "ba") {
		t.Fatalf("expected typing after prompt click to land in composer, got:\n%s", out)
	}
}
