package components

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/AlexanderGrooff/mermaid-ascii/pkg/diagram"
	"github.com/AlexanderGrooff/mermaid-ascii/pkg/render"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// MermaidDiagramStyles holds themed styles for MermaidDiagram.
type MermaidDiagramStyles struct {
	Container style.Style
	Row       style.Style
	Border    style.Style
	Edge      style.Style
	Arrow     style.Style
	Text      style.Style
	EdgeLabel style.Style
}

func NewMermaidDiagramStyles(s *theme.Scheme) MermaidDiagramStyles {
	common := styles.NewCommon(s)

	return MermaidDiagramStyles{
		Container: common.Column.Display(style.DisplayFlex),
		Row: common.Row.
			Display(style.DisplayFlex).
			WhiteSpace(style.WhiteSpacePre),
		Border: style.S().
			Foreground(s.Color.Text.Secondary).
			WhiteSpace(style.WhiteSpacePre),
		Edge: style.S().
			Foreground(s.Color.Border.Focus).
			WhiteSpace(style.WhiteSpacePre),
		Arrow: style.S().
			Foreground(s.Color.Text.Accent).
			WhiteSpace(style.WhiteSpacePre),
		Text: common.Primary.WhiteSpace(style.WhiteSpacePre),
		EdgeLabel: style.S().
			Foreground(s.Color.Text.Secondary).
			Italic(true).
			WhiteSpace(style.WhiteSpacePre),
	}
}

func (s MermaidDiagramStyles) runStyle(kind mermaidRunKind) style.Style {
	switch kind {
	case mermaidRunBorder:
		return s.Border
	case mermaidRunEdge:
		return s.Edge
	case mermaidRunArrow:
		return s.Arrow
	case mermaidRunEdgeLabel:
		return s.EdgeLabel
	default:
		return s.Text
	}
}

// MermaidDiagramProps defines properties for rendering a Mermaid diagram in the terminal.
type MermaidDiagramProps struct {
	Source   string
	Fallback CodeBlockProps
	Style    style.Style
	MaxWidth int
}

// MermaidDiagram renders supported Mermaid diagrams as themed Unicode box-drawing art,
// falling back to CodeBlock with an Alert notice when syntax is unsupported or wider than the viewport.
var MermaidDiagram = kx.FC("MermaidDiagram", func(props MermaidDiagramProps) kx.Node {
	sheet := styles.Use(NewMermaidDiagramStyles)
	viewport := term.UseViewportSize()

	maxWidth := props.MaxWidth
	if maxWidth <= 0 {
		maxWidth = max(0, int(viewport.Width)-4)
	}

	res := kx.UseMemo(func() mermaidRenderResult {
		return renderMermaidLines(props.Source, maxWidth)
	}, props.Source, maxWidth)

	if !res.OK {
		fallback := props.Fallback
		fallback.Style = fallback.Style.MarginBottom(0)

		containerStyle := sheet.Container.Merge(props.Style)
		if fallback.Style.PaddingOpt().IsSet() {
			containerStyle = containerStyle.Padding(0)
		}

		return term.Box.Style(
			containerStyle,
			CodeBlock.Props(fallback),
			Alert.Props(AlertProps{
				Tone:    ToneMuted,
				Message: mermaidFallbackMessage(res, props.MaxWidth, int(viewport.Width)),
			}),
		)
	}

	return term.Box.Style(
		sheet.Container.Merge(props.Style),
		kx.Map(res.Lines, func(line mermaidLine, _ int) kx.Node {
			return term.Box.Style(
				sheet.Row,
				kx.Map(line, func(run mermaidRun, _ int) kx.Node {
					return term.Span.Style(sheet.runStyle(run.Kind), kx.Text(run.Text))
				}),
			)
		}),
	)
})

func init() {
	if lexers.Get("mermaid") == nil {
		lexers.Register(chroma.MustNewLexer(
			&chroma.Config{
				Name:    "Mermaid",
				Aliases: []string{"mermaid", "mmd"},
			},
			mermaidLexerRules,
		))
	}
}

func mermaidLexerRules() chroma.Rules {
	return chroma.Rules{
		"root": {
			{Pattern: `%%[^\n]*`, Type: chroma.CommentSingle},
			{
				Pattern: `\b(?:flowchart|graph|sequenceDiagram|erDiagram|classDiagram|` +
					`stateDiagram(?:-v2)?|gantt|pie|subgraph|end|participant|actor|` +
					`activate|deactivate|Note|over|left of|right of|loop|alt|else|` +
					`opt|par|and|critical|option|break|rect|autonumber|classDef|` +
					`class|style|linkStyle|click|title|section|direction)\b`,
				Type: chroma.Keyword,
			},
			{Pattern: `\b(?:TD|TB|BT|LR|RL|PK|FK|UK)\b`, Type: chroma.KeywordType},
			{Pattern: `"[^"\n]*"`, Type: chroma.LiteralStringDouble},
			{
				Pattern: `<<?-->>|<<?->>|-->>|->>|-.->|-\.-|==>|===|-->|---|->|` +
					`--x|-x|--\)|-\)|[|o}][|o{](?:--|\.\.)[|o}][|o{]`,
				Type: chroma.Operator,
			},
			{Pattern: `[\[\](){}|:;,]`, Type: chroma.Punctuation},
			{Pattern: `\b\d+(?:\.\d+)?\b`, Type: chroma.LiteralNumber},
			{Pattern: `[A-Za-z_][A-Za-z0-9_-]*`, Type: chroma.NameVariable},
			{Pattern: `\s+`, Type: chroma.Text},
			{Pattern: `.`, Type: chroma.Text},
		},
	}
}

type mermaidRunKind uint8

const (
	mermaidRunText mermaidRunKind = iota
	mermaidRunEdgeLabel
	mermaidRunBorder
	mermaidRunEdge
	mermaidRunArrow
)

type mermaidDiagramKind uint8

const (
	mermaidDiagramOther mermaidDiagramKind = iota
	mermaidDiagramGraph
	mermaidDiagramSequence
	mermaidDiagramER
)

const mermaidWidePad rune = 0

type mermaidBox struct {
	x1 int
	y1 int
	x2 int
	y2 int
}

func (b mermaidBox) containsStrict(other mermaidBox) bool {
	return other.x1 > b.x1 &&
		other.x2 < b.x2 &&
		other.y1 > b.y1 &&
		other.y2 < b.y2
}

