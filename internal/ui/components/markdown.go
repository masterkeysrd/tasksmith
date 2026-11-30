package components

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// MarkdownProps defines properties for the Markdown rendering component.
type MarkdownProps struct {
	Source          string
	Style           style.Style
	PlainCodeBlocks bool
	Attachments     []api.Attachment
	// OnAttachmentClick is called when a @file:, @sym:, or @skill: pill is clicked.
	// Receives the ref type ("file", "sym", "skill") and the raw value from the token.
	// If nil, pills are rendered as static badges.
	OnAttachmentClick func(refType, rawValue string)
	IsDirectory       func(path string) bool
}

var markdownEngine = goldmark.New(
	goldmark.WithExtensions(extension.Table),
	goldmark.WithParserOptions(
		parser.WithBlockParsers(util.Prioritized(mathBlockParser{}, 850)),
		parser.WithInlineParsers(
			util.Prioritized(mathInlineParser{}, 150),
			util.Prioritized(attachmentRefParser{}, 999),
		),
	),
)

// Markdown renders markdown content into Kite UI nodes using goldmark.
func Markdown(props MarkdownProps) kitex.Node {
	return markdownFC.Props(props)
}

var markdownFC = kitex.FC("Markdown", func(props MarkdownProps) kitex.Node {
	sheet := styles.Use(newMarkdownStyles)
	t := theme.UseTheme() // *theme.Scheme

	// Only re-parse when Source changes.
	node := kitex.UseMemo(func() kitex.Node {
		if strings.TrimSpace(props.Source) == "" {
			return nil
		}

		attMap := make(map[string]api.Attachment, len(props.Attachments))
		for _, att := range props.Attachments {
			if att.Ref != "" {
				attMap[att.Ref] = att
			}
		}

		src := []byte(props.Source)
		pc := parser.NewContext()
		pc.Set(attachmentsContextKey, attachmentRefs(attMap))
		doc := markdownEngine.Parser().Parse(text.NewReader(src), parser.WithContext(pc))

		r := markdownRenderer{
			sheet:  &sheet,
			scheme: t,
			props:  props,
			src:    src,
		}

		return r.block(doc)
	}, t, props.Source, props.Style, props.PlainCodeBlocks, props.Attachments)

	return node
})

type markdownRenderer struct {
	sheet  *markdownStyles
	scheme *theme.Scheme
	props  MarkdownProps
	src    []byte
}

func mathSpan(seg mathSegment, sheet *markdownStyles) kitex.Node {
	s := sheet.Empty.When(seg.style&mathBold != 0, sheet.Bold).When(seg.style&mathMono != 0, sheet.Mono)
	return kitex.Span.Style(s, kitex.Text(seg.text))
}
func (r *markdownRenderer) inlineChildren(parent ast.Node) []kitex.Node {
	var out []kitex.Node
	var textBuf strings.Builder

	flushText := func() {
		if s := textBuf.String(); s != "" {
			out = append(out, kitex.Text(s))
			textBuf.Reset()
		}
	}

	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if m, ok := child.(*MathInlineNode); ok {
			for _, seg := range translateMath(m.Raw) {
				if seg.style == 0 {
					textBuf.WriteString(seg.text)
				} else {
					flushText()
					out = append(out, mathSpan(seg, r.sheet))
				}
			}
		} else if tn, ok := child.(*ast.Text); ok {
			textBuf.WriteString(string(tn.Value(r.src)))

			if tn.SoftLineBreak() || tn.HardLineBreak() {
				textBuf.WriteByte('\n')
			}
		} else {
			flushText()

			if n := r.inline(child); n != nil {
				out = append(out, n)
			}
		}
	}
	flushText()

	return out
}

func (r *markdownRenderer) blockChildren(parent ast.Node) []kitex.Node {
	var out []kitex.Node
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if n := r.block(child); n != nil {
			out = append(out, n)
		}
	}

	return out
}

