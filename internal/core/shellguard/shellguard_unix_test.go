//go:build !windows

package shellguard_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
)

func TestUnixCaseSensitiveAndBackslashBehavior(t *testing.T) {
	g := shellguard.New(shellguard.Config{
		WorkspaceDir: "/tmp/ws",
		HomeDir:      "/tmp/fake-home",
	})

	ops, err := g.Analyze(`scripts\run.bat`)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}

	if len(ops) == 0 || ops[0].Action == api.ActionExec {
		t.Errorf("expected backslash not to count as path separator on Unix, got %+v", ops)
	}

	if shellguard.TouchesProtectedPath("cat .ENV", "/tmp/ws", "/tmp/fake-home") {
		t.Error("expected uppercase .ENV not to match bare protected token on case-sensitive Unix")
	}
}
