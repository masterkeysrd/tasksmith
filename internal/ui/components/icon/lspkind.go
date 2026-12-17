package icon

import (
	"image/color"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type lspKindGlyphProps struct {
	Glyph Glyph
}

var lspKindGlyph = kx.FC("LspKindGlyph", func(props lspKindGlyphProps) kx.Node {
	return kx.Text(props.Glyph.For(UseMode()))
})

// LspKindIcon resolves a mode-aware icon and theme color for a given LSP symbol kind.
func LspKindIcon(kind string, t *theme.Scheme) (kx.Node, color.Color) {
	if t == nil {
		t = theme.UseTheme()
	}

	g, col := lspKindGlyphAndColor(kind, t)

	return ui.Span.Style(style.S().Foreground(col), lspKindGlyph.Props(lspKindGlyphProps{Glyph: g})), col
}

func lspKindGlyphAndColor(kind string, t *theme.Scheme) (Glyph, color.Color) {
	switch strings.ToLower(kind) {
	case "file":
		return Glyph{Nerd: "󰈔", Unicode: "▪", ASCII: "-"}, t.Color.Text.Primary
	case "module", "namespace", "package":
		return Glyph{Nerd: "󰏗", Unicode: "▪", ASCII: "#"}, t.Color.Icon.Info
	case "class":
		return Glyph{Nerd: "󰠱", Unicode: "◆", ASCII: "C"}, t.Color.Syntax.Type
	case "method":
		return Glyph{Nerd: "󰆧", Unicode: "▸", ASCII: "m"}, t.Color.Syntax.Function
	case "property", "field":
		return Glyph{Nerd: "󰫧", Unicode: "▪", ASCII: "p"}, t.Color.Text.Secondary
	case "constructor":
		return Glyph{Nerd: "󰡱", Unicode: "◆", ASCII: "c"}, t.Color.Syntax.Function
	case "enum":
		return Glyph{Nerd: "󰦻", Unicode: "◆", ASCII: "E"}, t.Color.Syntax.Type
	case "interface":
		return Glyph{Nerd: "󰓡", Unicode: "◎", ASCII: "I"}, t.Color.Icon.Info
	case "function":
		return Glyph{Nerd: "󰊕", Unicode: "ƒ", ASCII: "f"}, t.Color.Syntax.Function
	case "variable":
		return Glyph{Nerd: "󰆦", Unicode: "•", ASCII: "v"}, t.Color.Syntax.Variable
	case "constant":
		return Glyph{Nerd: "󰏿", Unicode: "κ", ASCII: "k"}, t.Color.Syntax.Number
	case "struct":
		return Glyph{Nerd: "󰆼", Unicode: "◆", ASCII: "S"}, t.Color.Syntax.Type
	case "typeparameter":
		return Glyph{Nerd: "󰗄", Unicode: "τ", ASCII: "T"}, t.Color.Syntax.Type
	default:
		return Glyph{Nerd: "󰚞", Unicode: "◆", ASCII: "*"}, t.Color.Text.Muted
	}
}
