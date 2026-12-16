//go:build darwin

package icon

import "path/filepath"

func defaultFontDirs(_ func(string) string, homeDir func() string) []string {
	var dirs []string

	if home := homeDir(); home != "" {
		dirs = append(dirs, filepath.Join(home, "Library", "Fonts"))
	}

	dirs = append(dirs, "/Library/Fonts")

	return dirs
}
