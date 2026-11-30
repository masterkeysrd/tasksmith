package components

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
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
var Markdown = trail.FC("Markdown", func(props MarkdownProps) trail.Node {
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

		// renderInline renders inline nodes (Text, Span) inside a block.
		var renderInline func(n ast.Node) kitex.Node
		// renderBlock renders block-level nodes (Box).
		var renderBlock func(n ast.Node) kitex.Node
		// renderBlockChildren collects block children of a parent.
		var renderBlockChildren func(parent ast.Node) []kitex.Node
		// renderInlineChildren collects inline children into nodes, coalescing
		// consecutive *ast.Text nodes into a single kitex.Text so that embedded
		// \n characters produce visual line breaks (a single text node with \n
		// works; separate nodes with \n at the boundary do not).
		mathSpan := func(seg mathSegment) trail.Node {
			s := style.S()
			if seg.style&mathBold != 0 {
				s = s.Bold(true)
			}

			if seg.style&mathMono != 0 {
				s = s.Foreground(t.Color.Text.Accent).Background(t.Color.Surface.Code)
			}

			return trail.Span(trail.SpanProps{Style: s}, trail.Text(seg.text))
		}
		var renderInlineChildren = func(parent ast.Node) []kitex.Node {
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
							out = append(out, mathSpan(seg))
						}
					}
				} else if tn, ok := child.(*ast.Text); ok {
					textBuf.WriteString(string(tn.Value(src)))

					if tn.SoftLineBreak() || tn.HardLineBreak() {
						textBuf.WriteByte('\n')
					}
				} else {
					flushText()

					if n := renderInline(child); n != nil {
						out = append(out, n)
					}
				}
			}
			flushText()

			return out
		}

		renderBlockChildren = func(parent ast.Node) []kitex.Node {
			var out []kitex.Node
			for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
				if n := renderBlock(child); n != nil {
					out = append(out, n)
				}
			}

			return out
		}

		renderInline = func(n ast.Node) kitex.Node {
			switch node := n.(type) {
			case *AttachmentRefNode:
				return renderAttachmentRefPill(node, t, props.OnAttachmentClick, props.IsDirectory)

			case *ast.Text:
				// Fallback: normally text is coalesced in renderInlineChildren.
				val := string(node.Value(src))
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
						b.Write(tn.Value(src))
					}
				}
				spanText := b.String()
				spanStyle := style.S().
					Display(style.DisplayInlineBlock).
					WhiteSpace(style.WhiteSpacePreWrap).
					OverflowWrap(style.OverflowWrapAnywhere).
					Background(t.Color.Surface.Code).
					Foreground(t.Color.Text.Accent)

				return kitex.Span(kitex.SpanProps{Style: spanStyle},
					kitex.Text(spanText),
				)

			case *ast.Emphasis:
				children := renderInlineChildren(node)
				if len(children) == 0 {
					return nil
				}

				empStyle := style.S()
				if node.Level == 1 {
					empStyle = empStyle.Italic(true)
				} else {
					empStyle = empStyle.Bold(true)
				}

				return kitex.Span(kitex.SpanProps{Style: empStyle}, children...)

			case *ast.Link:
				children := renderInlineChildren(node)
				if len(children) == 0 {
					return nil
				}
				linkStyle := style.S().Underline(true).Foreground(t.Color.Text.Accent)

				return kitex.Span(kitex.SpanProps{Style: linkStyle}, children...)

			case *ast.AutoLink:
				return kitex.Text(string(node.Label(src)))

			case *ast.RawHTML:
				return kitex.Text(strings.TrimSpace(string(node.Segments.Value(src))))

			case *ast.String:
				return kitex.Text(strings.TrimSpace(string(node.Value)))

			default:
				children := renderInlineChildren(node)
				if len(children) > 0 {
					return kitex.Fragment(children...)
				}

				return nil
			}
		}

		renderBlock = func(n ast.Node) kitex.Node {
			switch node := n.(type) {
			case *ast.Document:
				docStyle := style.S().
					Width(style.Percent(100)).
					MaxWidth(style.Percent(100)).
					MinWidth(style.Percent(0)).
					WhiteSpace(style.WhiteSpacePreWrap).
					OverflowWrap(style.OverflowWrapAnywhere).
					Foreground(t.Color.Text.Primary).
					Merge(props.Style)

				return kitex.Box(kitex.BoxProps{Style: docStyle},
					renderBlockChildren(node)...)

			case *MathBlockNode:
				var children []trail.Node

				for _, seg := range translateMath(node.Raw) {
					if seg.style == 0 {
						children = append(children, trail.Text(seg.text))
					} else {
						children = append(children, mathSpan(seg))
					}
				}

				s := style.S().PaddingLeft(2)
				if node.NextSibling() != nil {
					s = s.MarginBottom(1)
				}

				return trail.Box(trail.BoxProps{Style: s}, trail.Span(trail.SpanProps{}, children...))
			case *ast.Paragraph:
				children := renderInlineChildren(node)
				if len(children) == 0 {
					return nil
				}
				pStyle := style.S().
					Width(style.Percent(100)).
					MaxWidth(style.Percent(100)).
					MinWidth(style.Percent(0))
				// Paragraphs inside a ListItem have no extra margin — the
				// list's own spacing is sufficient.
				_, inListItem := node.Parent().(*ast.ListItem)

				_, inBlockquote := node.Parent().(*ast.Blockquote)
				if inListItem {
					// If it is the first block child of the list item, we render it inline
					// so it doesn't cause a line break next to the bullet/marker.
					if node.Parent().FirstChild() == node {
						return kitex.Fragment(children...)
					}
					// Subsequent block children of the list item should stack as block boxes
					pStyle = pStyle.MarginTop(1)
				} else if inBlockquote {
					if node.NextSibling() != nil {
						pStyle = pStyle.MarginBottom(1)
					}
				} else {
					if node.NextSibling() != nil {
						pStyle = pStyle.MarginBottom(1)
					}
				}
				spanStyle := style.S().
					WhiteSpace(style.WhiteSpacePreWrap).
					OverflowWrap(style.OverflowWrapAnywhere)

				return kitex.Box(kitex.BoxProps{Style: pStyle},
					kitex.Span(kitex.SpanProps{Style: spanStyle}, children...),
				)

			case *ast.TextBlock:
				children := renderInlineChildren(node)
				if len(children) == 0 {
					return nil
				}

				_, inListItem := node.Parent().(*ast.ListItem)
				if inListItem {
					if node.Parent().FirstChild() == node {
						return kitex.Fragment(children...)
					}
				}
				spanStyle := style.S().
					WhiteSpace(style.WhiteSpacePreWrap).
					OverflowWrap(style.OverflowWrapAnywhere)

				return kitex.Box(kitex.BoxProps{
					Style: style.S().
						Width(style.Percent(100)).
						MaxWidth(style.Percent(100)).
						MinWidth(style.Percent(0)),
				}, kitex.Span(kitex.SpanProps{Style: spanStyle}, children...),
				)

			case *ast.Heading:
				children := renderInlineChildren(node)
				if len(children) == 0 {
					return nil
				}

				marginBottom := 1
				if node.Level == 1 {
					marginBottom = 2
				}

				var hStyle style.Style
				if node.NextSibling() != nil {
					hStyle = style.S().MarginBottom(marginBottom)
				} else {
					hStyle = style.S()
				}
				hStyle = hStyle.
					Width(style.Percent(100)).
					MaxWidth(style.Percent(100)).
					MinWidth(style.Percent(0))
				spanStyle := style.S().
					Bold(true).
					WhiteSpace(style.WhiteSpacePreWrap).
					OverflowWrap(style.OverflowWrapAnywhere).
					Foreground(t.Color.Text.Primary)

				return kitex.Box(kitex.BoxProps{Style: hStyle},
					kitex.Span(kitex.SpanProps{Style: spanStyle}, children...),
				)

			case *ast.CodeBlock:
				var b strings.Builder
				for i := 0; i < node.Lines().Len(); i++ {
					seg := node.Lines().At(i)
					b.Write(seg.Value(src))
				}

				marginBottom := 1
				if node.NextSibling() == nil {
					marginBottom = 0
				}
				plain := props.PlainCodeBlocks || t.Transparent

				cbStyle := style.S().MarginBottom(marginBottom)
				if plain {
					cbStyle = cbStyle.PaddingLeft(2)
				}

				return CodeBlock(CodeBlockProps{
					Code:       strings.TrimRight(b.String(), "\n"),
					Lang:       "code",
					HideHeader: plain,
					Compact:    plain,
					Style:      cbStyle,
				})

			case *ast.FencedCodeBlock:
				var b strings.Builder
				for i := 0; i < node.Lines().Len(); i++ {
					seg := node.Lines().At(i)
					b.Write(seg.Value(src))
				}
				lang := "code"

				if node.Info != nil {
					if parts := strings.Fields(string(node.Info.Value(src))); len(parts) > 0 {
						lang = parts[0]
					}
				}

				marginBottom := 1
				if node.NextSibling() == nil {
					marginBottom = 0
				}
				plain := props.PlainCodeBlocks || t.Transparent

				cbStyle := style.S().MarginBottom(marginBottom)
				if plain {
					cbStyle = cbStyle.PaddingLeft(2)
				}

				return CodeBlock(CodeBlockProps{
					Code:       strings.TrimRight(b.String(), "\n"),
					Lang:       lang,
					HideHeader: plain,
					Compact:    plain,
					Style:      cbStyle,
				})

			case *ast.List:
				return renderList(node, t, renderBlock)

			case *ast.Blockquote:
				children := renderBlockChildren(node)
				if len(children) == 0 {
					return nil
				}
				qStyle := style.S().PaddingLeft(1).
					BorderLeft(true, style.SingleBorder(), t.Color.Border.Default)
				innerBox := kitex.Box(kitex.BoxProps{Style: qStyle}, children...)

				marginBottom := 1
				if node.NextSibling() == nil {
					marginBottom = 0
				}

				return kitex.Box(
					kitex.BoxProps{Style: style.S().MinWidth(style.Percent(0)).MarginBottom(marginBottom)},
					innerBox,
				)

			case *ast.ThematicBreak:
				marginBottom := 1
				if node.NextSibling() == nil {
					marginBottom = 0
				}
				tbStyle := style.S().MarginBottom(marginBottom).
					Foreground(t.Color.Border.Default).
					BorderBottom(true, style.SingleBorder(), t.Color.Border.Default)

				return kitex.Box(kitex.BoxProps{Style: tbStyle}) // kitex.Text(strings.Repeat("─", 40)),

			case *extast.Table:
				return renderTable(node, t, renderInlineChildren)

			default:
				// Try block children first; if none, fall back to inline
				// children. This handles unknown nodes that wrap either
				// block or inline content (e.g. *ast.TextBlock in some
				// goldmark extensions).
				blockChildren := renderBlockChildren(node)
				if len(blockChildren) > 0 {
					return kitex.Fragment(blockChildren...)
				}

				inlineChildren := renderInlineChildren(node)
				if len(inlineChildren) > 0 {
					return kitex.Box(kitex.BoxProps{}, inlineChildren...)
				}

				return nil
			}
		}

		return renderBlock(doc)
	}, []any{t, props.Source, props.Style, props.PlainCodeBlocks, props.Attachments})

	return node
})

