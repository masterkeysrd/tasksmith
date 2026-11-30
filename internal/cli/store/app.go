package store

import (
	"context"
	"slices"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/vcs"
)

const (
	// DefaultHint is the standard shortcut hint shown on the status line.
	DefaultHint = "Shift+Tab mode · /help"
	// CtrlCHint is the exit confirmation hint shown when Ctrl+C is first pressed.
	CtrlCHint = "Press Ctrl+C again to exit"
)

// DaemonStatus represents the connection health state between the REPL and Brain Daemon.
type DaemonStatus string

const (
	DaemonConnected    DaemonStatus = "connected"
	DaemonDisconnected DaemonStatus = "disconnected"
	DaemonRestarting   DaemonStatus = "restarting"
)

// AppState holds global application UI state for the REPL.
type AppState struct {
	CtrlCPending  bool
	ExitRequested bool
	Hint          string
	Version       string
	Workspace     string
	IsRestricted  bool
	Branch        string
	Warnings      *[]string
	Agents        *[]api.Agent
	Commands      *[]api.Command
	Skills        *[]api.Skill
	Rules         *[]api.Rule
	Tools         *[]api.Tool
	// MCPServers holds the last retrieved MCP server listing, including live
	// connection status and everything discovered on each server.
	MCPServers *[]api.MCPServer
	// ToolsAgent is the agent the cached Tools statuses were classified for.
	ToolsAgent string
	// ToolsFetched records that a tool listing has been retrieved at least once,
	// so an empty toolset is distinguishable from "never fetched" and does not
	// re-trigger a fetch on every render.
	ToolsFetched       bool
	DefaultAgent       string
	DaemonStatus       DaemonStatus
	DaemonStatusDetail string
	DaemonRetryAttempt int
	DaemonNextRetry    time.Time
	SandboxWarnings    *[]string
}

// UseApp subscribes a component to a comparable slice of AppState.
func UseApp[U comparable](selector func(AppState) U) U {
	s := Use()
	return kites.Use(s.app, selector)
}

// GetApp returns the current AppState snapshot.
func (s *Store) GetApp() AppState {
	return s.app.Get()
}

// SetHeaderMeta updates the version and workspace metadata in AppState.
func (s *Store) SetHeaderMeta(version, workspace string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	var branch string
	if info, err := vcs.Inspect(ctx, workspace); err == nil && info.Type != vcs.RepoTypeNone {
		branch = info.Branch
		if info.Detached {
			branch = "HEAD@" + info.Commit[:7]
		}
	}

	s.app.Set(func(state AppState) AppState {
		state.Version = version
		state.Workspace = workspace
		state.Branch = branch

		return state
	})
}

func (s *Store) SetWorkspaceRestricted(restricted bool) bool {
	var changed bool
	s.app.Set(func(state AppState) AppState {
		changed = state.IsRestricted != restricted
		state.IsRestricted = restricted

		return state
	})

	return changed
}

// SetCtrlCPending updates the Ctrl+C exit confirmation state.
func (s *Store) SetCtrlCPending(pending bool) {
	s.app.Set(func(state AppState) AppState {
		state.CtrlCPending = pending
		return state
	})
}

// RequestExit requests the REPL application to terminate.
func (s *Store) RequestExit() {
	s.app.Set(func(state AppState) AppState {
		state.ExitRequested = true
		return state
	})
}

// SetHint updates the status line hint.
func (s *Store) SetHint(hint string) {
	s.app.Set(func(state AppState) AppState {
		state.Hint = hint
		return state
	})
}

// UseHint sets the status line hint while hint is non-empty and the calling
// component is mounted, restoring the previous hint when hint clears or the
// component unmounts.
func UseHint(hint string) {
	s := Use()
	kitex.UseLayoutEffectCleanup(func() func() {
		if hint == "" {
			return nil
		}

		prev := s.GetApp().Hint
		s.SetHint(hint)

		return func() {
			if s.GetApp().Hint == hint {
				s.SetHint(prev)
			}
		}
	}, s, hint)
}

// SetWorkspaceWarnings updates the warning view and the sandbox-only header warnings.
func (s *Store) SetWorkspaceWarnings(warnings []string, sandboxWarnings ...string) {
	s.app.Set(func(state AppState) AppState {
		state.Warnings = warningSnapshot(state.Warnings, warnings)
		state.SandboxWarnings = warningSnapshot(state.SandboxWarnings, sandboxWarnings)

		return state
	})
}

func warningSnapshot(previous *[]string, warnings []string) *[]string {
	if len(warnings) == 0 {
		return nil
	}

	unique := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		if !slices.Contains(unique, warning) {
			unique = append(unique, warning)
		}
	}

	if previous != nil && slices.Equal(*previous, unique) {
		return previous
	}

	return &unique
}

// SetWorkspaceAgents updates the workspace agents in AppState.
func (s *Store) SetWorkspaceAgents(agents []api.Agent) {
	s.app.Set(func(state AppState) AppState {
		if len(agents) == 0 {
			if state.Agents == nil {
				return state
			}
			state.Agents = nil

			return state
		}
		a := slices.Clone(agents)
		state.Agents = &a

		return state
	})
}

// SetWorkspaceCommands updates the workspace commands in AppState.
func (s *Store) SetWorkspaceCommands(commands []api.Command) {
	s.app.Set(func(state AppState) AppState {
		if len(commands) == 0 {
			if state.Commands == nil {
				return state
			}
			state.Commands = nil

			return state
		}
		c := slices.Clone(commands)
		state.Commands = &c

		return state
	})
}