func (b mermaidBox) onPerimeter(x, y int) bool {
	onVertWall := (x == b.x1 || x == b.x2) && y >= b.y1 && y <= b.y2
	onHorizWall := (y == b.y1 || y == b.y2) && x >= b.x1 && x <= b.x2

	return onVertWall || onHorizWall
}

func (b mermaidBox) insideStrict(x, y int) bool {
	return x > b.x1 && x < b.x2 && y > b.y1 && y < b.y2
}

type mermaidRun struct {
	Kind mermaidRunKind
	Text string
}

type mermaidLine []mermaidRun

type mermaidRenderResult struct {
	Lines        []mermaidLine
	OK           bool
	TooWide      bool
	DiagramWidth int
}

type mermaidRenderPadding struct {
	boxBorderPadding int
	paddingBetweenX  int
	paddingBetweenY  int
}

var (
	mermaidComfortablePadding = mermaidRenderPadding{
		boxBorderPadding: 1,
		paddingBetweenX:  3,
		paddingBetweenY:  2,
	}
	mermaidCompactPadding = mermaidRenderPadding{
		boxBorderPadding: 0,
		paddingBetweenX:  2,
		paddingBetweenY:  1,
	}
	paddingDirectiveRe       = regexp.MustCompile(`^(?i)padding[xy]\s*=\s*\d+$`)
	trailingArrowWithLabelRe = regexp.MustCompile(`(?:<-->|-->|-\.->|==>|---|--o|--x)(?:\s*\|[^|]*\|?)?$`)
	leadingArrowRe           = regexp.MustCompile(`^(?:<-->|-->|-\.->|==>|---|--o|--x)(?:\s|$|\|)`)
	graphEdgeOperators       = []string{"<-->", "-.->", "-->", "==>", "---", "--o", "--x"}
)

func mermaidFallbackMessage(res mermaidRenderResult, propMaxWidth, viewportWidth int) string {
	if !res.TooWide {
		return "Mermaid diagram cannot be rendered — showing source."
	}

	currentCols := propMaxWidth
	requiredCols := res.DiagramWidth

	if propMaxWidth <= 0 {
		currentCols = viewportWidth
		requiredCols = res.DiagramWidth + 4
	}

	return fmt.Sprintf(
		"Mermaid diagram needs at least %d columns (current: %d) — showing source.",
		requiredCols,
		currentCols,
	)
}

func renderMermaidLines(source string, maxWidth int) (res mermaidRenderResult) {
	defer func() {
		if recover() != nil {
			res = mermaidRenderResult{}
		}
	}()

	trimmed := strings.TrimSpace(source)
	if trimmed == "" || isMalformedGraphSource(trimmed) {
		return mermaidRenderResult{}
	}

	diagramKind := detectMermaidDiagramKind(trimmed)
	prepared := preprocessMermaidSource(trimmed, diagramKind)

	type renderAttempt struct {
		source  string
		padding mermaidRenderPadding
	}

	attempts := []renderAttempt{
		{source: prepared, padding: mermaidComfortablePadding},
	}

	if diagramKind == mermaidDiagramGraph {
		attempts = append(attempts, renderAttempt{
			source:  prepared,
			padding: mermaidCompactPadding,
		})

		if flipped, ok := flipGraphDirection(prepared); ok {
			attempts = append(attempts,
				renderAttempt{source: flipped, padding: mermaidComfortablePadding},
				renderAttempt{source: flipped, padding: mermaidCompactPadding},
			)
		}
	}

	var (
		chosenGrid [][]rune
		minWidth   int
		haveWidth  bool
	)

	for i, attempt := range attempts {
		grid, width, ok := tryRenderMermaidGrid(attempt.source, attempt.padding)
		if !ok {
			if i == 0 {
				return mermaidRenderResult{}
			}

			continue
		}

		if !haveWidth || width < minWidth {
			minWidth = width
			haveWidth = true
		}

		if width <= maxWidth {
			chosenGrid = grid

			break
		}
	}

	if !haveWidth {
		return mermaidRenderResult{}
	}

	if chosenGrid == nil {
		return mermaidRenderResult{
			TooWide:      true,
			DiagramWidth: minWidth,
		}
	}

	boxes := detectMermaidBoxes(chosenGrid)

	normalizeVerticalArrowStubs(chosenGrid, boxes)
	flattenBoxPerimeterJunctions(chosenGrid, boxes)
	cleanEdgeLabelStrokes(chosenGrid, boxes, diagramKind)
	relocateSeveredVerticalEdgeLabels(chosenGrid, boxes, diagramKind)
	addEdgeLabelSpacing(chosenGrid, boxes, diagramKind)

	parsed := classifyAndBuildLines(chosenGrid, boxes, diagramKind)

	return mermaidRenderResult{
		Lines: parsed,
		OK:    true,
	}
}

func tryRenderMermaidGrid(source string, padding mermaidRenderPadding) ([][]rune, int, bool) {
	cfg := diagram.DefaultConfig()
	cfg.UseAscii = false
	cfg.Verbose = false
	cfg.BoxBorderPadding = padding.boxBorderPadding
	cfg.PaddingBetweenX = padding.paddingBetweenX
	cfg.PaddingBetweenY = padding.paddingBetweenY
	cfg.MaxWidth = 0

	output, _, err := render.RenderDiagramWithStatus(source, cfg)
	if err != nil {
		return nil, 0, false
	}

	clean := ansi.Strip(output)

	rawLines := trimMermaidOutput(clean)
	if len(rawLines) == 0 {
		return nil, 0, false
	}

	actualMaxLineWidth := 0

	for _, line := range rawLines {
		if w := ansi.StringWidth(line); w > actualMaxLineWidth {
			actualMaxLineWidth = w
		}
	}

	return buildMermaidCellGrid(rawLines), actualMaxLineWidth, true
}

func detectMermaidDiagramKind(source string) mermaidDiagramKind {
	stripped, _ := diagram.StripFrontmatter(source)
	rawLines := strings.Split(strings.ReplaceAll(stripped, "\r\n", "\n"), "\n")

	headerIdx := findMermaidHeaderIndex(rawLines)
	if headerIdx < 0 {
		return mermaidDiagramOther
	}

	fields := strings.Fields(strings.TrimRight(rawLines[headerIdx], "; \t\r"))
	if len(fields) == 0 {
		return mermaidDiagramOther
	}

	switch fields[0] {
	case "graph", "flowchart":
		return mermaidDiagramGraph
	case "sequenceDiagram":
		return mermaidDiagramSequence
	case "erDiagram":
		return mermaidDiagramER
	default:
		return mermaidDiagramOther
	}
}

