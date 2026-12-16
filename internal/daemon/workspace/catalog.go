package workspace

import (
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/warp"
)

type View interface {
	Catalog() *Catalog
	RootDir() string
	CWD() string
	PortablePath(string) string
	IsRestricted() bool
	SubprocessEnv() map[string]string
	ResolveShell() (shell.ResolvedShell, error)
}

// AgentSnapshot pairs an API Agent presentation with its defining warp.Agent
// and resolved inheritance tree.
type AgentSnapshot struct {
	api.Agent
	Def      *warp.Agent
	Resolved *warp.ResolvedAgent
}

// SkillSnapshot pairs an API Skill presentation with its defining warp.Skill.
type SkillSnapshot struct {
	api.Skill
	Def *warp.Skill
}

// CommandSnapshot pairs an API Command presentation with its defining warp.Command.
type CommandSnapshot struct {
	api.Command
	Def *warp.Command
}

// RuleSnapshot pairs an API Rule presentation with its defining warp.Rule.
type RuleSnapshot struct {
	api.Rule
	Def *warp.Rule
}

// DecisionSnapshot pairs a Decision manifest with the namespace scope it was
// resolved from. Decisions have no API presentation surface yet, so the
// snapshot carries the raw definition plus its normalized scope.
type DecisionSnapshot struct {
	Def   *warp.Decision
	Scope string
}

// ToolSnapshot pairs an API Tool presentation with its defining warp.Tool.
type ToolSnapshot struct {
	api.Tool
	Def *warp.Tool
}

// MCPSnapshot pairs an API MCPServer presentation with its defining warp.MCP.
// The presentation carries only what the manifest declares; live connection
// state and discovered tools, prompts, and resources are overlaid by the
// workspace's MCPService.
type MCPSnapshot struct {
	api.MCPServer
	Def *warp.MCP
}

// catalogState holds the precomputed values a Catalog publishes alongside its
// snapshot stores. It is replaced as one unit after populate() rebuilds every
// store, so a refresh never exposes a torn mix of old and old-and-new values.
type catalogState struct {
	workspaceTokens int
	toolTokens      map[string]int

	// availability is the per-rebuild tool/MCP availability decision table.
	// Stores may hold unavailable resources (for [Disabled] listings), so every
	// execution path reads availability here instead of assuming a listing is
	// already filtered.
	availability *availabilityIndex

	// validationWarnings holds non-fatal diagnostic messages produced by
	// registry.Validate() (structural correctness and cross-reference checks
	// across WORKSPACE.md and all loaded resources).
	validationWarnings []string
}

// Catalog acts as an in-memory query and resolution proxy over a warp.Registry
// (and scoped registry when cwd is inside a subproject), exposing native warp
// resource definitions pre-materialized in lock-free point-in-time memdb stores.
type Catalog struct {
	registry *warp.Registry
	cwd      string
	rootDir  string

	// populateMu serializes rebuilds. Each rebuild assembles its state locally and
	// publishes it through state, so concurrent readers observe either the full old
	// snapshot or the full new one.
	populateMu sync.Mutex
	state      atomic.Pointer[catalogState]

	agents    *memdb.DB[AgentSnapshot]
	skills    *memdb.DB[SkillSnapshot]
	commands  *memdb.DB[CommandSnapshot]
	rules     *memdb.DB[RuleSnapshot]
	tools     *memdb.DB[ToolSnapshot]
	mcps      *memdb.DB[MCPSnapshot]
	providers *memdb.DB[*warp.ModelProvider]

	// deniedMCPTools holds tools discovered on MCP servers that spec.policies
	// prohibits. They are deliberately absent from tools so they can never be
	// registered as callable, yet /tools must still show them as blocked.
	deniedMu   sync.Mutex
	deniedKeys map[string][]string
	denied     *memdb.DB[ToolSnapshot]

	// mcpResources probes whether the workspace's MCP runtime currently exposes a
	// resource that spec.policies permits, which decides whether the
	// resource-reading built-in tool is worth loading. It is a function rather
	// than a manager reference so the catalog keeps no dependency on the MCP
	// implementation, and it is safe to evaluate during a rebuild.
	mcpResources atomic.Pointer[func() bool]

	// runtimeEnv caches the workspace's probed host and CLI capabilities so
	// catalog-level prompt rendering and token estimates see consistent
	// {{.Environment.*}} values without re-probing on each render.
	runtimeEnv atomic.Pointer[RuntimeEnv]

	// attribution caches the workspace's effective git commit/PR attribution
	// settings from global and per-workspace settings.json.
	attribution atomic.Pointer[Attribution]

	// prompts caches the workspace's effective prompt feature flags and
	// appended user instructions from global and per-workspace settings.json.
	prompts atomic.Pointer[EffectivePrompts]
}

