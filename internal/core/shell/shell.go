package shell

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// ShellFlavor identifies the command syntax family of a resolved shell.
type ShellFlavor string

const (
	// ShellFlavorPOSIX indicates a POSIX-compatible shell invoked with -c.
	ShellFlavorPOSIX ShellFlavor = "posix"

	// ShellFlavorPowerShell indicates PowerShell invoked with -NoProfile -NonInteractive -Command.
	ShellFlavorPowerShell ShellFlavor = "powershell"
)

// Supported preset shell preference values.
const (
	PrefAuto       = "auto"
	PrefPwsh       = "pwsh"
	PrefPowerShell = "powershell"
	PrefGitBash    = "git-bash"
)

const (
	// DefaultUnixSafePath is the fallback PATH used on Unix hosts when PATH is unset.
	DefaultUnixSafePath = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin"

	// DefaultWindowsPATHEXT is the fallback PATHEXT suffix list on Windows.
	DefaultWindowsPATHEXT = ".COM;.EXE;.BAT;.CMD"
)

// ResolvedShell describes the executable, arguments, and syntax flavor selected
// to execute shell commands.
type ResolvedShell struct {
	Preference string
	Name       string
	Path       string
	Args       []string
	Flavor     ShellFlavor
}

// Executable returns the concrete binary path when resolved, or Name otherwise.
func (r ResolvedShell) Executable() string {
	if r.Path != "" {
		return r.Path
	}

	return r.Name
}

// Display returns the human-readable shell path or name for prompt templates.
func (r ResolvedShell) Display() string {
	return r.Executable()
}

// ResolverConfig configures a [Resolver] with injectable OS and filesystem probes.
type ResolverConfig struct {
	GOOS       string
	Preference string
	Env        map[string]string
	Getenv     func(string) string
	Stat       func(string) (os.FileInfo, error)
}

// Resolver resolves shell preferences into concrete executables and flavors.
type Resolver struct {
	goos       string
	preference string
	getenv     func(string) string
	stat       func(string) (os.FileInfo, error)
}

// NewResolver constructs a [Resolver] from cfg.
func NewResolver(cfg ResolverConfig) *Resolver {
	goos := strings.TrimSpace(cfg.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}

	getenv := cfg.Getenv
	if getenv == nil {
		if cfg.Env != nil {
			envCopy := cfg.Env
			getenv = func(key string) string {
				return LookupEnv(envCopy, key, goos)
			}
		} else {
			getenv = os.Getenv
		}
	}

	stat := cfg.Stat
	if stat == nil {
		stat = os.Stat
	}

	return &Resolver{
		goos:       goos,
		preference: strings.TrimSpace(cfg.Preference),
		getenv:     getenv,
		stat:       stat,
	}
}

// Resolve resolves the configured shell using cfg.
func Resolve(cfg ResolverConfig) (ResolvedShell, error) {
	return NewResolver(cfg).Resolve()
}

// Resolve resolves the shell using TASKSMITH_SHELL > cfg.Preference > "auto".
func (r *Resolver) Resolve() (ResolvedShell, error) {
	return r.ResolvePreference(r.preference)
}

// ResolvePreference resolves the shell using TASKSMITH_SHELL > pref > "auto".
func (r *Resolver) ResolvePreference(pref string) (ResolvedShell, error) {
	effective := strings.TrimSpace(r.getenv("TASKSMITH_SHELL"))
	if effective == "" {
		effective = strings.TrimSpace(pref)
	}

	if effective == "" {
		effective = PrefAuto
	}

	normalized, err := ValidatePreference(effective)
	if err != nil {
		return ResolvedShell{}, err
	}

	if r.goos == "windows" {
		return r.resolveWindows(normalized)
	}

	return r.resolveUnix(normalized)
}

