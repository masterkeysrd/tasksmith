package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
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

type Warning struct {
	Source  string
	Message string
}

type warningSources struct {
	workspace *[]string
	mcp       *[]api.MCPServer
}

func UseWarnings() []Warning {
	sources := UseApp(func(s AppState) warningSources {
		return warningSources{workspace: s.Warnings, mcp: s.MCPServers}
	})

	return sources.warnings()
}

func (s warningSources) warnings() []Warning {
	var warnings []Warning

	if s.workspace != nil {
		for _, message := range *s.workspace {
			warnings = append(warnings, Warning{Source: "Workspace", Message: message})
		}
	}

	if s.mcp != nil {
		for _, server := range *s.mcp {
			if message := MCPServerWarning(server); message != "" {
				warnings = append(warnings, Warning{Source: "MCP", Message: message})
			}
		}
	}

	return warnings
}

// MCPServerWarning explains in one line what a user must do about an unhealthy
// MCP server, or returns an empty string for a server that needs nothing. The
// advice differs by why the server is unhealthy: an interactive login can be
// started, while a missing static credential has to be supplied by the user.
func MCPServerWarning(server api.MCPServer) string {
	switch server.Status {
	case api.MCPStatusAuthRequired:
		switch {
		case server.AuthURL != "" || api.MCPSchemeUsesOAuth(server.AuthType):
			return fmt.Sprintf("MCP server %q requires authentication — run /mcp auth %s", server.Name, server.Name)
		case strings.TrimSpace(server.Error) != "":
			return fmt.Sprintf("MCP server %q requires authentication (%s) — run /mcp restart %s",
				server.Name, api.CleanMCPError(server.Error), server.Name)
		default:
			return fmt.Sprintf("MCP server %q requires authentication — run /mcp to inspect", server.Name)
		}
	case api.MCPStatusError:
		if reason := strings.TrimSpace(api.CleanMCPError(server.Error)); reason != "" {
			return fmt.Sprintf("MCP server %q failed to connect (%s) — run /mcp to inspect", server.Name, reason)
		}

		return fmt.Sprintf("MCP server %q failed to connect — run /mcp to inspect", server.Name)
	default:
		return ""
	}
}

// MCPServerWarnings renders the actionable warning for every MCP server that is
// unauthenticated or failing to connect, skipping healthy and in-flight servers.
func MCPServerWarnings(servers []api.MCPServer) []string {
	var warnings []string

	for _, server := range servers {
		if warning := MCPServerWarning(server); warning != "" {
			warnings = append(warnings, warning)
		}
	}

	return warnings
}

func RefreshWorkspaceWarnings() { defaultStore.RefreshWorkspaceWarnings() }
