package tools

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "probe" {
		os.Exit(runCustomToolProbe(os.Args[1:]))
	}

	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}

func runCustomToolProbe(args []string) int {
	if len(args) > 0 && strings.HasPrefix(args[0], "--mode=") {
		mode := strings.TrimPrefix(args[0], "--mode=")
		rest := args[1:]

		switch mode {
		case "shell-var":
			if len(rest) == 1 && rest[0] == "$1" {
				_, _ = fmt.Fprint(os.Stdout, "[]")
				return 0
			}

			_, _ = fmt.Fprintf(os.Stdout, "%q", rest)

			return 0
		case "env":
			val := ""
			if len(rest) > 0 {
				val = os.Getenv(rest[0])
			}

			_, _ = fmt.Fprintf(os.Stdout, "[%s]", val)

			return 0
		case "exit":
			code := 1

			if len(rest) > 0 {
				if parsed, err := strconv.Atoi(rest[0]); err == nil {
					code = parsed
				}
			}

			if len(rest) > 1 {
				_, _ = fmt.Fprintln(os.Stderr, rest[1])
			}

			return code
		case "rewrite":
			if len(rest) < 2 {
				return 2
			}

			if err := os.WriteFile(rest[0], []byte(rest[1]), 0o644); err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
				return 1
			}

			return 0
		case "env-probe":
			stdinData, err := io.ReadAll(os.Stdin)
			if err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
				return 1
			}

			prefix := ""
			if len(rest) > 0 {
				prefix = rest[0]
			}

			_, _ = fmt.Fprintf(os.Stdout, "%s%s", prefix, string(stdinData))

			return 0
		case "cat":
			if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
				return 1
			}

			return 0
		case "sleep":
			_, _ = fmt.Fprintln(os.Stdout, "starting")
			time.Sleep(30 * time.Second)

			return 0
		case "spill":
			for i := 1; i <= 600; i++ {
				_, _ = fmt.Fprintf(os.Stdout, "custom line %d\n", i)
			}

			return 0
		}
	}

	stdinData, err := io.ReadAll(os.Stdin)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}

	_, _ = fmt.Fprintf(os.Stdout, "argc=%d\n", len(args))
	for _, a := range args {
		_, _ = fmt.Fprintf(os.Stdout, "arg=%s\n", a)
	}

	_, _ = fmt.Fprintf(os.Stdout, "stdin_bytes=%d\n", len(stdinData))

	return 0
}