// ValidatePreference validates and normalizes a shell preference string.
// Known presets ("auto", "pwsh", "powershell", "git-bash") are canonicalized
// to lowercase; custom names/paths retain their casing. Whitespace-only strings
// and strings containing control characters are rejected.
func ValidatePreference(raw string) (string, error) {
	for _, ch := range raw {
		if unicode.IsControl(ch) {
			return "", fmt.Errorf("shell preference %q must not contain control characters", raw)
		}
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("shell preference must not be empty")
	}

	switch strings.ToLower(trimmed) {
	case PrefAuto:
		return PrefAuto, nil
	case PrefPwsh:
		return PrefPwsh, nil
	case PrefPowerShell:
		return PrefPowerShell, nil
	case PrefGitBash:
		return PrefGitBash, nil
	default:
		return trimmed, nil
	}
}

// InferFlavor infers the [ShellFlavor] for a shell preference or executable path.
func InferFlavor(pref, goos string) ShellFlavor {
	trimmed := strings.TrimSpace(pref)
	if trimmed == "" || strings.EqualFold(trimmed, PrefAuto) {
		if goos == "windows" {
			return ShellFlavorPowerShell
		}

		return ShellFlavorPOSIX
	}

	if strings.EqualFold(trimmed, PrefPwsh) || strings.EqualFold(trimmed, PrefPowerShell) {
		return ShellFlavorPowerShell
	}

	if strings.EqualFold(trimmed, PrefGitBash) {
		return ShellFlavorPOSIX
	}

	base := baseNameForOS(trimmed, goos)
	lower := strings.ToLower(base)

	for _, ext := range []string{".exe", ".cmd", ".bat", ".com"} {
		lower = strings.TrimSuffix(lower, ext)
	}

	if lower == "pwsh" || lower == "powershell" {
		return ShellFlavorPowerShell
	}

	return ShellFlavorPOSIX
}

// LookupEnv reads key from envMap, matching case-insensitively on Windows.
func LookupEnv(envMap map[string]string, key, goos string) string {
	if len(envMap) == 0 {
		return ""
	}

	if v, ok := envMap[key]; ok {
		return v
	}

	if goos != "windows" {
		return ""
	}

	for k, v := range envMap {
		if strings.EqualFold(k, key) {
			return v
		}
	}

	return ""
}

// DefaultWindowsSafePath returns the fallback PATH for Windows when PATH is unset.
func DefaultWindowsSafePath(getenv func(string) string) string {
	sysRoot := windowsSystemRoot(getenv)
	return sysRoot + `\System32;` + sysRoot
}

// LookPath probes pathEnv for an executable matching name on the target OS.
func LookPath(
	name, pathEnv, pathExt, goos string,
	stat func(string) (os.FileInfo, error),
) (string, bool) {
	return lookPathExcluding(name, pathEnv, pathExt, goos, stat, nil)
}

func lookPathExcluding(
	name, pathEnv, pathExt, goos string,
	stat func(string) (os.FileInfo, error),
	exclude func(string) bool,
) (string, bool) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(pathEnv) == "" {
		return "", false
	}

	if stat == nil {
		stat = os.Stat
	}

	if goos == "windows" {
		return lookPathWindows(name, pathEnv, pathExt, stat, exclude)
	}

	for dir := range strings.SplitSeq(pathEnv, ":") {
		if dir == "" {
			continue
		}

		candidate := joinPathForOS(dir, name, goos)

		if exclude != nil && exclude(candidate) {
			continue
		}

		if isExecutableFile(candidate, goos, stat) {
			return candidate, true
		}
	}

	return "", false
}

func lookPathWindows(
	name, pathEnv, pathExt string,
	stat func(string) (os.FileInfo, error),
	exclude func(string) bool,
) (string, bool) {
	exts := windowsPathExts(pathExt)
	hasExt := hasWindowsExt(name, exts)

	for dir := range strings.SplitSeq(pathEnv, ";") {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}

		var candidates []string
		if hasExt {
			candidates = []string{joinPathForOS(dir, name, "windows")}
		} else {
			for _, ext := range exts {
				candidates = append(candidates, joinPathForOS(dir, name+ext, "windows"))
			}
		}

		for _, candidate := range candidates {
			if exclude != nil && exclude(candidate) {
				continue
			}

			if isExecutableFile(candidate, "windows", stat) {
				return candidate, true
			}
		}
	}

	return "", false
}

