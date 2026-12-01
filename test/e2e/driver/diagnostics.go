package driver

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type diagnostics struct {
	mu      sync.Mutex
	results []CmdResult
}

func (h *diagnostics) add(r CmdResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.results = append(h.results, r)
}

func (d *Driver) dump(t testing.TB) {
	t.Helper()
	d.history.mu.Lock()
	defer d.history.mu.Unlock()

	for _, r := range d.history.results {
		t.Logf("tasksmith %q (exit %d)\nstdout: %s\nstderr: %s", r.Args, r.ExitCode, r.Stdout, r.Stderr)
	}

	logs, _ := filepath.Glob(filepath.Join(d.env.dirs["XDG_STATE_HOME"], "tasksmith", "logs", "*"))
	for _, path := range logs {
		if b, err := os.ReadFile(path); err == nil {
			t.Logf("%s:\n%s", path, b)
		}
	}

	if d.env.ai != nil {
		for _, req := range d.env.ai.Requests() {
			t.Logf("OpenAI: %s", req)
		}
	}
}
