package testutil

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestEventually(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		Eventually(t, time.Second, "third attempt", func() error {
			attempts++
			if attempts < 3 {
				return errors.New("not yet")
			}

			return nil
		})

		if attempts != 3 {
			t.Fatalf("attempts = %d", attempts)
		}
	})
}

func TestWorkspace(t *testing.T) {
	ws := NewWorkspace(t).WithManifest("manifest").WithFile("a/b", "file").WithRule("r", "rule").
		WithSkill("s", "skill").WithTool("t", "tool").WithMCP("m", "mcp").WithProvider("p", "provider")
	for path, want := range map[string]string{
		"WORKSPACE.md":                      "manifest",
		"a/b":                               "file",
		".agents/rules/r.rule.md":           "rule",
		".agents/skills/s/SKILL.md":         "skill",
		".agents/tools/t.tool.md":           "tool",
		".agents/mcps/m.mcp.yaml":           "mcp",
		".agents/providers/p.provider.yaml": "provider",
	} {
		if got := ws.ReadFile(t, path); got != want {
			t.Errorf("%s = %q; want %q", path, got, want)
		}
	}
}