func findMermaidHeaderIndex(lines []string) int {
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "%%") || paddingDirectiveRe.MatchString(t) {
			continue
		}

		return i
	}

	return -1
}

func skipFrontmatterLines(lines []string) int {
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return 0
	}

	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return i + 1
		}
	}

	return 0
}

func flipGraphDirection(source string) (string, bool) {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	startIdx := skipFrontmatterLines(lines)

	relHeaderIdx := findMermaidHeaderIndex(lines[startIdx:])
	if relHeaderIdx < 0 {
		return "", false
	}

	headerIdx := startIdx + relHeaderIdx
	headerLine := lines[headerIdx]
	fields := strings.Fields(strings.TrimRight(headerLine, "; \t\r"))

	if len(fields) != 2 || (fields[0] != "graph" && fields[0] != "flowchart") {
		return "", false
	}

	var flippedDir string

	switch fields[1] {
	case "LR":
		flippedDir = "TD"
	case "RL":
		flippedDir = "BT"
	default:
		return "", false
	}

	kwIdx := strings.Index(headerLine, fields[0])
	rest := headerLine[kwIdx+len(fields[0]):]
	dirRelIdx := strings.Index(rest, fields[1])
	dirIdx := kwIdx + len(fields[0]) + dirRelIdx

	out := make([]string, len(lines))
	copy(out, lines)
	out[headerIdx] = headerLine[:dirIdx] + flippedDir + headerLine[dirIdx+len(fields[1]):]

	return strings.Join(out, "\n"), true
}

func preprocessMermaidSource(source string, kind mermaidDiagramKind) string {
	if kind != mermaidDiagramGraph {
		return source
	}

	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	startIdx := skipFrontmatterLines(lines)

	relHeaderIdx := findMermaidHeaderIndex(lines[startIdx:])
	if relHeaderIdx < 0 {
		return source
	}

	headerIdx := startIdx + relHeaderIdx
	out := make([]string, len(lines))
	copy(out, lines)

	for i := headerIdx + 1; i < len(lines); i++ {
		if lines[i] == "---" {
			break
		}

		if strings.HasPrefix(strings.TrimSpace(lines[i]), "%%") {
			continue
		}

		out[i] = unquoteGraphLineEdgeLabels(lines[i])
	}

	return strings.Join(out, "\n")
}

func unquoteGraphLineEdgeLabels(line string) string {
	var out strings.Builder
	inQuotes := false
	bracketDepth := 0
	parenDepth := 0
	braceDepth := 0

	for i := 0; i < len(line); {
		ch := line[i]

		if !inQuotes && strings.HasPrefix(line[i:], "%%") {
			out.WriteString(line[i:])

			break
		}

		if ch == '"' && !isEscapedBackslash(line, i) {
			inQuotes = !inQuotes
			out.WriteByte(ch)
			i++

			continue
		}

		if inQuotes {
			out.WriteByte(ch)
			i++

			continue
		}

		switch ch {
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case '|':
			if bracketDepth == 0 && parenDepth == 0 && braceDepth == 0 &&
				endsWithGraphEdgeOperator(out.String()) {
				if closeIdx, ok := findClosingPipeLabel(line, i+1); ok {
					inner := line[i+1 : closeIdx]
					unquoted, _ := stripEdgeLabelOuterQuotes(inner)
					padded := padGraphEdgeLabel(unquoted)

					out.WriteByte('|')
					out.WriteString(padded)
					out.WriteByte('|')
					i = closeIdx + 1

					continue
				}
			}
		}

		out.WriteByte(ch)
		i++
	}

	return out.String()
}

func endsWithGraphEdgeOperator(prefix string) bool {
	trimmed := strings.TrimRight(prefix, " \t")
	for _, op := range graphEdgeOperators {
		if strings.HasSuffix(trimmed, op) {
			return true
		}
	}

	return false
}

func findClosingPipeLabel(line string, start int) (int, bool) {
	inQuotes := false

	for j := start; j < len(line); j++ {
		if line[j] == '"' && !isEscapedBackslash(line, j) {
			inQuotes = !inQuotes

			continue
		}

		if !inQuotes && line[j] == '|' {
			return j, true
		}
	}

	for j := start; j < len(line); j++ {
		if line[j] == '|' {
			return j, true
		}
	}

	return 0, false
}

func stripEdgeLabelOuterQuotes(inner string) (string, bool) {
	trimmed := strings.TrimSpace(inner)
	if len(trimmed) <= 2 || trimmed[0] != '"' || trimmed[len(trimmed)-1] != '"' {
		return inner, false
	}

	for i := 1; i < len(trimmed)-1; i++ {
		if trimmed[i] == '"' && !isEscapedBackslash(trimmed, i) {
			return inner, false
		}
	}

	unquoted := strings.ReplaceAll(trimmed[1:len(trimmed)-1], `\"`, `"`)

	return unquoted, true
}

func padGraphEdgeLabel(label string) string {
	if strings.TrimSpace(label) == "" {
		return label
	}

	if !strings.HasPrefix(label, " ") {
		label = " " + label
	}

	if !strings.HasSuffix(label, " ") {
		label += " "
	}

	return label
}

func trimMermaidOutput(raw string) []string {
	split := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i, line := range split {
		split[i] = strings.TrimRight(line, " \t")
	}

	for len(split) > 0 && split[0] == "" {
		split = split[1:]
	}

	for len(split) > 0 && split[len(split)-1] == "" {
		split = split[:len(split)-1]
	}

	return split
}

func buildMermaidCellGrid(rawLines []string) [][]rune {
	grid := make([][]rune, len(rawLines))
	maxCols := 0

	for y, line := range rawLines {
		var row []rune

		for _, r := range line {
			w := ansi.StringWidth(string(r))
			row = append(row, r)

			for pad := 1; pad < w; pad++ {
				row = append(row, mermaidWidePad)
			}
		}

		grid[y] = row
		if len(row) > maxCols {
			maxCols = len(row)
		}
	}

	for y, row := range grid {
		if len(row) < maxCols {
			padded := make([]rune, maxCols)
			copy(padded, row)

			for x := len(row); x < maxCols; x++ {
				padded[x] = ' '
			}

			grid[y] = padded
		}
	}

	return grid
}

