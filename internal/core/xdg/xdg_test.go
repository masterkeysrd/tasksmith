package xdg_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
)

func saveAndRestoreEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"HOME",
		"USERPROFILE",
		"LOCALAPPDATA",
		"TEMP",
		"XDG_CONFIG_HOME",
		"XDG_DATA_HOME",
		"XDG_STATE_HOME",
		"XDG_CACHE_HOME",
		"XDG_RUNTIME_DIR",
		"TASKSMITH_APPNAME",
	}

	orig := make(map[string]string, len(keys))
	for _, k := range keys {
		orig[k] = os.Getenv(k)
	}
	t.Cleanup(func() {
		for _, k := range keys {
			_ = os.Setenv(k, orig[k])
		}
		xdg.ClearCache()
	})
}

func TestUserResourceDirs(t *testing.T) {
	saveAndRestoreEnv(t)
	testutils.SetupXDG(t, "tasksmith-test")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	dir, err := xdg.SubConfigDir("agents")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(dir, filepath.Join(home, ".agents")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}
		t.Fatal(err)
	}

	if got := xdg.UserResourceDirs(); len(got) != 1 || got[0] != dir {
		t.Fatalf("expected only the XDG path %q, got %v", dir, got)
	}
}

func TestAppName(t *testing.T) {
	saveAndRestoreEnv(t)

	t.Run("DefaultAppName", func(t *testing.T) {
		_ = os.Setenv("TASKSMITH_APPNAME", "")
		xdg.ClearCache()

		if got := xdg.AppName(); got != "tasksmith" {
			t.Errorf("expected default appname %q, got %q", "tasksmith", got)
		}
	})

	t.Run("CustomAppName", func(t *testing.T) {
		_ = os.Setenv("TASKSMITH_APPNAME", "tasksmith-dev")
		xdg.ClearCache()

		if got := xdg.AppName(); got != "tasksmith-dev" {
			t.Errorf("expected custom appname %q, got %q", "tasksmith-dev", got)
		}
	})

	t.Run("RejectInvalidAppName", func(t *testing.T) {
		invalidNames := []string{
			"../evil",
			"foo/../../evil",
			"..",
			".",
			"/abs/path",
			`\abs\windows`,
		}
		for _, invalid := range invalidNames {
			_ = os.Setenv("TASKSMITH_APPNAME", invalid)
			xdg.ClearCache()

			if got := xdg.AppName(); got != "tasksmith" {
				t.Errorf("for TASKSMITH_APPNAME=%q: expected fallback %q, got %q", invalid, "tasksmith", got)
			}
		}
	})
}

