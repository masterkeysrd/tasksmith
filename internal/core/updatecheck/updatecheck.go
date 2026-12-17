package updatecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"golang.org/x/mod/semver"
)

const (
	// DefaultTTL controls how long a cached update check remains fresh before
	// another background HEAD probe is issued.
	DefaultTTL = 12 * time.Hour

	// DefaultTimeout bounds a single background release probe.
	DefaultTimeout = 3 * time.Second

	// DefaultReleaseURL is the GitHub latest-release redirect endpoint.
	// Probing it with HEAD avoids GitHub REST API unauthenticated rate limits.
	DefaultReleaseURL = "https://github.com/masterkeysrd/tasksmith/releases/latest"

	// EnvNoUpdateCheck disables automatic update checks when set to a truthy value.
	EnvNoUpdateCheck = "TASKSMITH_NO_UPDATE_CHECK"

	cacheFileName = "update-check.json"
)

// InstallMethod identifies how the running TaskSmith binary was installed.
type InstallMethod string

const (
	InstallHomebrew      InstallMethod = "homebrew"
	InstallWinGet        InstallMethod = "winget"
	InstallScoop         InstallMethod = "scoop"
	InstallScriptUnix    InstallMethod = "install_sh"
	InstallScriptWindows InstallMethod = "install_ps1"
	InstallGo            InstallMethod = "go_install"
	InstallSource        InstallMethod = "source"
)

// UpdateNotice describes an available newer release and the recommended command
// to upgrade the active installation.
type UpdateNotice struct {
	CurrentVersion string
	LatestVersion  string
	InstallMethod  InstallMethod
	Command        string
	ReleaseURL     string
}

// Summary formats a concise one-line upgrade hint for CLI banners and version output.
func (n UpdateNotice) Summary() string {
	base := fmt.Sprintf("Update available: %s → %s", n.CurrentVersion, n.LatestVersion)
	if strings.TrimSpace(n.Command) == "" {
		return base
	}

	return fmt.Sprintf("%s · run: %s", base, n.Command)
}

// DetectOptions supplies runtime facts used to classify how TaskSmith was installed.
type DetectOptions struct {
	ExecutablePath   string
	ResolvedPath     string
	GOOS             string
	ReleaseStamped   bool
	BuildInfoVersion string
	GOBIN            string
	GOPATH           string
}

// DetectInstallMethod classifies the installation source from executable paths
// and build metadata so upgrade notices recommend the matching package manager
// or installer command.
func DetectInstallMethod(opts DetectOptions) InstallMethod {
	goos := strings.ToLower(strings.TrimSpace(opts.GOOS))
	if goos == "" {
		goos = runtime.GOOS
	}

	paths := normalizedCandidatePaths(opts.ExecutablePath, opts.ResolvedPath)

	if slices.ContainsFunc(paths, isHomebrewPath) {
		return InstallHomebrew
	}

	if goos == "windows" {
		for _, p := range paths {
			if strings.Contains(p, "/microsoft/winget/") {
				return InstallWinGet
			}

			if strings.Contains(p, "/scoop/apps/tasksmith/") || strings.Contains(p, "/scoop/shims/") {
				return InstallScoop
			}
		}
	}

	if !opts.ReleaseStamped {
		bi := strings.TrimSpace(opts.BuildInfoVersion)
		if bi != "" && bi != "(devel)" {
			return InstallGo
		}

		if isInGoBin(paths, opts.GOBIN, opts.GOPATH) {
			return InstallGo
		}

		return InstallSource
	}

	if goos == "windows" {
		return InstallScriptWindows
	}

	return InstallScriptUnix
}

// DetectCurrentInstallMethod inspects the running process to determine its [InstallMethod].
func DetectCurrentInstallMethod() InstallMethod {
	exe, _ := os.Executable()
	resolved := exe

	if exe != "" {
		if target, err := filepath.EvalSymlinks(exe); err == nil {
			resolved = target
		}
	}

	var biVersion string

	if info, ok := debug.ReadBuildInfo(); ok && info != nil {
		biVersion = info.Main.Version
	}

	return DetectInstallMethod(DetectOptions{
		ExecutablePath:   exe,
		ResolvedPath:     resolved,
		GOOS:             runtime.GOOS,
		ReleaseStamped:   strings.TrimSpace(version.Version) != "",
		BuildInfoVersion: biVersion,
		GOBIN:            os.Getenv("GOBIN"),
		GOPATH:           os.Getenv("GOPATH"),
	})
}

