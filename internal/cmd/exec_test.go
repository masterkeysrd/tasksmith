package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/exec"
)

func TestPrintForceFlag(t *testing.T) {
	cmd := NewRootCmd()
	if err := cmd.ParseFlags([]string{"-p", "--model", "example", "--force"}); err != nil {
		t.Fatal(err)
	}

	if force, err := cmd.Flags().GetBool("force"); err != nil || !force {
		t.Fatalf("force = %t: %v", force, err)
	}
}

func TestRootWithoutPrintStillRejectsUnknownCommand(t *testing.T) {
	_, _, err := execCLI(t, "", "bogus-subcommand")
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("root with unknown args error = %v, want unknown command", err)
	}
}

func TestExecExitCodeErrorUnwrap(t *testing.T) {
	inner := errors.New("boom")

	err := &exec.ExitCodeError{Code: exec.ExitNeedsInput, Err: inner}
	if exec.ExitCode(err) != exec.ExitNeedsInput {
		t.Fatalf("ExitCode = %d, want %d", exec.ExitCode(err), exec.ExitNeedsInput)
	}

	if !errors.Is(err, inner) {
		t.Fatal("ExitCodeError must unwrap to its cause")
	}

	if exec.ExitCode(nil) != exec.ExitOK {
		t.Fatal("nil error must map to exit code 0")
	}

	if exec.ExitCode(errors.New("other")) != exec.ExitError {
		t.Fatal("generic errors must map to exit code 1")
	}
}

func execCLI(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := cmd.ExecuteContext(ctx)

	return outBuf.String(), errBuf.String(), err
}
