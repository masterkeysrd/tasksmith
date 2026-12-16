package sandbox

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const sbxTestHelperEnv = "TASKSMITH_SBX_TEST_HELPER"

func maybeRunSbxTestHelper() {
	action := os.Getenv(sbxTestHelperEnv)
	if action == "" {
		return
	}

	switch action {
	case "env-probe":
		_, _ = fmt.Fprintf(
			os.Stdout,
			"HOST=%s|BASE=%s|OVER=%s|HOME=%s",
			os.Getenv("TASKSMITH_HOST_SECRET_KEY"),
			os.Getenv("SANDBOX_BASE_VAR"),
			os.Getenv("OVERRIDE_ME"),
			os.Getenv("HOME"),
		)

		os.Exit(0)
	case "env-set-probe":
		drop := os.Getenv("DROP_ME")
		if drop == "" {
			drop = "missing"
		}

		_, _ = fmt.Fprintf(
			os.Stdout,
			"%s|%s|%s",
			os.Getenv("INITIAL"),
			os.Getenv("ADDED"),
			drop,
		)

		os.Exit(0)
	case "stderr-exit":
		_, _ = io.Copy(os.Stderr, os.Stdin)
		os.Exit(42)
	case "pwd":
		wd, err := os.Getwd()
		if err != nil {
			os.Exit(1)
		}

		_, _ = fmt.Fprintln(os.Stdout, wd)

		os.Exit(0)
	case "sleep":
		time.Sleep(10 * time.Second)
		os.Exit(0)
	case "true":
		os.Exit(0)
	case "ack-stdin":
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && len(line) == 0 {
			os.Exit(1)
		}

		line = strings.TrimRight(line, "\r\n")
		_, _ = fmt.Fprintf(os.Stdout, "ack:%s\n", line)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "print-tmpdir":
		_, _ = fmt.Fprint(os.Stdout, os.Getenv("TMPDIR"))
		os.Exit(0)
	case "cat-eof":
		_, _ = io.Copy(os.Stdout, os.Stdin)
		os.Exit(0)
	default:
		_, _ = fmt.Fprintf(os.Stderr, "unknown sandbox test helper %q\n", action)
		os.Exit(2)
	}
}
