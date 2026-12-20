package state

import (
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
)

var WorkspaceCtx = kites.NewContext(WorkspaceState{})

func NewWorkspace() *kites.Store[WorkspaceState] {
	return kites.Create(WorkspaceCtx.Default().Initial())
}

type WorkspaceState struct {
	IsRestricted    bool
	Warnings        []string
	SandboxWarnings []string
	Agents          []api.Agent
	Commands        []api.Command
	Skills          []api.Skill
	// MCPServers holds the last retrieved MCP server listing, including live
	// connection status and everything discovered on each server.
	MCPServers   []api.MCPServer
	DefaultAgent string
	HasAgentsMD  bool
	ShellFlavor  shell.ShellFlavor
}

// UseWorkspace subscribes a component to a selection from WorkspaceState.
func UseWorkspace[U any](selector func(WorkspaceState) U) U {
	return kites.UseContext(WorkspaceCtx, selector)
}

func uniqueWarnings(warnings []string) []string {
	if warnings == nil {
		return nil
	}

	unique := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if !slices.Contains(unique, warning) {
			unique = append(unique, warning)
		}
	}

	return unique
}

func (state *WorkspaceState) SetAgents(agents []api.Agent) {
	state.Agents = slices.Clone(agents)
}

func (state *WorkspaceState) SetCommands(commands []api.Command) {
	state.Commands = slices.Clone(commands)
}

func (state *WorkspaceState) SetSkills(skills []api.Skill) {
	state.Skills = slices.Clone(skills)
}

func (state *WorkspaceState) SetMCPServers(servers []api.MCPServer) {
	state.MCPServers = slices.Clone(servers)
}

func (state *WorkspaceState) SetDefaultAgent(agent string) {
	state.DefaultAgent = agent
}

func (state *WorkspaceState) SetHasAgentsMD(has bool) {
	state.HasAgentsMD = has
}

func (state *WorkspaceState) SetShellFlavor(flavor string) {
	state.ShellFlavor = shell.ShellFlavor(strings.ToLower(strings.TrimSpace(flavor)))
}

type WarningItem struct {
	Source  string
	Message string
}

func UseWarnings() []WarningItem {
	return UseWorkspace(WorkspaceState.CollectWarnings)
}

func (s WorkspaceState) CollectWarnings() []WarningItem {
	var warnings []WarningItem

	for _, message := range s.Warnings {
		warnings = append(warnings, WarningItem{Source: "Workspace", Message: message})
	}

	for _, server := range s.MCPServers {
		if message := MCPServerWarning(server); message != "" {
			warnings = append(warnings, WarningItem{Source: "MCP", Message: message})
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

func (s WorkspaceState) SelectAgents() []api.Agent { return s.Agents }

func (s WorkspaceState) SelectSkills() []api.Skill { return s.Skills }

func (s WorkspaceState) SelectCommands() []api.Command { return s.Commands }

func (s WorkspaceState) SelectMCPServers() []api.MCPServer { return s.MCPServers }

func (s WorkspaceState) SelectDefaultAgent() string { return s.DefaultAgent }

func (s WorkspaceState) SelectHasAgentsMD() bool { return s.HasAgentsMD }

func (s WorkspaceState) SelectShellFlavor() shell.ShellFlavor { return s.ShellFlavor }

func (s *WorkspaceState) SetRestricted(restricted bool) bool {
	changed := s.IsRestricted != restricted
	s.IsRestricted = restricted

	return changed
}

type WorkspaceWarnings struct{ Warnings, Sandbox []string }

func (s *WorkspaceState) SetWarnings(w WorkspaceWarnings) {
	s.Warnings = uniqueWarnings(w.Warnings)
	s.SandboxWarnings = uniqueWarnings(w.Sandbox)
}
