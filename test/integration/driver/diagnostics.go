package driver

import (
	"bytes"
	"sync"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

type diagnostics struct {
	mu     sync.Mutex
	logs   bytes.Buffer
	events []api.Event
}

func (d *diagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.logs.Write(p)
}

func (d *diagnostics) record(e api.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, e)
}

func (d *Driver) dump(t testing.TB) {
	t.Helper()
	h := &d.diagnostics
	h.mu.Lock()
	defer h.mu.Unlock()
	t.Logf("daemon logs:\n%s\nSSE events: %+v\nLLM requests: %v", h.logs.String(), h.events, d.env.llm.History())
}
