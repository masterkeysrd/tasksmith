package workspace

import (
	"path"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/warp"
)

// availabilityIndex is the per-rebuild decision table for tool and MCP
// availability. Manifest listings include disabled resources so /tools and /mcp
// can present and re-enable them, so every execution path must consult this
// index instead of assuming the effective listing is already filtered.
//
// A resource is unavailable when it is disabled (spec.enabled: false, or for an
// MCP tool when its parent server is disabled) or excluded by the workspace's
// WORKSPACE.md policies. disabled and excluded are kept apart because the
// listings distinguish a manifest opt-out ([Disabled], toggle re-enables the
// manifest) from a workspace policy exclusion ([Denied], toggle edits the
// WORKSPACE.md exclude entry).
type availabilityIndex struct {
	disabledTools map[string]bool
	excludedTools map[string]bool
	disabledMCPs  map[string]bool
	excludedMCPs  map[string]bool
}

func (idx *availabilityIndex) toolAvailable(name string) bool {
	if idx == nil {
		return true
	}

	return !idx.disabledTools[name] && !idx.excludedTools[name]
}

func (idx *availabilityIndex) mcpAvailable(name string) bool {
	if idx == nil {
		return true
	}

	return !idx.disabledMCPs[name] && !idx.excludedMCPs[name]
}

func (idx *availabilityIndex) toolDisabledBy(name string) api.DisabledReason {
	if idx == nil {
		return ""
	}

	switch {
	case idx.disabledTools[name]:
		return api.DisabledByManifest
	case idx.excludedTools[name]:
		return api.DisabledByWorkspacePolicy
	default:
		return ""
	}
}

func (idx *availabilityIndex) mcpDisabledBy(name string) api.DisabledReason {
	if idx == nil {
		return ""
	}

	switch {
	case idx.disabledMCPs[name]:
		return api.DisabledByManifest
	case idx.excludedMCPs[name]:
		return api.DisabledByWorkspacePolicy
	default:
		return ""
	}
}

// matchResourcePattern mirrors WARP's unexported policy matcher: a pattern is
// tried against the resource's short, namespace-qualified, and fully qualified
// identities with path.Match semantics. Keep in sync with warp.matchResourcePattern.
func matchResourcePattern(pattern, shortName, nsName, qualifiedName string) bool {
	if m, _ := path.Match(pattern, shortName); m {
		return true
	}

	if m, _ := path.Match(pattern, nsName); m {
		return true
	}

	if m, _ := path.Match(pattern, qualifiedName); m {
		return true
	}

	return false
}

// resourceIdentities returns the three identities WARP policy patterns match.
func resourceIdentities(res warp.Resource) (string, string, string) {
	short := res.GetName()
	return short, res.GetNamespace() + "/" + short, res.QualifiedName()
}

// toolPolicyExcluded reports whether a workspace tools policy denies a resource
// by name: an include allowlist that does not match, or an exclude pattern that
// does. Annotation-based actions (dangerous/openWorld/readOnly) are the
// permission gate's concern and are deliberately not evaluated here.
func toolPolicyExcluded(policy *warp.ToolPolicies, res warp.Resource) bool {
	if policy == nil {
		return false
	}
	short, nsName, qualified := resourceIdentities(res)

	if len(policy.Include) > 0 {
		matched := false

		for _, pat := range policy.Include {
			if matchResourcePattern(pat, short, nsName, qualified) {
				matched = true
				break
			}
		}

		if !matched {
			return true
		}
	}

	for _, pat := range policy.Exclude {
		if matchResourcePattern(pat, short, nsName, qualified) {
			return true
		}
	}

	return false
}

// mcpFilterExcluded mirrors WARP's MCP identity filter: "*" always matches
// (path.Match's star never crosses a namespace separator), then include and
// exclude patterns run against the server's three identities.
func mcpFilterExcluded(filter *warp.ResourceFilter, res warp.Resource) bool {
	if filter == nil {
		return false
	}
	short, nsName, qualified := resourceIdentities(res)

	matchesAny := func(patterns []string) bool {
		for _, pat := range patterns {
			if pat == "*" || matchResourcePattern(pat, short, nsName, qualified) {
				return true
			}
		}

		return false
	}
	if len(filter.Include) > 0 && !matchesAny(filter.Include) {
		return true
	}

	if len(filter.Exclude) > 0 && matchesAny(filter.Exclude) {
		return true
	}

	return false
}

