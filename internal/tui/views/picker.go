package components

import (
	"maps"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PickerStyles struct {
	Panel, Row, Title, Muted, Secondary, Highlight, SubtitleSpacing style.Style
	InputRow, FilterLabel, ActionLabel, Input, Footer, Notice       style.Style
}

func NewPickerStyles(s *theme.Scheme) PickerStyles {
	c := styles.NewCommon(s)
	label := c.Title.
		Margin(0, 1, 0, 0).
		Flex(0, 0).
		WhiteSpace(style.WhiteSpacePre)

	return PickerStyles{
		Panel:     c.Panel,
		Row:       c.Row,
		Title:     c.Title,
		Muted:     c.Muted,
		Secondary: c.Secondary,
		Highlight: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		SubtitleSpacing: style.S().Margin(0, 0, 1, 0),
		InputRow: c.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignCenter).
			Width(style.Pct(100)),
		FilterLabel: label,
		ActionLabel: label.Foreground(s.Color.Icon.Primary),
		Input:       style.S().Flex(1),
		Footer: c.Muted.
			Margin(1, 0, 0, 0).
			WhiteSpace(style.WhiteSpacePre),
		Notice: c.Secondary.Margin(1, 0, 0, 0),
	}
}

// PickerProps defines the properties for the interactive Picker component.
type PickerProps struct {
	Title    string
	Subtitle string // Optional muted line under the title (e.g. an item count)
	Header   kx.Node
	Options  []components.Option
	// MaxVisible limits options before scrolling (defaults to components.DefaultPickerMaxVisible).
	MaxVisible int
	Columns    []components.Column     // Column specifications forwarded to OptionList
	Bindings   []components.KeyBinding // Optional navigation shortcuts rendered inline via KeyboardHint
	// GroupLabel is forwarded to OptionList to render a muted heading whenever the
	// grouping changes between adjacent options.
	GroupLabel func(opt components.Option) string
	Filterable bool
	// FilterSafeKeys makes a filterable picker filter-first: single printable
	// key bindings (letters, digits, and "space") never fire ConfirmActions,
	// InputActions, or Keys while browsing, so every keystroke reaches the
	// filter box. Bind function keys or chords (f2, ctrl+s) in that mode.
	FilterSafeKeys bool
	// Footer renders a muted one-line detail for the highlighted option below
	// the list, e.g. a model description that would not fit in a row.
	Footer func(opt components.Option) string
	// FooterNode renders a custom detail block for the highlighted option below
	// the list, e.g. a model's effort selector. A nil node renders nothing.
	FooterNode     func(opt components.Option) kx.Node
	OnOpen         func()
	OnSelect       func(opt components.Option)
	Keys           map[string]func(opt components.Option)
	ConfirmActions map[string]ConfirmAction
	InputActions   map[string]InputAction
	OnCancel       func()
}

