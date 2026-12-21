package components

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type CodeBlockStyles struct {
	Title, Wrapper, Frame, Background, WrapWrapper          style.Style
	Code, CodeBox, WrapCode, Token, WrapToken               style.Style
	Row, Gutter, Separator, Compact, CompactY, CompactSides style.Style
	HeaderActions, CopyAction, CopyActionDone               style.Style
}

func NewCodeBlockStyles(s *theme.Scheme) CodeBlockStyles {
	common := styles.NewCommon(s)
	sized := style.S().
		Width(style.Pct(100)).
		MaxWidth(style.Pct(100)).
		MinWidth(style.Pct(0))
	code := sized.Merge(common.Secondary).
		WhiteSpace(style.WhiteSpacePre).
		OverflowX(style.OverflowAuto)
	background := style.S().Background(s.Color.Surface.Code)

	return CodeBlockStyles{
		Title: common.Title.
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			JustifyContent(style.JustifyBetween).
			PaddingHorizontal(1).
			Background(s.Color.Surface.Code).
			BorderBottom(true, style.SingleBorder(), s.Color.Border.Default),
		Wrapper: sized.Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			WhiteSpace(style.WhiteSpacePre),
		WrapWrapper: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			Overflow(style.OverflowHidden).
			OverflowWrap(style.OverflowWrapBreakWord),
		Background: background,
		Frame: background.MarginBottom(1).
			Border(true, style.SingleBorder(), s.Color.Border.Default),
		Code: code.Padding(1),
		CodeBox: code.Padding(1).
			Flex(1, 1, style.Cells(0)).
			MinHeight(style.Cells(0)),
		WrapCode: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowX(style.OverflowHidden).
			OverflowWrap(style.OverflowWrapBreakWord),
		Token: style.S().WhiteSpace(style.WhiteSpacePre),
		WrapToken: style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapBreakWord).
			MaxWidth(style.Pct(100)).
			MinWidth(style.Pct(0)),
		Row: sized.Display(style.DisplayFlex).
			FlexDirection(style.FlexRow),
		Gutter: common.Muted.
			Padding(1).
			TextAlign(style.TextAlignRight).
			WhiteSpace(style.WhiteSpacePre),
		Separator: style.S().
			PaddingVertical(1).
			Foreground(s.Color.Border.Default),
		Compact:      style.S().Padding(0),
		CompactY:     style.S().PaddingVertical(0),
		CompactSides: style.S().Padding(0, 1, 0, 1),
		HeaderActions: common.Row.
			Display(style.DisplayFlex).
			Gap(0, 2),
		CopyAction: common.Muted.
			Hover(style.S().
				Foreground(s.Color.Text.Primary).
				Background(styles.HoverBackground(s))),
		CopyActionDone: style.S().
			Bold(true).
			Foreground(s.Color.Text.Success),
	}
}

// CodeBlockProps defines properties for the CodeBlock rendering component.
type CodeBlockProps struct {
	Code            string
	Lang            string
	Style           style.Style
	HideHeader      bool
	ShowLineNumbers bool
	StartLine       int
	Compact         bool
	Wrap            bool
	GutterMinWidth  int
}

// CodeBlock renders a syntax-highlighted code block using chroma, fully styled
// using the active TUI theme.
var CodeBlock = kx.FC("CodeBlock", func(props CodeBlockProps) kx.Node {
	sheet := styles.Use(NewCodeBlockStyles)
	t := theme.UseTheme()

	return kx.UseMemo(func() kx.Node {
		codeStr := strings.ReplaceAll(props.Code, "\t", "    ")
		lang := props.Lang

		if strings.TrimSpace(codeStr) == "" {
			return nil
		}

		if lang == "" {
			lang = "code"
		}

		wrapper := sheet.Wrapper.When(props.Wrap, sheet.WrapWrapper).
			When(!props.HideHeader, sheet.Frame).
			When(props.HideHeader && !props.Compact, sheet.Background).
			Merge(props.Style)
		content := highlightedCode(&sheet, t, lang, codeStr, props.Wrap)
		code := sheet.Code.When(props.Wrap, sheet.WrapCode).When(props.Compact, sheet.Compact)

		codeContainer := ui.Box.Style(code, content...)
		if props.ShowLineNumbers {
			codeContainer = NumberedCode.Props(NumberedCodeProps{
				Sheet: &sheet,
				Block: props,
				Code:  codeStr,
			}, content...)
		}

		return ui.Box.Style(wrapper,
			kx.If(!props.HideHeader, func() kx.Node {
				return ui.Box.Style(sheet.Title,
					ui.Span(ui.SpanProps{}, kx.Text(strings.ToUpper(lang))),
					ui.Box.Style(sheet.HeaderActions,
						ui.Span(ui.SpanProps{}, kx.Text("READONLY")),
						CodeBlockCopyButton.Props(CodeBlockCopyButtonProps{
							Code: props.Code,
						}),
					),
				)
			}),
			codeContainer,
		)
	},
		t,
		props.Code,
		props.Lang,
		props.HideHeader,
		props.ShowLineNumbers,
		props.StartLine,
		props.Compact,
		props.Wrap,
		props.GutterMinWidth,
		props.Style,
	)
})

