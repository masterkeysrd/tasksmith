package components

import (
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type WarningsViewStyles struct {
	Title    style.Style
	Selected style.Style
	Body     style.Style
	Fix      style.Style
	Icon     style.Style
	Preview  style.Style
	Heading  style.Style
	Meta     style.Style
	Detail   style.Style
	Column   style.Style
}

func NewWarningsViewStyles(s *theme.Scheme) *WarningsViewStyles {
	c := styles.NewCommon(s)
	title := c.Title.WhiteSpace(style.WhiteSpacePre)

	return &WarningsViewStyles{
		Title:    title,
		Selected: title.Foreground(s.Color.Icon.Primary),
		Body:     c.Secondary.WhiteSpace(style.WhiteSpacePre),
		Fix:      c.Accent.WhiteSpace(style.WhiteSpacePre),
		Icon:     c.Warning,
		Preview:  c.Column.MarginBottom(1),
		Heading:  c.Warning.Bold(true),
		Meta:     c.Muted,
		Detail: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Column: c.Column,
	}
}

type WarningsViewProps struct{ SlotID string }

var WarningsView = kx.FC("WarningsView", func(props WarningsViewProps) kx.Node {
	st := controller.Use()
	sheet := styles.Use(NewWarningsViewStyles)
	window := ui.UseViewportSize()
	warnings := state.UseWarnings()
	cursor := uicomponents.UseCursor(len(warnings), 0)
	selected, setSelected := kx.UseState(state.WarningItem{})
	detail := selected()
	inspecting := slices.Contains(warnings, detail)

	kx.UseEffect(func() {
		if !inspecting {
			setSelected(state.WarningItem{})
		}
	}, inspecting)

	trail.UseInput(func(_ string, k event.KeyEvent) {
		if cursor.HandleKey(k) {
			return
		}

		switch {
		case k.MatchString("enter") && len(warnings) > 0:
			setSelected(warnings[cursor.Index])
		case k.MatchString("esc", "escape"):
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, props.SlotID))
			st.AppendCommandOutput("/warnings", "Exited /warnings command")
		}
	}, trail.InputOptions{IsActive: !inspecting})

	title := ui.Span.Style(
		sheet.Heading,
		kx.Textf("Warnings · %d unresolved", len(warnings)))
	fullscreen := uicomponents.UseFullscreen()

	if inspecting {
		return uicomponents.ScrollViewer.Props(uicomponents.ScrollViewerProps{
			Header: []kx.Node{title},
			Meta: []kx.Node{ui.Span.Style(
				sheet.Meta, kx.Text("Source: "+detail.Source))},
			MaxHeight: uicomponents.InspectorMaxHeight(int(window.Height), fullscreen, 20, 20),
			Bindings: []uicomponents.KeyBinding{
				{Key: warningNavigationKeys, Label: "Scroll"},
				{Key: "esc", Label: "Back"},
			},
			OnClose: func() { setSelected(state.WarningItem{}) },
		}, ui.Span.Style(
			sheet.Detail,
			kx.Text(detail.Message)))
	}

	options := make([]uicomponents.Option, 0, len(warnings))
	for i, warning := range warnings {
		options = append(options, warningPreviewOption(warning, max(1, int(window.Width)-6), i == cursor.Index, sheet))
	}

	bindings := []uicomponents.KeyBinding{{Key: "esc", Label: "Close"}}
	if len(options) > 0 {
		bindings = []uicomponents.KeyBinding{
			{Key: warningNavigationKeys, Label: "Navigate"},
			{Key: "enter", Label: "Details"},
			{Key: "esc", Label: "Close"},
		}
	}

	listCap := uicomponents.PickerMaxVisible(int(window.Height), fullscreen)
	margin := 6

	if fullscreen {
		margin = 8
	}

	return ui.Box.Style(sheet.Column,
		title,
		uicomponents.OptionList.Props(uicomponents.OptionListProps{
			Options:    options,
			Selected:   cursor.Index,
			EmptyText:  "No unresolved warnings.",
			Columns:    []uicomponents.Column{{Width: 4}, {}},
			MaxVisible: max(1, min(listCap, (int(window.Height)-margin)/4)),
		}),
		uicomponents.KeyboardHint.Props(uicomponents.KeyboardHintProps{Bindings: bindings}),
	)
})

func OpenWarnings(st *controller.Controller) {
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "slot-warnings",
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kx.Node { return WarningsView.Props(WarningsViewProps{SlotID: slotID}) },
	}))
}

const warningNavigationKeys = "↑/↓, j/k, Ctrl+P/N"

func warningPreview(warning state.WarningItem) (title, body, fix string) {
	message := warning.Message
	if warning.Source == "MCP" {
		if before, after, ok := strings.CutLast(message, " — run /mcp"); ok {
			fix = "/mcp" + after
			message = before
		}

		if heading, reason, ok := strings.Cut(message, " ("); ok {
			return heading, strings.TrimSuffix(reason, ")"), fix
		}

		if strings.HasSuffix(message, "requires authentication") {
			body = "Authorization is required before the server can connect."
		}

		return message, body, fix
	}

	if first, rest, ok := strings.Cut(message, "\n"); ok {
		return first, rest, ""
	}

	if summary, action, ok := strings.CutLast(message, ". "); ok {
		switch {
		case strings.HasPrefix(action, "Run /login ") &&
			(strings.HasPrefix(summary, `Authentication for provider "`) || strings.HasPrefix(summary, `Provider "`)):
			return "Provider sign-in", summary + ".", action
		case action == "Check its API key or run /providers.", action == "Update its credential or run /providers.":
			return "Provider API credential", summary + ".", action
		}
	}

	if subject, reason, ok := strings.Cut(message, ": "); ok {
		switch {
		case strings.HasPrefix(subject, `provider "`) &&
			strings.HasPrefix(reason, "missing required environment variable "):
			return "Provider " + strings.TrimPrefix(
					subject,
					"provider ",
				) + " is missing configuration", reason,
				"Set the required variable. See /providers for provider configuration."
		case strings.HasPrefix(subject, `provider "`) && strings.Contains(reason, " — run "):
			body, fix, _ = strings.Cut(reason, " — run ")
			return subject, body, fix
		case strings.HasPrefix(subject, `provider "`) && strings.Contains(reason, " — "):
			body, fix, _ = strings.Cut(reason, " — ")
			return subject, body, fix
		case strings.HasPrefix(strings.ToLower(subject), "skill ") &&
			strings.Contains(strings.ToLower(reason), "front matter"):
			return subject + " could not load", reason, "Correct the front matter and reload the workspace."
		default:
			return subject, reason, ""
		}
	}

	return message, "", ""
}

func warningPreviewOption(
	warning state.WarningItem,
	width int,
	selected bool,
	sheet *WarningsViewStyles,
) uicomponents.Option {
	title, body, fix := warningPreview(warning)

	titleStyle := sheet.Title
	if selected {
		titleStyle = sheet.Selected
	}

	line := func(text string, sty style.Style) kx.Node {
		return ui.Box(ui.BoxProps{}, ui.Span.Style(sty,
			kx.Text(format.CompactSingleLine(text, width))))
	}

	lines := []kx.Node{line(title, titleStyle)}
	if body != "" {
		lines = append(lines, line(body, sheet.Body))
	}

	if fix != "" {
		lines = append(lines, line("Fix: "+fix, sheet.Fix))
	}

	return uicomponents.Option{
		Cells: []string{"", ""},
		Icon:  ui.Span.Style(sheet.Icon, icon.Warning()),
		CellNodes: []kx.Node{nil, ui.Box.Style(
			sheet.Preview, lines...)},
	}
}
