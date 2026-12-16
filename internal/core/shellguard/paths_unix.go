//go:build !windows

package shellguard

import (
	"path"
	"strings"
)

func hasTildePrefix(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/")
}

func hasPathSep(p string) bool {
	return strings.Contains(p, "/")
}

func normalizeScriptExec(execName string) (string, string) {
	return execName, path.Base(execName)
}