// Picker is a trail functional component managing interactive item selection,
// filtering, custom actions, and keyboard navigation.
var Picker = kx.FC("Picker", func(props PickerProps) kx.Node {
	sheet := styles.Use(NewPickerStyles)
	winSize := ui.UseViewportSize()

	filter, setFilter := kx.UseState("")
	modal, setModal := kx.UseState(pickerModalState{mode: pickerModeBrowse})
	notice, setNotice := kx.UseState("")

	filterInputRef := kx.UseRef[dom.Element](nil)
	actionInputRef := kx.UseRef[dom.Element](nil)

	kx.UseEffect(func() {
		if props.OnOpen != nil {
			props.OnOpen()
		}
	})

	st := modal()
	trail.UseFocus(filterInputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  props.Filterable && st.mode == pickerModeBrowse,
	})
	trail.UseFocus(actionInputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  st.mode == pickerModeInput,
	})

	filtered := kx.UseMemo(func() []components.Option {
		return filterOptions(props.Options, filter())
	}, props.Options, filter())

	cursor := components.UseCursor(len(filtered), initialCursor(props.Options))
	cur := cursor.Index

	handleBrowseKey := func(ke event.KeyEvent) bool {
		if notice() != "" {
			setNotice("")
		}
		// A filter-safe picker is filter-first: a plain printable keystroke is
		// never an action (not even vim-style cursor moves), so queries like
		// "sonnet" reach the filter box intact.
		if props.FilterSafeKeys && props.Filterable && isFilterTypedKey(ke) {
			return false
		}

		if cursor.HandleKey(ke) {
			return true
		}

		switch {
		case ke.MatchString("enter"):
			if len(filtered) > 0 && props.OnSelect != nil {
				props.OnSelect(filtered[cur])
			}

			return true

		case ke.MatchString("esc", "escape"):
			if props.OnCancel != nil {
				props.OnCancel()
			}

			return true
		}

		for _, k := range slices.Sorted(maps.Keys(props.ConfirmActions)) {
			if ke.MatchString(k) && len(filtered) > 0 {
				ca := props.ConfirmActions[k]
				if ca.DisabledReason != nil {
					if reason := strings.TrimSpace(ca.DisabledReason(filtered[cur])); reason != "" {
						setNotice(reason)
						return true
					}
				}

				if ca.Prompt != nil && strings.TrimSpace(ca.Prompt(filtered[cur])) == "" {
					return true
				}
				setModal(pickerModalState{
					mode:          pickerModeConfirm,
					targetOpt:     filtered[cur],
					activeConfirm: ca,
				})

				return true
			}
		}

		for _, k := range slices.Sorted(maps.Keys(props.InputActions)) {
			if ke.MatchString(k) && len(filtered) > 0 {
				ia := props.InputActions[k]
				if ia.DisabledReason != nil {
					if reason := strings.TrimSpace(ia.DisabledReason(filtered[cur])); reason != "" {
						setNotice(reason)
						return true
					}
				}

				initVal := ""
				if ia.InitialValue != nil {
					initVal = ia.InitialValue(filtered[cur])
				}
				setModal(pickerModalState{
					mode:        pickerModeInput,
					targetOpt:   filtered[cur],
					activeInput: ia,
					inputVal:    initVal,
				})

				return true
			}
		}

		for _, k := range slices.Sorted(maps.Keys(props.Keys)) {
			if ke.MatchString(k) && len(filtered) > 0 {
				props.Keys[k](filtered[cur])
				return true
			}
		}

		return false
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		mst := modal()
		if mst.mode == pickerModeConfirm {
			if input == "y" || input == "Y" || k.MatchString("y", "enter") {
				if mst.activeConfirm.OnConfirm != nil {
					mst.activeConfirm.OnConfirm(mst.targetOpt)
				}
				setModal(pickerModalState{mode: pickerModeBrowse})

				return
			}

			if input == "n" || input == "N" || k.MatchString("n", "esc", "escape") {
				setModal(pickerModalState{mode: pickerModeBrowse})
				return
			}

			return
		}

		if mst.mode == pickerModeBrowse && !props.Filterable {
			handleBrowseKey(k)
		}
	})

	fullscreen := components.UseFullscreen()

	maxVis := props.MaxVisible
	if maxVis <= 0 {
		maxVis = components.PickerMaxVisible(int(winSize.Height), fullscreen)
	}

	return ui.Box.Style(sheet.Panel,
		kx.If(props.Title != "", func() kx.Node {
			return ui.Box.Style(sheet.Row, ui.Span.Style(sheet.Title, kx.Text(props.Title)))
		}),
		kx.If(props.Subtitle != "", func() kx.Node {
			return ui.Box.Style(sheet.Row.When(!props.Filterable, sheet.SubtitleSpacing),
				ui.Span.Style(sheet.Muted, kx.Text(props.Subtitle)))
		}),
		kx.If(props.Filterable && st.mode == pickerModeBrowse, func() kx.Node {
			return ui.Box.Style(sheet.InputRow, ui.Span.Style(sheet.FilterLabel, kx.Text("Filter:")),
				ui.Input(ui.InputProps{
					Ref:   filterInputRef,
					Value: filter(),
					Style: sheet.Input,
					OnValueChange: func(val string) {
						setFilter(val)
						cursor.Set(0)
					},
					OnKeyDown: func(ke *event.KeyEvent) {
						if handleBrowseKey(*ke) {
							ke.PreventDefault()
							ke.StopPropagation()
						}
					},
				}),
			)
		}),
		props.Header,
		components.OptionList.Props(components.OptionListProps{
			Options:    filtered,
			Selected:   cur,
			EmptyText:  "  No matching options.",
			MaxVisible: maxVis,
			Columns:    props.Columns,
			Styles: &components.OptionListStyles{
				Option:      sheet.Secondary,
				Selected:    sheet.Highlight,
				Description: sheet.Muted,
			},
			GroupLabel: props.GroupLabel,
			OnHover: func(index int, _ components.Option) {
				if st.mode == pickerModeBrowse {
					cursor.Set(index)
				}
			},
			OnSelect: func(index int, opt components.Option) {
				if st.mode != pickerModeBrowse {
					return
				}
				cursor.Set(index)

				if props.OnSelect != nil {
					props.OnSelect(opt)
				}
			},
		}),
		PickerFooter.Props(PickerFooterProps{
			Footer:   props.Footer,
			Filtered: filtered,
			Cursor:   cur,
			Width:    int(winSize.Width),
		}),
		kx.If(props.FooterNode != nil && len(filtered) > 0, func() kx.Node {
			return props.FooterNode(filtered[cur])
		}),
		kx.If(st.mode == pickerModeConfirm, func() kx.Node {
			return PickerConfirmation.Props(PickerConfirmationProps{
				Modal: st,
			})
		}),
		kx.If(st.mode == pickerModeInput, func() kx.Node {
			return kx.Fragment(trail.Newline(1), ui.Box.Style(sheet.InputRow,
				ui.Span.Style(sheet.ActionLabel, kx.Text(st.activeInput.Prompt)),
				ui.Input(ui.InputProps{
					Ref:   actionInputRef,
					Value: st.inputVal,
					Style: sheet.Input,
					OnValueChange: func(val string) {
						current := modal()
						current.inputVal = val
						setModal(current)
					},
					OnKeyDown: func(ke *event.KeyEvent) {
						switch {
						case ke.MatchString("enter"):
							ke.PreventDefault()
							ke.StopPropagation()

							current := modal()
							if current.activeInput.OnSubmit != nil {
								current.activeInput.OnSubmit(current.targetOpt, current.inputVal)
							}
							setModal(pickerModalState{mode: pickerModeBrowse})

						case ke.MatchString("esc", "escape"):
							ke.PreventDefault()
							ke.StopPropagation()
							setModal(pickerModalState{mode: pickerModeBrowse})
						}
					},
				}),
			))
		}),
		kx.If(notice() != "", func() kx.Node {
			return ui.Span.Style(sheet.Notice, kx.Textf("  %s", notice()))
		}),
		components.KeyboardHint.Props(components.KeyboardHintProps{Bindings: pickerBindings(st.mode, props.Bindings)}),
	)
})

