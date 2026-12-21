package components_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/mouse"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// renderOptionList renders a node in a fixed-size terminal and returns its text so
// assertions can read what a user would see.
func renderOptionList(t *testing.T, node kx.Node) string {
	t.Helper()
	return testutils.Render(t, node, 80, 24)
}

// trimmedLines splits rendered text into lines with their trailing padding
// removed, so assertions can reason about indentation and blank lines without
// carrying the terminal's right padding into every expectation.
func trimmedLines(out string) []string {
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}

	return lines
}

func TestOptionListFlexibleColumnEllipsis(t *testing.T) {
	desc := strings.Repeat("wide 界 ", 7) + "end"
	list := components.OptionList.Props(components.OptionListProps{
		Options: []components.Option{{Cells: []string{"label", desc}}},
		Columns: []components.Column{{Width: 12}, {}},
	})

	narrow := testutils.Render(t, list, 32, 10)
	if !strings.Contains(narrow, "wide 界") || !strings.HasSuffix(narrow, "…") || strings.Contains(narrow, "\n") {
		t.Fatalf("expected one abbreviated row, got %q", narrow)
	}

	wide := testutils.Render(t, list, 100, 10)
	if !strings.HasSuffix(strings.Join(strings.Fields(wide), " "), desc) {
		t.Fatalf("expected full description, got %q", wide)
	}
}

func TestOptionListHideCurrentSuffix(t *testing.T) {
	out := renderOptionList(t, components.OptionList.Props(components.OptionListProps{
		Options: []components.Option{{
			Cells:             []string{"Alpha", "metadata"},
			Current:           true,
			CurrentMark:       kx.Text(" ✓"),
			HideCurrentSuffix: true,
		}},
		Columns: []components.Column{{}, {}},
	}))

	if !strings.Contains(out, "Alpha ✓") || strings.Contains(out, "current") {
		t.Fatalf("current suffix was not hidden: %q", out)
	}
}

func TestOptionListFlexibleIconAndCellNode(t *testing.T) {
	const label = "abcdefghijklmnopqrstuvwxyz"

	for _, tc := range []struct {
		name   string
		option components.Option
		narrow string
		wide   string
	}{
		{
			name: "icon",
			option: components.Option{
				Cells: []string{label, "$2"},
				Icon:  ui.Span(ui.SpanProps{}, kx.Text("✔")),
			},
			narrow: "❯ ✔ abcdefgh…     $2",
			wide:   "❯ ✔ " + label,
		},
		{
			name: "cell node",
			option: components.Option{
				Cells:     []string{"", "$2"},
				CellNodes: []kx.Node{ui.Span(ui.SpanProps{}, kx.Text(label))},
			},
			narrow: "abcdefghijkl…     $2",
			wide:   label,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := components.OptionList.Props(components.OptionListProps{
				Options: []components.Option{tc.option},
				Columns: []components.Column{{}, {Width: 5, Align: style.TextAlignRight}},
			})

			if got := testutils.Render(t, list, 20, 3); got != tc.narrow {
				t.Errorf("narrow: got %q, want %q", got, tc.narrow)
			}

			want := tc.wide + strings.Repeat(" ", 48-len([]rune(tc.wide))) + "$2"
			if got := testutils.Render(t, list, 50, 3); got != want {
				t.Errorf("wide: got %q, want %q", got, want)
			}
		})
	}
}

func TestOptionListGroupsAndIcons(t *testing.T) {
	scheme := theme.Get()
	icon := func(text string) kx.Node {
		return ui.Span.Style(
			style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Success),
			kx.Text(text),
		)
	}
	options := []components.Option{
		{Value: "a", Label: "alpha", Cells: []string{"alpha", "2 tools"}, Icon: icon("✔")},
		{Value: "b", Label: "beta", Cells: []string{"beta", "1 tool"}, Icon: icon("✔")},
		{Value: "c", Label: "gamma", Cells: []string{"gamma", "idle"}},
	}
	groups := map[string]string{"a": "Workspace MCPs", "b": "Workspace MCPs", "c": "User MCPs"}

	out := renderOptionList(t, components.OptionList.Props(components.OptionListProps{
		Options:  options,
		Selected: 0,
		Columns:  []components.Column{{Width: 20}, {Width: 0}},
		GroupLabel: func(opt components.Option) string {
			return groups[opt.Value]
		},
	}))

	for _, want := range []string{"Workspace MCPs", "User MCPs", "✔ alpha", "✔ beta", "gamma"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing missing %q:\n%s", want, out)
		}
	}
	// A group after the first is separated by a blank line so the headings read
	// as blocks; the first heading keeps its line free because the caller already
	// printed a title or count above the listing. Headings share the column a
	// row's status glyph sits in rather than the cursor gutter.
	lines := trimmedLines(out)
	if len(lines) < 2 {
		t.Fatalf("expected a multi-line listing, got %q", out)
	}

	if lines[0] != "Workspace MCPs" {
		t.Errorf("first group heading should sit on the listing's first line, got %q:\n%s", lines[0], out)
	}
	userHeading := -1

	for i, line := range lines {
		if line == "  User MCPs" {
			userHeading = i
			break
		}
	}

	switch {
	case userHeading == -1:
		t.Errorf("second group heading missing its glyph-column indent:\n%s", out)
	case lines[userHeading-1] != "":
		t.Errorf("second group heading should be preceded by a blank line, got %q:\n%s", lines[userHeading-1], out)
	}
	// One heading per group, not one per row.
	if n := strings.Count(out, "Workspace MCPs"); n != 1 {
		t.Errorf("Workspace heading rendered %d times, want 1:\n%s", n, out)
	}
	// The cursor still marks the selected row, sharing its gutter with the icon.
	if !strings.Contains(out, "❯ ✔ alpha") {
		t.Errorf("selected row should carry the cursor and the icon:\n%s", out)
	}

	if strings.Contains(out, "❯ ✔ beta") {
		t.Errorf("only one row should carry the cursor:\n%s", out)
	}
}

