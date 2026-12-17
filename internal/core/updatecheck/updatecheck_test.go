package updatecheck_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/updatecheck"
)

func TestDetectInstallMethod(t *testing.T) {
	tests := []struct {
		name string
		opts updatecheck.DetectOptions
		want updatecheck.InstallMethod
	}{
		{
			name: "homebrew macOS cask symlink",
			opts: updatecheck.DetectOptions{
				ExecutablePath: "/opt/homebrew/bin/tasksmith",
				ResolvedPath:   "/opt/homebrew/Caskroom/tasksmith/0.0.6/tasksmith",
				GOOS:           "darwin",
				ReleaseStamped: true,
			},
			want: updatecheck.InstallHomebrew,
		},
		{
			name: "homebrew linuxbrew cellar",
			opts: updatecheck.DetectOptions{
				ExecutablePath: "/user/linuxbrew/.linuxbrew/bin/tasksmith",
				ResolvedPath:   "/user/linuxbrew/.linuxbrew/Cellar/tasksmith/0.0.6/bin/tasksmith",
				GOOS:           "linux",
				ReleaseStamped: true,
			},
			want: updatecheck.InstallHomebrew,
		},
		{
			name: "winget portable package",
			opts: updatecheck.DetectOptions{
				ExecutablePath: `C:\Users\dev\AppData\Local\Microsoft\WinGet\Links\tasksmith.exe`,
				ResolvedPath: `C:\Users\dev\AppData\Local\Microsoft\WinGet\` +
					`Packages\masterkeysrd.TaskSmith\tasksmith.exe`,
				GOOS:           "windows",
				ReleaseStamped: true,
			},
			want: updatecheck.InstallWinGet,
		},
		{
			name: "scoop shim",
			opts: updatecheck.DetectOptions{
				ExecutablePath: `C:\Users\dev\scoop\shims\tasksmith.exe`,
				ResolvedPath:   `C:\Users\dev\scoop\apps\tasksmith\current\tasksmith.exe`,
				GOOS:           "windows",
				ReleaseStamped: true,
			},
			want: updatecheck.InstallScoop,
		},
		{
			name: "windows install.ps1 release binary",
			opts: updatecheck.DetectOptions{
				ExecutablePath: `C:\Users\dev\AppData\Local\tasksmith\bin\tasksmith.exe`,
				ResolvedPath:   `C:\Users\dev\AppData\Local\tasksmith\bin\tasksmith.exe`,
				GOOS:           "windows",
				ReleaseStamped: true,
			},
			want: updatecheck.InstallScriptWindows,
		},
		{
			name: "unix install.sh release binary",
			opts: updatecheck.DetectOptions{
				ExecutablePath: "/user/dev/.local/bin/tasksmith",
				ResolvedPath:   "/user/dev/.local/bin/tasksmith",
				GOOS:           "linux",
				ReleaseStamped: true,
			},
			want: updatecheck.InstallScriptUnix,
		},
		{
			name: "go install via module build info",
			opts: updatecheck.DetectOptions{
				ExecutablePath:   "/user/dev/bin/tasksmith",
				ResolvedPath:     "/user/dev/bin/tasksmith",
				GOOS:             "darwin",
				ReleaseStamped:   false,
				BuildInfoVersion: "v0.0.6",
			},
			want: updatecheck.InstallGo,
		},
		{
			name: "go install via GOBIN",
			opts: updatecheck.DetectOptions{
				ExecutablePath:   "/user/dev/go/bin/tasksmith",
				ResolvedPath:     "/user/dev/go/bin/tasksmith",
				GOOS:             "linux",
				ReleaseStamped:   false,
				BuildInfoVersion: "(devel)",
				GOBIN:            "/user/dev/go/bin",
			},
			want: updatecheck.InstallGo,
		},
		{
			name: "local source build",
			opts: updatecheck.DetectOptions{
				ExecutablePath:   "/workspace/tasksmith",
				ResolvedPath:     "/workspace/tasksmith",
				GOOS:             "darwin",
				ReleaseStamped:   false,
				BuildInfoVersion: "(devel)",
			},
			want: updatecheck.InstallSource,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := updatecheck.DetectInstallMethod(tc.opts); got != tc.want {
				t.Fatalf("DetectInstallMethod = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestIsNewer(t *testing.T) {
	tests := []struct {
		latest  string
		current string
		want    bool
	}{
		{latest: "v0.0.7", current: "v0.0.6", want: true},
		{latest: "0.1.0", current: "0.0.6", want: true},
		{latest: "v0.0.6", current: "v0.0.6", want: false},
		{latest: "v0.0.5", current: "v0.0.6", want: false},
		{latest: "v0.0.7", current: "v0.0.0-dev", want: false},
		{latest: "v0.0.7", current: "v0.0.0-20261217-abc", want: false},
		{latest: "v0.0.7-rc.1", current: "v0.0.6", want: false},
		{latest: "not-a-version", current: "v0.0.6", want: false},
	}

	for _, tc := range tests {
		if got := updatecheck.IsNewer(tc.latest, tc.current); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestCheckerCacheTTLAndRefresh(t *testing.T) {
	var hits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("method = %s, want HEAD", r.Method)
		}

		hits.Add(1)
		w.Header().Set("Location", "https://github.com/masterkeysrd/tasksmith/releases/tag/v0.0.7")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	cachePath := filepath.Join(t.TempDir(), "update-check.json")

	checker := &updatecheck.Checker{
		CurrentVersion: "v0.0.6",
		CachePath:      cachePath,
		ReleaseURL:     srv.URL + "/releases/latest",
		TTL:            updatecheck.DefaultTTL,
		Client:         srv.Client(),
		Now:            func() time.Time { return now },
		InstallMethod:  updatecheck.InstallHomebrew,
	}

	// Empty cache: no notice yet, needsRefresh = true.
	notice, needsRefresh := checker.CachedNotice()
	if notice != nil || !needsRefresh {
		t.Fatalf("empty cache = (%+v, %v), want (nil, true)", notice, needsRefresh)
	}

	// Refresh fetches via HEAD redirect and persists cache.
	refreshed, err := checker.Refresh(t.Context())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}

	if refreshed == nil ||
		refreshed.LatestVersion != "v0.0.7" ||
		refreshed.CurrentVersion != "v0.0.6" ||
		!strings.Contains(refreshed.Summary(), "brew upgrade masterkeysrd/tasksmith/tasksmith") {
		t.Fatalf("unexpected refreshed notice: %+v", refreshed)
	}

	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// Within 12h TTL: returns cached notice with needsRefresh = false.
	now = now.Add(11 * time.Hour)

	notice, needsRefresh = checker.CachedNotice()
	if notice == nil || notice.LatestVersion != "v0.0.7" || needsRefresh {
		t.Fatalf("within 12h = (%+v, %v), want (v0.0.7, false)", notice, needsRefresh)
	}

	// After 12h TTL: still returns cached notice, but flags needsRefresh = true.
	now = now.Add(2 * time.Hour)

	notice, needsRefresh = checker.CachedNotice()
	if notice == nil || notice.LatestVersion != "v0.0.7" || !needsRefresh {
		t.Fatalf("past 12h = (%+v, %v), want (v0.0.7, true)", notice, needsRefresh)
	}
}

func TestCheckerSkipsDevBuildsAndDisabledEnv(t *testing.T) {
	checker := &updatecheck.Checker{
		CurrentVersion: "v0.0.0-dev",
		CachePath:      filepath.Join(t.TempDir(), "update-check.json"),
	}

	notice, needsRefresh := checker.CachedNotice()
	if notice != nil || needsRefresh {
		t.Fatalf("dev build CachedNotice = (%+v, %v), want (nil, false)", notice, needsRefresh)
	}

	t.Setenv(updatecheck.EnvNoUpdateCheck, "1")
	t.Setenv("CI", "")

	if !updatecheck.Disabled() {
		t.Fatal("Disabled() = false when TASKSMITH_NO_UPDATE_CHECK=1")
	}

	t.Setenv(updatecheck.EnvNoUpdateCheck, "")
	t.Setenv("CI", "true")

	if !updatecheck.Disabled() {
		t.Fatal("Disabled() = false when CI=true")
	}
}