type PickerConfirmationProps struct {
	Modal pickerModalState
}

var PickerConfirmation = kx.FC("PickerConfirmation", func(props PickerConfirmationProps) kx.Node {
	sheet := styles.Use(NewPickerStyles)

	promptText := ""
	if props.Modal.activeConfirm.Prompt != nil {
		promptText = props.Modal.activeConfirm.Prompt(props.Modal.targetOpt)
	}

	return kx.Fragment(trail.Newline(1), ui.Box.Style(sheet.Row,
		ui.Span.Style(sheet.Highlight, kx.Textf("? %s ", promptText)),
		ui.Span.Style(sheet.Secondary, kx.Text("(y/N)"))))
})

type PickerFooterProps struct {
	Footer   func(components.Option) string
	Filtered []components.Option
	Cursor   int
	Width    int
}

var PickerFooter = kx.FC("PickerFooter", func(props PickerFooterProps) kx.Node {
	sheet := styles.Use(NewPickerStyles)

	if props.Footer == nil || len(props.Filtered) == 0 {
		return nil
	}

	detail := strings.TrimSpace(props.Footer(props.Filtered[props.Cursor]))
	if detail == "" {
		return nil
	}

	if props.Width > 2 {
		detail = format.CompactSingleLine(detail, props.Width-2)
	}

	return ui.Box.Style(sheet.Row, ui.Span.Style(sheet.Footer, kx.Textf("  %s", detail)))
})