// buildAvailability computes the disabled/excluded decision table for one
// rebuild from the raw (disabled-inclusive) tool and MCP listings plus the
// workspace's WORKSPACE.md policies.
func buildAvailability(policies *warp.Policies, tools []*warp.Tool, mcps []*warp.MCP) *availabilityIndex {
	idx := &availabilityIndex{
		disabledTools: make(map[string]bool),
		excludedTools: make(map[string]bool),
		disabledMCPs:  make(map[string]bool),
		excludedMCPs:  make(map[string]bool),
	}
	var toolPolicy *warp.ToolPolicies
	var mcpFilter *warp.ResourceFilter

	if policies != nil {
		toolPolicy = policies.Tools
		mcpFilter = policies.MCPs
	}

	serverByName := make(map[string]*warp.MCP, len(mcps))
	for _, m := range mcps {
		if m == nil {
			continue
		}

		serverByName[m.Metadata.Name] = m
		if !m.Spec.IsEnabled() {
			idx.disabledMCPs[m.Metadata.Name] = true
		}

		if mcpFilterExcluded(mcpFilter, m) {
			idx.excludedMCPs[m.Metadata.Name] = true
		}
	}

	for _, t := range tools {
		if t == nil {
			continue
		}

		name := t.Metadata.Name
		if !t.Spec.IsEnabled() {
			idx.disabledTools[name] = true
		}

		if toolPolicyExcluded(toolPolicy, t) {
			idx.excludedTools[name] = true
		}
		// A tool discovered from an MCP server rides that server's availability:
		// a disabled or excluded server exposes zero tools.
		if serverName, _, ok := warp.ParseMCPToolName(name); ok {
			if server, found := serverByName[serverName]; found {
				if !server.Spec.IsEnabled() {
					idx.disabledTools[name] = true
				}

				if mcpFilterExcluded(mcpFilter, server) {
					idx.excludedTools[name] = true
				}
			}
		}
	}

	return idx
}

// explicitlyNamedAgentTools returns the tool names an agent lists outright in
// spec.tools.
func (c *Catalog) explicitlyNamedAgentTools(resolved *warp.ResolvedAgent) map[string]bool {
	names := make(map[string]bool)
	if resolved == nil || resolved.Agent == nil {
		return names
	}

	for _, entry := range resolved.Agent.Spec.Tools {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		names[entry] = true
	}

	return names
}

// MaxRecommendedEagerTools is the recommended maximum number of eager tools an
// agent should load on the first request. Agents resolving to more than this
// many eager tools emit a diagnostic advising the user to reduce spec.tools and
// rely on deferred loading via tool_search.
const MaxRecommendedEagerTools = 20

// builtinToolReadMCPResource names the built-in tool that reads a resource from an
// MCP server. It is conditional: it costs context only when the workspace actually
// has a readable MCP resource, so the catalog owns its activation.
const builtinToolReadMCPResource = "read_mcp_resource"

// ToolPartition splits an agent's effective tools into eager tools (loaded on
// the first request with DeferLoading: false) and deferred tools (discoverable
// via tool_search with DeferLoading: true).
type ToolPartition struct {
	Eager    []string
	Deferred []string
}

