//go:build windows

package sandbox

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func winTestHelperBin(t *testing.T) string {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	return exe
}

func requireWindowsAppContainer(t *testing.T) {
	t.Helper()

	if err := NativeAvailable(); err != nil {
		t.Skipf("AppContainer unavailable on this Windows host: %v", err)
	}
}

func TestWindowsAppContainerAvailability(t *testing.T) {
	if got := nativeBackendName(); got != "appcontainer" {
		t.Fatalf("nativeBackendName() = %q, want %q", got, "appcontainer")
	}

	requireWindowsAppContainer(t)

	avail := Availability()
	if !avail.Available || avail.Backend != "appcontainer" {
		t.Fatalf("Availability() = %+v, want Available=true Backend=appcontainer", avail)
	}
}

func TestWindowsAppContainerFileIsolation(t *testing.T) {
	requireWindowsAppContainer(t)

	workDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideSecret := filepath.Join(outsideDir, "secret.txt")

	if err := os.WriteFile(outsideSecret, []byte("TOP_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	gitDir := filepath.Join(workDir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	gitConfig := filepath.Join(gitDir, "config")
	if err := os.WriteFile(gitConfig, []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	inWorkspaceSecret := filepath.Join(workDir, ".env")
	if err := os.WriteFile(inWorkspaceSecret, []byte("API_KEY=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sbx, err := New(Config{
		WorkDir: workDir,
		Mode:    ModeNative,
		Network: NetworkPolicy{Disabled: true},
		Filesystem: FilesystemPolicy{
			DeniedReadPaths:  []string{outsideDir, inWorkspaceSecret},
			DeniedWritePaths: []string{gitDir},
		},
	})
	if err != nil {
		t.Fatalf("New ModeNative: %v", err)
	}

	defer checkClose(t, sbx)

	helper := winTestHelperBin(t)
	allowedFile := filepath.Join(workDir, "hello.txt")

	res, err := sbx.Proc().Exec(t.Context(), Command{
		Name: helper,
		Args: []string{allowedFile, "hello-appcontainer"},
		Env:  map[string]string{winHelperEnv: "write"},
	})
	if err != nil {
		t.Fatalf("expected workspace write to succeed, got err=%v", err)
	}

	if res.ExitCode != 0 {
		t.Fatalf("expected workspace write to succeed, got exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}

	got, err := os.ReadFile(allowedFile)
	if err != nil || string(got) != "hello-appcontainer" {
		t.Fatalf("workspace file content = %q, err=%v", string(got), err)
	}

	for _, tc := range []struct {
		name   string
		action string
		args   []string
	}{
		{
			name:   "blocks reading outside sentinel file",
			action: "read",
			args:   []string{outsideSecret},
		},
		{
			name:   "blocks reading workspace DenyRead file",
			action: "read",
			args:   []string{inWorkspaceSecret},
		},
		{
			name:   "blocks writing to DenyWrite .git inside workspace",
			action: "write",
			args:   []string{filepath.Join(gitDir, "pwned"), "bad"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := sbx.Proc().Exec(t.Context(), Command{
				Name: helper,
				Args: tc.args,
				Env:  map[string]string{winHelperEnv: tc.action},
			})
			if err == nil && res.ExitCode == 0 {
				t.Fatalf("expected %s to fail under AppContainer, but it succeeded", tc.name)
			}
		})
	}

	t.Run("enforces ReadOnly mode", func(t *testing.T) {
		roTarget := filepath.Join(workDir, "ro-blocked.txt")

		res, err := sbx.Proc().Exec(t.Context(), Command{
			Name:     helper,
			Args:     []string{roTarget, "nope"},
			Env:      map[string]string{winHelperEnv: "write"},
			ReadOnly: true,
		})
		if err == nil && res.ExitCode == 0 {
			t.Fatalf("expected write in ReadOnly mode to fail under AppContainer, but it succeeded")
		}
	})

	t.Run("powershell resolves WorkDir and deletes workspace file", func(t *testing.T) {
		delTarget := filepath.Join(workDir, "ps-delete.txt")
		if err := os.WriteFile(delTarget, []byte("bye"), 0o644); err != nil {
			t.Fatal(err)
		}

		ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)

		res, err := sbx.Proc().Exec(t.Context(), Command{
			Name: ps,
			Args: []string{"-NoProfile", "-NonInteractive", "-Command", "(Get-Location).Path; rm ps-delete.txt"},
		})
		if err != nil {
			t.Fatalf("powershell exec failed: %v", err)
		}

		if res.ExitCode != 0 {
			t.Fatalf("powershell exited %d: stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
		}

		gotLoc := strings.TrimSpace(string(res.Stdout))

		wantWorkDir := workDir
		if realWorkDir, realErr := filepath.EvalSymlinks(workDir); realErr == nil {
			wantWorkDir = realWorkDir
		}

		if gotReal, realErr := filepath.EvalSymlinks(gotLoc); realErr == nil {
			gotLoc = gotReal
		}

		if !strings.EqualFold(filepath.Clean(gotLoc), filepath.Clean(wantWorkDir)) {
			t.Fatalf("Get-Location = %q, want %q", string(res.Stdout), wantWorkDir)
		}

		if _, statErr := os.Stat(delTarget); !os.IsNotExist(statErr) {
			t.Fatalf("expected ps-delete.txt removed, statErr=%v", statErr)
		}
	})

	t.Run("powershell receives deterministic PSModulePath with System32 first", func(t *testing.T) {
		ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
		sysMod := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\Modules`)

		res, err := sbx.Proc().Exec(t.Context(), Command{
			Name: ps,
			Args: []string{"-NoProfile", "-NonInteractive", "-Command", "Write-Output $env:PSModulePath"},
		})
		if err != nil {
			t.Fatalf("powershell exec failed: %v", err)
		}

		if res.ExitCode != 0 {
			t.Fatalf("powershell exited %d: stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
		}

		got := strings.TrimSpace(string(res.Stdout))
		first, _, _ := strings.Cut(got, ";")

		if !strings.EqualFold(filepath.Clean(first), filepath.Clean(sysMod)) {
			t.Fatalf("PSModulePath first entry = %q (full %q), want %q", first, got, sysMod)
		}
	})

	t.Run("allows reading and writing NUL device inside AppContainer", func(t *testing.T) {
		res, err := sbx.Proc().Exec(t.Context(), Command{
			Name: helper,
			Args: []string{os.DevNull, "discard"},
			Env:  map[string]string{winHelperEnv: "write"},
		})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf(
				"writing to NUL inside AppContainer failed: err=%v exit=%d stderr=%s",
				err,
				res.ExitCode,
				res.Stderr,
			)
		}
	})
}

func TestWindowsAppContainerOfflineBlocksNetwork(t *testing.T) {
	requireWindowsAppContainer(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}

	defer func() { _ = ln.Close() }()

	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}

			_ = c.Close()
		}
	}()

	workDir := t.TempDir()
	helper := winTestHelperBin(t)

	for _, tc := range []struct {
		name   string
		policy NetworkPolicy
	}{
		{name: "disabled", policy: NetworkPolicy{Disabled: true}},
		{name: "empty allowedDomains", policy: NetworkPolicy{Allowlist: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sbx, err := New(Config{
				WorkDir: workDir,
				Mode:    ModeNative,
				Network: tc.policy,
			})
			if err != nil {
				t.Fatalf("New ModeNative: %v", err)
			}

			defer checkClose(t, sbx)

			for _, target := range []string{ln.Addr().String(), "1.1.1.1:80"} {
				res, err := sbx.Proc().Exec(t.Context(), Command{
					Name: helper,
					Args: []string{target},
					Env:  map[string]string{winHelperEnv: "dial-tcp"},
				})
				if err == nil && res.ExitCode == 0 {
					t.Fatalf("expected offline AppContainer dial to %q to fail, but it succeeded", target)
				}
			}
		})
	}
}

func TestWindowsAppContainerAllowedDomainsRelay(t *testing.T) {
	requireWindowsAppContainer(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("relay-ok"))
	}))
	defer upstream.Close()

	workDir := t.TempDir()
	helper := winTestHelperBin(t)

	sbx, err := New(Config{
		WorkDir: workDir,
		Mode:    ModeNative,
		Network: NetworkPolicy{
			Allowlist:    true,
			AllowedHosts: []string{"127.0.0.1"},
		},
	})
	if err != nil {
		t.Fatalf("New ModeNative allowlist: %v", err)
	}

	defer checkClose(t, sbx)

	res, err := sbx.Proc().Exec(t.Context(), Command{
		Name: helper,
		Args: []string{upstream.URL + "/ok"},
		Env:  map[string]string{winHelperEnv: "http-get"},
	})
	if err != nil {
		t.Fatalf("expected allowlisted HTTP GET via relay to succeed: err=%v", err)
	}

	if res.ExitCode != 0 {
		t.Fatalf("expected allowlisted HTTP GET via relay to succeed: exit=%d stderr=%s",
			res.ExitCode, res.Stderr)
	}

	if string(res.Stdout) != "200:relay-ok" {
		t.Fatalf("allowlisted response = %q, want %q", string(res.Stdout), "200:relay-ok")
	}

	disallowedRes, err := sbx.Proc().Exec(t.Context(), Command{
		Name: helper,
		Args: []string{"http://disallowed.invalid/blocked"},
		Env:  map[string]string{winHelperEnv: "http-get"},
	})
	if err == nil && disallowedRes.ExitCode == 0 && !strings.HasPrefix(string(disallowedRes.Stdout), "403:") {
		t.Fatalf("expected disallowed domain to be blocked, got exit=%d stdout=%q",
			disallowedRes.ExitCode, disallowedRes.Stdout)
	}

	// Direct TCP connection to host loopback bypassing the proxy must still fail.
	hostPort := strings.TrimPrefix(upstream.URL, "http://")

	directRes, err := sbx.Proc().Exec(t.Context(), Command{
		Name: helper,
		Args: []string{hostPort},
		Env:  map[string]string{winHelperEnv: "dial-tcp"},
	})
	if err == nil && directRes.ExitCode == 0 {
		t.Fatalf("expected direct host loopback TCP dial bypassing proxy to fail in AppContainer")
	}
}

func TestWindowsAppContainerCleanupRevokesACEs(t *testing.T) {
	requireWindowsAppContainer(t)

	workDir := t.TempDir()
	helper := winTestHelperBin(t)

	rawSbx, err := New(Config{
		WorkDir: workDir,
		Mode:    ModeNative,
		Network: NetworkPolicy{Disabled: true},
	})
	if err != nil {
		t.Fatalf("New ModeNative: %v", err)
	}

	s := rawSbx.(*session)
	acSID := s.native.win.ac.sid.String()
	profileName := s.native.win.ac.profileName

	target := filepath.Join(workDir, "cleanup-check.txt")

	res, err := rawSbx.Proc().Exec(t.Context(), Command{
		Name: helper,
		Args: []string{target, "ok"},
		Env:  map[string]string{winHelperEnv: "write"},
	})
	if err != nil {
		_ = rawSbx.Close()
		t.Fatalf("command failed: err=%v", err)
	}

	if res.ExitCode != 0 {
		_ = rawSbx.Close()
		t.Fatalf("command failed: exit=%d stderr=%s", res.ExitCode, res.Stderr)
	}

	sdBefore, err := windows.GetNamedSecurityInfo(workDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		_ = rawSbx.Close()
		t.Fatalf("GetNamedSecurityInfo before close: %v", err)
	}

	if !strings.Contains(sdBefore.String(), acSID) {
		_ = rawSbx.Close()
		t.Fatalf("expected AppContainer SID %s in %q DACL before Close: %s", acSID, workDir, sdBefore.String())
	}

	if err := rawSbx.Close(); err != nil {
		t.Fatalf("Close(): %v", err)
	}

	sdAfter, err := windows.GetNamedSecurityInfo(workDir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo after close: %v", err)
	}

	if strings.Contains(sdAfter.String(), acSID) {
		t.Fatalf("expected AppContainer SID %s to be revoked from %q DACL after Close: %s",
			acSID, workDir, sdAfter.String())
	}

	mappingPath := `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppContainer\Mappings\` +
		acSID

	key, openErr := registry.OpenKey(registry.CURRENT_USER, mappingPath, registry.QUERY_VALUE)
	if openErr == nil {
		_ = key.Close()
		t.Fatalf("expected AppContainer profile %q (%s) mapping to be deleted on Close()", profileName, acSID)
	}
}

func TestWindowsAppContainerFailsClosedOnNonNTFS(t *testing.T) {
	mgr := newWinACLManager(nil, func(string) (uint32, string, error) {
		return 0, "FAT32", nil
	})

	err := mgr.validateNTFS(`E:\workspace`)
	if !errors.Is(err, ErrNativeUnavailable) {
		t.Fatalf("validateNTFS on FAT32 = %v, want ErrNativeUnavailable", err)
	}

	if rem := nativeAvailabilityRemediation(err); !strings.Contains(rem, "NTFS") {
		t.Fatalf("nativeAvailabilityRemediation(%v) = %q, want NTFS guidance", err, rem)
	}

	workDir := t.TempDir()
	s := &session{
		id:          "non-ntfs-test",
		mode:        ModeNative,
		workDir:     workDir,
		realWorkDir: workDir,
	}

	_, initErr := initNativeWindowsWithVolumeCheck(s, func(string) (uint32, string, error) {
		return windows.FILE_UNICODE_ON_DISK, "exFAT", nil
	})
	if !errors.Is(initErr, ErrNativeUnavailable) {
		t.Fatalf("initNativeWindowsWithVolumeCheck on exFAT = %v, want ErrNativeUnavailable", initErr)
	}
}

func TestWindowsTraverseCapabilitySIDDerivation(t *testing.T) {
	first, err := deriveTraverseCapabilitySID()
	if err != nil {
		t.Fatalf("deriveTraverseCapabilitySID: %v", err)
	}

	second, err := deriveTraverseCapabilitySID()
	if err != nil {
		t.Fatalf("deriveTraverseCapabilitySID second call: %v", err)
	}

	if !first.IsValid() || !first.Equals(second) {
		t.Fatalf("capability SID not deterministic: first=%v second=%v", first, second)
	}

	if !strings.HasPrefix(first.String(), "S-1-15-3-") {
		t.Fatalf("capability SID = %q, want S-1-15-3-* AppAuthority prefix", first.String())
	}
}

func TestWindowsNonInheritingACEOnObjectAndPathHasSID(t *testing.T) {
	capSID, err := deriveTraverseCapabilitySID()
	if err != nil {
		t.Fatalf("deriveTraverseCapabilitySID: %v", err)
	}

	parent := t.TempDir()
	child := filepath.Join(parent, "secret.txt")

	if err := os.WriteFile(child, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	if has, err := pathHasSID(parent, capSID); err != nil || has {
		t.Fatalf("fresh dir unexpectedly has capability SID: has=%v err=%v", has, err)
	}

	if err := setNonInheritingACEOnObject(parent, capSID, winFileTraverseCapMask); err != nil {
		t.Fatalf("setNonInheritingACEOnObject apply: %v", err)
	}

	if has, err := pathHasSID(parent, capSID); err != nil || !has {
		t.Fatalf("parent missing capability SID after apply: has=%v err=%v", has, err)
	}

	if has, err := pathHasSID(child, capSID); err != nil || has {
		t.Fatalf("non-inheriting ACE unexpectedly propagated to child: has=%v err=%v", has, err)
	}

	if err := setNonInheritingACEOnObject(parent, capSID, 0); err != nil {
		t.Fatalf("setNonInheritingACEOnObject revoke: %v", err)
	}

	if has, err := pathHasSID(parent, capSID); err != nil || has {
		t.Fatalf("parent still has capability SID after revoke: has=%v err=%v", has, err)
	}
}

func TestWindowsHostSetupRemediation(t *testing.T) {
	setupErr := errors.New("Windows AppContainer host setup required (missing traverse capability ACE on C:\\)")

	rem := nativeAvailabilityRemediation(setupErr)
	if !strings.Contains(rem, "tasksmith sandbox setup") {
		t.Fatalf("nativeAvailabilityRemediation = %q, want 'tasksmith sandbox setup' guidance", rem)
	}
}
