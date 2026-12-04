package components

import (
	"cmp"
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/extras/kitex"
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

type MarkdownStyles struct {
	Empty, Bold, Italic, Mono, CodeSpan, Link, Document, Block, Wrap, Heading style.Style
	Indent, TopGap, NoGap, Gap, TitleGap, Narrow, Quote, Divider              style.Style
	Directory, Info, Pill, Label, Inline, ListRow, Bullet, ListContent, List  style.Style
	HeaderCell, BodyCell, HeaderRow, Stripe                                   style.Style
}

func NewMarkdownStyles(s *theme.Scheme) MarkdownStyles {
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

	return MarkdownStyles{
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

// Markdown renders markdown content into Kite UI nodes using goldmark.
var Markdown = kx.FC("Markdown", func(props MarkdownProps) kx.Node {
	sheet := styles.Use(NewMarkdownStyles)
	t := theme.UseTheme() // *theme.Scheme

	// Only re-parse when Source changes.
	node := kx.UseMemo(func() kx.Node {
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

type AttachmentRefPillProps struct {
	Ref         *AttachmentRefNode
	Sheet       *MarkdownStyles
	Theme       *theme.Scheme
	OnClick     func(refType, rawValue string)
	IsDirectory func(path string) bool
}

// AttachmentRefPill renders an @file:, @sym:, or @skill: token as an
// inline pill badge matching the style used in fs_widgets.go tool badges:
// a BaseFocus background pill with the appropriate icon and label.
// When onAttachmentClick is non-nil the pill is rendered as an interactive
// Button; otherwise it is a static box.
var AttachmentRefPill = kx.FC("AttachmentRefPill", func(p AttachmentRefPillProps) kx.Node {
	var iconNode kx.Node
	var labelText string

	switch p.Ref.RefType {
	case "file":
		isDir := p.Ref.IsDir
		if !isDir && p.IsDirectory != nil {
			isDir = p.IsDirectory(p.Ref.Label)
		}

		if isDir {
			iconNode = kx.Span.Style(p.Sheet.Directory, icon.Directory)
		} else {
			iconNode = icon.FileIcon.Props(icon.FileIconProps{Path: cmp.Or(p.Ref.Target, p.Ref.Label)})
		}
		labelText = p.Ref.Label
	case "sym":
		if p.Ref.SymKind != "" {
			iconNode, _ = icon.LspKindIcon(p.Ref.SymKind, p.Theme)
		} else {
			iconNode, _ = icon.LspKindIcon("function", p.Theme)
		}
		labelText = p.Ref.Label
	case "skill":
		iconNode = kx.Span.Style(p.Sheet.Info, icon.Plugin)
		labelText = p.Ref.Label
	case "rule":
		iconNode = kx.Span.Style(p.Sheet.Info, icon.Shield)
		labelText = p.Ref.Label
	case "mcp":
		iconNode = kx.Span.Style(p.Sheet.Info, icon.Network)
		labelText = p.Ref.Label
	case "media":
		iconNode = icon.FileIcon.Props(icon.FileIconProps{Path: cmp.Or(p.Ref.Target, "image.png")})
		labelText = p.Ref.Label
	}

	labelNode := kx.Span.Style(p.Sheet.Label, kx.Text(labelText))
	var contentNode kx.Node

	if p.OnClick != nil {
		refType := p.Ref.RefType

		rawValue := p.Ref.Label
		if p.Ref.SymKind != "" {
			rawValue = p.Ref.Label + ":" + p.Ref.SymKind
		}
		contentNode = Button.Props(ButtonProps{
			Variant: ButtonText,
			Color:   ButtonBase,
			Style:   p.Sheet.Pill,
			OnClick: func() { p.OnClick(refType, rawValue) },
		},
			iconNode,
			labelNode,
		)
	} else {
		contentNode = kx.Box.Style(p.Sheet.Pill,
			iconNode,
			labelNode,
		)
	}

	return kx.Span.Style(p.Sheet.Inline, contentNode)
})

type MarkdownListProps struct {
	List        *ast.List
	Sheet       *MarkdownStyles
	RenderBlock func(ast.Node) kx.Node
}

var MarkdownList = kx.FC("MarkdownList", func(p MarkdownListProps) kx.Node {
	var items []kx.Node

	idx := p.List.Start
	if idx <= 0 {
		idx = 1
	}

	for child := p.List.FirstChild(); child != nil; child = child.NextSibling() {
		li, ok := child.(*ast.ListItem)
		if !ok {
			continue
		}

		var bullet string
		if p.List.IsOrdered() {
			bullet = fmt.Sprintf("%d. ", idx)
			idx++
		} else {
			bullet = "• "
		}

		// Use p.RenderBlock for every p.List-item child so that multi-paragraph
		// (loose) p.List items preserve the break between their paragraphs.
		// Paragraphs rendered inside a ListItem parent already suppress their
		// MarginBottom, so stacking is tight without extra gaps.
		var content []kx.Node
		for liChild := li.FirstChild(); liChild != nil; liChild = liChild.NextSibling() {
			if n := p.RenderBlock(liChild); n != nil {
				content = append(content, n)
			}
		}

		if len(content) == 0 {
			continue
		}

		items = append(items, kx.Box.Style(p.Sheet.ListRow,
			kx.Box.Style(p.Sheet.Bullet, kx.Text(bullet)),
			kx.Box.Style(p.Sheet.ListContent, content...),
		))
	}

	if len(items) == 0 {
		return nil
	}

	return kx.Box.Style(p.Sheet.List.MarginBottom(markdownGap(p.List)), items...)
})

type MarkdownTableProps struct {
	Table                *extast.Table
	Sheet                *MarkdownStyles
	RenderInlineChildren func(ast.Node) []kx.Node
}

var MarkdownTable = kx.FC("MarkdownTable", func(p MarkdownTableProps) kx.Node {
	var headRows []kx.Node
	var bodyRows []kx.Node
	rowIdx := 0

	for child := p.Table.FirstChild(); child != nil; child = child.NextSibling() {
		switch node := child.(type) {
		case *extast.TableHeader:
			var cells []kx.Node
			for cellChild := node.FirstChild(); cellChild != nil; cellChild = cellChild.NextSibling() {
				if cell, ok := cellChild.(*extast.TableCell); ok {
					tdProps := kx.TDProps{
						Style: markdownCellStyle(p.Sheet.HeaderCell, cell.Alignment),
					}
					inlineNodes := p.RenderInlineChildren(cell)
					cells = append(cells, kx.TD(tdProps, inlineNodes...))
				}
			}

			if len(cells) > 0 {
				headRows = append(headRows, kx.TR(kx.TRProps{Style: p.Sheet.HeaderRow}, cells...))
			}

		case *extast.TableRow:
			var cells []kx.Node
			for cellChild := node.FirstChild(); cellChild != nil; cellChild = cellChild.NextSibling() {
				if cell, ok := cellChild.(*extast.TableCell); ok {
					tdProps := kx.TDProps{
						Style: markdownCellStyle(p.Sheet.BodyCell, cell.Alignment),
					}
					inlineNodes := p.RenderInlineChildren(cell)
					cells = append(cells, kx.TD(tdProps, inlineNodes...))
				}
			}

			if len(cells) > 0 {
				trStyle := p.Sheet.Empty.When(rowIdx%2 == 1, p.Sheet.Stripe)
				bodyRows = append(bodyRows, kx.TR(kx.TRProps{Style: trStyle}, cells...))
				rowIdx++
			}
		}
	}

	if len(headRows) == 0 && len(bodyRows) == 0 {
		return nil
	}

	return kx.Table(kx.TableProps{Style: p.Sheet.Narrow.MarginBottom(markdownGap(p.Table))},
		kx.If(len(headRows) > 0, func() kx.Node { return kx.THead(kx.THeadProps{}, headRows...) }),
		kx.If(len(bodyRows) > 0, func() kx.Node { return kx.TBody(kx.TBodyProps{}, bodyRows...) }),
	)
})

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

type markdownRenderer struct {
	sheet  *MarkdownStyles
	scheme *theme.Scheme
	props  MarkdownProps
	src    []byte
}

func mathSpan(seg mathSegment, sheet *MarkdownStyles) kx.Node {
	s := sheet.Empty.When(seg.style&mathBold != 0, sheet.Bold).When(seg.style&mathMono != 0, sheet.Mono)
	return kx.Span.Style(s, kx.Text(seg.text))
}

func (r *markdownRenderer) inlineChildren(parent ast.Node) []kx.Node {
	var out []kx.Node
	var textBuf strings.Builder

	flushText := func() {
		if s := textBuf.String(); s != "" {
			out = append(out, kx.Text(s))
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

func (r *markdownRenderer) blockChildren(parent ast.Node) []kx.Node {
	var out []kx.Node
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		if n := r.block(child); n != nil {
			out = append(out, n)
		}
	}

	return out
}

func (r *markdownRenderer) inline(n ast.Node) kx.Node {
	sheet := r.sheet
	switch node := n.(type) {
	case *AttachmentRefNode:
		return AttachmentRefPill.Props(AttachmentRefPillProps{
			Ref:         node,
			Sheet:       sheet,
			Theme:       r.scheme,
			OnClick:     r.props.OnAttachmentClick,
			IsDirectory: r.props.IsDirectory,
		})

	case *ast.Text:
		// Fallback: normally text is coalesced in renderInlineChildren.
		val := string(node.Value(r.src))
		if val == "" {
			return nil
		}

		if node.SoftLineBreak() || node.HardLineBreak() {
			return kx.Text(val + "\n")
		}

		return kx.Text(val)

	case *ast.CodeSpan:
		var b strings.Builder
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			if tn, ok := child.(*ast.Text); ok {
				b.Write(tn.Value(r.src))
			}
		}
		spanText := b.String()

		return kx.Span.Style(sheet.CodeSpan, kx.Text(spanText))
	case *ast.Emphasis:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		empStyle := sheet.Bold
		if node.Level == 1 {
			empStyle = sheet.Italic
		}

		return kx.Span.Style(empStyle, children...)

	case *ast.Link:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		return kx.Span.Style(sheet.Link, children...)
	case *ast.AutoLink:
		return kx.Text(string(node.Label(r.src)))

	case *ast.RawHTML:
		return kx.Text(strings.TrimSpace(string(node.Segments.Value(r.src))))

	case *ast.String:
		return kx.Text(strings.TrimSpace(string(node.Value)))

	default:
		children := r.inlineChildren(node)
		if len(children) > 0 {
			return kx.Fragment(children...)
		}

		return nil
	}
}

func (r *markdownRenderer) block(n ast.Node) kx.Node {
	sheet := r.sheet
	switch node := n.(type) {
	case *ast.Document:
		return kx.Box.Style(sheet.Document.Merge(r.props.Style), r.blockChildren(node)...)
	case *MathBlockNode:
		children := kx.Map(translateMath(node.Raw), func(seg mathSegment, _ int) kx.Node {
			if seg.style == 0 {
				return kx.Text(seg.text)
			}

			return mathSpan(seg, sheet)
		})

		return kx.Box.Style(
			sheet.Indent.When(node.NextSibling() != nil, sheet.Gap),
			kx.Span(kx.SpanProps{}, children),
		)
	case *ast.Paragraph:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		_, inList := node.Parent().(*ast.ListItem)
		if inList && node.Parent().FirstChild() == node {
			return kx.Fragment(children...)
		}
		paragraph := sheet.Block.When(inList, sheet.TopGap).When(!inList && node.NextSibling() != nil, sheet.Gap)

		return kx.Box.Style(paragraph, kx.Span.Style(sheet.Wrap, children...))
	case *ast.TextBlock:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		_, inListItem := node.Parent().(*ast.ListItem)
		if inListItem {
			if node.Parent().FirstChild() == node {
				return kx.Fragment(children...)
			}
		}

		return kx.Box.Style(sheet.Block, kx.Span.Style(sheet.Wrap, children...))
	case *ast.Heading:
		children := r.inlineChildren(node)
		if len(children) == 0 {
			return nil
		}

		gap := sheet.Gap
		if node.Level == 1 {
			gap = sheet.TitleGap
		}

		return kx.Box.Style(
			sheet.Block.When(node.NextSibling() != nil, gap),
			kx.Span.Style(sheet.Heading, children...),
		)
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		lang := "code"

		if fenced, ok := n.(*ast.FencedCodeBlock); ok && fenced.Info != nil {
			if parts := strings.Fields(string(fenced.Info.Value(r.src))); len(parts) > 0 {
				lang = parts[0]
			}
		}
		plain := r.props.PlainCodeBlocks || r.scheme.Transparent

		return CodeBlock.Props(CodeBlockProps{
			Code:       strings.TrimRight(string(n.Lines().Value(r.src)), "\n"),
			Lang:       lang,
			HideHeader: plain,
			Compact:    plain,
			Style:      sheet.NoGap.When(n.NextSibling() != nil, sheet.Gap).When(plain, sheet.Indent),
		})
	case *ast.List:
		return MarkdownList.Props(MarkdownListProps{
			List:        node,
			Sheet:       sheet,
			RenderBlock: r.block,
		})

	case *ast.Blockquote:
		children := r.blockChildren(node)
		if len(children) == 0 {
			return nil
		}

		return kx.Box.Style(sheet.Narrow.MarginBottom(markdownGap(node)), kx.Box.Style(sheet.Quote, children...))
	case *ast.ThematicBreak:
		return kx.Box.Style(sheet.Divider.MarginBottom(markdownGap(node)))
	case *extast.Table:
		return MarkdownTable.Props(MarkdownTableProps{
			Table:                node,
			Sheet:                sheet,
			RenderInlineChildren: r.inlineChildren,
		})

	default:
		// Try block children first; if none, fall back to inline
		// children. This handles unknown nodes that wrap either
		// block or inline content (e.g. *ast.TextBlock in some
		// goldmark extensions).
		blockChildren := r.blockChildren(node)
		if len(blockChildren) > 0 {
			return kx.Fragment(blockChildren...)
		}

		inlineChildren := r.inlineChildren(node)
		if len(inlineChildren) > 0 {
			return kx.Box(kx.BoxProps{}, inlineChildren...)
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
