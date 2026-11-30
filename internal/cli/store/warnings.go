package store

import (
	"context"
	"time"
)

// RefreshWorkspaceWarnings fetches the latest workspace warnings from the
// daemon on a background goroutine so runtime auth-health diagnostics appear
// in the statusline immediately.
func (s *Store) RefreshWorkspaceWarnings() {
	s.sessMu.Lock()

	c := s.activeClient
	if c == nil {
		s.sessMu.Unlock()
		return
	}
	lc := s.ensureLifecycleLocked()
	s.sessMu.Unlock()
	lc.goRun(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()

		ws, err := c.GetWorkspace(ctx)
		if err != nil || ws == nil || parent.Err() != nil || !s.isActiveLifecycle(lc) {
			return
		}
		s.SetWorkspaceWarnings(ws.Warnings, ws.SandboxWarnings...)
	})
}