func (r *markdownRenderer) inline(n ast.Node) kitex.Node {
	sheet := r.sheet
	switch node := n.(type) {
	case *AttachmentRefNode:
		return renderAttachmentRefPill(node, sheet, r.scheme, r.props.OnAttachmentClick, r.props.IsDirectory)

	case *ast.Text:
		// Fallback: normally text is coalesced in renderInlineChildren.
		val := string(node.Value(r.src))
		if val == "" {
			return nil
		}

		if node.SoftLineBreak() || node.HardLineBreak() {
			return kitex.Text(val + "\n")
		}

		return kitex.Text(val)

	case *ast.CodeSpan:
		var b strings.Builder
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			if tn, ok := child.(*ast.Text); ok {
				b.Write(tn.Value(r.src))
			}
		}
		spanText := b.String()

		return kitex.Span.Style(sheet.CodeSpan, kitex.Text(spanText))
	case *ast.Emphasis:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		empStyle := sheet.Bold
		if node.Level == 1 {
			empStyle = sheet.Italic
		}

		return kitex.Span.Style(empStyle, children...)

	case *ast.Link:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		return kitex.Span.Style(sheet.Link, children...)
	case *ast.AutoLink:
		return kitex.Text(string(node.Label(r.src)))

	case *ast.RawHTML:
		return kitex.Text(strings.TrimSpace(string(node.Segments.Value(r.src))))

	case *ast.String:
		return kitex.Text(strings.TrimSpace(string(node.Value)))

	default:
		children := r.inlineChildren(node)
		if len(children) > 0 {
			return kitex.Fragment(children...)
		}

		return nil
	}
}

func (r *markdownRenderer) block(n ast.Node) kitex.Node {
	sheet := r.sheet
	switch node := n.(type) {
	case *ast.Document:
		return kitex.Box.Style(sheet.Document.Merge(r.props.Style), r.blockChildren(node)...)
	case *MathBlockNode:
		children := kitex.Map(translateMath(node.Raw), func(seg mathSegment, _ int) kitex.Node {
			if seg.style == 0 {
				return kitex.Text(seg.text)
			}

			return mathSpan(seg, sheet)
		})

		return kitex.Box.Style(
			sheet.Indent.When(node.NextSibling() != nil, sheet.Gap),
			kitex.Span(kitex.SpanProps{}, children),
		)
	case *ast.Paragraph:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		_, inList := node.Parent().(*ast.ListItem)
		if inList && node.Parent().FirstChild() == node {
			return kitex.Fragment(children...)
		}
		paragraph := sheet.Block.When(inList, sheet.TopGap).When(!inList && node.NextSibling() != nil, sheet.Gap)

		return kitex.Box.Style(paragraph, kitex.Span.Style(sheet.Wrap, children...))
	case *ast.TextBlock:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		_, inListItem := node.Parent().(*ast.ListItem)
		if inListItem {
			if node.Parent().FirstChild() == node {
				return kitex.Fragment(children...)
			}
		}

		return kitex.Box.Style(sheet.Block, kitex.Span.Style(sheet.Wrap, children...))
	case *ast.Heading:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		gap := sheet.Gap
		if node.Level == 1 {
			gap = sheet.TitleGap
		}

		return kitex.Box.Style(
			sheet.Block.When(node.NextSibling() != nil, gap),
			kitex.Span.Style(sheet.Heading, children...),
		)
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		lang := "code"

		if fenced, ok := n.(*ast.FencedCodeBlock); ok && fenced.Info != nil {
			if parts := strings.Fields(string(fenced.Info.Value(r.src))); len(parts) > 0 {
				lang = parts[0]
			}
		}
		plain := r.props.PlainCodeBlocks || r.scheme.Transparent

		return CodeBlock(CodeBlockProps{
			Code:       strings.TrimRight(string(n.Lines().Value(r.src)), "\n"),
			Lang:       lang,
			HideHeader: plain,
			Compact:    plain,
			Style:      sheet.NoGap.When(n.NextSibling() != nil, sheet.Gap).When(plain, sheet.Indent),
		})
	case *ast.List:
		return renderList(node, sheet, r.block)

	case *ast.Blockquote:
		children := r.blockChildren(node)
		if len(children) == 0 {
			return nil
		}

		return kitex.Box.Style(sheet.Narrow.MarginBottom(markdownGap(node)), kitex.Box.Style(sheet.Quote, children...))
	case *ast.ThematicBreak:
		return kitex.Box.Style(sheet.Divider.MarginBottom(markdownGap(node)))
	case *extast.Table:
		return renderTable(node, sheet, r.inlineChildren)

	default:
		// Try block children first; if none, fall back to inline
		// children. This handles unknown nodes that wrap either
		// block or inline content (e.g. *ast.TextBlock in some
		// goldmark extensions).
		blockChildren := r.blockChildren(node)
		if len(blockChildren) > 0 {
			return kitex.Fragment(blockChildren...)
		}

		inlineChildren := r.inlineChildren(node)
		if len(inlineChildren) > 0 {
			return kitex.Box(kitex.BoxProps{}, inlineChildren...)
		}

		return nil
	}
}

func markdownGap(n ast.Node) int {
	if n.NextSibling() != nil {
		return 1
	}

	return 0
}