// PartitionAgentTools computes the eager/deferred tool partition for a resolved
// agent. When resolved is nil (agentless workspace), every effective tool is
// eager and nothing is deferred.
//
// Eager tools come from resolved.Tools (WARP-resolved from agent.spec.tools and
// filtered by workspace and agent policies), excluding MCP tools — which are
// deferred by default because they are discovered at runtime and can be numerous —
// unless the agent names one outright in spec.tools, and excluding conditional
// built-in tools whose preconditions aren't met (invoke_agent/manage_agents when
// the agent has no subagents, load_skill when it has no skills, read_mcp_resource
// when no server exposes a permitted resource). tool_search is
// eager only when explicitly listed.
//
// Deferred tools are every effective tool not already eager, not tool_search or
// a conditional built-in whose precondition isn't met, and passing the agent's
// policy ceiling (resolved.ToolAction != ToolPolicyDeny).
func (c *Catalog) PartitionAgentTools(resolved *warp.ResolvedAgent) ToolPartition {
	if resolved == nil {
		return ToolPartition{Eager: c.ToolNames()}
	}

	hasSubagents := len(resolved.Subagents) > 0
	hasSkills := len(resolved.Skills) > 0
	hasConditionalRules := c.HasConditionalRules(resolved)
	hasMCPResources := c.HasAllowedMCPResources()

	eagerSet := make(map[string]bool)
	var eager []string

	explicitlyNamed := c.explicitlyNamedAgentTools(resolved)
	for _, t := range resolved.Tools {
		name := t.Metadata.Name
		if !c.IsToolAvailable(name) {
			continue
		}
		// MCP tools are discovered at runtime and can be numerous, so they stay
		// deferred unless the agent names one outright in spec.tools.
		if _, _, isMCP := warp.ParseMCPToolName(name); isMCP && !explicitlyNamed[name] {
			continue
		}

		if (name == "invoke_agent" || name == "manage_agents") && !hasSubagents {
			continue
		}

		if name == "load_skill" && !hasSkills {
			continue
		}

		if name == "load_rule" && !hasConditionalRules {
			continue
		}

		if name == builtinToolReadMCPResource && !hasMCPResources {
			continue
		}

		if eagerSet[name] {
			continue
		}
		eagerSet[name] = true
		eager = append(eager, name)
	}

	// load_rule is always active (eager) when the agent has conditional rules,
	// even if a custom agent omitted it from spec.tools, unless it is explicitly
	// denied by the workspace or agent tool policy ceiling.
	if hasConditionalRules && !eagerSet["load_rule"] {
		if wt, ok := c.GetTool("load_rule"); ok && resolved.ToolAction(wt) != warp.ToolPolicyDeny {
			eagerSet["load_rule"] = true
			eager = append(eager, "load_rule")
		}
	}

	// read_mcp_resource is likewise always active once the workspace actually has a
	// readable MCP resource, since an agent author cannot know at authoring time
	// whether the servers it talks to expose resources.
	if hasMCPResources && !eagerSet[builtinToolReadMCPResource] {
		if wt, ok := c.GetTool(builtinToolReadMCPResource); ok && resolved.ToolAction(wt) != warp.ToolPolicyDeny {
			eagerSet[builtinToolReadMCPResource] = true
			eager = append(eager, builtinToolReadMCPResource)
		}
	}

	if !c.IsToolAvailable("tool_search") {
		return ToolPartition{Eager: eager}
	}

	var deferred []string

	for _, t := range c.Tools() {
		name := t.Metadata.Name
		if eagerSet[name] {
			continue
		}

		if name == "tool_search" {
			continue
		}

		if (name == "invoke_agent" || name == "manage_agents") && !hasSubagents {
			continue
		}

		if name == "load_skill" && !hasSkills {
			continue
		}
		// load_rule and read_mcp_resource are never deferred: each is either eager
		// (when its precondition is met) or omitted entirely (when it isn't). A
		// tool_search lookup for a tool that depends on a live MCP connection would
		// otherwise surface something that may not be callable.
		if name == "load_rule" || name == builtinToolReadMCPResource {
			continue
		}

		if resolved.ToolAction(t) == warp.ToolPolicyDeny {
			continue
		}
		deferred = append(deferred, name)
	}

	return ToolPartition{Eager: eager, Deferred: deferred}
}

