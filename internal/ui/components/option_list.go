package components

import (
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// DefaultPickerMaxVisible is the default number of visible options in a picker before scrolling.
const DefaultPickerMaxVisible = 8

// DefaultAutocompleteMaxVisible is the default number of visible options in autocomplete.
const DefaultAutocompleteMaxVisible = 5

// Column defines the width, alignment, and optional cell style for a column in OptionList.
type Column struct {
	Width int             // 0 = flexible / remaining space, >0 = fixed width in cells
	Align style.TextAlign // style.TextAlignLeft (default), style.TextAlignCenter, style.TextAlignRight
	Style style.Style     // optional style override for unselected rows
}

// Option represents a selectable item in an interactive command picker or autocomplete list.
type Option struct {
	Value       string
	Label       string
	Description string
	// Search holds row text that should answer the picker's filter box without
	// being rendered, e.g. a grouping key that only appears as a section heading.
	Search    string
	Cells     []string
	CellNodes []kitex.Node
	Current   bool
	// Icon renders in the cursor gutter between the selection marker and the first
	// cell, so a row can carry a status glyph without spending a column on it.
	Icon kitex.Node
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
}

// OptionListStyles optionally overrides the theme's list styles.
type OptionListStyles struct {
	Option      style.Style
	Selected    style.Style
	Description style.Style
}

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
func (p OptionListProps) groupOf(opt Option) string {
	if p.GroupLabel == nil {
		return ""
	}

	return strings.TrimSpace(p.GroupLabel(opt))
}

// optionSectionRow renders one muted group heading. It spans the table's columns
// so the heading sits at the listing's left edge instead of inside the first
// column, which carries the cursor gutter. The heading lines up with a row's
// status glyph, and it gets a blank line above it so adjacent groups read as
// separate blocks. The listing's very first row keeps that line for whatever the
// caller already printed above the table, such as a title or count.
func optionSectionRow(label string, numCols int, first bool, sheet *optionListStyles) kitex.Node {
	return kitex.TR(kitex.TRProps{}, kitex.TD(kitex.TDProps{
		Style:   sheet.SectionCell.When(!first, sheet.SectionGap),
		ColSpan: numCols,
	}, kitex.Span.Style(sheet.Heading, kitex.Text(label))))
}

// optionIconRow renders the first cell of a row that carries a status glyph: the
// cursor gutter, the glyph (already styled by the caller), then the cell's own
// content, which keeps its row styling.
func optionIconRow(sheet *optionListStyles, prefix string, icon kitex.Node, cell string, sty style.Style) kitex.Node {
	return kitex.Box.Style(sheet.IconRow,
		kitex.Span.Style(sheet.Pre, kitex.Text(prefix)), icon,
		kitex.If(cell != "", func() kitex.Node { return kitex.Span.Style(sty, kitex.Textf(" %s", cell)) }),
	)
}

// OptionList is a functional component rendering a selectable or informational list of options as a table.
func OptionList(props OptionListProps) kitex.Node {
	return optionListFC.Props(props)
}

var optionListFC = kitex.FC("OptionList", func(props OptionListProps) kitex.Node {
	sheet := styles.Use(newOptionListStyles)
	offset, setOffset := kitex.UseState(0)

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

	kitex.UseEffect(func() {
		if targetOff != offset() {
			setOffset(targetOff)
		}
	}, targetOff)

	if len(props.Options) == 0 {
		if props.EmptyText == "" {
			return nil
		}

		return kitex.Box.Style(
			sheet.Row,
			kitex.Span.Style(rows.Option.WhiteSpace(style.WhiteSpacePre), kitex.Text(props.EmptyText)),
		)
	}

	above := start
	below := len(props.Options) - end

	tableNode := optionTable(&sheet, props, rows, start, end)
	if above == 0 && below == 0 {
		return tableNode
	}

	more := func(count int, arrow string) kitex.Node {
		return kitex.If(count > 0, func() kitex.Node {
			return kitex.Box.Style(
				sheet.Row,
				kitex.Span.Style(rows.Description.Merge(sheet.Pre), kitex.Textf("  %s %d more", arrow, count)),
			)
		})
	}

	return kitex.Box.Style(sheet.Outer, more(above, "↑"), tableNode, more(below, "↓"))
})

func optionTable(sheet *optionListStyles, props OptionListProps, rows OptionListStyles, start, end int) kitex.Node {
	visibleOpts := props.Options[start:end]
	hasCells := len(visibleOpts[0].Cells) > 0
	trs := make([]kitex.Node, 0, len(visibleOpts))
	numCols := max(len(props.Columns), 1)

	previousGroup := ""
	if start > 0 {
		previousGroup = props.groupOf(props.Options[start-1])
	}

	for relIdx, opt := range visibleOpts {
		origIdx := start + relIdx
		rowStyle := rows.Option
		prefix := "  "

		if props.Selected < 0 {
			rowStyle = rows.Description
		} else if origIdx == props.Selected {
			rowStyle = rows.Selected
			prefix = "❯ "
		}

		group := props.groupOf(opt)
		if group != "" && group != previousGroup {
			trs = append(trs, optionSectionRow(group, numCols, len(trs) == 0, sheet))
		}
		previousGroup = group

		trs = append(trs, optionRow(sheet, props, opt, hasCells, origIdx, prefix, rowStyle, rows.Description))
	}

	tableStyle := (style.Style{}).When(len(props.Columns) > 0, sheet.Full)

	return kitex.Table(kitex.TableProps{
		Style: tableStyle,
	}, kitex.TBody(kitex.TBodyProps{}, trs...))
}

func optionRow(
	sheet *optionListStyles,
	props OptionListProps,
	opt Option,
	hasCells bool,
	origIdx int,
	prefix string,
	rowStyle, description style.Style,
) kitex.Node {
	var tds []kitex.Node

	if hasCells && len(opt.Cells) > 0 {
		cells := slices.Clone(opt.Cells)
		last := len(cells) - 1
		cells[last] = withCurrentSuffix(cells[last], opt.Current)

		for colIdx, cell := range cells {
			tdStyle := sheet.Cell
			text := cell
			spanStyle := rowStyle

			if colIdx == 0 {
				tdStyle = tdStyle.WhiteSpace(style.WhiteSpacePre)
				text = prefix + cell
				spanStyle = rowStyle.WhiteSpace(style.WhiteSpacePre)
			}

			if colIdx < len(props.Columns) {
				colSpec := props.Columns[colIdx]
				if colSpec.Width > 0 {
					tdStyle = tdStyle.Width(style.Cells(colSpec.Width)).
						MinWidth(style.Cells(colSpec.Width))
					if colIdx != 0 {
						tdStyle = tdStyle.WhiteSpace(style.WhiteSpaceNoWrap)
					}
				} else {
					tdStyle = tdStyle.Width(style.Percent(100))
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

				if props.Selected != origIdx {
					spanStyle = rowStyle.Merge(colSpec.Style)
				}
			}

			var content kitex.Node

			switch {
			case colIdx == 0 && opt.Icon != nil:
				content = optionIconRow(sheet, prefix, opt.Icon, cell, spanStyle)
			case colIdx < len(opt.CellNodes) && opt.CellNodes[colIdx] != nil:
				content = opt.CellNodes[colIdx]
			default:
				content = kitex.Span.Style(spanStyle, kitex.Text(text))
			}

			if colIdx < len(props.Columns) && props.Columns[colIdx].Width == 0 {
				content = kitex.Box.Style(sheet.FlexCell,
					kitex.Box.Style(sheet.Ellipsis.TextAlign(props.Columns[colIdx].Align), content))
			}
			tds = append(tds, kitex.TD(kitex.TDProps{Style: tdStyle}, content))
		}
	} else {
		desc := format.CompactSingleLine(opt.Description, 60)

		labelCell := kitex.Span.Style(rowStyle.WhiteSpace(style.WhiteSpacePre), kitex.Text(prefix+opt.Label))
		if opt.Icon != nil {
			labelCell = optionIconRow(sheet, prefix, opt.Icon, opt.Label, rowStyle.WhiteSpace(style.WhiteSpacePre))
		}
		tds = []kitex.Node{
			kitex.TD(kitex.TDProps{
				Style: sheet.Cell.WhiteSpace(style.WhiteSpacePre),
			}, labelCell),
			kitex.TD(kitex.TDProps{}, kitex.Span.Style(description, kitex.Text(withCurrentSuffix(desc, opt.Current)))),
		}
	}

	return kitex.TR(kitex.TRProps{}, tds...)
}

type optionListStyles struct {
	FlexCell, Ellipsis                                                                                    style.Style
	Option, Selected, Description, Row, IconRow, Heading, SectionCell, SectionGap, Cell, Pre, Full, Outer style.Style
}

func newOptionListStyles(s *theme.Scheme) optionListStyles {
	common := styles.NewCommon(s)

	return optionListStyles{
		FlexCell: common.Row.Display(style.DisplayFlex).Width(style.Percent(100)),
		Ellipsis: style.S().Display(style.DisplayBlock).
			Width(style.Cells(0)).
			Flex(1, 1).
			MinWidth(style.Cells(0)).
			WhiteSpace(style.WhiteSpacePre).
			Overflow(style.OverflowHidden).
			TextOverflow(style.TextOverflowEllipsis),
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
		Cell:        style.S().Padding(0, 2, 0, 0),
		Pre:         style.S().WhiteSpace(style.WhiteSpacePre),
		Full:        style.S().Width(style.Percent(100)),
		Outer:       common.Column.Width(style.Percent(100)),
	}
}
