package components

import (
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func OpenWarnings(st *controller.Controller) {
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		ID:   "slot-warnings",
		Kind: state.SlotKindPicker,
		Data: warningsView,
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
	sheet *warningsStyles,
) uicomponents.Option {
	title, body, fix := warningPreview(warning)

	titleStyle := sheet.title
	if selected {
		titleStyle = sheet.selected
	}

	line := func(text string, sty style.Style) kitex.Node {
		return kitex.Box(kitex.BoxProps{}, kitex.Span.Style(sty,
			kitex.Text(format.CompactSingleLine(text, width))))
	}

	lines := []kitex.Node{line(title, titleStyle)}
	if body != "" {
		lines = append(lines, line(body, sheet.body))
	}

	if fix != "" {
		lines = append(lines, line("Fix: "+fix, sheet.fix))
	}

	return uicomponents.Option{
		Cells: []string{"", ""},
		Icon:  kitex.Span.Style(sheet.icon, kitex.Text("⚠")),
		CellNodes: []kitex.Node{nil, kitex.Box.Style(
			sheet.preview, lines...)},
	}
}

func warningsView(slotID string) kitex.Node {
	return warningsViewFC.Props(slotID)
}

var warningsViewFC = kitex.FC("Warnings", func(slotID string) kitex.Node {
	st := controller.Use()
	sheet := styles.Use(newWarningsStyles)
	window := kitex.UseViewportSize()
	warnings := state.UseWarnings()
	cursor := uicomponents.UseCursor(len(warnings), 0)
	selected, setSelected := kitex.UseState(state.WarningItem{})
	detail := selected()
	inspecting := slices.Contains(warnings, detail)

	kitex.UseEffect(func() {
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
			st.Slot.Update(kites.Bind((*state.SlotState).Remove, slotID))
			st.AppendCommandOutput("/warnings", "Exited /warnings command")
		}
	}, trail.InputOptions{IsActive: !inspecting})

	title := kitex.Span.Style(
		sheet.heading,
		kitex.Textf("Warnings · %d unresolved", len(warnings)))
	if inspecting {
		return uicomponents.ScrollViewer(uicomponents.ScrollViewerProps{
			Header: []kitex.Node{title},
			Meta: []kitex.Node{kitex.Span.Style(
				sheet.meta, kitex.Text("Source: "+detail.Source))},
			MaxHeight: max(1, min(20, window.Height-6)),
			Bindings: []uicomponents.KeyBinding{
				{Key: warningNavigationKeys, Label: "Scroll"},
				{Key: "esc", Label: "Back"},
			},
			OnClose: func() { setSelected(state.WarningItem{}) },
		}, kitex.Span.Style(
			sheet.detail,
			kitex.Text(detail.Message)))
	}

	options := make([]uicomponents.Option, 0, len(warnings))
	for i, warning := range warnings {
		options = append(options, warningPreviewOption(warning, max(1, window.Width-6), i == cursor.Index, sheet))
	}

	bindings := []uicomponents.KeyBinding{{Key: "esc", Label: "Close"}}
	if len(options) > 0 {
		bindings = []uicomponents.KeyBinding{
			{Key: warningNavigationKeys, Label: "Navigate"},
			{Key: "enter", Label: "Details"},
			{Key: "esc", Label: "Close"},
		}
	}

	return kitex.Box.Style(sheet.column,
		title,
		uicomponents.OptionList(uicomponents.OptionListProps{
			Options:    options,
			Selected:   cursor.Index,
			EmptyText:  "No unresolved warnings.",
			Columns:    []uicomponents.Column{{Width: 4}, {}},
			MaxVisible: max(1, min(uicomponents.DefaultPickerMaxVisible, (window.Height-6)/4)),
		}),
		uicomponents.KeyboardHint(uicomponents.KeyboardHintProps{Bindings: bindings}),
	)
})

type warningsStyles struct {
	title    style.Style
	selected style.Style
	body     style.Style
	fix      style.Style
	icon     style.Style
	preview  style.Style
	heading  style.Style
	meta     style.Style
	detail   style.Style
	column   style.Style
}

func newWarningsStyles(s *theme.Scheme) *warningsStyles {
	c := styles.NewCommon(s)
	title := c.Title.WhiteSpace(style.WhiteSpacePre)

	return &warningsStyles{
		title:    title,
		selected: title.Foreground(s.Color.Icon.Primary),
		body:     c.Secondary.WhiteSpace(style.WhiteSpacePre),
		fix:      c.Accent.WhiteSpace(style.WhiteSpacePre),
		icon:     c.Warning,
		preview:  c.Column.MarginBottom(1),
		heading:  c.Warning.Bold(true),
		meta:     c.Muted,
		detail: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		column: c.Column,
	}
}