func detectMermaidBoxes(grid [][]rune) []mermaidBox {
	rows := len(grid)
	if rows < 3 {
		return nil
	}

	cols := len(grid[0])
	if cols < 3 {
		return nil
	}

	var boxes []mermaidBox

	for y1 := 0; y1 < rows-2; y1++ {
		for x1 := 0; x1 < cols-2; x1++ {
			if grid[y1][x1] != '┌' {
				continue
			}

			x2 := x1 + 1
			for x2 < cols && isHorizBoxBorderRune(grid[y1][x2]) {
				x2++
			}

			if x2 >= cols || grid[y1][x2] != '┐' || x2-x1 < 2 {
				continue
			}

			y2 := y1 + 1
			for y2 < rows && isVertBoxBorderRune(grid[y2][x1]) {
				y2++
			}

			if y2 >= rows || grid[y2][x1] != '└' || y2-y1 < 2 {
				continue
			}

			if grid[y2][x2] != '┘' {
				continue
			}

			validBottom := true

			for x := x1 + 1; x < x2; x++ {
				if !isHorizBoxBorderRune(grid[y2][x]) {
					validBottom = false

					break
				}
			}

			if !validBottom {
				continue
			}

			validRight := true

			for y := y1 + 1; y < y2; y++ {
				if !isVertBoxBorderRune(grid[y][x2]) {
					validRight = false

					break
				}
			}

			if validRight {
				boxes = append(boxes, mermaidBox{
					x1: x1,
					y1: y1,
					x2: x2,
					y2: y2,
				})
			}
		}
	}

	return boxes
}

func classifyBoxesHasInner(boxes []mermaidBox) []bool {
	hasInner := make([]bool, len(boxes))

	for i, outer := range boxes {
		for j, inner := range boxes {
			if i != j && outer.containsStrict(inner) {
				hasInner[i] = true

				break
			}
		}
	}

	return hasInner
}

func isCellInAnyBox(boxes []mermaidBox, x, y int) bool {
	for _, b := range boxes {
		if b.insideStrict(x, y) {
			return true
		}
	}

	return false
}

func isCellInLeafBox(boxes []mermaidBox, hasInner []bool, x, y int) bool {
	for i, b := range boxes {
		if !hasInner[i] && b.insideStrict(x, y) {
			return true
		}
	}

	return false
}

func isCellOnAnyBoxPerimeter(boxes []mermaidBox, x, y int) bool {
	for _, b := range boxes {
		if b.onPerimeter(x, y) {
			return true
		}
	}

	return false
}

func isBoxBottomEdgeCell(boxes []mermaidBox, grid [][]rune, x, y int) bool {
	r := grid[y][x]
	if r != '─' && r != '┴' && r != '┬' && r != '┼' {
		return false
	}

	for _, b := range boxes {
		if y == b.y2 && x > b.x1 && x < b.x2 {
			return true
		}
	}

	return false
}

func isBoxTopEdgeCell(boxes []mermaidBox, grid [][]rune, x, y int) bool {
	r := grid[y][x]
	if r != '─' && r != '┬' && r != '┴' && r != '┼' {
		return false
	}

	for _, b := range boxes {
		if y == b.y1 && x > b.x1 && x < b.x2 {
			return true
		}
	}

	return false
}

func normalizeVerticalArrowStubs(grid [][]rune, boxes []mermaidBox) {
	rows := len(grid)
	if rows < 4 || len(boxes) == 0 {
		return
	}

	cols := len(grid[0])

	for y := 1; y+2 < rows; y++ {
		for x := range cols {
			if isVertLineRune(grid[y][x]) &&
				!isCellInAnyBox(boxes, x, y) &&
				isBoxBottomEdgeCell(boxes, grid, x, y-1) &&
				grid[y+1][x] == '▲' &&
				continuesBelowUpArrow(grid[y+2][x]) {
				stub := grid[y][x]
				grid[y][x] = '▲'
				grid[y+1][x] = stub
			}

			if isVertLineRune(grid[y+1][x]) &&
				!isCellInAnyBox(boxes, x, y+1) &&
				isBoxTopEdgeCell(boxes, grid, x, y+2) &&
				grid[y][x] == '▼' &&
				continuesAboveDownArrow(grid[y-1][x]) {
				stub := grid[y+1][x]
				grid[y+1][x] = '▼'
				grid[y][x] = stub
			}
		}
	}
}

func flattenBoxPerimeterJunctions(grid [][]rune, boxes []mermaidBox) {
	if len(grid) == 0 || len(boxes) == 0 {
		return
	}

	hasInner := classifyBoxesHasInner(boxes)

	for i, b := range boxes {
		if hasInner[i] {
			continue
		}

		for x := b.x1 + 1; x < b.x2; x++ {
			switch grid[b.y2][x] {
			case '┬':
				grid[b.y2][x] = '─'
			case '┼':
				grid[b.y2][x] = '┴'
			}

			switch grid[b.y1][x] {
			case '┴':
				grid[b.y1][x] = '─'
			case '┼':
				grid[b.y1][x] = '┬'
			}
		}

		for y := b.y1 + 1; y < b.y2; y++ {
			switch grid[y][b.x2] {
			case '├':
				grid[y][b.x2] = '│'
			case '┼':
				grid[y][b.x2] = '┤'
			}

			switch grid[y][b.x1] {
			case '┤':
				grid[y][b.x1] = '│'
			case '┼':
				grid[y][b.x1] = '├'
			}
		}
	}
}

func cleanEdgeLabelStrokes(grid [][]rune, boxes []mermaidBox, kind mermaidDiagramKind) {
	if kind != mermaidDiagramGraph && kind != mermaidDiagramOther {
		return
	}

	rows := len(grid)
	if rows == 0 {
		return
	}

	cols := len(grid[0])
	hasInner := classifyBoxesHasInner(boxes)

	for y := range rows {
		for x := 0; x < cols; {
			if !isCleanableHorizStroke(grid, boxes, hasInner, x, y) {
				x++

				continue
			}

			end := x
			for end+1 < cols && isCleanableHorizStroke(grid, boxes, hasInner, end+1, y) {
				end++
			}

			lx := stepLeftOverPad(grid[y], x-1)
			rx := end + 1

			if lx >= 0 &&
				rx < cols &&
				isLabelTextRune(grid[y][lx]) &&
				isLabelTextRune(grid[y][rx]) &&
				!isCellInLeafBox(boxes, hasInner, lx, y) &&
				!isCellOnAnyBoxPerimeter(boxes, lx, y) &&
				!isCellInLeafBox(boxes, hasInner, rx, y) &&
				!isCellOnAnyBoxPerimeter(boxes, rx, y) {
				for k := x; k <= end; k++ {
					grid[y][k] = ' '
				}
			}

			x = end + 1
		}
	}
}

