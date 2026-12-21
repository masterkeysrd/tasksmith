package components

import (
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// OptionListStyles optionally overrides the theme's list styles.
type OptionListStyles struct {
	Option      style.Style
	Selected    style.Style
	Description style.Style
}

type OptionTableStyles struct {
	Option      style.Style
	Selected    style.Style
	Description style.Style
	Row         style.Style
	IconRow     style.Style
	RowHover    style.Style
	Heading     style.Style
	SectionCell style.Style
	SectionGap  style.Style
	Cell        style.Style
	Pre         style.Style
	Full        style.Style
	Outer       style.Style
}

func NewOptionTableStyles(s *theme.Scheme) OptionTableStyles {
	common := styles.NewCommon(s)

	return OptionTableStyles{
		Option: common.Secondary,
		Selected: style.S().
			Bold(true).
			Foreground(s.Color.Icon.Primary),
		Description: common.Muted,
		Heading: common.Muted.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		SectionCell: style.S().Padding(0, 0, 0, 2),
		SectionGap:  style.S().Padding(1, 0, 0, 2),
		Row:         common.Row,
		IconRow:     common.Row.MinWidth(style.Cells(0)),
		RowHover:    style.S().Background(styles.HoverBackground(s)),
		Cell:        style.S().Padding(0, 2, 0, 0),
		Pre:         style.S().WhiteSpace(style.WhiteSpacePre),
		Full:        style.S().Width(style.Pct(100)),
		Outer:       common.Column,
	}
}

// DefaultPickerMaxVisible is the default number of visible options in a picker before scrolling.
const DefaultPickerMaxVisible = 8

// DefaultAutocompleteMaxVisible is the default number of visible options in autocomplete.
const DefaultAutocompleteMaxVisible = 5

// Column defines the width, alignment, and optional cell style for a column in OptionList.
type Column struct {
	Width int             // 0 = flexible / remaining space, >0 = fixed width in cells
	Align style.TextAlign // style.TextAlignLeft (default), style.TextAlignCenter, style.TextAlignRight
	Clip  bool            // clip fixed-width content with an ellipsis instead of allowing overlap
	Style style.Style     // optional style override for unselected rows
}

// Option represents a selectable item in an interactive command picker or autocomplete list.
type Option struct {
	Value       string
	Label       string
	Description string
	// Search holds row text that should answer the picker's filter box without
	// being rendered, e.g. a grouping key that only appears as a section heading.
	Search      string
	Cells       []string
	CellNodes   []kx.Node
	Current     bool
	CurrentMark kx.Node
	// HideCurrentSuffix keeps Current for the initial cursor but skips the
	// trailing " • current" text, for rows that mark the current item themselves.
	HideCurrentSuffix bool
	// Icon renders in the cursor gutter between the selection marker and the first
	// cell, so a row can carry a status glyph without spending a column on it.
	Icon kx.Node
}

// OptionListProps defines the properties for the OptionList component.
type OptionListProps struct {
	Options    []Option
	Selected   int      // index of highlighted row, or -1 if no row is highlighted with "❯ "
	EmptyText  string   // optional message when len(Options) == 0 (e.g. "  No matching options.")
	MaxVisible int      // max number of rows visible simultaneously before sliding-window pagination
	Columns    []Column // column specifications (width, alignment, style override)
	Styles     *OptionListStyles
	// GroupLabel returns the heading a row belongs under. A muted heading row is
	// rendered whenever it changes, which keeps a listing scannable without
	// spending a column on the grouping.
	GroupLabel func(opt Option) string
	// OnSelect is called when a row is left-clicked, with its index in Options.
	OnSelect func(index int, opt Option)
	// OnHover is called when the pointer enters a row, with its index in Options.
	OnHover func(index int, opt Option)
}

// OptionList is a functional component rendering a selectable or informational list of options as a table.
var OptionList = kx.FC("OptionList", func(props OptionListProps) kx.Node {
	sheet := styles.Use(NewOptionTableStyles)
	offset, setOffset := kx.UseState(0)

	rows := OptionListStyles{
		Option:      sheet.Option,
		Selected:    sheet.Selected,
		Description: sheet.Description,
	}
	if props.Styles != nil {
		rows = *props.Styles
	}

	start := 0
	end := len(props.Options)
	targetOff := 0

	if props.MaxVisible > 0 && len(props.Options) > props.MaxVisible {
		off := offset()
		if props.Selected >= 0 {
			if props.Selected < off {
				off = props.Selected
			} else if props.Selected >= off+props.MaxVisible {
				off = props.Selected - props.MaxVisible + 1
			}
		}

		maxOff := len(props.Options) - props.MaxVisible
		if off < 0 {
			off = 0
		} else if off > maxOff {
			off = maxOff
		}

		targetOff = off
		start = off
		end = off + props.MaxVisible
	}

	kx.UseEffect(func() {
		if targetOff != offset() {
			setOffset(targetOff)
		}
	}, targetOff)

	if len(props.Options) == 0 {
		if props.EmptyText == "" {
			return nil
		}

		return ui.Box.Style(sheet.Row,
			ui.Span.Style(rows.Option.WhiteSpace(style.WhiteSpacePre),
				kx.Text(props.EmptyText),
			),
		)
	}

	previousGroup := ""
	if start > 0 {
		previousGroup = groupOf(props.Options[start-1], props.GroupLabel)
	}

	selected := -1
	if props.Selected >= 0 {
		selected = props.Selected - start
	}

	below := len(props.Options) - end
	fullWidth := len(props.Columns) > 0 || start > 0 || below > 0

	onSelect := props.OnSelect
	onHover := props.OnHover
	autoActions := kx.UseContext(autocompleteActionsCtx)

	if onSelect == nil && autoActions.onSelect != nil {
		cb := autoActions.onSelect
		onSelect = func(index int, _ Option) { cb(index) }
	}

	if onHover == nil && autoActions.onHover != nil {
		cb := autoActions.onHover
		onHover = func(index int, _ Option) { cb(index) }
	}

	return ui.Box.Style(sheet.Outer.When(fullWidth, sheet.Full),
		OptionOverflowRow.Props(OptionOverflowRowProps{
			Count: start,
			Arrow: "↑",
			Style: rows.Description,
		}),
		OptionTable.Props(OptionTableProps{
			Options:       props.Options[start:end],
			Start:         start,
			Selected:      selected,
			PreviousGroup: previousGroup,
			Columns:       props.Columns,
			GroupLabel:    props.GroupLabel,
			Rows:          rows,
			OnSelect:      onSelect,
			OnHover:       onHover,
		}),
		OptionOverflowRow.Props(OptionOverflowRowProps{
			Count: below,
			Arrow: "↓",
			Style: rows.Description,
		}),
	)
})

type OptionOverflowRowProps struct {
	Count int
	Arrow string
	Style style.Style
}

var OptionOverflowRow = kx.FC("OptionOverflowRow", func(p OptionOverflowRowProps) kx.Node {
	sheet := styles.Use(NewOptionTableStyles)

	if p.Count <= 0 {
		return nil
	}

	return ui.Box.Style(sheet.Row,
		ui.Span.Style(p.Style.Merge(sheet.Pre), kx.Textf("  %s %d more", p.Arrow, p.Count)),
	)
})

type OptionTableProps struct {
	Options       []Option
	Start         int
	Selected      int
	PreviousGroup string
	Columns       []Column
	GroupLabel    func(Option) string
	Rows          OptionListStyles
	OnSelect      func(index int, opt Option)
	OnHover       func(index int, opt Option)
}

var OptionTable = kx.FC("OptionTable", func(p OptionTableProps) kx.Node {
	sheet := styles.Use(NewOptionTableStyles)
	hasCells := len(p.Options[0].Cells) > 0
	trs := make([]kx.Node, 0, len(p.Options))
	numCols := max(len(p.Columns), 1)
	previousGroup := p.PreviousGroup

	for idx, opt := range p.Options {
		rowStyle := p.Rows.Option
		prefix := "  "

		if p.Selected < 0 {
			rowStyle = p.Rows.Description
		} else if idx == p.Selected {
			rowStyle = p.Rows.Selected
			prefix = "❯ "
		}

		group := groupOf(opt, p.GroupLabel)
		if group != "" && group != previousGroup {
			trs = append(trs, OptionSectionRow.Props(OptionSectionRowProps{
				Label:   group,
				NumCols: numCols,
				First:   len(trs) == 0,
			}))
		}
		previousGroup = group

		trs = append(trs, OptionRow.Props(OptionRowProps{
			Columns:     p.Columns,
			Option:      opt,
			Index:       p.Start + idx,
			HasCells:    hasCells,
			Selected:    idx == p.Selected,
			Prefix:      prefix,
			RowStyle:    rowStyle,
			Description: p.Rows.Description,
			OnSelect:    p.OnSelect,
			OnHover:     p.OnHover,
		}))
	}

	tableStyle := (style.Style{}).When(len(p.Columns) > 0, sheet.Full)

	return ui.Table(ui.TableProps{
		Style: tableStyle,
	}, ui.TBody(ui.TBodyProps{}, trs...))
})

type OptionRowProps struct {
	Columns     []Column
	Option      Option
	Index       int
	HasCells    bool
	Selected    bool
	Prefix      string
	RowStyle    style.Style
	Description style.Style
	OnSelect    func(index int, opt Option)
	OnHover     func(index int, opt Option)
}

var OptionRow = kx.FC("OptionRow", func(p OptionRowProps) kx.Node {
	sheet := styles.Use(NewOptionTableStyles)

	var tds []kx.Node

	if p.HasCells && len(p.Option.Cells) > 0 {
		cells := slices.Clone(p.Option.Cells)
		last := len(cells) - 1
		cells[last] = withCurrentSuffix(cells[last], p.Option.Current && !p.Option.HideCurrentSuffix)

		for colIdx, cell := range cells {
			tdStyle := sheet.Cell
			text := cell
			spanStyle := p.RowStyle

			if colIdx == 0 {
				tdStyle = tdStyle.WhiteSpace(style.WhiteSpacePre)
				text = p.Prefix + cell
				spanStyle = p.RowStyle.WhiteSpace(style.WhiteSpacePre)
			}

			if colIdx < len(p.Columns) {
				colSpec := p.Columns[colIdx]
				if colSpec.Width > 0 {
					tdStyle = tdStyle.
						Width(style.Cells(colSpec.Width)).
						MinWidth(style.Cells(colSpec.Width))
					if colSpec.Clip {
						tdStyle = tdStyle.
							Overflow(style.OverflowHidden).
							TextOverflow(style.TextOverflowEllipsis)
					}

					if colIdx != 0 {
						tdStyle = tdStyle.WhiteSpace(style.WhiteSpaceNoWrap)
					}
				} else {
					tdStyle = tdStyle.Width(style.Pct(100)).
						WhiteSpace(style.WhiteSpacePre).
						Overflow(style.OverflowHidden).
						TextOverflow(style.TextOverflowEllipsis)
				}

				if colSpec.Align != 0 {
					tdStyle = tdStyle.TextAlign(colSpec.Align)
					if colSpec.Align == style.TextAlignRight {
						if colIdx == len(cells)-1 {
							tdStyle = tdStyle.Padding(0, 0, 0, 0)
						} else {
							tdStyle = tdStyle.Padding(0, 2, 0, 0)
						}
					}
				}

				if !p.Selected {
					spanStyle = p.RowStyle.Merge(colSpec.Style)
				}
			}

			var content kx.Node

			switch {
			case colIdx == 0 && p.Option.Icon != nil:
				content = OptionIconRow.Props(OptionIconRowProps{
					Prefix: p.Prefix,
					Icon:   p.Option.Icon,
					Cell:   cell,
					Style:  spanStyle,
				})
			case colIdx < len(p.Option.CellNodes) && p.Option.CellNodes[colIdx] != nil:
				content = p.Option.CellNodes[colIdx]
			default:
				content = ui.Span.Style(spanStyle, kx.Text(text))
			}

			if colIdx == 0 && p.Option.Current && p.Option.CurrentMark != nil {
				content = ui.Span(ui.SpanProps{}, content, p.Option.CurrentMark)
			}

			tds = append(tds, ui.TD(ui.TDProps{Style: tdStyle}, content))
		}
	} else {
		desc := format.CompactSingleLine(p.Option.Description, 60)

		labelStyle := p.RowStyle.WhiteSpace(style.WhiteSpacePre)

		labelCell := ui.Span.Style(labelStyle, kx.Text(p.Prefix+p.Option.Label))
		if p.Option.Icon != nil {
			labelCell = OptionIconRow.Props(OptionIconRowProps{
				Prefix: p.Prefix,
				Icon:   p.Option.Icon,
				Cell:   p.Option.Label,
				Style:  labelStyle,
			})
		}
		showCurrent := p.Option.Current && !p.Option.HideCurrentSuffix
		tds = []kx.Node{
			ui.TD(ui.TDProps{
				Style: sheet.Cell.WhiteSpace(style.WhiteSpacePre),
			}, labelCell),
			ui.TD(ui.TDProps{}, ui.Span.Style(p.Description, kx.Text(withCurrentSuffix(desc, showCurrent)))),
		}
	}

	trProps := ui.TRProps{}
	if p.OnSelect != nil || p.OnHover != nil {
		trProps.Style = (style.Style{}).Hover(sheet.RowHover)
	}

	if p.OnSelect != nil {
		trProps.OnClick = func(ev *event.MouseEvent) {
			if ev.Button == event.ButtonLeft {
				p.OnSelect(p.Index, p.Option)
			}
		}
	}

	if p.OnHover != nil {
		trProps.OnMouseEnter = func(*event.MouseEvent) {
			p.OnHover(p.Index, p.Option)
		}
	}

	return ui.TR(trProps, tds...)
})

type OptionSectionRowProps struct {
	Label   string
	NumCols int
	First   bool
}

var OptionSectionRow = kx.FC("OptionSectionRow", func(p OptionSectionRowProps) kx.Node {
	sheet := styles.Use(NewOptionTableStyles)

	return ui.TR(ui.TRProps{}, ui.TD(ui.TDProps{
		Style:   sheet.SectionCell.When(!p.First, sheet.SectionGap),
		ColSpan: p.NumCols,
	}, ui.Span.Style(sheet.Heading, kx.Text(p.Label))))
})

type OptionIconRowProps struct {
	Prefix string
	Icon   kx.Node
	Cell   string
	Style  style.Style
}

var OptionIconRow = kx.FC("OptionIconRow", func(p OptionIconRowProps) kx.Node {
	sheet := styles.Use(NewOptionTableStyles)

	return ui.Box.Style(sheet.IconRow,
		ui.Span.Style(sheet.Pre, kx.Text(p.Prefix)),
		p.Icon,
		kx.If(p.Cell != "", func() kx.Node { return ui.Span.Style(p.Style, kx.Textf(" %s", p.Cell)) }),
	)
})

// withCurrentSuffix appends " • current" (or returns "current" if text is empty) when current is true.
func withCurrentSuffix(text string, current bool) string {
	if !current {
		return text
	}

	if text != "" {
		return text + " • current"
	}

	return "current"
}

// groupOf returns the heading an option belongs under, or "" when the listing is
// ungrouped or the accessor is unset.
func groupOf(opt Option, label func(Option) string) string {
	if label == nil {
		return ""
	}

	return strings.TrimSpace(label(opt))
}