// RecommendedCommand returns the user-facing upgrade command for method.
func RecommendedCommand(method InstallMethod) string {
	switch method {
	case InstallHomebrew:
		return "brew upgrade masterkeysrd/tasksmith/tasksmith"
	case InstallWinGet:
		return "winget upgrade masterkeysrd.TaskSmith"
	case InstallScoop:
		return "scoop update tasksmith"
	case InstallScriptWindows:
		return "irm https://github.com/masterkeysrd/tasksmith/releases/latest/download/install.ps1 | iex"
	case InstallScriptUnix:
		return "curl -fsSL https://github.com/masterkeysrd/tasksmith/releases/latest/download/install.sh | sh"
	case InstallGo:
		return "go install github.com/masterkeysrd/tasksmith/cmd/tasksmith@latest"
	default:
		return ""
	}
}

// Disabled reports whether automatic update checks are disabled via environment.
func Disabled() bool {
	return isTruthyEnv(os.Getenv(EnvNoUpdateCheck)) || isTruthyEnv(os.Getenv("CI"))
}

// IsNewer reports whether latest is a stable semantic version strictly newer
// than current. Development builds (v0.0.0-dev) and prerelease targets return false.
func IsNewer(latest, current string) bool {
	cur := version.Normalize(current)
	lat := version.Normalize(latest)

	if !semver.IsValid(cur) || !semver.IsValid(lat) {
		return false
	}

	if cur == "v0.0.0-dev" || strings.HasPrefix(cur, "v0.0.0-") {
		return false
	}

	if semver.Prerelease(lat) != "" {
		return false
	}

	return semver.Compare(lat, cur) > 0
}

type cacheRecord struct {
	CheckedAt     time.Time `json:"checked_at"`
	LatestVersion string    `json:"latest_version"`
}

// Checker reads and refreshes the cached latest-release tag.
type Checker struct {
	CurrentVersion string
	CachePath      string
	ReleaseURL     string
	TTL            time.Duration
	Timeout        time.Duration
	Client         *http.Client
	Now            func() time.Time
	InstallMethod  InstallMethod
}

// DefaultChecker returns a [Checker] configured for the running TaskSmith binary.
func DefaultChecker() *Checker {
	cachePath, _ := xdg.SubCacheDir(cacheFileName)

	return &Checker{
		CurrentVersion: version.Get(),
		CachePath:      cachePath,
		ReleaseURL:     DefaultReleaseURL,
		TTL:            DefaultTTL,
		Timeout:        DefaultTimeout,
		Now:            time.Now,
		InstallMethod:  DetectCurrentInstallMethod(),
	}
}

// CachedNotice reads the local update cache without making any network requests.
// It returns the notice (if the cached version is newer than CurrentVersion) and
// whether the cache is missing or older than TTL and should be refreshed.
func (c *Checker) CachedNotice() (*UpdateNotice, bool) {
	if !c.shouldCheck() {
		return nil, false
	}

	rec, ok := c.readCache()
	if !ok {
		return nil, true
	}

	needsRefresh := c.now().Sub(rec.CheckedAt) >= c.ttl()

	return c.buildNotice(rec.LatestVersion), needsRefresh
}

// Refresh fetches the latest release tag via HEAD redirect, updates the cache
// file atomically, and returns an [UpdateNotice] if a newer version exists.
func (c *Checker) Refresh(ctx context.Context) (*UpdateNotice, error) {
	if !c.shouldCheck() {
		return nil, nil
	}

	latest, err := c.fetchLatestTag(ctx)
	if err != nil {
		return nil, err
	}

	_ = c.writeCache(cacheRecord{
		CheckedAt:     c.now().UTC(),
		LatestVersion: latest,
	})

	return c.buildNotice(latest), nil
}

func (c *Checker) shouldCheck() bool {
	cur := version.Normalize(c.CurrentVersion)
	if !semver.IsValid(cur) || cur == "v0.0.0-dev" || strings.HasPrefix(cur, "v0.0.0-") {
		return false
	}

	return true
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}

	return time.Now()
}

func (c *Checker) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}

	return DefaultTTL
}

func (c *Checker) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}

	return DefaultTimeout
}

func (c *Checker) releaseURL() string {
	if strings.TrimSpace(c.ReleaseURL) != "" {
		return c.ReleaseURL
	}

	return DefaultReleaseURL
}