func (r *Resolver) resolveUnix(pref string) (ResolvedShell, error) {
	pathEnv := strings.TrimSpace(r.getenv("PATH"))
	if pathEnv == "" {
		pathEnv = DefaultUnixSafePath
	}

	if pref == PrefAuto {
		found, _ := LookPath("sh", pathEnv, "", r.goos, r.stat)

		return ResolvedShell{
			Preference: PrefAuto,
			Name:       "sh",
			Path:       found,
			Args:       []string{"-c"},
			Flavor:     ShellFlavorPOSIX,
		}, nil
	}

	var resolvedPath string

	if strings.Contains(pref, "/") {
		cleaned := path.Clean(pref)
		if !isExecutableFile(cleaned, r.goos, r.stat) {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q not found or not executable",
				pref,
			)
		}

		resolvedPath = cleaned
	} else {
		found, ok := LookPath(pref, pathEnv, "", r.goos, r.stat)
		if !ok {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q not found in PATH",
				pref,
			)
		}

		resolvedPath = found
	}

	flavor := InferFlavor(resolvedPath, r.goos)
	args := argsForFlavor(flavor)

	return ResolvedShell{
		Preference: pref,
		Name:       baseNameForOS(resolvedPath, r.goos),
		Path:       resolvedPath,
		Args:       args,
		Flavor:     flavor,
	}, nil
}

func (r *Resolver) resolveWindows(pref string) (ResolvedShell, error) {
	pathEnv := strings.TrimSpace(r.getenv("PATH"))
	if pathEnv == "" {
		pathEnv = DefaultWindowsSafePath(r.getenv)
	}

	pathExt := strings.TrimSpace(r.getenv("PATHEXT"))
	sysRoot := windowsSystemRoot(r.getenv)

	switch pref {
	case PrefAuto:
		if found, ok := r.findWindowsPwsh(pathEnv, pathExt); ok {
			return windowsPwshResult(PrefAuto, found), nil
		}

		if found, ok := r.findWindowsPowerShell(pathEnv, pathExt, sysRoot); ok {
			return windowsPowerShellResult(PrefAuto, found), nil
		}

		if found, ok := r.findWindowsGitBash(pathEnv, pathExt, sysRoot); ok {
			return windowsGitBashResult(PrefAuto, found), nil
		}

		return ResolvedShell{}, fmt.Errorf(
			"shell: no supported Windows shell found (probed pwsh.exe, powershell.exe, and Git Bash)",
		)
	case PrefPwsh:
		found, ok := r.findWindowsPwsh(pathEnv, pathExt)
		if !ok {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q (pwsh.exe) not found in PATH or Program Files",
				pref,
			)
		}

		return windowsPwshResult(PrefPwsh, found), nil
	case PrefPowerShell:
		found, ok := r.findWindowsPowerShell(pathEnv, pathExt, sysRoot)
		if !ok {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q (powershell.exe) not found in PATH or WindowsPowerShell",
				pref,
			)
		}

		return windowsPowerShellResult(PrefPowerShell, found), nil
	case PrefGitBash:
		found, ok := r.findWindowsGitBash(pathEnv, pathExt, sysRoot)
		if !ok {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q not found in Git install locations or PATH",
				pref,
			)
		}

		return windowsGitBashResult(PrefGitBash, found), nil
	default:
		return r.resolveWindowsCustom(pref, pathEnv, pathExt)
	}
}

func (r *Resolver) findWindowsPwsh(pathEnv, pathExt string) (string, bool) {
	if found, ok := LookPath("pwsh.exe", pathEnv, pathExt, "windows", r.stat); ok {
		return found, true
	}

	var candidates []string

	if pf := strings.TrimSpace(r.getenv("ProgramFiles")); pf != "" {
		candidates = append(candidates, joinPathForOS(pf, `PowerShell\7\pwsh.exe`, "windows"))
	}

	candidates = appendUniquePath(candidates, `C:\Program Files\PowerShell\7\pwsh.exe`)

	for _, cand := range candidates {
		if isExecutableFile(cand, "windows", r.stat) {
			return cand, true
		}
	}

	return "", false
}

