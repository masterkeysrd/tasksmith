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

// FileIcon resolves a Nerd Font icon dynamically by the given file path.
// It relies on the go-nf library's internal map-lookup cache (which is O(1) and extremely fast),
// and falls back to a default file icon if no matching icon is found.
var FileIcon = kx.FC("FileIcon", func(props FileIconProps) kx.Node {
	t := theme.UseTheme()
	dark := t.Type != "light"

	if props.IsDir {
		return term.Span.Style(style.S().Foreground(t.Color.Text.Secondary), Directory)
	}

	res := neo.ByPath(props.Path)
	if res == nil {
		return term.Span.Style(style.S().Foreground(t.Color.Text.Secondary), File)
	}

	return term.Span.Style(style.S().Foreground(res.Color(dark)), kx.Text(res.String()))
})