type mermaidElbowCorner struct {
	x     int
	y     int
	found bool
}

type mermaidHorizRun struct {
	y     int
	x1    int
	x2    int
	found bool
}

func (r mermaidHorizRun) length() int {
	if !r.found {
		return 0
	}

	return r.x2 - r.x1 + 1
}

func relocateSeveredVerticalEdgeLabels(grid [][]rune, boxes []mermaidBox, kind mermaidDiagramKind) {
	if kind != mermaidDiagramGraph && kind != mermaidDiagramOther {
		return
	}

	rows := len(grid)
	if rows < 3 {
		return
	}

	cols := len(grid[0])
	if cols == 0 {
		return
	}

	hasInner := classifyBoxesHasInner(boxes)

	for y := 1; y < rows-1; y++ {
		for x := 0; x < cols; {
			x1, x2, ok := nextEdgeLabelSpan(grid, boxes, hasInner, x, y)
			if !ok {
				break
			}

			col, ok := findUniqueSeveredVerticalCol(grid, x1, x2, y)
			if !ok {
				x = x2 + 1

				continue
			}

			topElbow, botElbow, hasElbow := findAdjacentElbowCorners(grid, boxes, hasInner, col, y)
			if !hasElbow {
				x = x2 + 1

				continue
			}

			label := make([]rune, x2-x1+1)
			copy(label, grid[y][x1:x2+1])
			stem := verticalStemRune(grid, col, y)

			if target, ok := pickLongestFittingElbowRun(grid, boxes, hasInner, topElbow, botElbow, len(label)); ok {
				writeLabelOnHorizontalRun(grid, target, label)
				clearSpanAndRestoreStem(grid[y], x1, x2, col, stem)
				x = x2 + 1

				continue
			}

			touchesElbow := (topElbow.found && topElbow.y == y-1) ||
				(botElbow.found && botElbow.y == y+1)
			if touchesElbow {
				dstStart, dstEnd, ok := findSideShiftPlacement(grid, boxes, hasInner, x1, x2, col, y, len(label))
				if ok {
					clearSpanAndRestoreStem(grid[y], x1, x2, col, stem)
					copy(grid[y][dstStart:dstEnd+1], label)
					x = max(x2, dstEnd) + 1

					continue
				}
			}

			x = x2 + 1
		}
	}
}

func isEdgeLabelCell(grid [][]rune, boxes []mermaidBox, hasInner []bool, x, y int) bool {
	if !isLabelTextRune(grid[y][x]) {
		return false
	}

	if isCellInLeafBox(boxes, hasInner, x, y) || isCellOnAnyBoxPerimeter(boxes, x, y) {
		return false
	}

	return !isSubgraphTitleCell(grid, boxes, hasInner, x, y)
}

func isEdgeLabelGapSpace(grid [][]rune, boxes []mermaidBox, hasInner []bool, x, y int) bool {
	if grid[y][x] != ' ' {
		return false
	}

	if isCellInLeafBox(boxes, hasInner, x, y) || isCellOnAnyBoxPerimeter(boxes, x, y) {
		return false
	}

	return !isSubgraphTitleCell(grid, boxes, hasInner, x, y)
}

func advanceThroughWidePad(row []rune, idx int) int {
	for idx+1 < len(row) && row[idx+1] == mermaidWidePad {
		idx++
	}

	return idx
}

func nextEdgeLabelSpan(grid [][]rune, boxes []mermaidBox, hasInner []bool, startX, y int) (int, int, bool) {
	row := grid[y]
	cols := len(row)

	x1 := startX
	for x1 < cols && !isEdgeLabelCell(grid, boxes, hasInner, x1, y) {
		x1++
	}

	if x1 >= cols {
		return 0, 0, false
	}

	x2 := advanceThroughWidePad(row, x1)

	for x2+1 < cols {
		next := x2 + 1
		if isEdgeLabelCell(grid, boxes, hasInner, next, y) {
			x2 = advanceThroughWidePad(row, next)

			continue
		}

		if isEdgeLabelGapSpace(grid, boxes, hasInner, next, y) &&
			next+1 < cols &&
			isEdgeLabelCell(grid, boxes, hasInner, next+1, y) {
			x2 = advanceThroughWidePad(row, next+1)

			continue
		}

		break
	}

	return x1, x2, true
}

func isVertConnectsDown(r rune) bool {
	switch r {
	case '│', '┆', '┊', '┌', '┐', '├', '┤', '┬', '┼':
		return true
	default:
		return false
	}
}

func isVertConnectsUp(r rune) bool {
	switch r {
	case '│', '┆', '┊', '└', '┘', '├', '┤', '┴', '┼':
		return true
	default:
		return false
	}
}

func findUniqueSeveredVerticalCol(grid [][]rune, x1, x2, y int) (int, bool) {
	col := -1
	count := 0

	for x := x1; x <= x2; x++ {
		if isVertConnectsDown(grid[y-1][x]) && isVertConnectsUp(grid[y+1][x]) {
			col = x
			count++
		}
	}

	return col, count == 1
}

func findAdjacentElbowCorners(
	grid [][]rune,
	boxes []mermaidBox,
	hasInner []bool,
	col, y int,
) (mermaidElbowCorner, mermaidElbowCorner, bool) {
	var topElbow, botElbow mermaidElbowCorner

	topY := y - 1
	for topY > 0 &&
		isVertLineRune(grid[topY][col]) &&
		!isCellOnAnyBoxPerimeter(boxes, col, topY) &&
		!isCellInLeafBox(boxes, hasInner, col, topY) {
		topY--
	}

	if topY >= 0 &&
		(grid[topY][col] == '┌' || grid[topY][col] == '┐') &&
		!isCellOnAnyBoxPerimeter(boxes, col, topY) &&
		!isCellInLeafBox(boxes, hasInner, col, topY) {
		topElbow = mermaidElbowCorner{
			x:     col,
			y:     topY,
			found: true,
		}
	}

	rows := len(grid)
	botY := y + 1

	for botY+1 < rows &&
		isVertLineRune(grid[botY][col]) &&
		!isCellOnAnyBoxPerimeter(boxes, col, botY) &&
		!isCellInLeafBox(boxes, hasInner, col, botY) {
		botY++
	}

	if botY < rows &&
		(grid[botY][col] == '└' || grid[botY][col] == '┘') &&
		!isCellOnAnyBoxPerimeter(boxes, col, botY) &&
		!isCellInLeafBox(boxes, hasInner, col, botY) {
		botElbow = mermaidElbowCorner{
			x:     col,
			y:     botY,
			found: true,
		}
	}

	return topElbow, botElbow, topElbow.found || botElbow.found
}

