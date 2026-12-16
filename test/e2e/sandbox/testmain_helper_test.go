package sandbox_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
)

const e2eSbxHelperEnv = "TASKSMITH_E2E_SBX_HELPER"

func maybeRunE2ESbxHelper() {
	action := os.Getenv(e2eSbxHelperEnv)
	if action == "" {
		return
	}

	args := os.Args[1:]

	switch action {
	case "write-file":
		if len(args) < 2 {
			os.Exit(2)
		}

		if err := os.WriteFile(args[0], []byte(args[1]), 0o644); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		os.Exit(0)
	case "read-file":
		if len(args) < 1 {
			os.Exit(2)
		}

		data, err := os.ReadFile(args[0])
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		_, _ = os.Stdout.Write(data)

		os.Exit(0)
	case "probe-home":
		if len(args) < 1 {
			os.Exit(2)
		}

		home := os.Getenv("HOME")
		if runtime.GOOS == "windows" {
			home = os.Getenv("USERPROFILE")
		}

		if err := os.WriteFile(args[0], []byte(home+"\n"), 0o644); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		if err := os.MkdirAll(home, 0o755); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		if err := os.WriteFile(filepath.Join(home, "test_home.txt"), []byte("home-ok\n"), 0o644); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		os.Exit(0)
	case "print-proxy-env":
		_, _ = fmt.Fprintf(
			os.Stdout,
			"HTTP_PROXY=%s\nNO_PROXY=%s\n",
			os.Getenv("HTTP_PROXY"),
			os.Getenv("NO_PROXY"),
		)

		os.Exit(0)
	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown e2e sandbox helper %q\n", action)
		os.Exit(2)
	}
}

func e2eSbxHelperCmd(t *testing.T, action string, args ...string) sandbox.Command {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	return sandbox.Command{
		Name: exe,
		Args: args,
		Env:  map[string]string{e2eSbxHelperEnv: action},
	}
}
