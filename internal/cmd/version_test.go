package cmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/version"
)

func TestRelativeWorkspace(t *testing.T) {
	for _, path := range []string{".", "./child", "../repo"} {
		want, err := filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}

		got, err := (&rootOptions{workspace: " " + path + " "}).resolveWorkspace()
		if err != nil || got != want {
			t.Fatalf("resolveWorkspace(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestRootVersionFlag(t *testing.T) {
	out, err := execCLI(t, "--version")
	if err != nil {
		t.Fatalf("--version error: %v", err)
	}

	if !strings.Contains(out, version.Get()) {
		t.Errorf("--version output = %q, want it to contain %q", out, version.Get())
	}
}

func TestVersionCommandWithoutDaemon(t *testing.T) {
	shortTmp := t.TempDir()
	missingSock := shortTmp + "/none.sock"

	out, err := execCLI(t, "version", "--socket", missingSock)
	if err != nil {
		t.Fatalf("version error: %v", err)
	}

	if !strings.Contains(out, "TaskSmith "+version.Get()) {
		t.Errorf("version output = %q, want client line with %q", out, version.Get())
	}

	if !strings.Contains(out, "not running") {
		t.Errorf("version output = %q, want daemon 'not running'", out)
	}
}

func TestDaemonVersionSkewed(t *testing.T) {
	current := version.Get()

	tests := []struct {
		name string
		vers string
		want bool
	}{
		{
			name: "matching version",
			vers: current,
			want: false,
		},
		{
			name: "older daemon",
			vers: "v0.0.1",
			want: true,
		},
		{
			name: "predates version reporting",
			vers: "",
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &api.HealthResponse{Version: tt.vers}
			if got := client.DaemonVersionSkewed(h); got != tt.want {
				t.Errorf("client.DaemonVersionSkewed(%q) = %v, want %v", tt.vers, got, tt.want)
			}
		})
	}

	if client.DaemonVersionSkewed(nil) {
		t.Error("client.DaemonVersionSkewed(nil) = true, want false")
	}
}

func TestHasActiveSessions(t *testing.T) {
	if client.HasActiveSessions(nil) {
		t.Error("client.HasActiveSessions(nil) = true, want false")
	}

	idle := []api.Session{
		{Status: api.StatusIdle},
		{Status: api.StatusIdle},
	}
	if client.HasActiveSessions(idle) {
		t.Error("client.HasActiveSessions(all idle) = true, want false")
	}

	mixed := []api.Session{
		{Status: api.StatusIdle},
		{Status: api.StatusExecuting},
	}
	if !client.HasActiveSessions(mixed) {
		t.Error("client.HasActiveSessions(with executing session) = false, want true")
	}
}

func TestDaemonCommandsRejectSandboxFlag(t *testing.T) {
	_, err := execCLI(t, "daemon", "serve", "--sandbox", "local")
	if err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Errorf("daemon serve --sandbox error = %v, want unknown flag rejection", err)
	}
}

func TestResolveSandboxModeValidation(t *testing.T) {
	for _, tc := range []struct {
		input   string
		want    api.SandboxMode
		wantErr bool
	}{
		{input: "", want: ""},
		{input: "native", want: api.SandboxNative},
		{input: "Local", want: api.SandboxLocal},
		{input: " native ", want: api.SandboxNative},
		{input: "docker", wantErr: true},
	} {
		got, err := (&replOptions{sandboxMode: tc.input}).resolveSandboxMode()
		if tc.wantErr {
			if err == nil {
				t.Errorf("resolveSandboxMode(%q) error = nil, want error", tc.input)
			}

			continue
		}

		if err != nil {
			t.Errorf("resolveSandboxMode(%q): %v", tc.input, err)
			continue
		}

		if got != tc.want {
			t.Errorf("resolveSandboxMode(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestVersionCommandCheckSkipsDevBuild(t *testing.T) {
	shortTmp := t.TempDir()
	missingSock := shortTmp + "/none.sock"

	out, err := execCLI(t, "version", "--check", "--socket", missingSock)
	if err != nil {
		t.Fatalf("version --check error: %v", err)
	}

	if !strings.Contains(out, "Update check skipped for development build") {
		t.Errorf("version --check output = %q, want dev-build skip notice", out)
	}
}