// renderAttachmentRefPill renders an @file:, @sym:, or @skill: token as an
// inline pill badge matching the style used in fs_widgets.go tool badges:
// a BaseFocus background pill with the appropriate icon and label.
// When onAttachmentClick is non-nil the pill is rendered as an interactive
// Button; otherwise it is a static box.
func renderAttachmentRefPill(
	node *AttachmentRefNode,
	t *theme.Scheme,
	onAttachmentClick func(refType, rawValue string),
	isDirectory func(path string) bool,
) kitex.Node {
	var iconNode kitex.Node
	var labelText string
	iconColor := t.Color.Text.Secondary

	switch node.RefType {
	case "file":
		isDir := node.IsDir
		if !isDir && isDirectory != nil {
			isDir = isDirectory(node.Label)
		}

		if isDir {
			iconNode = kitex.Span(kitex.SpanProps{
				Style: style.S().Foreground(iconColor),
			}, icon.Directory)
		} else {
			iconNode = icon.FileIcon(icon.FileIconProps{Path: cmp.Or(node.Target, node.Label)})
		}
		labelText = node.Label
	case "sym":
		if node.SymKind != "" {
			iconNode, iconColor = icon.LspKindIcon(node.SymKind, t)
		} else {
			iconNode, iconColor = icon.LspKindIcon("function", t)
		}
		labelText = node.Label
	case "skill":
		iconColor = t.Color.Icon.Info
		iconNode = kitex.Span(kitex.SpanProps{
			Style: style.S().Foreground(iconColor),
		}, icon.Plugin)
		labelText = node.Label
	case "rule":
		iconColor = t.Color.Icon.Info
		iconNode = kitex.Span(kitex.SpanProps{
			Style: style.S().Foreground(iconColor),
		}, icon.Shield)
		labelText = node.Label
	case "mcp":
		iconColor = t.Color.Icon.Info
		iconNode = kitex.Span(kitex.SpanProps{
			Style: style.S().Foreground(iconColor),
		}, icon.Network)
		labelText = node.Label
	case "media":
		iconNode = icon.FileIcon(icon.FileIconProps{Path: cmp.Or(node.Target, "image.png")})
		labelText = node.Label
	}

	_ = iconColor // used for icon coloring above

	bg := t.Color.Surface.Elevated

	pillBoxStyle := style.S().
		Display(style.DisplayFlex).
		FlexDirection(style.FlexRow).
		AlignItems(style.AlignCenter).
		Background(bg).
		PaddingHorizontal(1).
		Gap(1)

	labelNode := kitex.Span(kitex.SpanProps{
		Style: style.S().
			Bold(true).
			Foreground(t.Color.Text.Primary),
	}, kitex.Text(labelText))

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
			Style:   pillBoxStyle,
			OnClick: func() { onAttachmentClick(refType, rawValue) },
		},
			iconNode,
			labelNode,
		)
	} else {
		contentNode = kitex.Box(kitex.BoxProps{Style: pillBoxStyle},
			iconNode,
			labelNode,
		)
	}

	return kitex.Span(kitex.SpanProps{
		Style: style.S().Display(style.DisplayInlineBlock),
	}, contentNode)
}