// renderAttachmentRefPill renders an @file:, @sym:, or @skill: token as an
// inline pill badge matching the style used in fs_widgets.go tool badges:
// a BaseFocus background pill with the appropriate icon and label.
// When onAttachmentClick is non-nil the pill is rendered as an interactive
// Button; otherwise it is a static box.
func renderAttachmentRefPill(
	node *AttachmentRefNode,
	sheet *markdownStyles,
	t *theme.Scheme,
	onAttachmentClick func(refType, rawValue string),
	isDirectory func(path string) bool,
) kitex.Node {
	var iconNode kitex.Node
	var labelText string

	switch node.RefType {
	case "file":
		isDir := node.IsDir
		if !isDir && isDirectory != nil {
			isDir = isDirectory(node.Label)
		}

		if isDir {
			iconNode = kitex.Span.Style(sheet.Directory, icon.Directory)
		} else {
			iconNode = icon.FileIcon(icon.FileIconProps{Path: cmp.Or(node.Target, node.Label)})
		}
		labelText = node.Label
	case "sym":
		if node.SymKind != "" {
			iconNode, _ = icon.LspKindIcon(node.SymKind, t)
		} else {
			iconNode, _ = icon.LspKindIcon("function", t)
		}
		labelText = node.Label
	case "skill":
		iconNode = kitex.Span.Style(sheet.Info, icon.Plugin)
		labelText = node.Label
	case "rule":
		iconNode = kitex.Span.Style(sheet.Info, icon.Shield)
		labelText = node.Label
	case "mcp":
		iconNode = kitex.Span.Style(sheet.Info, icon.Network)
		labelText = node.Label
	case "media":
		iconNode = icon.FileIcon(icon.FileIconProps{Path: cmp.Or(node.Target, "image.png")})
		labelText = node.Label
	}

	labelNode := kitex.Span.Style(sheet.Label, kitex.Text(labelText))
	var contentNode kitex.Node

	if onAttachmentClick != nil {
		refType := node.RefType

		rawValue := node.Label
		if node.SymKind != "" {
			rawValue = node.Label + ":" + node.SymKind
		}
		contentNode = Button(ButtonProps{
			Variant: ButtonText,
			Color:   ButtonBase,
			Style:   sheet.Pill,
			OnClick: func() { onAttachmentClick(refType, rawValue) },
		},
			iconNode,
			labelNode,
		)
	} else {
		contentNode = kitex.Box.Style(sheet.Pill,
			iconNode,
			labelNode,
		)
	}

	return kitex.Span.Style(sheet.Inline, contentNode)
}
func renderList(
	list *ast.List,
	sheet *markdownStyles,
	renderBlock func(ast.Node) kitex.Node,
) kitex.Node {
	var items []kitex.Node

	idx := list.Start
	if idx <= 0 {
		idx = 1
	}

	for child := list.FirstChild(); child != nil; child = child.NextSibling() {
		li, ok := child.(*ast.ListItem)
		if !ok {
			continue
		}

		var bullet string
		if list.IsOrdered() {
			bullet = fmt.Sprintf("%d. ", idx)
			idx++
		} else {
			bullet = "• "
		}

		// Use renderBlock for every list-item child so that multi-paragraph
		// (loose) list items preserve the break between their paragraphs.
		// Paragraphs rendered inside a ListItem parent already suppress their
		// MarginBottom, so stacking is tight without extra gaps.
		var content []kitex.Node
		for liChild := li.FirstChild(); liChild != nil; liChild = liChild.NextSibling() {
			if n := renderBlock(liChild); n != nil {
				content = append(content, n)
			}
		}

		if len(content) == 0 {
			continue
		}

		items = append(items, kitex.Box.Style(sheet.ListRow,
			kitex.Box.Style(sheet.Bullet, kitex.Text(bullet)),
			kitex.Box.Style(sheet.ListContent, content...),
		))
	}

	if len(items) == 0 {
		return nil
	}

	return kitex.Box.Style(sheet.List.MarginBottom(markdownGap(list)), items...)
}
func renderTable(
	table *extast.Table,
	sheet *markdownStyles,
	renderInlineChildren func(ast.Node) []kitex.Node,
) kitex.Node {
	var headRows []kitex.Node
	var bodyRows []kitex.Node
	rowIdx := 0

	for child := table.FirstChild(); child != nil; child = child.NextSibling() {
		switch node := child.(type) {
		case *extast.TableHeader:
			var cells []kitex.Node
			for cellChild := node.FirstChild(); cellChild != nil; cellChild = cellChild.NextSibling() {
				if cell, ok := cellChild.(*extast.TableCell); ok {
					tdProps := kitex.TDProps{
						Style: markdownCellStyle(sheet.HeaderCell, cell.Alignment),
					}
					inlineNodes := renderInlineChildren(cell)
					cells = append(cells, kitex.TD(tdProps, inlineNodes...))
				}
			}

			if len(cells) > 0 {
				headRows = append(headRows, kitex.TR(kitex.TRProps{Style: sheet.HeaderRow}, cells...))
			}

		case *extast.TableRow:
			var cells []kitex.Node
			for cellChild := node.FirstChild(); cellChild != nil; cellChild = cellChild.NextSibling() {
				if cell, ok := cellChild.(*extast.TableCell); ok {
					tdProps := kitex.TDProps{
						Style: markdownCellStyle(sheet.BodyCell, cell.Alignment),
					}
					inlineNodes := renderInlineChildren(cell)
					cells = append(cells, kitex.TD(tdProps, inlineNodes...))
				}
			}

			if len(cells) > 0 {
				trStyle := sheet.Empty.When(rowIdx%2 == 1, sheet.Stripe)
				bodyRows = append(bodyRows, kitex.TR(kitex.TRProps{Style: trStyle}, cells...))
				rowIdx++
			}
		}
	}

	if len(headRows) == 0 && len(bodyRows) == 0 {
		return nil
	}

	return kitex.Table(kitex.TableProps{Style: sheet.Narrow.MarginBottom(markdownGap(table))},
		kitex.If(len(headRows) > 0, func() kitex.Node { return kitex.THead(kitex.THeadProps{}, headRows...) }),
		kitex.If(len(bodyRows) > 0, func() kitex.Node { return kitex.TBody(kitex.TBodyProps{}, bodyRows...) }),
	)
}
func markdownCellStyle(s style.Style, align extast.Alignment) style.Style {
	switch align {
	case extast.AlignLeft:
		s = s.TextAlign(style.TextAlignLeft)
	case extast.AlignCenter:
		s = s.TextAlign(style.TextAlignCenter)
	case extast.AlignRight:
		s = s.TextAlign(style.TextAlignRight)
	}

	return s
}

