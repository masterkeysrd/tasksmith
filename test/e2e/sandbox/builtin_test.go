package sandbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

// TestBashUnsandboxedNativeExecution exercises the real kernel profile: a
// DeniedReadPaths-masked secret stays unreadable through the sandboxed path,
// becomes readable when the tool-execution context is tagged unsandboxed, and
// the child environment still comes strictly from Config.Env (never the host
// process environment).
func TestBashUnsandboxedNativeExecution(t *testing.T) {
	if err := sandbox.NativeAvailable(); err != nil {
		t.Skipf("skipping live ModeNative test: %v", err)
	}
	testutils.SetupXDG(t, "tasksmith-unsandboxed-native-test")
	ctx := context.Background()

	dir := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(dir); err == nil {
		dir = realDir
	}

	secretHome := t.TempDir()

	secretFile := filepath.Join(secretHome, ".gnupg", "secring")
	if err := os.MkdirAll(filepath.Dir(secretFile), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if err := os.WriteFile(secretFile, []byte("TOP-SECRET-KEYBLOCK"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ws, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	sb, err := sandbox.New(sandbox.Config{
		Mode:    sandbox.ModeNative,
		WorkDir: dir,
		Env:     map[string]string{"SCRUB_PROBE": "from_config"},
		Filesystem: sandbox.FilesystemPolicy{
			DeniedReadPaths: []string{secretHome},
		},
	})
	if err != nil {
		t.Fatalf("sandbox.New (native): %v", err)
	}
	t.Cleanup(func() { _ = sb.Close() })

	stdLib, err := std.New(std.Config{
		Sandbox: sb,
		Tracker: std.NewMemoryTracker(),
		Logger:  log.Default(),
	})
	if err != nil {
		t.Fatalf("std.New: %v", err)
	}

	builtinTools, err := builtin.New(builtin.Config{
		Std:          stdLib,
		Sandbox:      sb,
		Guard:        shellguard.New(shellguard.Config{WorkspaceDir: dir}),
		Workspace:    ws,
		AllowedTools: ws.Catalog().ToolNames(),
	})
	if err != nil {
		t.Fatalf("builtin.New: %v", err)
	}

	store := tasks.New(tasks.Config{Context: t.Context()})
	t.Cleanup(func() { _ = store.Close() })

	container, err := tools.NewContainer(tools.Config{
		CommandRunner: stdLib,
		Tasks:         store,
		Tools:         builtinTools,
		Sandbox:       sb,
		Workspace:     ws,
		Logger:        log.Default(),
		AllowedTools:  ws.Catalog().ToolNames(),
	})
	if err != nil {
		t.Fatalf("tools.NewContainer: %v", err)
	}

	// A host-only variable must never leak into sandboxed or unsandboxed
	// children: both paths build the environment from Config.Env.
	t.Setenv("TASKSMITH_NATIVE_TEST_HOST_ONLY", "leaked")

	readProbe := `cat ` + secretFile + ` ; printf "|%s|%s|" "$SCRUB_PROBE" "$TASKSMITH_NATIVE_TEST_HOST_ONLY"`
	if ws.RuntimeEnv().ShellFlavor == string(shell.ShellFlavorPowerShell) {
		readProbe = `Get-Content -Raw '` + secretFile +
			`' 2>$null; "|$($env:SCRUB_PROBE)|$($env:TASKSMITH_NATIVE_TEST_HOST_ONLY)|"`
	}

	// Sandboxed: the kernel profile masks the secret store.
	sbOut := runNativeProbe(t, container, ctx, "call-native-masked", readProbe)
	if strings.Contains(sbOut, "TOP-SECRET-KEYBLOCK") {
		t.Fatalf("expected kernel mask to block the secret, got output %q", sbOut)
	}

	if !strings.Contains(sbOut, "|from_config||") {
		t.Errorf("expected Config.Env scrubbing sandboxed (SCRUB_PROBE set, host var absent), got %q", sbOut)
	}

	// Unsandboxed (context-tagged, as the permission flow does after
	// approval): the secret is readable and scrubbing still holds.
	unsandboxedCtx := tools.WithUnsandboxedExecution(ctx, true)

	unOut := runNativeProbe(t, container, unsandboxedCtx, "call-native-unsandboxed", readProbe)
	if !strings.Contains(unOut, "TOP-SECRET-KEYBLOCK") {
		t.Fatalf("expected unsandboxed run to read the host secret, got output %q", unOut)
	}

	if !strings.Contains(unOut, "|from_config||") {
		t.Errorf("expected Config.Env scrubbing unsandboxed too, got %q", unOut)
	}
}

// runNativeProbe executes a bash tool call and returns its combined output.
func runNativeProbe(t *testing.T, c tools.Container, ctx context.Context, id, command string) string {
	t.Helper()

	res, err := c.Execute(ctx, &message.ToolCall{
		ID:   id,
		Name: builtin.ToolBash,
		Args: map[string]any{"command": command},
	})
	if err != nil {
		t.Fatalf("Execute(%s): %v", id, err)
	}

	out, ok := res.StructuredContent.(api.BashOutput)
	if !ok {
		t.Fatalf("Execute(%s): unexpected structured content %T", id, res.StructuredContent)
	}

	return out.Output
}