func traceElbowHorizontalRun(
	grid [][]rune,
	boxes []mermaidBox,
	hasInner []bool,
	corner mermaidElbowCorner,
) mermaidHorizRun {
	if !corner.found {
		return mermaidHorizRun{}
	}

	var dir int

	switch grid[corner.y][corner.x] {
	case '┌', '└':
		dir = 1
	case '┐', '┘':
		dir = -1
	default:
		return mermaidHorizRun{}
	}

	cols := len(grid[0])
	cx := corner.x + dir

	if cx < 0 || cx >= cols || !isCleanableHorizStroke(grid, boxes, hasInner, cx, corner.y) {
		return mermaidHorizRun{}
	}

	for cx+dir >= 0 &&
		cx+dir < cols &&
		isCleanableHorizStroke(grid, boxes, hasInner, cx+dir, corner.y) {
		cx += dir
	}

	hx1, hx2 := corner.x+1, cx
	if dir < 0 {
		hx1, hx2 = cx, corner.x-1
	}

	return mermaidHorizRun{
		y:     corner.y,
		x1:    hx1,
		x2:    hx2,
		found: true,
	}
}

func pickLongestFittingElbowRun(
	grid [][]rune,
	boxes []mermaidBox,
	hasInner []bool,
	topElbow, botElbow mermaidElbowCorner,
	labelWidth int,
) (mermaidHorizRun, bool) {
	minLen := labelWidth + 4
	topRun := traceElbowHorizontalRun(grid, boxes, hasInner, topElbow)
	botRun := traceElbowHorizontalRun(grid, boxes, hasInner, botElbow)

	var best mermaidHorizRun
	if topRun.found && topRun.length() >= minLen {
		best = topRun
	}

	if botRun.found && botRun.length() >= minLen && botRun.length() > best.length() {
		best = botRun
	}

	return best, best.found
}

func writeLabelOnHorizontalRun(grid [][]rune, run mermaidHorizRun, label []rune) {
	runLen := run.x2 - run.x1 + 1
	w := len(label)
	startX := run.x1 + (runLen-w)/2
	endX := startX + w - 1

	grid[run.y][startX-1] = ' '
	copy(grid[run.y][startX:endX+1], label)
	grid[run.y][endX+1] = ' '
}

func clearSpanAndRestoreStem(row []rune, x1, x2, col int, stem rune) {
	for x := x1; x <= x2; x++ {
		row[x] = ' '
	}

	row[col] = stem
}

func verticalStemRune(grid [][]rune, col, y int) rune {
	if isVertLineRune(grid[y-1][col]) {
		return grid[y-1][col]
	}

	if isVertLineRune(grid[y+1][col]) {
		return grid[y+1][col]
	}

	return '│'
}

func findSideShiftPlacement(
	grid [][]rune,
	boxes []mermaidBox,
	hasInner []bool,
	x1, x2, col, y, labelWidth int,
) (int, int, bool) {
	cols := len(grid[y])

	canPlace := func(dstStart, dstEnd, clearStart, clearEnd int) bool {
		if dstStart < 0 || dstEnd >= cols {
			return false
		}

		for x := max(0, clearStart); x <= min(cols-1, clearEnd); x++ {
			if isCellInLeafBox(boxes, hasInner, x, y) || isCellOnAnyBoxPerimeter(boxes, x, y) {
				return false
			}

			if grid[y][x] != ' ' && (x < x1 || x > x2) {
				return false
			}
		}

		return true
	}

	rightStart := col + 2
	rightEnd := col + 1 + labelWidth

	if canPlace(rightStart, rightEnd, col+1, col+2+labelWidth) {
		return rightStart, rightEnd, true
	}

	leftStart := col - 1 - labelWidth
	leftEnd := col - 2

	if canPlace(leftStart, leftEnd, col-2-labelWidth, col-1) {
		return leftStart, leftEnd, true
	}

	return 0, 0, false
}

func addEdgeLabelSpacing(grid [][]rune, boxes []mermaidBox, kind mermaidDiagramKind) {
	rows := len(grid)
	if rows == 0 {
		return
	}

	cols := len(grid[0])
	hasInner := classifyBoxesHasInner(boxes)

	for y := range rows {
		for x := 0; x < cols; {
			if !isHorizStrokeCellOutsideBoxes(grid, boxes, hasInner, x, y) {
				x++

				continue
			}

			end := x
			for end+1 < cols && isHorizStrokeCellOutsideBoxes(grid, boxes, hasInner, end+1, y) {
				end++
			}

			runLen := end - x + 1
			if runLen >= 2 {
				trimLeft := false
				trimRight := false

				lx := stepLeftOverPad(grid[y], x-1)
				if lx >= 0 &&
					!hasVerticalConnection(grid, x, y) &&
					isLabelTextRune(grid[y][lx]) &&
					!isCellInLeafBox(boxes, hasInner, lx, y) &&
					!isCellOnAnyBoxPerimeter(boxes, lx, y) &&
					(kind != mermaidDiagramER || !isERCardinalityCell(grid, boxes, lx, y)) {
					trimLeft = true
				}

				rx := end + 1
				if rx < cols &&
					!hasVerticalConnection(grid, end, y) &&
					isLabelTextRune(grid[y][rx]) &&
					!isCellInLeafBox(boxes, hasInner, rx, y) &&
					!isCellOnAnyBoxPerimeter(boxes, rx, y) &&
					(kind != mermaidDiagramER || !isERCardinalityCell(grid, boxes, rx, y)) {
					trimRight = true
				}

				remaining := runLen
				if trimLeft && remaining >= 2 {
					grid[y][x] = ' '
					remaining--
				}

				if trimRight && remaining >= 2 {
					grid[y][end] = ' '
				}
			}

			x = end + 1
		}
	}
}

