package components

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/core/diff"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// DiffProps defines the properties for rendering a unified diff.
type DiffProps struct {
	Text  string
	Path  string
	Lang  string
	Style style.Style
}

// AlignedRow represents a single line in a unified diff layout.
type AlignedRow struct {
	IsHeader   bool
	HeaderText string
	Op         diff.Op
	NumA       int
	NumB       int
	Text       string
}

func parseHunkHeader(line string) (aStart, bStart int, ok bool) {
	parts := strings.Split(line, "@@")
	if len(parts) < 3 {
		return 0, 0, false
	}
	spec := strings.TrimSpace(parts[1])

	fields := strings.Fields(spec)
	if len(fields) < 2 {
		return 0, 0, false
	}
	aStr := strings.TrimPrefix(fields[0], "-")
	bStr := strings.TrimPrefix(fields[1], "+")

	if idx := strings.IndexByte(aStr, ','); idx != -1 {
		aStr = aStr[:idx]
	}

	if idx := strings.IndexByte(bStr, ','); idx != -1 {
		bStr = bStr[:idx]
	}
	var errA, errB error
	aStart, errA = strconv.Atoi(aStr)

	bStart, errB = strconv.Atoi(bStr)
	if errA != nil || errB != nil {
		return 0, 0, false
	}

	return aStart, bStart, true
}

