package store

import (
	"slices"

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
	s := Use()
	return kites.Use(s.workspace, selector)
}

// GetWorkspace returns the current WorkspaceState snapshot.
func (s *Store) GetWorkspace() WorkspaceState {
	return s.workspace.Get()
}

func (s *Store) SetWorkspaceRestricted(restricted bool) bool {
	var changed bool
	s.workspace.Update(func(state *WorkspaceState) {
		changed = state.IsRestricted != restricted
		state.IsRestricted = restricted
	})

	return changed
}

// SetWorkspaceWarnings updates the warning view and the sandbox-only header warnings.
func (s *Store) SetWorkspaceWarnings(warnings []string, sandboxWarnings ...string) {
	s.workspace.Update(func(state *WorkspaceState) {
		state.Warnings = uniqueWarnings(warnings)
		state.SandboxWarnings = uniqueWarnings(sandboxWarnings)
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
func (s *Store) SetWorkspaceAgents(agents []api.Agent) {
	s.workspace.Update(kites.Bind((*WorkspaceState).SetWorkspaceAgents, agents))
}

func (state *WorkspaceState) SetWorkspaceAgents(agents []api.Agent) {
	state.Agents = slices.Clone(agents)
}

// SetWorkspaceCommands updates the workspace commands in WorkspaceState.
func (s *Store) SetWorkspaceCommands(commands []api.Command) {
	s.workspace.Update(kites.Bind((*WorkspaceState).SetWorkspaceCommands, commands))
}

func (state *WorkspaceState) SetWorkspaceCommands(commands []api.Command) {
	state.Commands = slices.Clone(commands)
}

// SetWorkspaceSkills updates the workspace skills in WorkspaceState.
func (s *Store) SetWorkspaceSkills(skills []api.Skill) {
	s.workspace.Update(kites.Bind((*WorkspaceState).SetWorkspaceSkills, skills))
}

func (state *WorkspaceState) SetWorkspaceSkills(skills []api.Skill) {
	state.Skills = slices.Clone(skills)
}

// SetWorkspaceMCPServers replaces the cached listing used by the warnings view and MCP tools.
func (s *Store) SetWorkspaceMCPServers(servers []api.MCPServer) {
	s.workspace.Update(kites.Bind((*WorkspaceState).SetWorkspaceMCPServers, servers))
}

func (state *WorkspaceState) SetWorkspaceMCPServers(servers []api.MCPServer) {
	state.MCPServers = slices.Clone(servers)
}

// SetDefaultAgent records the workspace's default agent name in WorkspaceState. It is
// the agent used for tool status classification when the session has none.
func (s *Store) SetDefaultAgent(agent string) {
	s.workspace.Update(kites.Bind((*WorkspaceState).SetDefaultAgent, agent))
}

func (state *WorkspaceState) SetDefaultAgent(agent string) {
	state.DefaultAgent = agent
}