// ToolStatuses classifies every effective tool for a resolved agent as eager,
// deferred, denied, or inactive, sharing the partition's decision rules so an
// interactive tool browser can report what the agent can actually reach.
//
// A nil resolved (agentless workspace) makes every effective tool eager,
// mirroring [Catalog.PartitionAgentTools]. tool_search is eager whenever any
// tool is deferred (the session auto-activates it) unless a policy denies it.
// Tools that are neither eager nor deferred are denied when the workspace or
// agent policy ceiling blocks them, and inactive otherwise (conditional
// built-ins whose preconditions are unmet, for example).
func (c *Catalog) ToolStatuses(resolved *warp.ResolvedAgent) map[string]api.ToolStatus {
	idx := c.availability()
	// Classify over the full snapshot superset so a disabled tool reports
	// [Disabled] instead of falling through to inactive/denied.
	snaps := c.ToolSnapshots()
	statuses := make(map[string]api.ToolStatus, len(snaps))
	// Policy-prohibited MCP tools are not in the effective list, so classify them
	// directly; they are blocked regardless of the agent's own policy.
	denied := c.DeniedMCPToolSnapshots()
	var available []*warp.Tool

	for _, snap := range snaps {
		if !idx.toolAvailable(snap.Name) {
			statuses[snap.Name] = api.ToolStatusDisabled
			continue
		}
		available = append(available, snap.Def)
	}

	if resolved == nil {
		for _, t := range available {
			statuses[t.Metadata.Name] = api.ToolStatusEager
		}

		for _, snap := range denied {
			statuses[snap.Name] = api.ToolStatusDenied
		}

		return statuses
	}

	partition := c.PartitionAgentTools(resolved)
	for _, name := range partition.Eager {
		statuses[name] = api.ToolStatusEager
	}

	for _, name := range partition.Deferred {
		statuses[name] = api.ToolStatusDeferred
	}

	hasDeferred := len(partition.Deferred) > 0

	for _, t := range available {
		name := t.Metadata.Name
		if _, ok := statuses[name]; ok {
			continue
		}

		switch {
		case name == "tool_search" && hasDeferred && resolved.ToolAction(t) != warp.ToolPolicyDeny:
			statuses[name] = api.ToolStatusEager
		case resolved.ToolAction(t) == warp.ToolPolicyDeny:
			statuses[name] = api.ToolStatusDenied
		default:
			statuses[name] = api.ToolStatusInactive
		}
	}

	for _, snap := range denied {
		statuses[snap.Name] = api.ToolStatusDenied
	}

	return statuses
}

// MaxListedMCPToolsPerServer caps how many deferred tool names are listed for a
// single MCP server in the system prompt's <deferred_tools> directory.
const MaxListedMCPToolsPerServer = 15

// DeferredToolSummary describes a non-MCP deferred tool for system prompt discovery.
type DeferredToolSummary struct {
	Name        string
	Description string
}

// DeferredMCPSummary describes an MCP server and its deferred tools for system
// prompt discovery.
type DeferredMCPSummary struct {
	Name        string
	Prefix      string // "<name>__*"
	Description string
	Tools       []string
	ExtraCount  int
}

// DeferredToolsCatalog groups deferred custom/built-in tools and MCP servers.
type DeferredToolsCatalog struct {
	Tools      []DeferredToolSummary
	MCPServers []DeferredMCPSummary
}

// oneLine returns the first non-empty line of s, trimmed.
func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}

	return strings.TrimSpace(s)
}

// oneLineDescription returns a single-line trimmed description for a tool.
func oneLineDescription(wt *warp.Tool) string {
	if wt == nil {
		return ""
	}

	return oneLine(wt.Metadata.Description)
}

// mcpDescription looks up a deferred MCP server's one-line description from the
// resolved agent's MCP resources.
func (c *Catalog) mcpDescription(resolved *warp.ResolvedAgent, serverName string) string {
	if resolved == nil {
		return ""
	}

	for _, m := range resolved.MCPs {
		if m != nil && m.Metadata.Name == serverName {
			return oneLine(m.Metadata.Description)
		}
	}

	return ""
}

