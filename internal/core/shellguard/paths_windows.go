//go:build windows

package shellguard

import (
	"path/filepath"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

func hasTildePrefix(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

func hasPathSep(p string) bool {
	return strings.ContainsAny(p, `/\`)
}

func normalizeScriptExec(execName string) (string, string) {
	norm := fsutils.NormalizeWindowsMSYSPath(execName)
	base := strings.ToLower(filepath.Base(norm))
	base = strings.TrimSuffix(base, ".exe")

	return norm, base
}
