package clipboard

import (
	"strings"

	"github.com/masterkeysrd/kite/promise"
	"github.com/masterkeysrd/kite/terminal"
)

// WriteText returns the clipboard write result, or nil if no write was dispatched.
func WriteText(term terminal.Terminal, text string) *promise.Promise[struct{}] {
	if term == nil || strings.TrimSpace(text) == "" {
		return nil
	}

	cb := term.Clipboard()
	if cb == nil {
		return nil
	}

	return cb.WriteText(text)
}
