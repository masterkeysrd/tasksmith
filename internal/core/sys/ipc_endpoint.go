package sys

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
)

const windowsPipePrefix = `\\.\pipe\`

// IsWindowsPipePath reports whether endpoint uses the Windows Named Pipe
// namespace prefix (case-insensitive `\\.\pipe\`).
func IsWindowsPipePath(endpoint string) bool {
	trimmed := strings.TrimSpace(endpoint)
	if len(trimmed) < len(windowsPipePrefix) {
		return false
	}

	return strings.EqualFold(trimmed[:len(windowsPipePrefix)], windowsPipePrefix)
}

// WindowsPipeName resolves endpoint to a Windows Named Pipe path. Explicit
// `\\.\pipe\...` endpoints are returned trimmed with a canonical prefix; all
// other endpoints are cleaned, lowercased for Windows case-insensitivity, and
// deterministically hashed to `\\.\pipe\tasksmith-<sha256[:16]>`.
func WindowsPipeName(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	if IsWindowsPipePath(trimmed) {
		suffix := strings.TrimLeft(trimmed[len(windowsPipePrefix):], `\/`)
		return windowsPipePrefix + suffix
	}

	normalized := strings.ToLower(filepath.Clean(trimmed))
	sum := sha256.Sum256([]byte(normalized))

	return fmt.Sprintf(`%stasksmith-%x`, windowsPipePrefix, sum[:8])
}