// NewCatalog constructs a Catalog proxying reg for the given cwd and rootDir,
// pre-materializing all effective resources in lock-free memdb stores.
func NewCatalog(reg *warp.Registry, cwd, rootDir string) *Catalog {
	return newCatalogWithEnv(reg, cwd, rootDir, nil, nil, nil)
}

func newCatalogWithEnv(
	reg *warp.Registry,
	cwd, rootDir string,
	env *RuntimeEnv,
	attr *Attribution,
	prompts *EffectivePrompts,
) *Catalog {
	c := &Catalog{
		registry:   reg,
		cwd:        cwd,
		rootDir:    rootDir,
		agents:     memdb.New(func(a AgentSnapshot) string { return a.Name }),
		skills:     memdb.New(func(s SkillSnapshot) string { return s.Name }),
		commands:   memdb.New(func(cmd CommandSnapshot) string { return cmd.Name }),
		rules:      memdb.New(func(r RuleSnapshot) string { return r.Name }),
		tools:      memdb.New(func(t ToolSnapshot) string { return t.Name }),
		mcps:       memdb.New(func(m MCPSnapshot) string { return m.Name }),
		providers:  memdb.New(func(p *warp.ModelProvider) string { return p.Metadata.Name }),
		deniedKeys: make(map[string][]string),
		denied:     memdb.New(func(t ToolSnapshot) string { return t.Name }),
	}

	if env != nil {
		cp := *env
		c.runtimeEnv.Store(&cp)
	}

	if attr != nil {
		cp := *attr
		c.attribution.Store(&cp)
	}

	if prompts != nil {
		cp := prompts.clone()
		c.prompts.Store(&cp)
	}

	c.state.Store(&catalogState{toolTokens: make(map[string]int)})
	c.populate()

	return c
}

// SetPrompts replaces the cached prompt preferences snapshot on this catalog.
func (c *Catalog) SetPrompts(prompts EffectivePrompts) {
	cp := prompts.clone()
	c.prompts.Store(&cp)
}

// Prompts returns the catalog's cached prompt preferences snapshot, falling
// back to [DefaultPrompts] when unset.
func (c *Catalog) Prompts() EffectivePrompts {
	if p := c.prompts.Load(); p != nil {
		return p.clone()
	}

	return DefaultPrompts()
}

// SetAttribution replaces the cached attribution snapshot used when rendering
// templates through this catalog.
func (c *Catalog) SetAttribution(attr Attribution) {
	cp := attr
	c.attribution.Store(&cp)
}

// Attribution returns the catalog's cached git commit and pull request
// attribution snapshot. Defaults to disabled (empty strings) when unset.
func (c *Catalog) Attribution() Attribution {
	if attr := c.attribution.Load(); attr != nil {
		return *attr
	}

	return Attribution{}
}

// SetRuntimeEnv replaces the cached runtime environment snapshot used when
// rendering templates through this catalog.
func (c *Catalog) SetRuntimeEnv(env RuntimeEnv) {
	cp := env
	c.runtimeEnv.Store(&cp)
}

