package clipboard

import (
	"context"
	"strings"

	kiteclipboard "github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/promise"
)

// Host exposes a W3C clipboard handle; satisfied by both kite/term and kite/gfx hosts.
type Host interface {
	Clipboard() kiteclipboard.Clipboard
}

// WriteText returns the clipboard write result, or nil if no write was dispatched.
func WriteText(_ context.Context, h Host, text string) *promise.Void {
	if h == nil || strings.TrimSpace(text) == "" {
		return nil
	}

	cb := h.Clipboard()
	if cb == nil {
		return nil
	}

	return cb.WriteText(text)
}
