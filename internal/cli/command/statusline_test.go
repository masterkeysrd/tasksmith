package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestStatusLineCommandArgsValidation(t *testing.T) {
	uiStore := testStore(t)

	reg := NewRegistry(uiStore)

	if err := reg.Execute("/statusline extra"); err == nil {
		t.Fatal("expected error when running /statusline with args, got nil")
	}

	uiStore.ClearSlot()

	if err := reg.Execute("/statusline"); err != nil {
		t.Fatalf("unexpected error running /statusline: %v", err)
	}

	st := uiStore.GetSlot()
	if st.Active == nil || st.Active.Kind != state.SlotKindPicker {
		t.Fatalf("expected picker slot to be enqueued, got %+v", st.Active)
	}

	// The /status alias resolves to the same command.
	if err := reg.Execute("/status"); err != nil {
		t.Fatalf("unexpected error running /status alias: %v", err)
	}
}

func openStatusLineEditor(t *testing.T, st *store.Store, rows [][]state.StatusLineSegmentID) *testutils.App {
	t.Helper()
	t.Cleanup(xdg.ClearCache)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TASKSMITH_APPNAME", "tasksmith")
	xdg.ClearCache()

	original := st.GetStatusLine()
	t.Cleanup(func() {
		if _, err := st.ApplyStatusLine(original); err != nil {
			t.Errorf("restore status line: %v", err)
		}
	})

	if _, err := st.ApplyStatusLine(state.StatusLineConfig{Rows: rows}); err != nil {
		t.Fatalf("set initial status line: %v", err)
	}

	if err := NewRegistry(st).Execute("/statusline"); err != nil {
		t.Fatalf("open statusline editor: %v", err)
	}

	return testutils.NewApp(t, store.Provider(st, components.Slot()), 100, 30)
}

func assertStatusLineRows(t *testing.T, got, want [][]state.StatusLineSegmentID) {
	t.Helper()

	if !slices.EqualFunc(got, want, slices.Equal[[]state.StatusLineSegmentID]) {
		t.Fatalf("statusline rows = %v, want %v", got, want)
	}
}

func TestStatusLineEditorShowsIgnoredEntries(t *testing.T) {
	st := testStore(t)

	app := openStatusLineEditor(t,
		st,
		[][]state.StatusLineSegmentID{{state.StatusLineHint, "nope"}, {state.StatusLineHint}},
	)

	out := app.Text()
	if !strings.Contains(out, `Ignored entries: nope, duplicate segment "hint"`) {
		t.Fatalf("expected validation details in the editor:\n%s", out)
	}
}

func TestStatusLineEditorViewAndSave(t *testing.T) {
	st := testStore(t)

	app := openStatusLineEditor(t, st, [][]state.StatusLineSegmentID{
		{state.StatusLineHint, state.StatusLineMode},
		{state.StatusLineContext, state.StatusLineCost},
	})

	text := app.Text()
	for _, want := range []string{
		"Status line configuration",
		"Row 1",
		"Row 2",
		"Disabled",
		"hint",
		"mode",
		"model",
		"effort",
		"warnings",
		"context",
		"cost",
		"tokens",
		"r Move to other row",
		"Save",
		"compact: off",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in:\n%s", want, text)
		}
	}

	text = app.Press(key.Key{Code: ' ', Text: " "})
	assertStatusLineRows(t, st.GetStatusLine().Rows, [][]state.StatusLineSegmentID{
		{state.StatusLineMode}, {state.StatusLineContext, state.StatusLineCost},
	})

	_, disabled, ok := strings.Cut(text, "Disabled")
	if !ok || !strings.Contains(disabled, "❯ hint") {
		t.Fatalf("expected hint selected under Disabled after toggle:\n%s", text)
	}

	app.Press(key.Key{Code: key.KeyUp})
	app.Press(key.Key{Code: 'r', Text: "r"})
	want := [][]state.StatusLineSegmentID{{state.StatusLineMode, state.StatusLineCost}, {state.StatusLineContext}}
	assertStatusLineRows(t, st.GetStatusLine().Rows, want)

	text = app.Press(key.Key{Code: 'c', Text: "c"})
	if !st.GetStatusLine().Compact || !strings.Contains(text, "compact: on") {
		t.Fatalf("expected compact mode on after c:\n%s", text)
	}

	app.Press(key.Key{Code: 's', Text: "s"})

	path, err := xdg.SubConfigDir("statusline.json")
	if err != nil {
		t.Fatalf("resolve config path: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}

	var saved state.StatusLineConfig
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("decode saved config: %v", err)
	}
	assertStatusLineRows(t, saved.Rows, want)

	if !saved.Compact {
		t.Fatalf("expected compact persisted:\n%s", data)
	}

	if st.GetSlot().Active != nil {
		t.Fatalf("expected slot dismissed after save, got %+v", st.GetSlot().Active)
	}
}

