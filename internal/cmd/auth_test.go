package cmd

import (
	"strings"
	"testing"
)

// TestAuthCommandsRequireRunningDaemon proves the CLI never spawns a daemon
// just to read credential status.
func TestAuthCommandsRequireRunningDaemon(t *testing.T) {
	shortTmp := t.TempDir()
	missingSock := shortTmp + "/none.sock"

	_, _, err := execCLI(t, "", "auth", "status", "--socket", missingSock)
	if err == nil || !strings.Contains(err.Error(), "daemon not running") {
		t.Fatalf("auth status against a stopped daemon = %v, want the not-running error", err)
	}
}

// TestReadAuthLine covers the stdin plumbing behind --paste.
func TestReadAuthLine(t *testing.T) {
	line, err := readAuthLine(strings.NewReader("  https://cb.example?code=1 \nrest"))
	if err != nil || line != "https://cb.example?code=1" {
		t.Fatalf("readAuthLine = (%q, %v)", line, err)
	}

	if _, err := readAuthLine(strings.NewReader("   \n")); err == nil {
		t.Error("expected a blank line to be rejected")
	}

	if _, err := readAuthLine(strings.NewReader("")); err == nil {
		t.Error("expected EOF with no content to be rejected")
	}
}