func renderList(
	list *ast.List,
	t *theme.Scheme,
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

		bulletStyle := style.S().
			WhiteSpace(style.WhiteSpaceNoWrap).
			Foreground(t.Color.Text.Accent)

		items = append(items, kitex.Box(kitex.BoxProps{
			Style: style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexRow),
		},
			kitex.Box(kitex.BoxProps{Style: bulletStyle}, kitex.Text(bullet)),
			kitex.Box(kitex.BoxProps{Style: style.S().Flex(1)}, content...),
		))
	}

	if len(items) == 0 {
		return nil
	}

	marginBottom := 1
	if list.NextSibling() == nil {
		marginBottom = 0
	}

	return kitex.Box(kitex.BoxProps{
		Style: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			MarginBottom(marginBottom).
			PaddingLeft(2).
			MinWidth(style.Percent(0)),
	}, items...)
}

func renderTable(
	table *extast.Table,
	t *theme.Scheme,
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
						Style: getHeaderCellStyle(cell.Alignment),
					}
					inlineNodes := renderInlineChildren(cell)
					cells = append(cells, kitex.TD(tdProps, inlineNodes...))
				}
			}

			if len(cells) > 0 {
				trStyle := style.S().Background(t.Color.Surface.Elevated)
				headRows = append(headRows, kitex.TR(kitex.TRProps{Style: trStyle}, cells...))
			}

		case *extast.TableRow:
			var cells []kitex.Node
			for cellChild := node.FirstChild(); cellChild != nil; cellChild = cellChild.NextSibling() {
				if cell, ok := cellChild.(*extast.TableCell); ok {
					tdProps := kitex.TDProps{
						Style: getBodyCellStyle(cell.Alignment),
					}
					inlineNodes := renderInlineChildren(cell)
					cells = append(cells, kitex.TD(tdProps, inlineNodes...))
				}
			}

			if len(cells) > 0 {
				trStyle := style.S()
				if rowIdx%2 == 1 {
					trStyle = trStyle.Background(t.Color.Surface.Hover)
				}
				bodyRows = append(bodyRows, kitex.TR(kitex.TRProps{Style: trStyle}, cells...))
				rowIdx++
			}
		}
	}

	var tableChildren []kitex.Node
	if len(headRows) > 0 {
		tableChildren = append(tableChildren, kitex.THead(kitex.THeadProps{}, headRows...))
	}

	if len(bodyRows) > 0 {
		tableChildren = append(tableChildren, kitex.TBody(kitex.TBodyProps{}, bodyRows...))
	}

	if len(tableChildren) == 0 {
		return nil
	}

	marginBottom := 1
	if table.NextSibling() == nil {
		marginBottom = 0
	}
	tableStyle := style.S().MarginBottom(marginBottom)

	return kitex.Table(kitex.TableProps{Style: tableStyle.MinWidth(style.Percent(0))}, tableChildren...)
}

func getHeaderCellStyle(align extast.Alignment) style.Style {
	s := style.S().Bold(true).PaddingHorizontal(1)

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

func getBodyCellStyle(align extast.Alignment) style.Style {
	s := style.S().PaddingHorizontal(1)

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
