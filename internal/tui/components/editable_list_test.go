package components_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestEditableListCRUDAndInherited(t *testing.T) {
	var added, editedVal string
	editedIdx, deletedIdx, resetCalls := -1, -1, 0

	app := testutils.NewApp(t, components.EditableList.Props(components.EditableListProps{
		Header:          "Rules (1)",
		Items:           []string{"first rule"},
		InheritedHeader: "Inherited (1)",
		Inherited:       []string{"global rule"},
		AddLabel:        "Add rule:",
		EditLabel:       "Edit rule:",
		Helper:          "Example: allow bash",
		Validate: func(v string) string {
			if strings.TrimSpace(v) == "" {
				return "Must not be empty"
			}

			return ""
		},
		OnAdd:      func(v string) { added = v },
		OnEdit:     func(idx int, v string) { editedIdx, editedVal = idx, v },
		OnDelete:   func(idx int) { deletedIdx = idx },
		OnReset:    func() { resetCalls++ },
		Standalone: true,
	}), 80, 18)

	out := app.Text()

	for _, want := range []string{
		"Rules (1)",
		"❯ first rule",
		"Inherited (1)",
		"global rule",
		"a Add",
		"e Edit",
		"d/⌫ Delete",
		"r/x Reset",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}

	// Add with empty input shows validation error, then typing submits.
	app.Press(key.Key{Code: 'a', Text: "a"})
	app.Press(key.Key{Code: key.KeyEnter})
	out = app.Text()

	if !strings.Contains(out, "Must not be empty") {
		t.Fatalf("expected validation error:\n%s", out)
	}

	app.Type("second rule")
	app.Press(key.Key{Code: key.KeyEnter})

	if added != "second rule" {
		t.Fatalf("expected added=%q, got %q", "second rule", added)
	}

	// Edit existing item in place.
	app.Press(key.Key{Code: 'e', Text: "e"})
	app.Type("!")
	app.Press(key.Key{Code: key.KeyEnter})

	if editedIdx != 0 || editedVal != "first rule!" {
		t.Fatalf("expected edit idx=0 val=%q, got idx=%d val=%q", "first rule!", editedIdx, editedVal)
	}

	// Delete and reset.
	app.Press(key.Key{Code: 'd', Text: "d"})
	app.Press(key.Key{Code: 'r', Text: "r"})

	if deletedIdx != 0 || resetCalls != 1 {
		t.Fatalf("expected delete=0 reset=1, got delete=%d reset=%d", deletedIdx, resetCalls)
	}
}

func TestEditableListPaginationAndEmpty(t *testing.T) {
	items := make([]string, 8)
	for i := range items {
		items[i] = fmt.Sprintf("item-%02d", i)
	}

	app := testutils.NewApp(t, components.EditableList.Props(components.EditableListProps{
		Header:     "Items",
		Items:      items,
		MaxVisible: 3,
		OnAdd:      func(string) {},
		Standalone: true,
	}), 60, 12)

	out := app.Text()
	if !strings.Contains(out, "↓ 5 more") {
		t.Fatalf("expected bottom overflow indicator:\n%s", out)
	}

	for range 4 {
		app.Press(key.Key{Code: key.KeyDown})
	}

	out = app.Text()
	if !strings.Contains(out, "↑ ") || !strings.Contains(out, "↓ ") || !strings.Contains(out, "❯ item-04") {
		t.Fatalf("expected sliding window with both overflow markers:\n%s", out)
	}

	emptyOut := testutils.Render(t, components.EditableList.Props(components.EditableListProps{
		Header:     "Empty",
		EmptyText:  "Nothing here yet.",
		Standalone: true,
	}), 60, 8)

	if !strings.Contains(emptyOut, "Nothing here yet.") || slices.Contains(strings.Fields(emptyOut), "❯") {
		t.Fatalf("unexpected empty render:\n%s", emptyOut)
	}
}