// SetWorkspaceSkills updates the workspace skills in AppState.
func (s *Store) SetWorkspaceSkills(skills []api.Skill) {
	s.app.Set(func(state AppState) AppState {
		if len(skills) == 0 {
			if state.Skills == nil {
				return state
			}
			state.Skills = nil

			return state
		}
		sk := slices.Clone(skills)
		state.Skills = &sk

		return state
	})
}

// SetWorkspaceRules updates the workspace rules in AppState.
func (s *Store) SetWorkspaceRules(rules []api.Rule) {
	s.app.Set(func(state AppState) AppState {
		if len(rules) == 0 {
			if state.Rules == nil {
				return state
			}
			state.Rules = nil

			return state
		}
		rl := slices.Clone(rules)
		state.Rules = &rl

		return state
	})
}

// SetWorkspaceMCPServers replaces the cached listing used by the warnings view and MCP tools.
func (s *Store) SetWorkspaceMCPServers(servers []api.MCPServer) {
	s.app.Set(func(state AppState) AppState {
		if len(servers) == 0 {
			if state.MCPServers == nil {
				return state
			}
			state.MCPServers = nil

			return state
		}
		sm := slices.Clone(servers)
		state.MCPServers = &sm

		return state
	})
}

// SetDefaultAgent records the workspace's default agent name in AppState. It is
// the agent used for tool status classification when the session has none.
func (s *Store) SetDefaultAgent(agent string) {
	s.app.Set(func(state AppState) AppState {
		if state.DefaultAgent == agent {
			return state
		}
		state.DefaultAgent = agent

		return state
	})
}

// SetWorkspaceTools updates the workspace tools in AppState along with the name
// of the agent the tool statuses were classified for.
func (s *Store) SetWorkspaceTools(tools []api.Tool, agent string) {
	s.app.Set(func(state AppState) AppState {
		state.ToolsFetched = true
		if len(tools) == 0 {
			if state.Tools == nil && state.ToolsAgent == agent {
				return state
			}
			state.Tools = nil
			state.ToolsAgent = agent

			return state
		}
		tl := slices.Clone(tools)
		state.Tools = &tl
		state.ToolsAgent = agent

		return state
	})
}

// SetDaemonStatus updates the daemon connection status in AppState.
func (s *Store) SetDaemonStatus(status DaemonStatus) {
	s.SetDaemonReconnectState(status, "", 0, time.Time{})
}

func (s *Store) SetDaemonReconnectState(status DaemonStatus, detail string, attempt int, nextRetry time.Time) {
	s.app.Set(func(state AppState) AppState {
		state.DaemonStatus = status
		state.DaemonStatusDetail = detail
		state.DaemonRetryAttempt = attempt
		state.DaemonNextRetry = nextRetry

		return state
	})
}

func SetDaemonReconnectState(status DaemonStatus, detail string, attempt int, nextRetry time.Time) {
	defaultStore.SetDaemonReconnectState(status, detail, attempt, nextRetry)
}

type DaemonConnectionState struct {
	Status    DaemonStatus
	Detail    string
	Attempt   int
	NextRetry time.Time
}

func UseDaemonConnection() DaemonConnectionState {
	return UseApp(func(s AppState) DaemonConnectionState {
		return DaemonConnectionState{
			Status:    s.DaemonStatus,
			Detail:    s.DaemonStatusDetail,
			Attempt:   s.DaemonRetryAttempt,
			NextRetry: s.DaemonNextRetry,
		}
	})
}

// UseDaemonStatus subscribes a component to AppState.DaemonStatus.
func UseDaemonStatus() DaemonStatus {
	return UseApp(func(s AppState) DaemonStatus {
		return s.DaemonStatus
	})
}

// ResetApp resets AppState to its default values while preserving version, workspace, and warnings.
func (s *Store) ResetApp() {
	s.app.Set(func(state AppState) AppState {
		return AppState{
			Hint:            DefaultHint,
			Version:         state.Version,
			Workspace:       state.Workspace,
			Branch:          state.Branch,
			Warnings:        state.Warnings,
			SandboxWarnings: state.SandboxWarnings,
			DaemonStatus:    DaemonConnected,
		}
	})
}

func GetApp() AppState { return defaultStore.GetApp() }

func SetHeaderMeta(version, workspace string) { defaultStore.SetHeaderMeta(version, workspace) }

func SetWorkspaceRestricted(restricted bool) bool {
	return defaultStore.SetWorkspaceRestricted(restricted)
}

func SetCtrlCPending(pending bool) { defaultStore.SetCtrlCPending(pending) }

func RequestExit() { defaultStore.RequestExit() }

func SetHint(hint string) { defaultStore.SetHint(hint) }

func SetWorkspaceWarnings(warnings []string, sandboxWarnings ...string) {
	defaultStore.SetWorkspaceWarnings(warnings, sandboxWarnings...)
}

func SetWorkspaceAgents(agents []api.Agent) { defaultStore.SetWorkspaceAgents(agents) }

func SetWorkspaceCommands(commands []api.Command) { defaultStore.SetWorkspaceCommands(commands) }

func SetWorkspaceSkills(skills []api.Skill) { defaultStore.SetWorkspaceSkills(skills) }

func SetWorkspaceRules(rules []api.Rule) { defaultStore.SetWorkspaceRules(rules) }

func SetWorkspaceMCPServers(servers []api.MCPServer) { defaultStore.SetWorkspaceMCPServers(servers) }

func SetDefaultAgent(agent string) { defaultStore.SetDefaultAgent(agent) }

func SetWorkspaceTools(tools []api.Tool, agent string) { defaultStore.SetWorkspaceTools(tools, agent) }

func SetDaemonStatus(status DaemonStatus) { defaultStore.SetDaemonStatus(status) }

func ResetApp() { defaultStore.ResetApp() }