// DefaultPickerBindings defines the default keyboard shortcuts displayed on the picker.
var DefaultPickerBindings = []components.KeyBinding{
	{Key: "↑/↓", Label: "Navigate"},
	{Key: "enter", Label: "Confirm"},
	{Key: "esc", Label: "Cancel"},
}

// ConfirmAction defines an inline confirmation prompt triggered by a custom key.
type ConfirmAction struct {
	Prompt         func(opt components.Option) string
	DisabledReason func(opt components.Option) string
	OnConfirm      func(opt components.Option)
}

// InputAction defines an inline text input prompt triggered by a custom key.
type InputAction struct {
	Prompt       string
	InitialValue func(opt components.Option) string
	// DisabledReason optionally explains, per option, why the prompt must not
	// open (e.g. the highlighted row is not editable). A non-empty reason
	// surfaces as an inline notice instead of the input modal.
	DisabledReason func(opt components.Option) string
	OnSubmit       func(opt components.Option, value string)
}

type pickerMode int

const (
	pickerModeBrowse pickerMode = iota
	pickerModeConfirm
	pickerModeInput
)

type pickerModalState struct {
	mode          pickerMode
	targetOpt     components.Option
	activeConfirm ConfirmAction
	activeInput   InputAction
	inputVal      string
}

// NewPicker constructs an initialized PickerProps with default bindings and cursor at current.
func NewPicker(title string, opts []components.Option, onSelect func(opt components.Option)) PickerProps {
	return PickerProps{
		Title:    title,
		Options:  opts,
		Bindings: DefaultPickerBindings,
		OnSelect: onSelect,
	}
}

// isFilterTypedKey reports whether the event is a plain unmodified printable
// keystroke destined for a filter input (Text is set for printable characters
// only, and chords like ctrl+s keep their modifier bits).
func isFilterTypedKey(ke event.KeyEvent) bool {
	return ke.Text != "" && ke.Mod == 0
}

func initialCursor(opts []components.Option) int {
	for i, opt := range opts {
		if opt.Current {
			return i
		}
	}

	return 0
}

func filterOptions(opts []components.Option, query string) []components.Option {
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return opts
	}
	var res []components.Option

	for _, opt := range opts {
		if strings.Contains(strings.ToLower(opt.Label), q) ||
			strings.Contains(strings.ToLower(opt.Description), q) ||
			strings.Contains(strings.ToLower(opt.Value), q) ||
			strings.Contains(strings.ToLower(opt.Search), q) {
			res = append(res, opt)
			continue
		}
		match := false

		for _, cell := range opt.Cells {
			if strings.Contains(strings.ToLower(cell), q) {
				match = true
				break
			}
		}

		if match {
			res = append(res, opt)
		}
	}

	return res
}

func pickerBindings(mode pickerMode, bindings []components.KeyBinding) []components.KeyBinding {
	var activeBindings []components.KeyBinding

	switch mode {
	case pickerModeConfirm:
		activeBindings = []components.KeyBinding{
			{Key: "y/enter", Label: "Confirm"},
			{Key: "n/esc", Label: "Cancel"},
		}
	case pickerModeInput:
		activeBindings = []components.KeyBinding{
			{Key: "enter", Label: "Submit"},
			{Key: "esc", Label: "Cancel"},
		}
	default:
		activeBindings = bindings
		if len(activeBindings) == 0 {
			activeBindings = DefaultPickerBindings
		}
	}

	return activeBindings
}
