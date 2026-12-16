//go:build windows

package sandbox_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	osexec "os/exec"
	"os/signal"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == sandbox.SandboxRelayArg {
		os.Exit(runTestSandboxRelayWindows(os.Args[2:]))
	}

	maybeRunE2ESbxHelper()
	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}

func runTestSandboxRelayWindows(args []string) int {
	fs := flag.NewFlagSet(sandbox.SandboxRelayArg, flag.ContinueOnError)

	var (
		pipeName string
		port     int
	)

	fs.StringVar(&pipeName, "pipe", "", "Proxy Named Pipe path")
	fs.IntVar(&port, "port", 0, "Loopback port to bridge")

	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprintln(os.Stderr, "sandbox-relay: missing target command")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	err := sandbox.RelayRunWindows(ctx, pipeName, port, rest)
	if err == nil {
		return 0
	}

	if exitErr, ok := errors.AsType[*osexec.ExitError](err); ok {
		return exitErr.ExitCode()
	}

	fmt.Fprintln(os.Stderr, err)

	return 1
}
