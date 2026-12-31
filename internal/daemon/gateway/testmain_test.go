package gateway

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
)

func TestMain(m *testing.M) {
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "claude":
		os.Exit(runClaudeFixtureCLI(os.Args[1:]))
	case "copilot":
		os.Exit(runCopilotFixtureCLI())
	}

	os.Exit(testutils.RunWithXDG(m, "tasksmith"))
}

func runClaudeFixtureCLI(args []string) int {
	if len(args) >= 2 && args[0] == "auth" {
		switch args[1] {
		case "login":
			return 0
		case "status":
			_, _ = fmt.Fprintln(
				os.Stdout,
				`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"fixture@example.test"}`,
			)

			return 0
		case "logout":
			root := filepath.Dir(os.Getenv("CLAUDE_CONFIG_DIR"))
			block := filepath.Join(root, "block")

			if _, err := os.Stat(block); err == nil {
				_ = os.WriteFile(filepath.Join(root, "entered"), nil, 0o600)

				for {
					if _, err := os.Stat(block); err != nil {
						break
					}

					time.Sleep(20 * time.Millisecond)
				}
			}

			return 0
		}
	}

	for _, key := range []string{"ANTHROPIC_API_KEY", "GH_TOKEN"} {
		if _, found := os.LookupEnv(key); found {
			_, _ = fmt.Fprintf(os.Stderr, "host %s leaked into Claude runtime\n", key)
			return 1
		}
	}

	if slices.Contains(args, "/usage") {
		if _, err := fmt.Fprintln(
			os.Stdout,
			`{"type":"assistant","usage_report":{"rate_limits":{"limits":[{"kind":"five_hour","percent":50,`+
				`"resets_at":"2030-01-01T05:00:00Z"}]}}}`,
		); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}

		return 0
	}

	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() {
		_, _ = fmt.Fprintf(os.Stderr, "missing Claude initialize frame: %v\n", in.Err())
		return 1
	}

	var frame struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
	}

	if err := json.Unmarshal(in.Bytes(), &frame); err != nil ||
		frame.Type != "control_request" ||
		frame.Request.Subtype != "initialize" ||
		frame.RequestID == "" {
		_, _ = fmt.Fprintf(os.Stderr, "unexpected Claude initialize frame: %s (%v)\n", in.Bytes(), err)
		return 1
	}

	if _, err := fmt.Fprintf(
		os.Stdout,
		`{"type":"system","subtype":"init","session_id":"fixture","model":"claude-sonnet-5-5"}
{"type":"control_response","response":{"subtype":"success","request_id":%q,`+
			`"response":{"models":[{"value":"claude-sonnet-5-5","displayName":"Fixture Model"}]}}}
`,
		frame.RequestID,
	); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}

	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}

	return 0
}

func runCopilotFixtureCLI() int {
	if os.Getenv("COPILOT_DISABLE_KEYTAR") != "1" {
		_, _ = fmt.Fprintln(os.Stderr, "Copilot runtime did not disable keytar")
		return 1
	}

	if _, found := os.LookupEnv("GH_TOKEN"); found {
		_, _ = fmt.Fprintln(os.Stderr, "host GH_TOKEN leaked into Copilot runtime")
		return 1
	}

	responses := map[string]string{
		"connect": `{"ok":true,"protocolVersion":4,"version":"fixture"}`,
		"models.list": `{"models":[{"id":"gpt-6.2-sol","name":"Fixture Model",` +
			`"capabilities":{"limits":{"max_context_window_tokens":128000}}}],` +
			`"decisionModels":[{"id":"fixture-decision","name":"Fixture Decision","isDefault":true,` +
			`"supportsRefusals":false,"limits":{"contextPlusQuestionTokens":4096}}]}`,
		"account.getQuota": `{"quotaSnapshots":{"chat":{"entitlementRequests":100,"usedRequests":50,` +
			`"remainingPercentage":50}}}`,
	}
	reader := bufio.NewReader(os.Stdin)

	for {
		header, err := reader.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return 0
		}

		var length int
		if _, scanErr := fmt.Sscanf(header, "Content-Length: %d", &length); err != nil ||
			scanErr != nil ||
			length <= 0 ||
			length > 65536 {
			_, _ = fmt.Fprintf(os.Stderr, "invalid fixture frame: %q (%v, %v)\n", header, err, scanErr)
			return 1
		}

		if sep, err := reader.ReadString('\n'); err != nil || sep != "\r\n" {
			_, _ = fmt.Fprintf(os.Stderr, "invalid fixture frame separator: %q (%v)\n", sep, err)
			return 1
		}

		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}

		var request struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
		}

		if err := json.Unmarshal(body, &request); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}

		if len(request.ID) == 0 {
			continue
		}

		result := responses[request.Method]
		if result == "" {
			result = "{}"
		}

		response := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, request.ID, result)
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(response), response); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
}