func isCleanableHorizStroke(grid [][]rune, boxes []mermaidBox, hasInner []bool, x, y int) bool {
	return isHorizStrokeCellOutsideBoxes(grid, boxes, hasInner, x, y) &&
		!hasVerticalConnection(grid, x, y)
}

func isHorizStrokeCellOutsideBoxes(grid [][]rune, boxes []mermaidBox, hasInner []bool, x, y int) bool {
	return isHorizStrokeRune(grid[y][x]) &&
		!isCellInLeafBox(boxes, hasInner, x, y) &&
		!isCellOnAnyBoxPerimeter(boxes, x, y)
}

func stepLeftOverPad(row []rune, idx int) int {
	for idx >= 0 && row[idx] == mermaidWidePad {
		idx--
	}

	return idx
}

func hasVerticalConnection(grid [][]rune, x, y int) bool {
	if y > 0 && connectsDownFromAbove(grid[y-1][x]) {
		return true
	}

	if y+1 < len(grid) && connectsUpFromBelow(grid[y+1][x]) {
		return true
	}

	return false
}

func connectsDownFromAbove(r rune) bool {
	switch r {
	case '│', '┆', '┊', '┌', '┐', '├', '┤', '┬', '┼', '▼', '▲':
		return true
	default:
		return false
	}
}

func connectsUpFromBelow(r rune) bool {
	switch r {
	case '│', '┆', '┊', '└', '┘', '├', '┤', '┴', '┼', '▲', '▼':
		return true
	default:
		return false
	}
}

func continuesBelowUpArrow(r rune) bool {
	return connectsUpFromBelow(r)
}

func continuesAboveDownArrow(r rune) bool {
	return connectsDownFromAbove(r)
}

func classifyAndBuildLines(grid [][]rune, boxes []mermaidBox, kind mermaidDiagramKind) []mermaidLine {
	rows := len(grid)
	hasInner := classifyBoxesHasInner(boxes)
	parsed := make([]mermaidLine, 0, rows)

	for y := range rows {
		row := grid[y]
		end := len(row)

		for end > 0 && row[end-1] == ' ' {
			end--
		}

		if end == 0 {
			parsed = append(parsed, mermaidLine{{Kind: mermaidRunText, Text: ""}})

			continue
		}

		var runs mermaidLine
		var buf strings.Builder
		var curKind mermaidRunKind
		hasCur := false

		flush := func() {
			if hasCur && buf.Len() > 0 {
				runs = append(runs, mermaidRun{
					Kind: curKind,
					Text: buf.String(),
				})
				buf.Reset()
			}
		}

		for x := range end {
			r := row[x]
			if r == mermaidWidePad {
				continue
			}

			remapped := remapHeavyBoxRune(r)
			runKind := classifyMermaidCell(grid, boxes, hasInner, kind, x, y, r)

			if !hasCur {
				curKind = runKind
				hasCur = true
				buf.WriteRune(remapped)

				continue
			}

			if runKind != curKind {
				flush()
				curKind = runKind
			}

			buf.WriteRune(remapped)
		}

		flush()
		parsed = append(parsed, mergeBorderWhitespace(runs))
	}

	return parsed
}

func classifyMermaidCell(
	grid [][]rune,
	boxes []mermaidBox,
	hasInner []bool,
	kind mermaidDiagramKind,
	x, y int,
	r rune,
) mermaidRunKind {
	if isMermaidArrowRune(r) {
		return mermaidRunArrow
	}

	if isMermaidBorderRune(r) {
		if isCellOnAnyBoxPerimeter(boxes, x, y) || isCellInLeafBox(boxes, hasInner, x, y) {
			return mermaidRunBorder
		}

		return mermaidRunEdge
	}

	if kind == mermaidDiagramER && isERCardinalityCell(grid, boxes, x, y) {
		return mermaidRunEdge
	}

	if isCellInLeafBox(boxes, hasInner, x, y) || isSubgraphTitleCell(grid, boxes, hasInner, x, y) {
		return mermaidRunText
	}

	return mermaidRunEdgeLabel
}

func isSubgraphTitleCell(grid [][]rune, boxes []mermaidBox, hasInner []bool, x, y int) bool {
	inOuter := false

	for i, b := range boxes {
		if hasInner[i] && b.insideStrict(x, y) {
			inOuter = true

			break
		}
	}

	if !inOuter {
		return false
	}

	row := grid[y]

	lx := x
	for lx > 0 && isLabelTextRune(row[lx-1]) {
		lx--
	}

	rx := x
	for rx+1 < len(row) && isLabelTextRune(row[rx+1]) {
		rx++
	}

	if lx > 0 && (isHorizStrokeRune(row[lx-1]) || isMermaidArrowRune(row[lx-1])) {
		return false
	}

	if rx+1 < len(row) && (isHorizStrokeRune(row[rx+1]) || isMermaidArrowRune(row[rx+1])) {
		return false
	}

	return true
}

func isERCardinalityCell(grid [][]rune, boxes []mermaidBox, x, y int) bool {
	if isCellInAnyBox(boxes, x, y) || isCellOnAnyBoxPerimeter(boxes, x, y) {
		return false
	}

	row := grid[y]
	if !isERCardinalityRune(row[x]) {
		return false
	}

	start := x
	for start > 0 && isERCardinalityRune(row[start-1]) {
		start--
	}

	end := x
	for end+1 < len(row) && isERCardinalityRune(row[end+1]) {
		end++
	}

	if end-start+1 != 2 {
		return false
	}

	left := rune(0)
	if start > 0 {
		left = row[start-1]
	}

	right := rune(0)
	if end+1 < len(row) {
		right = row[end+1]
	}

	return (isBoxAnchorBorderRune(left) && isMermaidBorderRune(right)) ||
		(isBoxAnchorBorderRune(right) && isMermaidBorderRune(left))
}

func isBoxAnchorBorderRune(r rune) bool {
	switch r {
	case '┌', '┐', '└', '┘', '│', '├', '┤', '┬', '┴', '┼':
		return true
	default:
		return false
	}
}

func isERCardinalityRune(r rune) bool {
	return r == '|' || r == 'o' || r == '{' || r == '}'
}