type CodeBlockCopyButtonProps struct {
	Code string
}

var CodeBlockCopyButton = kx.FC("CodeBlockCopyButton", func(props CodeBlockCopyButtonProps) kx.Node {
	sheet := styles.Use(NewCodeBlockStyles)
	clip := ui.UseClipboard()
	copied, setCopied := kx.UseState(false)
	copyTick, setCopyTick := kx.UseState(0)

	kx.UseTimeout(func() {
		if copied() {
			setCopied(false)
		}
	}, 2*time.Second, copyTick())

	label := "COPY"
	copyStyle := sheet.CopyAction

	if copied() {
		label = "COPIED"
		copyStyle = sheet.CopyActionDone
	}

	return ui.Span(ui.SpanProps{
		Style: copyStyle,
		OnClick: func(ev *event.MouseEvent) {
			if ev.Button != event.ButtonLeft || clip == nil {
				return
			}
			clip.WriteText(props.Code)
			setCopied(true)
			setCopyTick.Update(func(n int) int { return n + 1 })
		},
	}, kx.Text(label))
})

type NumberedCodeProps struct {
	Sheet *CodeBlockStyles
	Block CodeBlockProps
	Code  string
}

var NumberedCode = kx.FCC("NumberedCode", func(p NumberedCodeProps, contentNodes ...kx.Node) kx.Node {
	gutterStyle := p.Sheet.Gutter.When(p.Block.Compact, p.Sheet.CompactSides)
	if p.Block.GutterMinWidth > 0 {
		gutterStyle = gutterStyle.MinWidth(style.Cells(p.Block.GutterMinWidth))
	}
	separatorStyle := p.Sheet.Separator.When(p.Block.Compact, p.Sheet.CompactY)
	codeBoxStyle := p.Sheet.CodeBox.When(p.Block.Wrap, p.Sheet.WrapCode).When(p.Block.Compact, p.Sheet.CompactSides)

	start := p.Block.StartLine
	if start <= 0 {
		start = 1
	}

	lineCount := 0
	if p.Code != "" {
		lineCount = strings.Count(p.Code, "\n") + 1
	}
	var gutterBuilder strings.Builder
	var sepBuilder strings.Builder
	for i := 0; i < lineCount; i++ {
		if i > 0 {
			gutterBuilder.WriteByte('\n')
			sepBuilder.WriteByte('\n')
		}
		fmt.Fprintf(&gutterBuilder, "%d", start+i)
		sepBuilder.WriteString("│")
	}
	gutterText := gutterBuilder.String()
	separatorText := sepBuilder.String()

	return ui.Box.Style(p.Sheet.Row,
		ui.Box.Style(gutterStyle,
			kx.Text(gutterText),
		),
		ui.Box.Style(separatorStyle,
			kx.Text(separatorText),
		),
		ui.Box.Style(codeBoxStyle,
			contentNodes...,
		),
	)
})

