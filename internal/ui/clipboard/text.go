package clipboard

import (
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/promise"
)

// WriteText returns the clipboard write result, or nil if no write was dispatched.
func WriteText(doc dom.Document, text string) *promise.Promise[struct{}] {
	if doc == nil || strings.TrimSpace(text) == "" {
		return nil
	}

	cb := doc.Clipboard()
	if cb == nil {
		return nil
	}

	return cb.WriteText(text)
}
