package format

import (
	"os"
	"path/filepath"
	"strings"
)

// ShortenHomePath replaces a leading user home directory with "~".
func ShortenHomePath(path string) string {
	home := userHomePath()
	if home == "" {
		return path
	}

	cleaned := filepath.Clean(path)
	if cleaned == home {
		return "~"
	}

	if strings.HasPrefix(cleaned, home+string(filepath.Separator)) {
		return "~" + cleaned[len(home):]
	}

	return path
}

// ShortenHomeInText replaces complete user-home path prefixes embedded in display text.
func ShortenHomeInText(text string) string {
	home := userHomePath()
	if home == "" || home == string(filepath.Separator) {
		return text
	}

	var out strings.Builder
	for {
		idx := strings.Index(text, home)
		if idx < 0 {
			out.WriteString(text)
			return out.String()
		}

		out.WriteString(text[:idx])

		end := idx + len(home)
		if end == len(text) || !isPathContinuation(text[end]) {
			out.WriteByte('~')
		} else {
			out.WriteString(home)
		}
		text = text[end:]
	}
}

func isPathContinuation(char byte) bool {
	return char >= 0x80 || char == '_' || char == '-' || char == '.' ||
		(char >= '0' && char <= '9') ||
		(char >= 'A' && char <= 'Z') ||
		(char >= 'a' && char <= 'z')
}

func userHomePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}

	return filepath.Clean(home)
}