func remapHeavyBoxRune(r rune) rune {
	switch r {
	case '─':
		return '━'
	case '│':
		return '┃'
	case '┌':
		return '┏'
	case '┐':
		return '┓'
	case '└':
		return '┗'
	case '┘':
		return '┛'
	case '├':
		return '┣'
	case '┤':
		return '┫'
	case '┬':
		return '┳'
	case '┴':
		return '┻'
	case '┼':
		return '╋'
	case '╴':
		return '╸'
	case '╵':
		return '╹'
	case '╶':
		return '╺'
	case '╷':
		return '╻'
	case '╌':
		return '╍'
	case '┄':
		return '┅'
	case '┆':
		return '┇'
	case '┈':
		return '┉'
	case '┊':
		return '┋'
	case '►':
		return '▶'
	case '◄':
		return '◀'
	default:
		return r
	}
}

func mergeBorderWhitespace(runs mermaidLine) mermaidLine {
	if len(runs) < 3 {
		return runs
	}

	merged := make(mermaidLine, 0, len(runs))

	for i := 0; i < len(runs); i++ {
		cur := runs[i]
		isSpaceOnly := (cur.Kind == mermaidRunText || cur.Kind == mermaidRunEdgeLabel) &&
			strings.Trim(cur.Text, " ") == ""

		if isSpaceOnly &&
			len(merged) > 0 &&
			i+1 < len(runs) &&
			merged[len(merged)-1].Kind == runs[i+1].Kind &&
			(runs[i+1].Kind == mermaidRunBorder || runs[i+1].Kind == mermaidRunEdge) {
			merged[len(merged)-1].Text += cur.Text + runs[i+1].Text
			i++

			continue
		}

		merged = append(merged, cur)
	}

	return merged
}

func isHorizBoxBorderRune(r rune) bool {
	return r == '─' || r == '┬' || r == '┴' || r == '┼'
}

func isVertBoxBorderRune(r rune) bool {
	return r == '│' || r == '├' || r == '┤' || r == '┼'
}

func isHorizStrokeRune(r rune) bool {
	return r == '─' || r == '┄' || r == '╌' || r == '┈'
}

func isVertLineRune(r rune) bool {
	return r == '│' || r == '┆' || r == '┊'
}

func isLabelTextRune(r rune) bool {
	return r != 0 &&
		r != ' ' &&
		r != '\t' &&
		!isMermaidBorderRune(r) &&
		!isMermaidArrowRune(r)
}

func isMermaidArrowRune(r rune) bool {
	switch r {
	case '▶', '◀', '▲', '▼', '►', '◄', '▸', '◂', '▴', '▾':
		return true
	default:
		return false
	}
}

func isMermaidBorderRune(r rune) bool {
	return r >= 0x2500 && r <= 0x257F
}

// isMalformedGraphSource rejects incomplete mid-stream graph/flowchart syntax
// (dangling arrows or unclosed delimiters) that mermaid-ascii's graph parser
// otherwise turns into bare text nodes instead of returning an error.
func isMalformedGraphSource(source string) bool {
	stripped, _ := diagram.StripFrontmatter(source)
	rawLines := strings.Split(strings.ReplaceAll(stripped, "\r\n", "\n"), "\n")

	headerIdx := -1

	for i, line := range rawLines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "%%") {
			continue
		}

		headerIdx = i

		break
	}

	if headerIdx < 0 {
		return false
	}

	headerFields := strings.Fields(strings.TrimRight(rawLines[headerIdx], "; \t\r"))
	if len(headerFields) == 0 || (headerFields[0] != "graph" && headerFields[0] != "flowchart") {
		return false
	}

	inQuotes := false
	bracketDepth := 0
	parenDepth := 0
	braceDepth := 0

	var logical strings.Builder

	checkLogical := func(s string) bool {
		t := strings.TrimSpace(s)
		if t == "" {
			return false
		}

		masked := maskQuotedAndBracketed(t)

		return trailingArrowWithLabelRe.MatchString(masked) || leadingArrowRe.MatchString(masked)
	}

	for _, raw := range rawLines[headerIdx+1:] {
		if raw == "---" {
			break
		}

		if strings.HasPrefix(strings.TrimSpace(raw), "%%") {
			continue
		}

		line := stripGraphInlineComment(raw)
		if strings.TrimSpace(line) == "" && !inQuotes && bracketDepth == 0 && parenDepth == 0 && braceDepth == 0 {
			continue
		}

		for i := 0; i < len(line); i++ {
			ch := line[i]
			if ch == '"' && !isEscapedBackslash(line, i) {
				inQuotes = !inQuotes

				continue
			}

			if inQuotes {
				continue
			}

			switch ch {
			case '[':
				bracketDepth++
			case ']':
				if bracketDepth > 0 {
					bracketDepth--
				}
			case '(':
				parenDepth++
			case ')':
				if parenDepth > 0 {
					parenDepth--
				}
			case '{':
				braceDepth++
			case '}':
				if braceDepth > 0 {
					braceDepth--
				}
			}
		}

		if logical.Len() > 0 {
			logical.WriteByte(' ')
		}

		logical.WriteString(line)

		if !inQuotes && bracketDepth == 0 && parenDepth == 0 && braceDepth == 0 {
			if checkLogical(logical.String()) {
				return true
			}

			logical.Reset()
		}
	}

	if inQuotes || bracketDepth > 0 || parenDepth > 0 || braceDepth > 0 {
		return true
	}

	return checkLogical(logical.String())
}

func stripGraphInlineComment(line string) string {
	inQuotes := false

	for i := 0; i < len(line); i++ {
		if line[i] == '"' && !isEscapedBackslash(line, i) {
			inQuotes = !inQuotes

			continue
		}

		if !inQuotes && strings.HasPrefix(line[i:], "%%") {
			return strings.TrimSpace(line[:i])
		}
	}

	return strings.TrimSpace(line)
}

func isEscapedBackslash(s string, idx int) bool {
	count := 0

	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}

	return count%2 == 1
}

func maskQuotedAndBracketed(line string) string {
	var out strings.Builder
	inQuotes := false
	depth := 0

	for i := 0; i < len(line); i++ {
		ch := line[i]
		if ch == '"' && !isEscapedBackslash(line, i) {
			if !inQuotes && depth == 0 {
				out.WriteByte('_')
			}

			inQuotes = !inQuotes

			continue
		}

		if inQuotes {
			continue
		}

		switch ch {
		case '[', '(', '{':
			if depth == 0 {
				out.WriteByte('_')
			}

			depth++
		case ']', ')', '}':
			if depth > 0 {
				depth--
			}
		default:
			if depth == 0 && !unicode.IsControl(rune(ch)) {
				out.WriteByte(ch)
			}
		}
	}

	return strings.TrimSpace(out.String())
}