func TestStatusLineEditorEscapeRestores(t *testing.T) {
	st := testStore(t)

	original := [][]state.StatusLineSegmentID{{state.StatusLineHint}, {state.StatusLineContext}}
	app := openStatusLineEditor(t, st, original)
	app.Press(key.Key{Code: 'r', Text: "r"})
	app.Press(key.Key{Code: 'c', Text: "c"})
	assertStatusLineRows(t, st.GetStatusLine().Rows, [][]state.StatusLineSegmentID{
		nil, {state.StatusLineContext, state.StatusLineHint},
	})

	if !st.GetStatusLine().Compact {
		t.Fatal("expected live preview to enable compact mode before discarding")
	}

	app.Press(key.Key{Code: key.KeyEscape})
	assertStatusLineRows(t, st.GetStatusLine().Rows, original)

	if st.GetStatusLine().Compact {
		t.Fatal("escape should restore original compact mode")
	}

	path, err := xdg.SubConfigDir("statusline.json")
	if err != nil {
		t.Fatalf("resolve config path: %v", err)
	}

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("escape must not persist the draft, stat error: %v", err)
	}

	if st.GetSlot().Active != nil {
		t.Fatalf("expected slot dismissed after escape, got %+v", st.GetSlot().Active)
	}
}

func TestStatusLineEditorReorder(t *testing.T) {
	st := testStore(t)

	original := [][]state.StatusLineSegmentID{
		{state.StatusLineHint, state.StatusLineMode}, {state.StatusLineContext, state.StatusLineTokens},
	}
	app := openStatusLineEditor(t, st, original)
	app.Press(key.Key{Code: key.KeyRight})
	swapped := [][]state.StatusLineSegmentID{
		{state.StatusLineMode, state.StatusLineHint}, {state.StatusLineContext, state.StatusLineTokens},
	}
	assertStatusLineRows(t, st.GetStatusLine().Rows, swapped)

	app.Press(key.Key{Code: key.KeyRight})
	assertStatusLineRows(t, st.GetStatusLine().Rows, swapped)
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyLeft})
	assertStatusLineRows(t, st.GetStatusLine().Rows, swapped)
	app.Press(key.Key{Code: key.KeyUp})
	app.Press(key.Key{Code: 'h', Text: "h"})
	assertStatusLineRows(t, st.GetStatusLine().Rows, original)
}

func TestStatusLineEditorReenableUsesDefaultRow(t *testing.T) {
	st := testStore(t)

	for row, defaults := range state.DefaultStatusLineRows {
		t.Run(fmt.Sprintf("row_%d", row+1), func(t *testing.T) {
			id := defaults[0]
			other := 1 - row
			anchor := state.DefaultStatusLineRows[other][0]
			initial := make([][]state.StatusLineSegmentID, 2)
			initial[other] = []state.StatusLineSegmentID{id, anchor}
			app := openStatusLineEditor(t, st, initial)

			app.Press(key.Key{Code: 't', Text: "t"})
			want := make([][]state.StatusLineSegmentID, 2)
			want[other] = []state.StatusLineSegmentID{anchor}
			assertStatusLineRows(t, st.GetStatusLine().Rows, want)
			app.Press(key.Key{Code: 'r', Text: "r"})
			assertStatusLineRows(t, st.GetStatusLine().Rows, want)
			app.Press(key.Key{Code: key.KeyEnter})
			want[row] = []state.StatusLineSegmentID{id}
			assertStatusLineRows(t, st.GetStatusLine().Rows, want)
		})
	}
}

func TestStatusLineEditorRetainsLastEnabledSegment(t *testing.T) {
	st := testStore(t)

	original := [][]state.StatusLineSegmentID{nil, {state.StatusLineMode}}
	app := openStatusLineEditor(t, st, original)
	app.Press(key.Key{Code: ' ', Text: " "})
	assertStatusLineRows(t, st.GetStatusLine().Rows, original)

	text := app.Press(key.Key{Code: 'r', Text: "r"})
	assertStatusLineRows(t, st.GetStatusLine().Rows, [][]state.StatusLineSegmentID{{state.StatusLineMode}, nil})

	if !strings.Contains(text, "❯ mode") {
		t.Fatalf("expected mode to stay selected after moving to an empty row:\n%s", text)
	}
	app.Press(key.Key{Code: 'r', Text: "r"})
	assertStatusLineRows(t, st.GetStatusLine().Rows, original)
}