// RuntimeEnv returns the catalog's runtime environment snapshot with the current
// calendar date refreshed. When constructed standalone via [NewCatalog] without a
// workspace probe, it returns baseline platform and CWD metadata.
func (c *Catalog) RuntimeEnv() RuntimeEnv {
	if env := c.runtimeEnv.Load(); env != nil {
		return env.withCurrentDate()
	}

	return RuntimeEnv{
		Date:        time.Now().Format("2006-01-02"),
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		ShellFlavor: string(shell.InferFlavor(api.DefaultShell, runtime.GOOS)),
		CWD:         c.cwd,
	}
}

// Registry returns the underlying warp.Registry instance.
func (c *Catalog) Registry() *warp.Registry {
	return c.registry
}

// snapshot returns the currently published precomputed state, which is never nil
// once the catalog is constructed.
func (c *Catalog) snapshot() *catalogState {
	if s := c.state.Load(); s != nil {
		return s
	}

	return &catalogState{toolTokens: make(map[string]int)}
}

// WorkspaceSpec returns the workspace specification resource from WORKSPACE.md.
func (c *Catalog) WorkspaceSpec() *warp.Workspace {
	if c.registry == nil {
		return nil
	}

	return c.registry.WorkspaceSpec()
}

// Project returns the project corresponding to cwd, if cwd is within a project scope.
func (c *Catalog) Project() *warp.Project {
	if c.registry == nil {
		return nil
	}

	if proj, ok := c.registry.ProjectFromPath(c.cwd); ok {
		return proj
	}

	return nil
}

// Projects returns all projects mapped into the workspace, sorted by project
// name. It returns nil when the catalog has no registry.
func (c *Catalog) Projects() []*warp.Project {
	if c.registry == nil {
		return nil
	}

	return c.registry.ListProjects()
}

// Plugins returns a deep-copied slice of the plugins declared in WORKSPACE.md
// (spec.plugins). It returns nil when the workspace spec or its definition is
// unavailable so callers cannot mutate the catalog's internal state.
func (c *Catalog) Plugins() []warp.WorkspacePlugin {
	ws := c.WorkspaceSpec()
	if ws == nil || ws.Def == nil {
		return nil
	}

	plugins := ws.Def.Spec.Plugins
	if len(plugins) == 0 {
		return nil
	}

	out := make([]warp.WorkspacePlugin, len(plugins))
	for i := range plugins {
		out[i] = *plugins[i].DeepCopy()
	}

	return out
}

// Warnings returns non-fatal diagnostic warnings collected during registry
// loading and structural validation. The returned slice is a defensive copy so
// callers cannot mutate the catalog's internal state.
func (c *Catalog) Warnings() []string {
	state := c.snapshot()

	combined := make([]string, 0, len(state.validationWarnings))
	if c.registry != nil {
		combined = append(combined, c.registry.Warnings()...)
	}
	combined = append(combined, state.validationWarnings...)

	return combined
}

// DefaultAgentName returns the workspace's configured default agent name, or "main".
func (c *Catalog) DefaultAgentName() string {
	if c.registry != nil {
		if ws := c.registry.WorkspaceSpec(); ws != nil && ws.Def != nil && ws.Def.Spec.DefaultAgent != "" {
			return ws.Def.Spec.DefaultAgent
		}
	}

	return AgentNameMain
}

// Policies returns the workspace-level policies declared in WORKSPACE.md.
func (c *Catalog) Policies() *warp.Policies {
	if c.registry == nil {
		return nil
	}

	ws := c.registry.WorkspaceSpec()
	if ws == nil || ws.Def == nil {
		return nil
	}

	return ws.Def.Spec.Policies
}

// ToolSnapshots returns all effective tool snapshots in scope, sorted by
// metadata name. Each snapshot carries the pre-materialized api.Tool
// presentation (scope, schemas, annotations, and token cost) alongside the
// defining warp.Tool.
func (c *Catalog) ToolSnapshots() []ToolSnapshot {
	return c.tools.Snapshot().All()
}

