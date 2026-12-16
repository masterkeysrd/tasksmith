package cmd

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
)

func TestSandboxStatusCommand(t *testing.T) {
	root := NewRootCmd()

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"sandbox", "status"})

	if err := root.Execute(); err != nil {
		t.Fatalf("sandbox status failed: %v (output=%q)", err, out.String())
	}

	got := out.String()
	if !strings.Contains(got, "Backend:") || !strings.Contains(got, "Available:") {
		t.Fatalf("sandbox status output missing required fields:\n%s", got)
	}

	if runtime.GOOS == "windows" && !strings.Contains(got, "Host setup:") {
		t.Fatalf("Windows sandbox status missing Host setup line:\n%s", got)
	}
}

func TestSandboxSubcommandsRegistered(t *testing.T) {
	root := NewRootCmd()

	sandboxCmd, _, err := root.Find([]string{"sandbox"})
	if err != nil || sandboxCmd.Name() != "sandbox" {
		t.Fatalf("sandbox subcommand not registered: cmd=%v err=%v", sandboxCmd, err)
	}

	for _, name := range []string{"status", "setup", "teardown"} {
		sub, _, findErr := root.Find([]string{"sandbox", name})
		if findErr != nil || sub.Name() != name {
			t.Fatalf("sandbox %s subcommand not registered: cmd=%v err=%v", name, sub, findErr)
		}
	}
}