// BuildDeferredToolsCatalog groups a resolved agent's deferred tools into a
// compact directory of custom/built-in tools and MCP servers for the system
// prompt. It returns nil when the agent has no deferred tools.
func (c *Catalog) BuildDeferredToolsCatalog(resolved *warp.ResolvedAgent) *DeferredToolsCatalog {
	partition := c.PartitionAgentTools(resolved)
	if len(partition.Deferred) == 0 {
		return nil
	}

	cat := &DeferredToolsCatalog{}

	// Preserve deterministic MCP server order and accumulate their tools.
	var serverOrder []string
	serverMap := make(map[string]*DeferredMCPSummary)

	for _, name := range partition.Deferred {
		serverName, shortToolName, isMCP := warp.ParseMCPToolName(name)
		if isMCP {
			srv, ok := serverMap[serverName]
			if !ok {
				srv = &DeferredMCPSummary{
					Name:        serverName,
					Prefix:      serverName + "__*",
					Description: c.mcpDescription(resolved, serverName),
				}
				serverMap[serverName] = srv
				serverOrder = append(serverOrder, serverName)
			}

			if len(srv.Tools) < MaxListedMCPToolsPerServer {
				srv.Tools = append(srv.Tools, shortToolName)
			} else {
				srv.ExtraCount++
			}

			continue
		}

		wt, _ := c.GetTool(name)
		cat.Tools = append(cat.Tools, DeferredToolSummary{
			Name:        name,
			Description: oneLineDescription(wt),
		})
	}

	for _, name := range serverOrder {
		cat.MCPServers = append(cat.MCPServers, *serverMap[name])
	}

	if len(cat.Tools) == 0 && len(cat.MCPServers) == 0 {
		return nil
	}

	return cat
}

// AgentRenderGlobals returns the template globals for rendering an agent's system
// prompt: a HasTool predicate over the agent's eager tools (including tool_search
// when the agent has deferred tools) and a compact DeferredTools directory for the
// tool_search section.
func (c *Catalog) AgentRenderGlobals(resolved *warp.ResolvedAgent) map[string]any {
	partition := c.PartitionAgentTools(resolved)

	eagerSet := make(map[string]bool, len(partition.Eager)+1)
	for _, name := range partition.Eager {
		eagerSet[strings.ToLower(name)] = true
	}

	if len(partition.Deferred) > 0 {
		eagerSet["tool_search"] = true
	}
	hasTool := func(toolName string) bool {
		return eagerSet[strings.ToLower(strings.TrimSpace(toolName))]
	}

	return map[string]any{
		"Environment":      c.RuntimeEnv(),
		"Attribution":      c.Attribution(),
		"HasTool":          hasTool,
		"DeferredTools":    c.BuildDeferredToolsCatalog(resolved),
		"ConditionalRules": c.ConditionalTemplateRules(resolved),
	}
}

// mcpServerForTool reports the MCP server a tool was discovered from, or nil when
// the tool is a regular manifest tool. MCP tools are materialized as
// "<server>__<tool>", so a tool is attributed to a server only when a server with
// that name exists and produced exactly this tool name.
func (c *Catalog) mcpServerForTool(t *warp.Tool) *warp.MCP {
	if t == nil {
		return nil
	}

	serverName, rawName, ok := warp.ParseMCPToolName(t.Metadata.Name)
	if !ok {
		return nil
	}

	res, ok := c.resolveByKind(warp.KindMCP, serverName)
	if !ok {
		return nil
	}

	server, ok := res.(*warp.MCP)
	if !ok || server == nil {
		return nil
	}

	if server.ToolName(rawName) != t.Metadata.Name {
		return nil
	}

	return server
}

// MCPServerForTool reports the MCP server a tool was discovered from, or nil when
// the tool is a regular manifest tool. It is the exported form of the attribution
// used to give MCP tools their scope label, so a tool container can register MCP
// tools without duplicating the naming rules.
func (c *Catalog) MCPServerForTool(t *warp.Tool) *warp.MCP {
	return c.mcpServerForTool(t)
}

// availability returns the tool/MCP decision table of the current snapshot.
// A nil index (a catalog that was never populated) treats everything available.
func (c *Catalog) availability() *availabilityIndex {
	return c.snapshot().availability
}

// IsToolAvailable reports whether a tool can reach an agent in this workspace:
// its manifest (and, for MCP tools, its parent server) is enabled and neither
// is excluded by the workspace's WORKSPACE.md policies. Disabled tools remain
// in listings so /tools can present and re-enable them.
func (c *Catalog) IsToolAvailable(name string) bool {
	return c.availability().toolAvailable(name)
}

// IsMCPServerAvailable reports whether an MCP server may connect in this
// workspace: its manifest is enabled and the workspace's WORKSPACE.md policies
// do not exclude it.
func (c *Catalog) IsMCPServerAvailable(name string) bool {
	return c.availability().mcpAvailable(name)
}