// Tools returns all available tools in scope, sorted by metadata name. Tools
// disabled through spec.enabled or excluded by WORKSPACE.md policies are
// omitted; use ToolSnapshots for the superset with availability flags.
func (c *Catalog) Tools() []*warp.Tool {
	snaps := c.tools.Snapshot().All()
	idx := c.availability()

	out := make([]*warp.Tool, 0, len(snaps))
	for _, s := range snaps {
		if idx.toolAvailable(s.Name) {
			out = append(out, s.Def)
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// ToolNames returns the metadata names of all effective tools in scope, in the
// same order as [Tools]. It is a convenience for callers that need an explicit
// allowlist of every workspace tool.
func (c *Catalog) ToolNames() []string {
	tools := c.Tools()
	if len(tools) == 0 {
		return nil
	}

	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Metadata.Name
	}

	return names
}

// GetTool resolves an effective tool by name or qualified name.
func (c *Catalog) GetTool(name string) (*warp.Tool, bool) {
	if snap, ok := c.GetToolSnapshot(name); ok && snap.Enabled {
		return snap.Def, true
	}

	return nil, false
}

// GetToolSnapshot resolves an effective tool snapshot by name or qualified name.
func (c *Catalog) GetToolSnapshot(name string) (ToolSnapshot, bool) {
	if snap, ok := c.tools.Snapshot().Get(name); ok {
		return snap, true
	}

	if strings.Contains(name, "/") {
		for _, s := range c.tools.Snapshot().All() {
			if s.Def != nil && s.Def.QualifiedName() == name {
				return s, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindTool, name); ok {
			if t, ok := res.(*warp.Tool); ok {
				snap := c.newToolSnapshot(t)
				policies := c.Policies()
				snap.Enabled = c.IsToolAvailable(snap.Name) && t.Spec.IsEnabled() &&
					(policies == nil || !toolPolicyExcluded(policies.Tools, t))

				return snap, true
			}
		}
	}

	return ToolSnapshot{}, false
}

// MCPSnapshots returns all effective MCP server snapshots in scope, sorted by
// metadata name. Each snapshot carries the manifest-derived api.MCPServer
// presentation alongside the defining warp.MCP.
func (c *Catalog) MCPSnapshots() []MCPSnapshot {
	return c.mcps.Snapshot().All()
}

// MCPs returns all available MCP server definitions in scope, sorted by
// metadata name. Servers disabled through spec.enabled or excluded by
// WORKSPACE.md policies are omitted, so the MCP manager never spawns them;
// use MCPSnapshots for the superset with availability flags.
func (c *Catalog) MCPs() []*warp.MCP {
	snaps := c.mcps.Snapshot().All()
	idx := c.availability()

	out := make([]*warp.MCP, 0, len(snaps))
	for _, s := range snaps {
		if idx.mcpAvailable(s.Name) {
			out = append(out, s.Def)
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// GetMCPSnapshot resolves an effective MCP server snapshot by name or qualified
// name.
func (c *Catalog) GetMCPSnapshot(name string) (MCPSnapshot, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return MCPSnapshot{}, false
	}

	if snap, ok := c.mcps.Snapshot().Get(name); ok {
		return snap, true
	}

	if strings.Contains(name, "/") {
		for _, s := range c.mcps.Snapshot().All() {
			if s.Def != nil && s.Def.QualifiedName() == name {
				return s, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindMCP, name); ok {
			if m, ok := res.(*warp.MCP); ok {
				snap := c.newMCPSnapshot(m)
				policies := c.Policies()
				snap.Enabled = c.IsMCPServerAvailable(snap.Name) && m.Spec.IsEnabled() &&
					(policies == nil || !mcpFilterExcluded(policies.MCPs, m))

				return snap, true
			}
		}
	}

	return MCPSnapshot{}, false
}

// GetMCP resolves an effective MCP server definition by name or qualified name.
func (c *Catalog) GetMCP(name string) (*warp.MCP, bool) {
	if snap, ok := c.GetMCPSnapshot(name); ok && snap.Enabled {
		return snap.Def, true
	}

	return nil, false
}

// Providers returns all effective model providers in scope, sorted by metadata name.
func (c *Catalog) Providers() []*warp.ModelProvider {
	return c.providers.Snapshot().All()
}

// GetProvider resolves an effective model provider by name or qualified name.
func (c *Catalog) GetProvider(name string) (*warp.ModelProvider, bool) {
	if p, ok := c.providers.Snapshot().Get(name); ok {
		return p, true
	}

	if strings.Contains(name, "/") {
		for _, p := range c.providers.Snapshot().All() {
			if p.QualifiedName() == name {
				return p, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindModelProvider, name); ok {
			if p, ok := res.(*warp.ModelProvider); ok {
				return p, true
			}
		}
	}

	return nil, false
}

// AgentContext calculates token breakdown metrics for the named agent.
func (c *Catalog) AgentContext(name string) api.ContextBreakdown {
	if name == "" {
		name = c.DefaultAgentName()
	}

	if snap, ok := c.GetAgent(name); ok {
		return snap.Context
	}

	return api.ContextBreakdown{ContextFiles: c.snapshot().workspaceTokens}
}

// ScopeNamespace normalizes a project-slug namespace to warp.NamespaceLocal
// when reg.GetProject(ns) matches, for display and API conversion.
func (c *Catalog) ScopeNamespace(b warp.BaseResource) string {
	ns := b.Namespace
	if c.registry != nil && ns != "" && ns != warp.NamespaceSystem && ns != warp.NamespaceUser &&
		ns != warp.NamespaceWorkspace {
		if _, isProj := c.registry.GetProject(ns); isProj {
			return warp.NamespaceLocal
		}
	}

	return ns
}

// ParseThinking extracts an api.ThinkingSetting from an agent's thinking configuration.
func ParseThinking(thinking *warp.AgentThinking) *api.ThinkingSetting {
	if thinking == nil {
		return nil
	}

	switch thinking.Type {
	case warp.ThinkingStrategyEffort:
		if thinking.Effort != "" {
			return &api.ThinkingSetting{Type: "effort", Effort: thinking.Effort}
		}
	case warp.ThinkingStrategyBudget:
		if thinking.BudgetTokens > 0 {
			return &api.ThinkingSetting{Type: "budget", Budget: thinking.BudgetTokens}
		}
	case warp.ThinkingStrategyToggle:
		if thinking.Enabled != nil {
			return &api.ThinkingSetting{Type: "toggle", Enabled: *thinking.Enabled}
		}
	case warp.ThinkingStrategyAdaptive:
		return &api.ThinkingSetting{Type: "adaptive", Enabled: true}
	}

	return nil
}

// ToAPIArguments converts warp arguments to public API arguments.
func ToAPIArguments(args []warp.Argument) []api.Argument {
	if args == nil {
		return nil
	}

	out := make([]api.Argument, len(args))
	for i, a := range args {
		out[i] = api.Argument{
			Name:        a.Name,
			Description: a.Description,
			Required:    a.Required,
			Default:     a.Default,
		}
	}

	return out
}

// FormatSkillScope formats a namespace into its user-facing scope title.
func FormatSkillScope(ns string) string {
	switch strings.ToLower(strings.TrimSpace(ns)) {
	case "workspace":
		return "Workspace"
	case "local", "project":
		return "Project"
	case "user":
		return "User"
	case "system", "builtin", "":
		return "Builtin"
	default:
		s := strings.TrimSpace(ns)
		if len(s) > 0 {
			return strings.ToUpper(s[:1]) + s[1:]
		}

		return "Builtin"
	}
}