func (c *Checker) buildNotice(latest string) *UpdateNotice {
	if !IsNewer(latest, c.CurrentVersion) {
		return nil
	}

	lat := version.Normalize(latest)
	cur := version.Normalize(c.CurrentVersion)
	method := c.InstallMethod

	if method == "" {
		method = InstallSource
	}

	return &UpdateNotice{
		CurrentVersion: cur,
		LatestVersion:  lat,
		InstallMethod:  method,
		Command:        RecommendedCommand(method),
		ReleaseURL:     "https://github.com/masterkeysrd/tasksmith/releases/tag/" + lat,
	}
}

func (c *Checker) fetchLatestTag(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, c.releaseURL(), nil)
	if err != nil {
		return "", fmt.Errorf("updatecheck: build request: %w", err)
	}

	req.Header.Set("User-Agent", "tasksmith/"+version.Normalize(c.CurrentVersion))

	httpClient := c.httpClient()

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("updatecheck: probe latest release: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return "", fmt.Errorf("updatecheck: missing redirect location (status %d)", resp.StatusCode)
	}

	tag, ok := extractTagFromLocation(loc)
	if !ok {
		return "", fmt.Errorf("updatecheck: unrecognized release redirect %q", loc)
	}

	return tag, nil
}

func (c *Checker) httpClient() *http.Client {
	base := c.Client
	if base == nil {
		base = &http.Client{}
	}

	cp := *base
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	return &cp
}

func extractTagFromLocation(location string) (string, bool) {
	u, err := url.Parse(location)
	if err != nil {
		return "", false
	}

	path := strings.TrimRight(u.Path, "/")
	const marker = "/releases/tag/"

	_, after, ok := strings.Cut(path, marker)
	if !ok {
		return "", false
	}

	tag := strings.TrimSpace(after)
	if tag == "" || strings.Contains(tag, "/") {
		return "", false
	}

	normalized := version.Normalize(tag)
	if !semver.IsValid(normalized) {
		return "", false
	}

	return normalized, true
}

func (c *Checker) readCache() (cacheRecord, bool) {
	if strings.TrimSpace(c.CachePath) == "" {
		return cacheRecord{}, false
	}

	data, err := os.ReadFile(c.CachePath)
	if err != nil {
		return cacheRecord{}, false
	}

	var rec cacheRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return cacheRecord{}, false
	}

	if rec.CheckedAt.IsZero() {
		return cacheRecord{}, false
	}

	return rec, true
}

func (c *Checker) writeCache(rec cacheRecord) error {
	if strings.TrimSpace(c.CachePath) == "" {
		return nil
	}

	dir := filepath.Dir(c.CachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "update-check-*.tmp")
	if err != nil {
		return err
	}

	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)

		return err
	}

	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}

	if err := os.Rename(tmpName, c.CachePath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}

	return nil
}

func normalizedCandidatePaths(paths ...string) []string {
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}

		// Replace both backslashes and platform separators so cross-OS tests
		// (e.g. Windows paths tested on macOS/Linux) normalize consistently.
		norm := strings.ToLower(strings.ReplaceAll(raw, `\`, "/"))
		out = append(out, norm)
	}

	return out
}

func isHomebrewPath(normPath string) bool {
	return strings.Contains(normPath, "/caskroom/") ||
		strings.Contains(normPath, "/cellar/") ||
		strings.Contains(normPath, "/opt/homebrew/") ||
		strings.Contains(normPath, "/usr/local/homebrew/") ||
		strings.Contains(normPath, "/.linuxbrew/") ||
		strings.Contains(normPath, "/home/linuxbrew/")
}

func isInGoBin(normPaths []string, goBin, goPath string) bool {
	var dirs []string

	if b := strings.TrimSpace(goBin); b != "" {
		dirs = append(dirs, strings.TrimRight(strings.ToLower(strings.ReplaceAll(b, `\`, "/")), "/")+"/")
	}

	for entry := range strings.SplitSeq(goPath, string(os.PathListSeparator)) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		norm := strings.TrimRight(strings.ToLower(strings.ReplaceAll(entry, `\`, "/")), "/")
		dirs = append(dirs, norm+"/bin/")
	}

	for _, p := range normPaths {
		for _, dir := range dirs {
			if strings.HasPrefix(p, dir) {
				return true
			}
		}
	}

	return false
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