func (r *Resolver) findWindowsPowerShell(pathEnv, pathExt, sysRoot string) (string, bool) {
	if found, ok := LookPath("powershell.exe", pathEnv, pathExt, "windows", r.stat); ok {
		return found, true
	}

	cand := joinPathForOS(sysRoot, `System32\WindowsPowerShell\v1.0\powershell.exe`, "windows")
	if isExecutableFile(cand, "windows", r.stat) {
		return cand, true
	}

	return "", false
}

func (r *Resolver) findWindowsGitBash(pathEnv, pathExt, sysRoot string) (string, bool) {
	var candidates []string

	if pf := strings.TrimSpace(r.getenv("ProgramFiles")); pf != "" {
		candidates = append(
			candidates,
			joinPathForOS(pf, `Git\bin\bash.exe`, "windows"),
			joinPathForOS(pf, `Git\usr\bin\bash.exe`, "windows"),
		)
	}

	candidates = appendUniquePath(candidates, `C:\Program Files\Git\bin\bash.exe`)
	candidates = appendUniquePath(candidates, `C:\Program Files\Git\usr\bin\bash.exe`)

	if pf86 := strings.TrimSpace(r.getenv("ProgramFiles(x86)")); pf86 != "" {
		candidates = appendUniquePath(candidates, joinPathForOS(pf86, `Git\bin\bash.exe`, "windows"))
	}

	candidates = appendUniquePath(candidates, `C:\Program Files (x86)\Git\bin\bash.exe`)

	if localAppData := strings.TrimSpace(r.getenv("LOCALAPPDATA")); localAppData != "" {
		candidates = appendUniquePath(candidates, joinPathForOS(localAppData, `Programs\Git\bin\bash.exe`, "windows"))
	}

	for _, cand := range candidates {
		if isExecutableFile(cand, "windows", r.stat) {
			return cand, true
		}
	}

	return lookPathExcluding("bash.exe", pathEnv, pathExt, "windows", r.stat, func(cand string) bool {
		return isWSLBashShim(cand, sysRoot)
	})
}

func (r *Resolver) resolveWindowsCustom(pref, pathEnv, pathExt string) (ResolvedShell, error) {
	var resolvedPath string

	if hasWindowsPathParts(pref) {
		cleaned := cleanWindowsPath(pref)
		if found, ok := r.probeExplicitWindowsPath(cleaned, pathExt); ok {
			resolvedPath = found
		} else {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q not found",
				pref,
			)
		}
	} else {
		found, ok := LookPath(pref, pathEnv, pathExt, "windows", r.stat)
		if !ok {
			return ResolvedShell{}, fmt.Errorf(
				"shell: configured shell %q not found in PATH",
				pref,
			)
		}

		resolvedPath = found
	}

	flavor := InferFlavor(resolvedPath, "windows")

	return ResolvedShell{
		Preference: pref,
		Name:       baseNameForOS(resolvedPath, "windows"),
		Path:       resolvedPath,
		Args:       argsForFlavor(flavor),
		Flavor:     flavor,
	}, nil
}

func (r *Resolver) probeExplicitWindowsPath(cleaned, pathExt string) (string, bool) {
	if isExecutableFile(cleaned, "windows", r.stat) {
		return cleaned, true
	}

	exts := windowsPathExts(pathExt)
	if hasWindowsExt(cleaned, exts) {
		return "", false
	}

	for _, ext := range exts {
		cand := cleaned + ext
		if isExecutableFile(cand, "windows", r.stat) {
			return cand, true
		}
	}

	return "", false
}

func windowsPwshResult(pref, found string) ResolvedShell {
	return ResolvedShell{
		Preference: pref,
		Name:       "pwsh.exe",
		Path:       found,
		Args:       []string{"-NoProfile", "-NonInteractive", "-Command"},
		Flavor:     ShellFlavorPowerShell,
	}
}

func windowsPowerShellResult(pref, found string) ResolvedShell {
	return ResolvedShell{
		Preference: pref,
		Name:       "powershell.exe",
		Path:       found,
		Args:       []string{"-NoProfile", "-NonInteractive", "-Command"},
		Flavor:     ShellFlavorPowerShell,
	}
}

func windowsGitBashResult(pref, found string) ResolvedShell {
	return ResolvedShell{
		Preference: pref,
		Name:       "bash.exe",
		Path:       found,
		Args:       []string{"-c"},
		Flavor:     ShellFlavorPOSIX,
	}
}

