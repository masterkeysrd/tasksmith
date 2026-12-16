//go:build !windows && !darwin

package icon

import "path/filepath"

func defaultFontDirs(getenv func(string) string, homeDir func() string) []string {
	var dirs []string

	if dataHome := getenv("XDG_DATA_HOME"); dataHome != "" {
		dirs = append(dirs, filepath.Join(dataHome, "fonts"))
	} else if home := homeDir(); home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "fonts"))
	}

	dirs = append(dirs, "/usr/share/fonts", "/usr/local/share/fonts")

	return dirs
}
