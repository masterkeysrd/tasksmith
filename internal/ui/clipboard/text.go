package clipboard

import (
	"context"
	"strings"

	"github.com/masterkeysrd/kite/core/promise"
	"github.com/masterkeysrd/kite/term"
)

// WriteText returns the clipboard write result, or nil if no write was dispatched.
func WriteText(ctx context.Context, t term.Terminal, text string) *promise.Void {
	if t == nil || strings.TrimSpace(text) == "" {
		return nil
	}

	cb := t.Clipboard()
	if cb == nil {
		return nil
	}

	return cb.WriteText(ctx, text)
}
