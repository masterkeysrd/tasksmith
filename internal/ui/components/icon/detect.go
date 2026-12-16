package icon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxFontWalkDepth   = 4
	maxFontWalkEntries = 4000
)

type detectEnv struct {
	getenv   func(string) string
	homeDir  func() string
	readFile func(string) ([]byte, error)
	readDir  func(string) ([]os.DirEntry, error)
	glob     func(string) ([]string, error)
	fontDirs func() []string
}

func defaultDetectEnv() detectEnv {
	homeFn := func() string {
		home, _ := os.UserHomeDir()
		return home
	}

	return detectEnv{
		getenv:   os.Getenv,
		homeDir:  homeFn,
		readFile: os.ReadFile,
		readDir:  os.ReadDir,
		glob:     filepath.Glob,
		fontDirs: func() []string { return defaultFontDirs(os.Getenv, homeFn) },
	}
}

// DetectMode probes the active terminal environment and local font directories
// to determine whether Nerd Font glyphs are available, returning either
// [ModeNerd] or [ModeUnicode].
func DetectMode() Mode {
	return detectModeWithEnv(defaultDetectEnv())
}

func detectModeWithEnv(env detectEnv) Mode {
	// 1. Remote or minimal terminal short-circuit.
	if env.getenv("SSH_CONNECTION") != "" || env.getenv("SSH_TTY") != "" {
		return ModeUnicode
	}

	termVal := strings.TrimSpace(env.getenv("TERM"))
	if strings.EqualFold(termVal, "dumb") || strings.EqualFold(termVal, "linux") {
		return ModeUnicode
	}

	// 2. Terminals that ship Nerd Font Symbols built-in.
	termProgram := strings.TrimSpace(env.getenv("TERM_PROGRAM"))
	if strings.EqualFold(termProgram, "ghostty") || strings.EqualFold(termProgram, "wezterm") {
		return ModeNerd
	}

	// 3. Active terminal configuration inspection.
	if env.getenv("WT_SESSION") != "" {
		if mode, ok := detectWindowsTerminal(env); ok {
			return mode
		}
	}

	if env.getenv("KITTY_WINDOW_ID") != "" {
		if detectKittyNerdFont(env) {
			return ModeNerd
		}
	}

	if env.getenv("ALACRITTY_SOCKET") != "" || env.getenv("ALACRITTY_LOG") != "" {
		if detectAlacrittyNerdFont(env) {
			return ModeNerd
		}
	}

	// 4. Local OS installed Nerd Font filename scan.
	if hasInstalledNerdFont(env) {
		return ModeNerd
	}

	return ModeUnicode
}

type windowsTerminalSettings struct {
	DefaultProfile string `json:"defaultProfile"`
	Profiles       struct {
		Defaults windowsTerminalProfile   `json:"defaults"`
		List     []windowsTerminalProfile `json:"list"`
	} `json:"profiles"`
}

type windowsTerminalProfile struct {
	GUID     string `json:"guid"`
	FontFace string `json:"fontFace"`
	Font     struct {
		Face string `json:"face"`
	} `json:"font"`
}

func (p windowsTerminalProfile) effectiveFace() string {
	if face := strings.TrimSpace(p.Font.Face); face != "" {
		return face
	}

	return strings.TrimSpace(p.FontFace)
}

func detectWindowsTerminal(env detectEnv) (Mode, bool) {
	localAppData := strings.TrimSpace(env.getenv("LOCALAPPDATA"))
	if localAppData == "" {
		return ModeUnicode, false
	}

	var candidates []string

	patterns := []string{
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminal_*", "LocalState", "settings.json"),
		filepath.Join(localAppData, "Packages", "Microsoft.WindowsTerminalPreview_*", "LocalState", "settings.json"),
	}
	for _, pattern := range patterns {
		if matches, err := env.glob(pattern); err == nil {
			candidates = append(candidates, matches...)
		}
	}

	candidates = append(candidates, filepath.Join(localAppData, "Microsoft", "Windows Terminal", "settings.json"))

	for _, path := range candidates {
		data, err := env.readFile(path)
		if err != nil {
			continue
		}

		cleaned := stripJSONC(data)

		var cfg windowsTerminalSettings
		if err := json.Unmarshal(cleaned, &cfg); err != nil {
			continue
		}

		face := resolveWindowsTerminalFace(cfg)
		if isNerdFontName(face) {
			return ModeNerd, true
		}

		return ModeUnicode, true
	}

	return ModeUnicode, false
}

func resolveWindowsTerminalFace(cfg windowsTerminalSettings) string {
	defaultGUID := strings.TrimSpace(cfg.DefaultProfile)
	if defaultGUID != "" {
		for _, p := range cfg.Profiles.List {
			if strings.EqualFold(strings.TrimSpace(p.GUID), defaultGUID) {
				if face := p.effectiveFace(); face != "" {
					return face
				}

				break
			}
		}
	}

	if face := cfg.Profiles.Defaults.effectiveFace(); face != "" {
		return face
	}

	return ""
}

