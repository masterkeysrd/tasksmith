package components

import (
	"image/color"

	"github.com/alecthomas/chroma/v3"
	"github.com/alecthomas/chroma/v3/lexers"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// ShellHighlightProps configures syntax highlighting for a shell command span.
type ShellHighlightProps struct {
	Command string
	Flavor  shell.ShellFlavor // Defaults to POSIX/Bash when empty
	Style   style.Style       // Outer span style (wrap, flex, truncation)
	Base    color.Color       // Default token foreground; defaults to Text.Primary when nil
}

// ShellHighlight renders a syntax-highlighted shell command span using
// mvdan.cc/sh/v3/syntax for POSIX/Bash or github.com/masterkeysrd/pwsh/syntax
// for PowerShell, falling back to Chroma on parse error.
var ShellHighlight = kx.FC("ShellHighlight", func(props ShellHighlightProps) kx.Node {
	scheme := theme.UseTheme()

	base := props.Base
	if base == nil {
		base = scheme.Color.Text.Primary
	}

	return term.Span.Style(
		props.Style,
		highlightShellSpans(props.Command, props.Flavor, scheme, base)...,
	)
})

func highlightShellSpans(
	cmd string,
	flavor shell.ShellFlavor,
	scheme *theme.Scheme,
	base color.Color,
) []kx.Node {
	kinds := make([]chroma.TokenType, len(cmd))

	var ok bool
	var fallbackLexer string

	if flavor == shell.ShellFlavorPowerShell {
		ok = highlightPwsh(cmd, kinds)
		fallbackLexer = "powershell"
	} else {
		ok = highlightSh(cmd, kinds)
		fallbackLexer = "bash"
	}

	if !ok {
		return highlightChromaFallback(cmd, fallbackLexer, scheme, base)
	}

	return renderHighlightSpans(cmd, kinds, scheme, base)
}

func renderHighlightSpans(
	cmd string,
	kinds []chroma.TokenType,
	scheme *theme.Scheme,
	base color.Color,
) []kx.Node {
	var spans []kx.Node

	for i := 0; i < len(cmd); {
		j := i + 1
		for j < len(cmd) && kinds[j] == kinds[i] {
			j++
		}

		spans = append(spans, term.Span.Style(resolveTokenStyle(scheme, kinds[i], base), kx.Text(cmd[i:j])))
		i = j
	}

	return spans
}

func highlightChromaFallback(
	cmd string,
	lexerName string,
	scheme *theme.Scheme,
	base color.Color,
) []kx.Node {
	span := func(text string, kind chroma.TokenType) kx.Node {
		return term.Span.Style(resolveTokenStyle(scheme, kind, base), kx.Text(text))
	}

	lexer := lexers.Get(lexerName)
	if lexer == nil {
		return []kx.Node{span(cmd, chroma.Text)}
	}

	iter, err := chroma.Coalesce(lexer).Tokenise(cmd, chroma.WithState("root"))
	if err != nil {
		return []kx.Node{span(cmd, chroma.Text)}
	}

	var spans []kx.Node
	for tok := range iter {
		spans = append(spans, span(tok.Value, tok.Type))
	}

	return spans
}

type shellHighlight struct {
	cmd   string
	kinds []chroma.TokenType
}

func (h shellHighlight) paint(start, end int, kind chroma.TokenType) {
	if start < 0 {
		start = 0
	}

	for i := start; i < min(end, len(h.kinds)); i++ {
		h.kinds[i] = kind
	}
}
