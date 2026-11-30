package store

import (
	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func (s *Store) GetWorkspace() uistate.WorkspaceState {
	return s.Stores.GetWorkspace()
}

func (s *Store) SetWorkspaceRestricted(restricted bool) bool {
	return s.Stores.SetWorkspaceRestricted(restricted)
}

func (s *Store) SetWorkspaceWarnings(warnings []string, sandboxWarnings ...string) {
	s.Stores.SetWorkspaceWarnings(warnings, sandboxWarnings...)
}

func (s *Store) SetWorkspaceAgents(agents []api.Agent) {
	s.Stores.SetWorkspaceAgents(agents)
}

func (s *Store) SetWorkspaceCommands(commands []api.Command) {
	s.Stores.SetWorkspaceCommands(commands)
}

func (s *Store) SetWorkspaceSkills(skills []api.Skill) {
	s.Stores.SetWorkspaceSkills(skills)
}

func (s *Store) SetWorkspaceMCPServers(servers []api.MCPServer) {
	s.Stores.SetWorkspaceMCPServers(servers)
}

func (s *Store) SetDefaultAgent(agent string) {
	s.Stores.SetDefaultAgent(agent)
}