func parseUnifiedDiff(diffStr string) ([]AlignedRow, string) {
	lines := strings.Split(diffStr, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var rows []AlignedRow
	var extractedPath string
	lineA := 0
	lineB := 0

	for _, line := range lines {
		if strings.HasPrefix(line, "--- ") {
			continue
		}

		if after, ok := strings.CutPrefix(line, "+++ "); ok {
			if extractedPath == "" {
				p := strings.TrimSpace(after)
				p = strings.TrimPrefix(p, "b/")
				extractedPath = p
			}

			continue
		}

		if strings.HasPrefix(line, "@@") {
			aStart, bStart, ok := parseHunkHeader(line)
			if ok {
				lineA = aStart
				lineB = bStart
			}
			rows = append(rows, AlignedRow{
				IsHeader:   true,
				HeaderText: line,
			})

			continue
		}

		if strings.HasPrefix(line, "-") {
			rows = append(rows, AlignedRow{
				Op:   diff.OpDelete,
				NumA: lineA,
				Text: line[1:],
			})
			lineA++

			continue
		}

		if strings.HasPrefix(line, "+") {
			rows = append(rows, AlignedRow{
				Op:   diff.OpInsert,
				NumB: lineB,
				Text: line[1:],
			})
			lineB++

			continue
		}

		if strings.HasPrefix(line, " ") {
			rows = append(rows, AlignedRow{
				Op:   diff.OpEqual,
				NumA: lineA,
				NumB: lineB,
				Text: line[1:],
			})
			lineA++
			lineB++

			continue
		}

		if strings.HasPrefix(line, `\`) {
			continue
		}
		rows = append(rows, AlignedRow{
			Op:   diff.OpEqual,
			NumA: lineA,
			NumB: lineB,
			Text: line,
		})
		lineA++
		lineB++
	}

	return rows, extractedPath
}

// DiffView is a trail functional component rendering unified diff lines with syntax highlighting
// and theme-aware colors in a 3-column layout (gutter, separator, code).
func DiffView(props DiffProps) kitex.Node {
	return diffViewFC.Props(props)
}

var diffViewFC = kitex.FC("DiffView", func(props DiffProps) kitex.Node {
	sheet := styles.Use(newDiffViewStyles)

	diffText := strings.TrimSpace(props.Text)
	if diffText == "" {
		return nil
	}

	rows, extractedPath := parseUnifiedDiff(props.Text)
	if len(rows) == 0 {
		return nil
	}

	targetPath := props.Path
	if targetPath == "" {
		targetPath = extractedPath
	}

	var lexer chroma.Lexer
	if props.Lang != "" {
		lexer = lexers.Get(props.Lang)
	}

	if lexer == nil && targetPath != "" {
		lexer = lexers.Match(targetPath)
	}

	if lexer == nil {
		lexer = lexers.Fallback
	}
	lexer = chroma.Coalesce(lexer)

	var gutterSpans []kitex.Node
	var sepSpans []kitex.Node
	var codeSpans []kitex.Node

	for _, row := range rows {
		line := sheet.line(row)

		var gutterText string
		if row.IsHeader {
			gutterText = fmt.Sprintf("%12s\n", "")
		} else {
			numAStr := ""
			if row.NumA > 0 {
				numAStr = strconv.Itoa(row.NumA)
			}

			numBStr := ""
			if row.NumB > 0 {
				numBStr = strconv.Itoa(row.NumB)
			}
			sign := " "

			switch row.Op {
			case diff.OpDelete:
				sign = "-"
			case diff.OpInsert:
				sign = "+"
			}
			gutterText = fmt.Sprintf("%5s%5s %s\n", numAStr, numBStr, sign)
		}

		gutterSpans = append(gutterSpans, kitex.Span.Style(line.Gutter, kitex.Text(gutterText)))
		sepSpans = append(sepSpans, kitex.Span.Style(line.Separator, kitex.Text("│\n")))

		if row.IsHeader {
			codeSpans = append(codeSpans, kitex.Span.Style(sheet.Header, kitex.Text(row.HeaderText)))
			if line.bg != nil {
				if paddingLength := 500 - len(row.HeaderText); paddingLength > 0 {
					codeSpans = append(codeSpans, kitex.Span.Style(
						line.Space,
						kitex.Text(strings.Repeat(" ", paddingLength)),
					))
				}
			}

			codeSpans = append(codeSpans, kitex.Span.Style(line.Space, kitex.Text("\n")))
		} else {
			codeLine := strings.ReplaceAll(row.Text, "\t", "    ")

			iterator, err := lexer.Tokenise(nil, codeLine)
			if err != nil {
				codeSpans = append(codeSpans, kitex.Span.Style(line.Fallback, kitex.Text(codeLine)))
			} else {
				for tok := iterator(); tok != chroma.EOF; tok = iterator() {
					tokStyle := line.withBackground(uicomponents.ResolveTokenStyle(sheet.scheme, tok.Type))
					codeSpans = append(codeSpans, kitex.Span.Style(
						tokStyle, kitex.Text(tok.Value)))
				}
			}

			if line.bg != nil {
				if paddingLength := 500 - len(codeLine); paddingLength > 0 {
					codeSpans = append(codeSpans, kitex.Span.Style(
						line.Space,
						kitex.Text(strings.Repeat(" ", paddingLength)),
					))
				}
			}

			codeSpans = append(codeSpans, kitex.Span.Style(line.Space, kitex.Text("\n")))
		}
	}

	return kitex.Box.Style(sheet.Root.Merge(props.Style),
		kitex.Box.Style(sheet.Gutter, gutterSpans...),
		kitex.Box.Style(sheet.Separator, sepSpans...),
		kitex.Box.Style(sheet.Code, codeSpans...),
	)
})

type diffLineStyles struct {
	bg                                 color.Color
	Gutter, Separator, Space, Fallback style.Style
}

func (line *diffLineStyles) withBackground(base style.Style) style.Style {
	if line.bg != nil {
		return base.Background(line.bg)
	}

	return base
}

type diffViewStyles struct {
	scheme                                *theme.Scheme
	Root, Gutter, Separator, Code, Header style.Style
	Equal, Added, Removed, Hunk           diffLineStyles
}

func (sheet *diffViewStyles) line(row AlignedRow) *diffLineStyles {
	switch {
	case row.IsHeader:
		return &sheet.Hunk
	case row.Op == diff.OpDelete:
		return &sheet.Removed
	case row.Op == diff.OpInsert:
		return &sheet.Added
	default:
		return &sheet.Equal
	}
}

func newDiffViewStyles(s *theme.Scheme) *diffViewStyles {
	common := styles.NewCommon(s)
	pre := style.S().WhiteSpace(style.WhiteSpacePre)
	line := func(bg color.Color) diffLineStyles {
		row := diffLineStyles{bg: bg}
		row.Gutter = row.withBackground(pre.Merge(common.Muted))
		row.Separator = row.withBackground(pre.Foreground(s.Color.Border.Default))
		row.Space = row.withBackground(pre)
		row.Fallback = row.withBackground(pre.Merge(common.Primary))

		return row
	}
	fixed := func(width int) style.Style {
		return style.S().
			Width(style.Cells(width)).
			MinWidth(style.Cells(width)).
			MaxWidth(style.Cells(width)).
			Flex(0, 0)
	}
	hunk := line(s.Color.Diff.HunkBg)

	return &diffViewStyles{
		scheme: s,
		Root: common.Row.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)),
		Gutter:    fixed(12),
		Separator: fixed(1),
		Code: style.S().
			Flex(1, 1).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Header: hunk.Space.
			Bold(true).
			Foreground(s.Color.Diff.HunkText),
		Equal:   line(nil),
		Added:   line(s.Color.Diff.AddedBg),
		Removed: line(s.Color.Diff.RemovedBg),
		Hunk:    hunk,
	}
}
