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
	slash := strings.ReplaceAll(execName, `\`, "/")
	if len(slash) >= 3 && isDriveLetter(slash[0]) && slash[1] == ':' && slash[2] == '/' {
		base := strings.ToLower(path.Base(slash))
		base = strings.TrimSuffix(base, ".exe")

		return execName, base
	}

	return execName, path.Base(execName)
}
