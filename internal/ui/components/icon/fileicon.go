package icon

import (
	"github.com/lrstanley/go-nf/glyphs/neo"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// FileIconProps defines properties for the FileIcon component.
type FileIconProps struct {
	Path  string
	IsDir bool
}

// FileIcon resolves a file or directory icon dynamically for the active icon mode.
// In ModeNerd it uses the go-nf O(1) cache; in ModeUnicode and ModeASCII it
// renders deterministic fallback glyphs without Private Use Area runes.
var FileIcon = kx.FC("FileIcon", func(props FileIconProps) kx.Node {
	t := theme.UseTheme()
	mode := UseMode()
	dark := t.Type != "light"

	if props.IsDir {
		return term.Span.Style(style.S().Foreground(t.Color.Text.Secondary), Directory())
	}

	if mode != ModeNerd {
		return term.Span.Style(style.S().Foreground(t.Color.Text.Secondary), File())
	}

	res := neo.ByPath(props.Path)
	if res == nil {
		return term.Span.Style(style.S().Foreground(t.Color.Text.Secondary), File())
	}

	return term.Span.Style(style.S().Foreground(res.Color(dark)), kx.Text(res.String()))
})