func highlightedCode(sheet *CodeBlockStyles, t *theme.Scheme, lang, codeStr string, wrap bool) []kx.Node {
	var contentNodes []kx.Node

	// Fetch and coalesce lexer
	lexer := lexers.Get(lang)
	if lexer == nil {
		lexer = lexers.Fallback
	}
	lexer = chroma.Coalesce(lexer)

	// Tokenize code string
	iterator, err := lexer.Tokenise(codeStr)

	if err != nil {
		return []kx.Node{ui.Span.Style(sheet.Token.When(wrap, sheet.WrapToken), kx.Text(codeStr))}
	}
	token := sheet.Token.When(wrap, sheet.WrapToken)
	var currentType chroma.TokenType
	var currentText strings.Builder
	var hasPending bool

	flushCurrent := func() {
		if hasPending {
			tokenStyle := token.Merge(resolveTokenStyle(t, currentType, t.Color.Text.Primary))
			contentNodes = append(contentNodes, ui.Span.Style(tokenStyle,
				kx.Text(currentText.String()),
			))
			currentText.Reset()
			hasPending = false
		}
	}

	for tok := range iterator {
		switch {
		case !hasPending:
			currentType = tok.Type
			currentText.WriteString(tok.Value)
			hasPending = true
		case tok.Type == currentType:
			currentText.WriteString(tok.Value)
		default:
			flushCurrent()
			currentType = tok.Type
			currentText.WriteString(tok.Value)
			hasPending = true
		}
	}
	flushCurrent()

	return contentNodes
}

// ResolveTokenStyle maps a chroma.TokenType to an editor color dynamically from the active theme.
func ResolveTokenStyle(t *theme.Scheme, tokType chroma.TokenType) style.Style {
	return resolveTokenStyle(t, tokType, t.Color.Text.Primary).WhiteSpace(style.WhiteSpacePre)
}

func resolveTokenStyle(t *theme.Scheme, tokType chroma.TokenType, themeText color.Color) style.Style {
	themeMuted := t.Color.Syntax.Comment
	themeKeyword := t.Color.Syntax.Keyword
	themeFunction := t.Color.Syntax.Function
	themeString := t.Color.Syntax.String
	themeNumber := t.Color.Syntax.Number
	themeType := t.Color.Syntax.Type
	themeOperator := t.Color.Syntax.Operator
	themeVariable := t.Color.Syntax.Variable
	themePunctuation := t.Color.Syntax.Punctuation

	var styled style.Style

	switch {
	case tokType.InCategory(chroma.Comment):
		styled = styled.Foreground(themeMuted)
	case tokType.InCategory(chroma.Keyword):
		if tokType == chroma.KeywordType {
			styled = styled.Foreground(themeType)
		} else {
			styled = styled.Foreground(themeKeyword)
		}

		if tokType == chroma.Keyword || tokType == chroma.KeywordNamespace {
			styled = styled.Bold(true)
		}
	case tokType.InCategory(chroma.Name):
		switch tokType {
		case chroma.NameFunction, chroma.NameBuiltin:
			styled = styled.Foreground(themeFunction)
		case chroma.NameClass:
			styled = styled.Foreground(themeType)
		case chroma.NameTag:
			styled = styled.Foreground(themeKeyword)
		case chroma.NameAttribute:
			styled = styled.Foreground(themeNumber)
		case chroma.NameVariable, chroma.NameVariableClass, chroma.NameVariableGlobal, chroma.NameVariableInstance:
			styled = styled.Foreground(themeVariable)
		default:
			styled = styled.Foreground(themeText)
		}
	case tokType.InCategory(chroma.Literal):
		switch {
		case tokType.InSubCategory(chroma.LiteralString):
			styled = styled.Foreground(themeString)
		case tokType.InSubCategory(chroma.LiteralNumber):
			styled = styled.Foreground(themeNumber)
		default:
			styled = styled.Foreground(themeText)
		}
	case tokType.InCategory(chroma.Operator):
		styled = styled.Foreground(themeOperator)
	case tokType.InCategory(chroma.Punctuation):
		styled = styled.Foreground(themePunctuation)
	case tokType.InCategory(chroma.Generic):
		switch tokType {
		case chroma.GenericInserted:
			styled = styled.Foreground(themeString)
		case chroma.GenericDeleted:
			styled = styled.Foreground(themeNumber)
		case chroma.GenericStrong:
			styled = styled.Foreground(themeText).Bold(true)
		case chroma.GenericEmph:
			styled = styled.Foreground(themeText).Italic(true)
		default:
			styled = styled.Foreground(themeText)
		}
	default:
		styled = styled.Foreground(themeText)
	}

	return styled
}
