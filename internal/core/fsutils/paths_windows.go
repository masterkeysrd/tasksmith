//go:build windows

package fsutils

import (
	"path/filepath"
	"strings"
)

// NormalizeWindowsMSYSPath converts Git Bash / MSYS single-letter drive paths
// (such as "/c/Users/foo" or "/c") to Windows drive paths ("C:\\Users\\foo" or
// "C:\\"), leaving non-drive POSIX paths like "/etc/hosts", "/tmp/x", or
// "/usr/bin" untouched.
func NormalizeWindowsMSYSPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if len(trimmed) < 2 || trimmed[0] != '/' || !isASCIILetter(trimmed[1]) {
		return p
	}

	if len(trimmed) > 2 && trimmed[2] != '/' {
		return p
	}

	drive := strings.ToUpper(string(trimmed[1]))
	if len(trimmed) == 2 {
		return drive + `:\`
	}

	rest := strings.TrimLeft(trimmed[2:], "/")
	if rest == "" {
		return drive + `:\`
	}

	return drive + `:\` + strings.ReplaceAll(rest, "/", `\`)
}

// NormalizePath normalizes p for Windows, converting MSYS drive paths, forward
// slashes, and lowercase drive letters.
func NormalizePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}

	msys := NormalizeWindowsMSYSPath(trimmed)
	if msys == "/dev/null" {
		return "/dev/null"
	}

	return cleanWindowsPath(msys)
}

// ExpandAndCleanPath trims targetPath, expands ~ with homeDir (if provided),
// and returns a cleaned path relative to baseDir (if targetPath is relative and baseDir is non-empty),
// or a cleaned absolute path otherwise.
func ExpandAndCleanPath(targetPath, baseDir, homeDir string) string {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "/dev/null" {
		return "/dev/null"
	}

	p := trimmed

	if homeDir != "" {
		homeClean := NormalizePath(homeDir)
		if p == "~" {
			p = homeClean
		} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
			p = filepath.Join(homeClean, p[2:])
		}
	}

	p = NormalizeWindowsMSYSPath(p)
	if filepath.IsAbs(p) || baseDir == "" {
		return cleanWindowsPath(p)
	}

	baseClean := NormalizePath(baseDir)

	return cleanWindowsPath(filepath.Join(baseClean, p))
}

// IsInsideDir reports whether targetPath is equal to or located within dir
// using Windows case-insensitive comparison. Both paths are normalized before
// checking.
func IsInsideDir(targetPath, dir string) bool {
	d := NormalizePath(dir)
	t := NormalizePath(targetPath)

	if d == "" || t == "" {
		return false
	}

	if strings.EqualFold(t, d) {
		return true
	}

	tLower := strings.ToLower(t)
	dLower := strings.ToLower(d)

	if strings.HasSuffix(dLower, `\`) {
		return strings.HasPrefix(tLower, dLower)
	}

	return strings.HasPrefix(tLower, dLower+`\`)
}

// RelPath returns target relative to base using Windows path and
// case-insensitivity rules. When target cannot be expressed relative to base, it
// returns ("", false).
func RelPath(base, target string) (string, bool) {
	b := NormalizePath(base)
	t := NormalizePath(target)

	if !IsInsideDir(t, b) {
		return "", false
	}

	if strings.EqualFold(t, b) {
		return ".", true
	}

	prefixLen := len(b)
	if !strings.HasSuffix(b, `\`) {
		prefixLen++
	}

	if prefixLen >= len(t) {
		return ".", true
	}

	return t[prefixLen:], true
}

// PathsEqual reports whether a and b refer to the same normalized path using
// Windows case-insensitive comparison.
func PathsEqual(a, b string) bool {
	return strings.EqualFold(NormalizePath(a), NormalizePath(b))
}

// NameEqual reports whether two filenames or path segments match using Windows
// case-insensitive comparison.
func NameEqual(a, b string) bool {
	return strings.EqualFold(a, b)
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func cleanWindowsPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}

	if len(trimmed) == 2 && isASCIILetter(trimmed[0]) && trimmed[1] == ':' {
		return strings.ToUpper(trimmed[:1]) + `:\`
	}

	cleaned := filepath.Clean(trimmed)
	if len(cleaned) >= 2 && isASCIILetter(cleaned[0]) && cleaned[1] == ':' {
		cleaned = strings.ToUpper(cleaned[:1]) + cleaned[1:]
		if len(cleaned) == 2 {
			return cleaned + `\`
		}
	}

	return cleaned
}