type markdownStyles struct {
	Empty, Bold, Italic, Mono, CodeSpan, Link, Document, Block, Wrap, Heading style.Style
	Indent, TopGap, NoGap, Gap, TitleGap, Narrow, Quote, Divider              style.Style
	Directory, Info, Pill, Label, Inline, ListRow, Bullet, ListContent, List  style.Style
	HeaderCell, BodyCell, HeaderRow, Stripe                                   style.Style
}

func newMarkdownStyles(s *theme.Scheme) markdownStyles {
	common := styles.NewCommon(s)
	block := style.S().
		Width(style.Percent(100)).
		MaxWidth(style.Percent(100)).
		MinWidth(style.Percent(0))
	wrap := style.S().
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)
	mono := common.Accent.Background(s.Color.Surface.Code)
	cell := style.S().PaddingHorizontal(1)

	return markdownStyles{
		Bold:   style.S().Bold(true),
		Italic: style.S().Italic(true),
		Mono:   mono,
		CodeSpan: mono.Merge(wrap).
			Display(style.DisplayInlineBlock),
		Link: common.Accent.Underline(true),
		Document: block.Merge(wrap).
			Merge(common.Primary),
		Block:    block,
		Wrap:     wrap,
		Heading:  common.Title.Merge(wrap),
		Indent:   style.S().PaddingLeft(2),
		TopGap:   style.S().MarginTop(1),
		Gap:      style.S().MarginBottom(1),
		NoGap:    style.S().MarginBottom(0),
		TitleGap: style.S().MarginBottom(2),
		Narrow:   style.S().MinWidth(style.Percent(0)),
		Quote: style.S().
			PaddingLeft(1).
			BorderLeft(true, style.SingleBorder(), s.Color.Border.Default),
		Divider: style.S().
			Foreground(s.Color.Border.Default).
			BorderBottom(true, style.SingleBorder(), s.Color.Border.Default),
		Directory: common.Secondary,
		Info:      style.S().Foreground(s.Color.Icon.Info),
		Pill: common.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignCenter).
			Background(s.Color.Surface.Elevated).
			PaddingHorizontal(1).
			Gap(1),
		Label:       common.Title,
		Inline:      style.S().Display(style.DisplayInlineBlock),
		ListRow:     common.Row.Display(style.DisplayFlex),
		Bullet:      common.Accent.WhiteSpace(style.WhiteSpaceNoWrap),
		ListContent: style.S().Flex(1),
		List: common.Column.
			Display(style.DisplayFlex).
			PaddingLeft(2).
			MinWidth(style.Percent(0)),
		HeaderCell: cell.Bold(true),
		BodyCell:   cell,
		HeaderRow:  style.S().Background(s.Color.Surface.Elevated),
		Stripe:     style.S().Background(s.Color.Surface.Hover),
	}
}