func TestDirectories(t *testing.T) {
	saveAndRestoreEnv(t)

	t.Run("DefaultDirs", func(t *testing.T) {
		_ = os.Setenv("HOME", "/user/home")
		_ = os.Setenv("LOCALAPPDATA", `C:\Users\alice\AppData\Local`)
		_ = os.Setenv("TEMP", `C:\Users\alice\AppData\Local\Temp`)
		_ = os.Setenv("XDG_CONFIG_HOME", "")
		_ = os.Setenv("XDG_DATA_HOME", "")
		_ = os.Setenv("XDG_STATE_HOME", "")
		_ = os.Setenv("XDG_CACHE_HOME", "")
		_ = os.Setenv("XDG_RUNTIME_DIR", "")
		_ = os.Setenv("TASKSMITH_APPNAME", "")
		xdg.ClearCache()

		wantCfg := "/user/home/.config/tasksmith/settings"
		wantData := "/user/home/.local/share/tasksmith/db"
		wantState := "/user/home/.local/state/tasksmith/sessions"
		wantCache := "/user/home/.cache/tasksmith/http"
		wantRT := "/user/home/.local/state/tasksmith/run/brain.sock"

		if runtime.GOOS == "windows" {
			wantCfg = `C:\Users\alice\AppData\Local\tasksmith\settings`
			wantData = `C:\Users\alice\AppData\Local\tasksmith\db`
			wantState = `C:\Users\alice\AppData\Local\tasksmith\sessions`
			wantCache = `C:\Users\alice\AppData\Local\Temp\tasksmith\http`
			wantRT = `C:\Users\alice\AppData\Local\tasksmith\run\brain.sock`
		}

		cfg, err := xdg.SubConfigDir("settings")
		if err != nil {
			t.Fatalf("SubConfigDir error: %v", err)
		}

		if cfg != wantCfg {
			t.Errorf("SubConfigDir: want %q, got %q", wantCfg, cfg)
		}

		data, err := xdg.SubDataDir("db")
		if err != nil {
			t.Fatalf("SubDataDir error: %v", err)
		}

		if data != wantData {
			t.Errorf("SubDataDir: want %q, got %q", wantData, data)
		}

		state, err := xdg.SubStateDir("sessions")
		if err != nil {
			t.Fatalf("SubStateDir error: %v", err)
		}

		if state != wantState {
			t.Errorf("SubStateDir: want %q, got %q", wantState, state)
		}

		cache, err := xdg.SubCacheDir("http")
		if err != nil {
			t.Fatalf("SubCacheDir error: %v", err)
		}

		if cache != wantCache {
			t.Errorf("SubCacheDir: want %q, got %q", wantCache, cache)
		}

		// When XDG_RUNTIME_DIR is unset, Home(VarTypeRuntime) falls back to <StateHome>/run
		rt, err := xdg.SubRuntimeDir("brain.sock")
		if err != nil {
			t.Fatalf("SubRuntimeDir error: %v", err)
		}

		if rt != wantRT {
			t.Errorf("SubRuntimeDir (unset fallback): want %q, got %q", wantRT, rt)
		}
	})

	t.Run("OverrideDirs", func(t *testing.T) {
		customCfg := filepath.FromSlash("/custom/config")
		customData := filepath.FromSlash("/custom/data")
		customState := filepath.FromSlash("/custom/state")
		customCache := filepath.FromSlash("/custom/cache")
		customRun := filepath.FromSlash("/custom/run/user/1000")

		_ = os.Setenv("XDG_CONFIG_HOME", customCfg)
		_ = os.Setenv("XDG_DATA_HOME", customData)
		_ = os.Setenv("XDG_STATE_HOME", customState)
		_ = os.Setenv("XDG_CACHE_HOME", customCache)
		_ = os.Setenv("XDG_RUNTIME_DIR", customRun)
		_ = os.Setenv("TASKSMITH_APPNAME", "custom-app")
		xdg.ClearCache()

		cfg, err := xdg.SubConfigDir("init.toml")
		if err != nil {
			t.Fatalf("SubConfigDir error: %v", err)
		}

		if want := filepath.Join(customCfg, "custom-app", "init.toml"); cfg != want {
			t.Errorf("SubConfigDir: want %q, got %q", want, cfg)
		}

		data, err := xdg.SubDataDir("store")
		if err != nil {
			t.Fatalf("SubDataDir error: %v", err)
		}

		if want := filepath.Join(customData, "custom-app", "store"); data != want {
			t.Errorf("SubDataDir: want %q, got %q", want, data)
		}

		state, err := xdg.SubStateDir("history")
		if err != nil {
			t.Fatalf("SubStateDir error: %v", err)
		}

		if want := filepath.Join(customState, "custom-app", "history"); state != want {
			t.Errorf("SubStateDir: want %q, got %q", want, state)
		}

		cache, err := xdg.SubCacheDir("blobs")
		if err != nil {
			t.Fatalf("SubCacheDir error: %v", err)
		}

		if want := filepath.Join(customCache, "custom-app", "blobs"); cache != want {
			t.Errorf("SubCacheDir: want %q, got %q", want, cache)
		}

		rt, err := xdg.SubRuntimeDir("brain.sock")
		if err != nil {
			t.Fatalf("SubRuntimeDir error: %v", err)
		}

		if want := filepath.Join(customRun, "custom-app", "brain.sock"); rt != want {
			t.Errorf("SubRuntimeDir (set): want %q, got %q", want, rt)
		}
	})
}