func detectKittyNerdFont(env detectEnv) bool {
	path := xdgOrHomeConfigPath(env, "kitty", "kitty.conf")
	if path == "" {
		return false
	}

	data, err := env.readFile(path)
	if err != nil {
		return false
	}

	for rawLine := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		directive := strings.ToLower(fields[0])
		if directive != "font_family" && directive != "symbol_map" {
			continue
		}

		rest := strings.TrimSpace(strings.TrimPrefix(line, fields[0]))
		if isNerdFontName(rest) {
			return true
		}
	}

	return false
}

func detectAlacrittyNerdFont(env detectEnv) bool {
	path := xdgOrHomeConfigPath(env, "alacritty", "alacritty.toml")
	if path == "" {
		return false
	}

	data, err := env.readFile(path)
	if err != nil {
		return false
	}

	for rawLine := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" || strings.HasPrefix(line, "[") {
			continue
		}

		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}

		if strings.EqualFold(strings.TrimSpace(key), "family") && isNerdFontName(val) {
			return true
		}
	}

	return false
}

func xdgOrHomeConfigPath(env detectEnv, appDir, fileName string) string {
	if xdgCfg := strings.TrimSpace(env.getenv("XDG_CONFIG_HOME")); xdgCfg != "" {
		return filepath.Join(xdgCfg, appDir, fileName)
	}

	if home := strings.TrimSpace(env.homeDir()); home != "" {
		return filepath.Join(home, ".config", appDir, fileName)
	}

	return ""
}

func hasInstalledNerdFont(env detectEnv) bool {
	dirs := env.fontDirs()
	remaining := maxFontWalkEntries

	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" || remaining <= 0 {
			continue
		}

		if walkFontDir(env, dir, 0, &remaining) {
			return true
		}
	}

	return false
}

func walkFontDir(env detectEnv, dir string, depth int, remaining *int) bool {
	if depth > maxFontWalkDepth || *remaining <= 0 {
		return false
	}

	entries, err := env.readDir(dir)
	if err != nil {
		return false
	}

	for _, entry := range entries {
		if *remaining <= 0 {
			return false
		}

		*remaining--

		if entry.IsDir() {
			if depth < maxFontWalkDepth && walkFontDir(env, filepath.Join(dir, entry.Name()), depth+1, remaining) {
				return true
			}

			continue
		}

		if isNerdFontFilename(entry.Name()) {
			return true
		}
	}

	return false
}

func isNerdFontName(raw string) bool {
	cleaned := strings.Trim(strings.TrimSpace(raw), `"'`)
	if cleaned == "" {
		return false
	}

	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "nerd") {
		return true
	}

	return hasNFToken(lower)
}

func isNerdFontFilename(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".ttf", ".otf", ".ttc", ".woff2":
	default:
		return false
	}

	stem := strings.ToLower(strings.TrimSuffix(name, ext))
	if strings.Contains(stem, "nerdfont") ||
		strings.Contains(stem, "nerd font") ||
		strings.Contains(stem, "nfm") ||
		strings.Contains(stem, "nfp") {
		return true
	}

	return hasNFToken(stem)
}

func hasNFToken(lower string) bool {
	tokens := strings.FieldsFunc(lower, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '-' || r == '_' || r == '.' || r == '/' || r == '(' || r == ')' || r == ','
	})

	for _, tok := range tokens {
		switch tok {
		case "nf", "nfm", "nfp":
			return true
		}

		if strings.HasSuffix(tok, "nf") && len(tok) > 4 {
			return true
		}
	}

	return false
}

func stripTOMLComment(line string) string {
	var inSingle, inDouble, escaped bool

	for i := 0; i < len(line); i++ {
		c := line[i]

		if escaped {
			escaped = false
			continue
		}

		if inDouble && c == '\\' {
			escaped = true
			continue
		}

		switch c {
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}

	return line
}

// stripJSONC removes // line comments, /* */ block comments, and trailing commas
// outside JSON string literals so Windows Terminal settings.json parses via encoding/json.
func stripJSONC(src []byte) []byte {
	noComments := stripJSONComments(src)
	return stripTrailingCommas(noComments)
}

func stripJSONComments(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src))

	var inString, escaped bool

	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)

			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}

			continue
		}

		if c == '"' {
			inString = true
			out.WriteByte(c)

			continue
		}

		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}

				if i < len(src) {
					out.WriteByte('\n')
				}

				continue
			}

			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && (src[i] != '*' || src[i+1] != '/') {
					i++
				}

				i++

				continue
			}
		}

		out.WriteByte(c)
	}

	return out.Bytes()
}

func stripTrailingCommas(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src))

	var inString, escaped bool

	for i := range src {
		c := src[i]
		if inString {
			out.WriteByte(c)

			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}

			continue
		}

		if c == '"' {
			inString = true
			out.WriteByte(c)

			continue
		}

		if c == ',' {
			j := i + 1
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
				j++
			}

			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue
			}
		}

		out.WriteByte(c)
	}

	return out.Bytes()
}