func argsForFlavor(flavor ShellFlavor) []string {
	if flavor == ShellFlavorPowerShell {
		return []string{"-NoProfile", "-NonInteractive", "-Command"}
	}

	return []string{"-c"}
}

func isExecutableFile(candidate, goos string, stat func(string) (os.FileInfo, error)) bool {
	info, err := stat(candidate)
	if err != nil || info == nil || info.IsDir() {
		return false
	}

	if goos == "windows" {
		return true
	}

	return info.Mode()&0o111 != 0
}

func isWSLBashShim(candidate, sysRoot string) bool {
	norm := strings.ToLower(cleanWindowsPath(candidate))
	sysBash := strings.ToLower(cleanWindowsPath(joinPathForOS(sysRoot, `System32\bash.exe`, "windows")))

	if norm == sysBash {
		return true
	}

	if strings.HasSuffix(norm, `\system32\bash.exe`) ||
		strings.HasSuffix(norm, `\syswow64\bash.exe`) ||
		strings.HasSuffix(norm, `\sysnative\bash.exe`) {
		return true
	}

	if strings.Contains(norm, `\windowsapps\`) && strings.HasSuffix(norm, `\bash.exe`) {
		return true
	}

	return false
}

func windowsSystemRoot(getenv func(string) string) string {
	sysRoot := strings.TrimSpace(getenv("SystemRoot"))
	if sysRoot == "" {
		return `C:\Windows`
	}

	return cleanWindowsPath(sysRoot)
}

func windowsPathExts(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		raw = DefaultWindowsPATHEXT
	}

	var exts []string

	for ext := range strings.SplitSeq(raw, ";") {
		ext = strings.TrimSpace(ext)
		if ext == "" {
			continue
		}

		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}

		exts = append(exts, strings.ToLower(ext))
	}

	if len(exts) == 0 {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}

	return exts
}

func hasWindowsExt(name string, exts []string) bool {
	lower := strings.ToLower(baseNameForOS(name, "windows"))
	for _, ext := range exts {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}

	return false
}

func hasWindowsPathParts(p string) bool {
	if strings.ContainsAny(p, `/\`) {
		return true
	}

	return len(p) >= 2 && isASCIILetter(p[0]) && p[1] == ':'
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func cleanWindowsPath(p string) string {
	trimmed := strings.TrimSpace(p)
	unc := strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`)
	slash := strings.ReplaceAll(trimmed, `\`, "/")
	cleaned := path.Clean(slash)

	if len(cleaned) >= 2 && isASCIILetter(cleaned[0]) && cleaned[1] == ':' {
		cleaned = strings.ToUpper(cleaned[:1]) + cleaned[1:]
		if len(cleaned) == 2 {
			return cleaned + `\`
		}
	}

	out := strings.ReplaceAll(cleaned, "/", `\`)
	if unc && !strings.HasPrefix(out, `\\`) {
		return `\` + out
	}

	return out
}

func joinPathForOS(dir, elem, goos string) string {
	if goos == "windows" {
		dirClean := strings.TrimRight(strings.ReplaceAll(dir, "/", `\`), `\`)
		elemClean := strings.TrimLeft(strings.ReplaceAll(elem, "/", `\`), `\`)

		if dirClean == "" {
			return elemClean
		}

		if len(dirClean) == 2 && isASCIILetter(dirClean[0]) && dirClean[1] == ':' {
			return dirClean + `\` + elemClean
		}

		return dirClean + `\` + elemClean
	}

	if runtime.GOOS != "windows" {
		return filepath.Join(dir, elem)
	}

	return path.Join(dir, elem)
}

func baseNameForOS(p, goos string) string {
	if goos == "windows" {
		slash := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
		return path.Base(slash)
	}

	return path.Base(strings.TrimSpace(p))
}

func appendUniquePath(list []string, cand string) []string {
	norm := strings.ToLower(cleanWindowsPath(cand))

	for _, existing := range list {
		if strings.ToLower(cleanWindowsPath(existing)) == norm {
			return list
		}
	}

	return append(list, cand)
}
