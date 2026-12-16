//go:build windows

package icon

import "path/filepath"

func defaultFontDirs(getenv func(string) string, _ func() string) []string {
	var dirs []string

	if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
		dirs = append(dirs, filepath.Join(localAppData, "Microsoft", "Windows", "Fonts"))
	}

	if sysRoot := getenv("SystemRoot"); sysRoot != "" {
		dirs = append(dirs, filepath.Join(sysRoot, "Fonts"))
	}

	return dirs
}
