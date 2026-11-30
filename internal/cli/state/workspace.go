package state

import (
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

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
}

// UseWorkspace subscribes a component to a selection from WorkspaceState.
func UseWorkspace[U any](selector func(WorkspaceState) U) U {
	return kites.UseContext(WorkspaceCtx, selector)
}

// GetWorkspace returns the current WorkspaceState snapshot.
func (s *Stores) GetWorkspace() WorkspaceState {
	return s.Workspace.Get()
}

func (s *Stores) SetWorkspaceRestricted(restricted bool) bool {
	var changed bool
	s.Workspace.Update(func(state *WorkspaceState) {
		changed = state.SetRestricted(restricted)
	})

	return changed
}

// SetWorkspaceWarnings updates the warning view and the sandbox-only header warnings.
func (s *Stores) SetWorkspaceWarnings(warnings []string, sandboxWarnings ...string) {
	s.Workspace.Update(func(state *WorkspaceState) {
		state.SetWarnings(warnings, sandboxWarnings...)
	})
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

// SetWorkspaceAgents updates the workspace agents in WorkspaceState.
func (s *Stores) SetWorkspaceAgents(agents []api.Agent) {
	s.Workspace.Update(kites.Bind((*WorkspaceState).SetAgents, agents))
}

func (state *WorkspaceState) SetAgents(agents []api.Agent) {
	state.Agents = slices.Clone(agents)
}

// SetWorkspaceCommands updates the workspace commands in WorkspaceState.
func (s *Stores) SetWorkspaceCommands(commands []api.Command) {
	s.Workspace.Update(kites.Bind((*WorkspaceState).SetCommands, commands))
}

func (state *WorkspaceState) SetCommands(commands []api.Command) {
	state.Commands = slices.Clone(commands)
}

// SetWorkspaceSkills updates the workspace skills in WorkspaceState.
func (s *Stores) SetWorkspaceSkills(skills []api.Skill) {
	s.Workspace.Update(kites.Bind((*WorkspaceState).SetSkills, skills))
}

func (state *WorkspaceState) SetSkills(skills []api.Skill) {
	state.Skills = slices.Clone(skills)
}

// SetWorkspaceMCPServers replaces the cached listing used by the warnings view and MCP tools.
func (s *Stores) SetWorkspaceMCPServers(servers []api.MCPServer) {
	s.Workspace.Update(kites.Bind((*WorkspaceState).SetMCPServers, servers))
}

func (state *WorkspaceState) SetMCPServers(servers []api.MCPServer) {
	state.MCPServers = slices.Clone(servers)
}

// SetDefaultAgent records the workspace's default agent name in WorkspaceState. It is
// the agent used for tool status classification when the session has none.
func (s *Stores) SetDefaultAgent(agent string) {
	s.Workspace.Update(kites.Bind((*WorkspaceState).SetDefaultAgent, agent))
}

func (state *WorkspaceState) SetDefaultAgent(agent string) {
	state.DefaultAgent = agent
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

func (s *WorkspaceState) SetRestricted(restricted bool) bool {
	changed := s.IsRestricted != restricted
	s.IsRestricted = restricted

	return changed
}

func (s *WorkspaceState) SetWarnings(warnings []string, sandboxWarnings ...string) {
	s.Warnings = uniqueWarnings(warnings)
	s.SandboxWarnings = uniqueWarnings(sandboxWarnings)
}
