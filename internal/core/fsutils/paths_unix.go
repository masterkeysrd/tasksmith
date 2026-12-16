//go:build !windows

package fsutils

import (
	"path/filepath"
	"strings"
)

// NormalizePath trims whitespace and cleans p using host Unix path semantics.
func NormalizePath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}

	return filepath.Clean(trimmed)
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
		homeClean := filepath.Clean(homeDir)
		if p == "~" {
			p = homeClean
		} else if strings.HasPrefix(p, "~/") {
			p = filepath.Join(homeClean, p[2:])
		}
	}

	if filepath.IsAbs(p) || baseDir == "" {
		return filepath.Clean(p)
	}

	return filepath.Clean(filepath.Join(baseDir, p))
}

// IsInsideDir reports whether targetPath is equal to or located within dir.
// Both paths are cleaned before checking.
func IsInsideDir(targetPath, dir string) bool {
	d := NormalizePath(dir)
	t := NormalizePath(targetPath)

	if d == "" || t == "" {
		return false
	}

	if t == d {
		return true
	}

	if d == "/" {
		return strings.HasPrefix(t, "/")
	}

	return strings.HasPrefix(t, d+"/")
}

// RelPath returns target relative to base using Unix path semantics. When
// target cannot be expressed relative to base, it returns ("", false).
func RelPath(base, target string) (string, bool) {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return "", false
	}

	return rel, true
}

// PathsEqual reports whether a and b refer to the same normalized path.
func PathsEqual(a, b string) bool {
	return NormalizePath(a) == NormalizePath(b)
}

// NameEqual reports whether two filenames or path segments match using Unix
// case-sensitive comparison.
func NameEqual(a, b string) bool {
	return a == b
}
