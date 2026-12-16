//go:build windows

package sandbox

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	osexec "os/exec"
	"os/signal"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

const winHelperEnv = "TASKSMITH_WIN_SBX_HELPER"

// TestMain intercepts the hidden sandbox-relay subcommand and in-process test
// helper actions when the Go test binary itself is re-exec'd inside a Windows
// AppContainer.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == SandboxRelayArg {
		os.Exit(runTestSandboxRelayWindows(os.Args[2:]))
	}

	if action := os.Getenv(winHelperEnv); action != "" {
		os.Exit(runWinSandboxTestHelper(action, os.Args[1:]))
	}

	maybeRunSbxTestHelper()
	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}

func runTestSandboxRelayWindows(args []string) int {
	fs := flag.NewFlagSet(SandboxRelayArg, flag.ContinueOnError)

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

	err := RelayRunWindows(ctx, pipeName, port, rest)
	if err == nil {
		return 0
	}

	if exitErr, ok := errors.AsType[*osexec.ExitError](err); ok {
		return exitErr.ExitCode()
	}

	fmt.Fprintln(os.Stderr, err)

	return 1
}

func runWinSandboxTestHelper(action string, args []string) int {
	switch action {
	case "write":
		if len(args) < 2 {
			return 2
		}

		if err := os.WriteFile(args[0], []byte(args[1]), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		return 0
	case "read":
		if len(args) < 1 {
			return 2
		}

		data, err := os.ReadFile(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		_, _ = os.Stdout.Write(data)

		return 0
	case "dial-tcp":
		if len(args) < 1 {
			return 2
		}

		conn, err := net.DialTimeout("tcp", args[0], 2*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		_ = conn.Close()

		return 0
	case "http-get":
		if len(args) < 1 {
			return 2
		}

		proxyFn := http.ProxyFromEnvironment

		if rawProxy := os.Getenv("HTTP_PROXY"); rawProxy != "" {
			if parsed, err := url.Parse(rawProxy); err == nil {
				proxyFn = http.ProxyURL(parsed)
			}
		}

		client := &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy: proxyFn,
			},
		}

		resp, err := client.Get(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		defer func() { _ = resp.Body.Close() }()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}

		_, _ = fmt.Fprintf(os.Stdout, "%d:%s", resp.StatusCode, strings.TrimSpace(string(body)))

		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown helper action %q\n", action)
		return 2
	}
}