func TestHelpers(t *testing.T) {
	saveAndRestoreEnv(t)

	tmpDir := testutils.SetupXDG(t, "tasksmith-test")

	t.Run("WorkspaceDir", func(t *testing.T) {
		path1, err := xdg.WorkspaceDir("/workspace/project-a")
		if err != nil {
			t.Fatalf("WorkspaceDir error: %v", err)
		}

		if !strings.Contains(path1, filepath.Join("tasksmith-test", "workspaces")) {
			t.Errorf("expected path to contain tasksmith-test/workspaces, got %q", path1)
		}

		base := filepath.Base(path1)
		if len(base) != 16 {
			t.Errorf("expected 16-char hex prefix, got %q (len %d)", base, len(base))
		}

		// Deterministic
		path2, err := xdg.WorkspaceDir("/workspace/project-a")
		if err != nil {
			t.Fatalf("WorkspaceDir error: %v", err)
		}

		if path1 != path2 {
			t.Errorf("expected deterministic workspace dir: %q != %q", path1, path2)
		}

		// Distinct keys yield distinct dirs
		path3, err := xdg.WorkspaceDir("/workspace/project-b")
		if err != nil {
			t.Fatalf("WorkspaceDir error: %v", err)
		}

		if path1 == path3 {
			t.Errorf("expected distinct workspace dirs for different keys, both got %q", path1)
		}
	})

	t.Run("LogsDirAndLogFilePath", func(t *testing.T) {
		logsDir, err := xdg.LogsDir()
		if err != nil {
			t.Fatalf("LogsDir error: %v", err)
		}

		wantLogsDir := filepath.Join(tmpDir, "state", "tasksmith-test", "logs")
		if logsDir != wantLogsDir {
			t.Errorf("LogsDir: want %q, got %q", wantLogsDir, logsDir)
		}

		logFile, err := xdg.LogFilePath("brain.log")
		if err != nil {
			t.Fatalf("LogFilePath error: %v", err)
		}

		wantLogFile := filepath.Join(wantLogsDir, "brain.log")
		if logFile != wantLogFile {
			t.Errorf("LogFilePath: want %q, got %q", wantLogFile, logFile)
		}
	})

	t.Run("SocketPath", func(t *testing.T) {
		sock, err := xdg.SocketPath("brain.sock")
		if err != nil {
			t.Fatalf("SocketPath error: %v", err)
		}

		wantSock := filepath.Join(tmpDir, "runtime", "tasksmith-test", "brain.sock")
		if sock != wantSock {
			t.Errorf("SocketPath: want %q, got %q", wantSock, sock)
		}
	})

	t.Run("LockPathForSocket", func(t *testing.T) {
		wantUnix := filepath.FromSlash("/run/tasksmith/brain.lock")
		if got := xdg.LockPathForSocket("/run/tasksmith/brain.sock"); got != wantUnix {
			t.Errorf("LockPathForSocket unix = %q, want %q", got, wantUnix)
		}

		winPath := `C:\Users\alice\brain.sock`
		if got, want := xdg.LockPathForSocket(winPath), `C:\Users\alice\brain.lock`; got != want {
			t.Errorf("LockPathForSocket windows path = %q, want %q", got, want)
		}

		pipeLock := xdg.LockPathForSocket(`\\.\pipe\tasksmith-dev`)

		wantPipeLock := filepath.Join(tmpDir, "runtime", "tasksmith-test", "tasksmith-dev.lock")
		if pipeLock != wantPipeLock {
			t.Errorf("LockPathForSocket pipe = %q, want %q", pipeLock, wantPipeLock)
		}

		nestedPipeLock := xdg.LockPathForSocket(`\\.\PIPE\sub\my:pipe`)

		wantNested := filepath.Join(tmpDir, "runtime", "tasksmith-test", "sub-my-pipe.lock")
		if nestedPipeLock != wantNested {
			t.Errorf("LockPathForSocket nested pipe = %q, want %q", nestedPipeLock, wantNested)
		}

		traversalPipeLock := xdg.LockPathForSocket(`\\.\pipe\..\evil`)
		if filepath.Dir(traversalPipeLock) != filepath.Join(tmpDir, "runtime", "tasksmith-test") {
			t.Errorf("LockPathForSocket traversal escaped runtime dir: %q", traversalPipeLock)
		}

		if !strings.HasPrefix(filepath.Base(traversalPipeLock), "pipe-") {
			t.Errorf("LockPathForSocket traversal = %q, want pipe-<hash>.lock", traversalPipeLock)
		}
	})

	t.Run("HistoryDirAndHistoryFilePath", func(t *testing.T) {
		histDir, err := xdg.HistoryDir()
		if err != nil {
			t.Fatalf("HistoryDir error: %v", err)
		}

		wantHistDir := filepath.Join(tmpDir, "state", "tasksmith-test", "history")
		if histDir != wantHistDir {
			t.Errorf("HistoryDir: want %q, got %q", wantHistDir, histDir)
		}

		histFile, err := xdg.HistoryFilePath("repl.jsonl")
		if err != nil {
			t.Fatalf("HistoryFilePath error: %v", err)
		}

		wantHistFile := filepath.Join(wantHistDir, "repl.jsonl")
		if histFile != wantHistFile {
			t.Errorf("HistoryFilePath: want %q, got %q", wantHistFile, histFile)
		}
	})
}

func TestLockPathForSocketFallback(t *testing.T) {
	saveAndRestoreEnv(t)

	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("XDG_STATE_HOME", "$TASKSMITH_UNSET_STATE_HOME_FOR_TEST")
	xdg.ClearCache()

	fallbackLock := xdg.LockPathForSocket(`\\.\pipe\tasksmith-dev`)
	if gotDir, wantDir := filepath.Dir(fallbackLock), filepath.Clean(os.TempDir()); gotDir != wantDir {
		t.Errorf("LockPathForSocket fallback dir = %q, want %q", gotDir, wantDir)
	}

	if !strings.HasPrefix(filepath.Base(fallbackLock), "tasksmith-") ||
		!strings.HasSuffix(fallbackLock, ".lock") {
		t.Errorf("LockPathForSocket fallback = %q, want tasksmith-<hash>.lock", fallbackLock)
	}
}

func TestConcurrentAccess(t *testing.T) {
	saveAndRestoreEnv(t)
	testutils.SetupXDG(t, "tasksmith-race")

	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			for j := range 50 {
				if j%15 == 0 {
					xdg.ClearCache()
				}
				_ = xdg.AppName()
				_, _ = xdg.SubConfigDir("cfg")
				_, _ = xdg.SubDataDir("data")
				_, _ = xdg.SubStateDir("state")
				_, _ = xdg.SubCacheDir("cache")
				_, _ = xdg.SubRuntimeDir("run")
				_, _ = xdg.WorkspaceDir("ws")
				_, _ = xdg.LogFilePath("app.log")
				_, _ = xdg.SocketPath("brain.sock")
				_, _ = xdg.HistoryFilePath("repl.jsonl")
			}
		})
	}
	wg.Wait()
}
