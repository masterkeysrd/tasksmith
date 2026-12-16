package providers

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestMain(m *testing.M) {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "claude":
		os.Exit(runProviderClaudeHelper())
	case "copilot":
		os.Exit(runProviderCopilotHelper())
	case "fake-vendor":
		os.Exit(runFakeVendorHelper())
	}

	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}

func runProviderClaudeHelper() int {
	wd, err := os.Getwd()
	if err != nil {
		return 1
	}

	var arg5 string
	if len(os.Args) > 5 {
		arg5 = os.Args[5]
	}

	lines := []string{
		wd,
		arg5,
		os.Getenv("ANTHROPIC_API_KEY"),
		os.Getenv("GH_TOKEN"),
		os.Getenv("TASKSMITH_PRIVATE"),
		os.Getenv("CLAUDE_CONFIG_DIR"),
		os.Getenv("LANG"),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(os.Stdout, line); err != nil {
			return 1
		}
	}

	return 0
}

func runProviderCopilotHelper() int {
	if os.Getenv("COPILOT_DISABLE_KEYTAR") != "1" || os.Getenv("GH_TOKEN") != "" {
		return 1
	}

	return 0
}

func runFakeVendorHelper() int {
	configKey := os.Getenv("AUTH_TEST_CONFIG_KEY")
	workEnv := os.Getenv("AUTH_TEST_WORK")
	profileEnv := os.Getenv("AUTH_TEST_PROFILE")

	wdInfo, wdErr := os.Stat(".")
	envWorkInfo, envWorkErr := os.Stat(workEnv)
	profInfo, profErr := os.Stat(os.Getenv(configKey))
	envProfInfo, envProfErr := os.Stat(profileEnv)

	if wdErr != nil ||
		envWorkErr != nil ||
		profErr != nil ||
		envProfErr != nil ||
		!os.SameFile(wdInfo, envWorkInfo) ||
		!os.SameFile(profInfo, envProfInfo) {
		return 98
	}

	joined := strings.Join(os.Args[1:], " ")

	switch os.Getenv("AUTH_TEST_MODE") {
	case "claude-logout":
		switch joined {
		case "auth status --json":
			if _, err := os.Stat("signed-out"); err == nil {
				_, _ = fmt.Fprintln(os.Stdout, `{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}`)
				return 1
			}

			_, _ = fmt.Fprintln(
				os.Stdout,
				`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"alice@example.com"}`,
			)

			return 0
		case "auth logout":
			if _, err := os.Stat("signed-out"); err == nil {
				return 99
			}

			if err := os.WriteFile("signed-out", nil, 0o600); err != nil {
				return 99
			}

			return 0
		default:
			return 99
		}
	case "copilot-preflight":
		if joined == "--no-auto-update login --web-flow" {
			if err := os.WriteFile("login-attempted", nil, 0o600); err != nil {
				return 1
			}

			return 0
		}

		_, _ = fmt.Fprint(os.Stderr, "fixture-secret")

		return 1
	default:
		return 99
	}
}