func TestOptionListScrolledGroup(t *testing.T) {
	list := components.OptionList.Props(components.OptionListProps{
		Options: []components.Option{
			{Label: "alpha", Value: "first"},
			{Label: "beta", Value: "first"},
			{Label: "gamma", Value: "second"},
			{Label: "delta", Value: "second"},
		},
		MaxVisible: 2,
		Selected:   2,
		GroupLabel: func(opt components.Option) string { return opt.Value },
	})

	out := testutils.Render(t, list, 40, 12)
	if got, want := strings.Join(strings.Fields(out), " "), "↑ 1 more beta second ❯ gamma ↓ 1 more"; got != want {
		t.Fatalf("visible window: got %q, want %q", got, want)
	}
}

func TestOptionListWithoutGroupsOrIcons(t *testing.T) {
	options := []components.Option{
		{Value: "a", Label: "alpha", Cells: []string{"alpha", "ready"}},
		{Value: "b", Label: "beta", Cells: []string{"beta", "ready"}},
	}

	out := renderOptionList(t, components.OptionList.Props(components.OptionListProps{
		Options: options,
		Columns: []components.Column{{Width: 20}, {Width: 0}},
	}))
	for _, unwanted := range []string{"MCPs", "✔"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("an ungrouped listing should not render %q:\n%s", unwanted, out)
		}
	}

	for _, want := range []string{"alpha", "beta", "ready"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing missing %q:\n%s", want, out)
		}
	}
}

// TestOptionListIconInLabelOnlyRows covers the two-column fallback path, where a
// row has no explicit cells and renders its label and description.
func TestOptionListIconInLabelOnlyRows(t *testing.T) {
	scheme := theme.Get()

	out := renderOptionList(t, components.OptionList.Props(components.OptionListProps{
		Options: []components.Option{
			{
				Value:       "a",
				Label:       "alpha",
				Description: "ready",
				Icon: ui.Span.Style(
					style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Warning),
					kx.Text("⚠"),
				),
			},
		},
	}))
	if !strings.Contains(out, "⚠ alpha") {
		t.Errorf("label-only row missing its icon:\n%s", out)
	}

	if !strings.Contains(out, "ready") {
		t.Errorf("label-only row missing its description:\n%s", out)
	}
}

func TestOptionListHoverAndClickCallbacks(t *testing.T) {
	b := headless.New(60, 10)
	app := term.New(b, term.WithMouseMode(term.MouseModeTrack))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	hovered := -1
	clicked := -1
	clickedVal := ""

	root.Render(components.OptionList.Props(components.OptionListProps{
		Options: []components.Option{
			{Value: "one", Label: "alpha"},
			{Value: "two", Label: "beta"},
		},
		Selected: 0,
		OnHover: func(index int, _ components.Option) {
			hovered = index
		},
		OnSelect: func(index int, opt components.Option) {
			clicked = index
			clickedVal = opt.Value
		},
	}))
	env.Flush()

	rowY := -1

	for y, line := range strings.Split(env.DumpText(), "\n") {
		if strings.Contains(line, "beta") {
			rowY = y
			break
		}
	}

	if rowY < 0 {
		t.Fatalf("missing beta row in:\n%s", env.DumpText())
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      3,
		Y:      rowY,
		Action: mouse.ActionMove,
	})
	env.Flush()

	if hovered != 1 {
		t.Fatalf("hovered = %d, want 1", hovered)
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      3,
		Y:      rowY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      3,
		Y:      rowY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if clicked != 1 || clickedVal != "two" {
		t.Fatalf("clicked = (%d, %q), want (1, %q)", clicked, clickedVal, "two")
	}
}
