package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/tokenizer"
	"github.com/masterkeysrd/warp"
)

var (
	reProjectContext = regexp.MustCompile(`(?s)<project_context\b[^>]*>.*?</project_context>`)
	reSkillsSection  = regexp.MustCompile(
		`(?s)<skills_and_specialized_knowledge\b[^>]*>.*?</skills_and_specialized_knowledge>`,
	)
	reRulesSection = regexp.MustCompile(`(?s)<rules_and_guidelines\b[^>]*>.*?</rules_and_guidelines>`)
	reSubagentsSec = regexp.MustCompile(`(?s)<subagents_and_delegation\b[^>]*>.*?</subagents_and_delegation>`)
)

// Refresh re-materializes every snapshot store from the current registry state.
// It exists for registry mutations that happen after the catalog was built, such
// as an MCP server's discovered tools being registered at runtime, so tool lists,
// agent partitions, and token counts reflect what the registry now holds. Readers
// keep seeing a consistent point-in-time view because each store and the
// precomputed state are published atomically.
func (c *Catalog) Refresh() error {
	if c == nil {
		return errors.New("workspace: catalog is nil")
	}
	c.populate()

	return nil
}

// populate rebuilds every snapshot store from the registry. It computes into a
// scratch state and publishes immutable copies, so a refresh racing a reader
// exposes either the complete previous state or the complete new one, never a mix.
func (c *Catalog) populate() {
	if c.registry == nil {
		return
	}

	resolver := c.resolver()
	if resolver == nil {
		return
	}

	c.populateMu.Lock()
	defer c.populateMu.Unlock()
	st := &catalogState{toolTokens: make(map[string]int)}

	// 0. Workspace prompt tokens pre-computed once
	if wsSpec := c.registry.WorkspaceSpec(); wsSpec != nil {
		wsPrompt, _ := wsSpec.Render(&warp.WorkspaceRenderOptions{})
		st.workspaceTokens = tokenizer.Estimate(wsPrompt)
	}

	// 1. Tools and MCP servers. Disabled manifests (spec.enabled: false) are
	// listed so /tools and /mcp can render them as [Disabled] and offer
	// re-enabling; availability itself is decided by the per-rebuild index
	// below, which Tools()/ToolNames()/MCPs()/the partition all consult.
	var toolsList []*warp.Tool

	rawTools := resolver.ListResources(warp.QueryOptions{
		Kinds:           []warp.Kind{warp.KindTool},
		Effective:       true,
		IncludeDisabled: true,
	})
	for _, r := range rawTools {
		if t, ok := r.(*warp.Tool); ok {
			toolsList = append(toolsList, t)
		}
	}
	var mcpDefs []*warp.MCP

	rawMCPs := resolver.ListResources(warp.QueryOptions{
		Kinds:           []warp.Kind{warp.KindMCP},
		Effective:       true,
		IncludeDisabled: true,
	})
	for _, r := range rawMCPs {
		if m, ok := r.(*warp.MCP); ok {
			mcpDefs = append(mcpDefs, m)
		}
	}
	st.availability = buildAvailability(c.Policies(), toolsList, mcpDefs)

	toolSnapshots := make([]ToolSnapshot, 0, len(toolsList))
	for _, t := range toolsList {
		snapshot := c.newToolSnapshot(t)
		snapshot.Enabled = st.availability.toolAvailable(snapshot.Name)

		snapshot.DisabledBy = st.availability.toolDisabledBy(snapshot.Name)
		if !snapshot.Enabled {
			snapshot.Status = api.ToolStatusDisabled
		}
		st.toolTokens[snapshot.Name] = snapshot.Tokens
		toolSnapshots = append(toolSnapshots, snapshot)
	}
	c.tools.Replace(toolSnapshots...)

	// 2. Providers
	var provList []*warp.ModelProvider

	rawProviders := resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindModelProvider},
		Effective: true,
	})
	for _, r := range rawProviders {
		if mp, ok := r.(*warp.ModelProvider); ok {
			provList = append(provList, mp)
		}
	}
	c.providers.Replace(provList...)

	// 3. Commands
	var cmdList []CommandSnapshot

	rawCommands := resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindCommand},
		Effective: true,
	})
	for _, r := range rawCommands {
		if cmd, ok := r.(*warp.Command); ok {
			cmdList = append(cmdList, CommandSnapshot{
				Command: api.Command{
					Name:         cmd.Metadata.Name,
					DisplayName:  cmd.Metadata.DisplayName,
					Description:  cmd.Metadata.Description,
					Agent:        cmd.Spec.Agent,
					Context:      string(cmd.Spec.Context),
					ArgumentHint: cmd.Spec.ArgumentHint,
					Arguments:    ToAPIArguments(cmd.Spec.Arguments),
					Models:       slices.Clone(cmd.Spec.Models),
					Tools:        slices.Clone(cmd.Spec.Tools),
					Skills:       slices.Clone(cmd.Spec.Skills),
					Rules:        slices.Clone(cmd.Spec.Rules),
					Namespace:    cmd.Namespace,
				},
				Def: cmd,
			})
		}
	}
	c.commands.Replace(cmdList...)

	// 4. Skills
	var skillList []SkillSnapshot

	rawSkills := resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindSkill},
		Effective: true,
	})
	for _, r := range rawSkills {
		if sk, ok := r.(*warp.Skill); ok {
			scopeNamespace := c.ScopeNamespace(sk.BaseResource)
			skillList = append(skillList, SkillSnapshot{
				Skill: api.Skill{
					Name:         sk.Metadata.Name,
					DisplayName:  sk.Metadata.DisplayName,
					Description:  sk.Metadata.Description,
					UseWhen:      sk.Spec.UseWhen,
					Keywords:     slices.Clone(sk.Spec.Keywords),
					ArgumentHint: sk.Spec.ArgumentHint,
					Arguments:    ToAPIArguments(sk.Spec.Arguments),
					Tools:        slices.Clone(sk.Spec.Tools),
					Namespace:    scopeNamespace,
					Scope:        FormatSkillScope(scopeNamespace),
					Instructions: sk.Spec.Instructions,
					Tokens:       tokenizer.Estimate(strings.TrimSpace(sk.Spec.Instructions)),
				},
				Def: sk,
			})
		}
	}
	c.skills.Replace(skillList...)

	// 5. Rules
	var ruleList []RuleSnapshot

	rawRules := resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindRule},
		Effective: true,
	})
	for _, r := range rawRules {
		if rl, ok := r.(*warp.Rule); ok {
			scopeNamespace := c.ScopeNamespace(rl.BaseResource)
			// triggers.decision is not yet supported; surface a non-fatal
			// diagnostic so the user knows the condition is ignored.
			if strings.TrimSpace(rl.Spec.Triggers.Decision) != "" {
				st.validationWarnings = append(
					st.validationWarnings,
					fmt.Sprintf(
						"Rule %q specifies unsupported triggers.decision %q; decision triggers are ignored",
						rl.Metadata.Name,
						rl.Spec.Triggers.Decision,
					),
				)
			}
			ruleList = append(ruleList, RuleSnapshot{
				Rule: api.Rule{
					Name:        rl.Metadata.Name,
					DisplayName: rl.Metadata.DisplayName,
					Description: rl.Metadata.Description,
					Priority:    rl.Spec.Priority,
					Triggers: api.RuleTriggers{
						Always:   rl.Spec.Triggers.Always,
						Globs:    slices.Clone(rl.Spec.Triggers.Globs),
						UseWhen:  rl.Spec.Triggers.UseWhen,
						Keywords: slices.Clone(rl.Spec.Triggers.Keywords),
						Decision: rl.Spec.Triggers.Decision,
						Tools:    slices.Clone(rl.Spec.Triggers.Tools),
					},
					Namespace:    scopeNamespace,
					Scope:        FormatSkillScope(scopeNamespace),
					Path:         rl.GetPath(),
					Instructions: rl.Spec.Instructions,
					Tokens:       tokenizer.Estimate(strings.TrimSpace(rl.Spec.Instructions)),
				},
				Def: rl,
			})
		}
	}
	c.rules.Replace(ruleList...)

	view := &Catalog{
		registry:  c.registry,
		cwd:       c.cwd,
		rootDir:   c.rootDir,
		agents:    c.agents,
		skills:    c.skills,
		commands:  c.commands,
		rules:     c.rules,
		tools:     c.tools,
		mcps:      c.mcps,
		providers: c.providers,
	}
	view.state.Store(st)
	view.mcpResources.Store(c.mcpResources.Load())

	// 6. Agents
	var agentList []AgentSnapshot

	rawAgents := resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindAgent},
		Effective: true,
	})
	for _, r := range rawAgents {
		if ag, ok := r.(*warp.Agent); ok {
			baseAgent, resolved, _ := c.resolveWarpAgent(ag.Metadata.Name)
			if baseAgent == nil {
				baseAgent = ag
			}
			ctxBreakdown := view.calculateAgentContext(baseAgent, resolved)
			// Emit a diagnostic when the agent loads more than the recommended
			// number of eager tools on the first request.
			if partition := view.PartitionAgentTools(resolved); len(partition.Eager) > MaxRecommendedEagerTools {
				st.validationWarnings = append(
					st.validationWarnings,
					fmt.Sprintf(
						"Agent %q loads %d tools on the first request (recommended maximum is %d); consider "+
							"reducing spec.tools to use deferred loading",
						baseAgent.Metadata.Name,
						len(partition.Eager),
						MaxRecommendedEagerTools,
					),
				)
			}
			agentList = append(agentList, AgentSnapshot{
				Agent: api.Agent{
					Name:        baseAgent.Metadata.Name,
					DisplayName: baseAgent.Metadata.DisplayName,
					Description: baseAgent.Metadata.Description,
					Triggers:    slices.Clone(baseAgent.Spec.Triggers),
					Models:      slices.Clone(baseAgent.Spec.Models),
					Thinking:    ParseThinking(baseAgent.Spec.Thinking),
					Context:     ctxBreakdown,
				},
				Def:      baseAgent,
				Resolved: resolved,
			})
		}
	}
	c.agents.Replace(agentList...)

	// 7. MCP server snapshots, from the same disabled-inclusive listing as the
	// availability index. The store keeps unavailable servers so /mcp can
	// render them as [Disabled] and re-enable them; MCPs() (the spawn list
	// behind MCPDefinitions()) filters through the index instead.
	mcpList := make([]MCPSnapshot, 0, len(mcpDefs))
	for _, m := range mcpDefs {
		snap := c.newMCPSnapshot(m)
		snap.Enabled = st.availability.mcpAvailable(snap.Name)
		snap.DisabledBy = st.availability.mcpDisabledBy(snap.Name)
		mcpList = append(mcpList, snap)
	}
	c.mcps.Replace(mcpList...)

	// 8. Registry validation: surface cross-reference and structural issues
	// (missing defaultAgent/defaultProvider, invalid modelAliases, bad
	// policies.tools, dangling resource references) as non-fatal diagnostic
	// warnings so workspace.Open stays resilient to typos in WORKSPACE.md or
	// .agents/ instead of crashing.
	if err := c.registry.Validate(); err != nil {
		if valErr, ok := errors.AsType[*warp.ValidationError](err); ok && len(valErr.Issues) > 0 {
			for _, issue := range valErr.Issues {
				if isToleratedSystemTierIssue(issue) {
					continue
				}

				if msg := strings.TrimSpace(issue.Error()); msg != "" {
					st.validationWarnings = append(st.validationWarnings, msg)
				}
			}
		} else {
			st.validationWarnings = append(st.validationWarnings, err.Error())
		}
	}

	c.state.Store(st)
}

// isToleratedSystemTierIssue reports whether issue is an unresolvable-model-ref
// diagnostic on a built-in system resource. For system agents, a missing tier
// alias ("@fast", "@balanced", "@smart", "@flagship") is tolerated; for the
// built-in permission-reviewer Decision, any alias-resolution failure on its
// spec.models references is tolerated (an unmatched "@permission-reviewer"
// alias, or "@default"/"@fast" in workspaces without decision models or tier
// aliases). Both cases intentionally fall back to subsequent spec.models
// entries — the permission reviewer degrades to a local defer with a warning
// instead of surfacing spurious startup noise — while user-authored resources
// keep strict validation.
func isToleratedSystemTierIssue(issue warp.ValidationIssue) bool {
	if issue.Namespace != warp.NamespaceSystem || issue.Field != "spec.models" {
		return false
	}

	switch issue.Kind {
	case warp.KindAgent:
		if issue.QualifiedName == "system/Agent/code-reviewer" &&
			strings.HasSuffix(issue.Message, `unknown model alias "@code-reviewer"`) {
			return true
		}

		for _, tier := range TierAliases {
			if strings.HasSuffix(issue.Message, fmt.Sprintf("unknown model alias %q", tier)) {
				return true
			}
		}
	case warp.KindDecision:
		if !strings.HasSuffix(issue.QualifiedName, "/"+PermissionReviewerDecisionName) {
			return false
		}

		return strings.Contains(issue.Message, "unknown model alias") ||
			strings.Contains(issue.Message, "cannot resolve @default") ||
			strings.Contains(issue.Message, "has no default or decision model for @default")
	}

	return false
}

// SetDeniedMCPTools records the tools discovered on one MCP server that
// spec.policies prohibits, replacing any previously recorded set for that server.
// They stay out of the effective tool list so they can never be called, while
// still appearing in tool listings as blocked by policy.
func (c *Catalog) SetDeniedMCPTools(def *warp.MCP, raw []*warp.Tool) {
	if def == nil || strings.TrimSpace(def.Metadata.Name) == "" {
		return
	}
	serverName := def.Metadata.Name

	snaps := make([]ToolSnapshot, 0, len(raw))
	for _, t := range raw {
		if t == nil {
			continue
		}
		snap := c.newToolSnapshot(t)
		// A discovered raw tool carries no namespace of its own, so report the
		// namespace of the server that exposed it.
		if ns := def.GetNamespace(); ns != "" {
			snap.Namespace = ns
		}
		snap.Status = api.ToolStatusDenied
		snaps = append(snaps, snap)
	}

	c.deniedMu.Lock()
	defer c.deniedMu.Unlock()

	if c.deniedKeys == nil {
		c.deniedKeys = make(map[string][]string)
	}

	for _, name := range c.deniedKeys[serverName] {
		c.denied.Delete(name)
	}

	if len(snaps) == 0 {
		delete(c.deniedKeys, serverName)
		return
	}

	keys := make([]string, 0, len(snaps))
	for _, snap := range snaps {
		keys = append(keys, snap.Name)
	}
	slices.Sort(keys)
	c.denied.Save(snaps...)
	c.deniedKeys[serverName] = keys
}

// DeniedMCPToolSnapshots returns the discovered MCP tools that policy prohibits,
// sorted by name.
func (c *Catalog) DeniedMCPToolSnapshots() []ToolSnapshot {
	snaps := c.denied.Snapshot().All()
	snaps = slices.DeleteFunc(snaps, func(s ToolSnapshot) bool {
		server, _, ok := warp.ParseMCPToolName(s.Name)
		return ok && !c.IsMCPServerAvailable(server)
	})
	slices.SortFunc(snaps, func(a, b ToolSnapshot) int { return strings.Compare(a.Name, b.Name) })

	return snaps
}

// SetMCPResourceProbe installs the predicate that decides whether the
// resource-reading built-in tool is worth loading. Passing nil clears it, which
// makes the tool inactive. The probe is consulted on every rebuild, because MCP
// resources appear only once a server has connected in the background.
func (c *Catalog) SetMCPResourceProbe(probe func() bool) {
	if probe == nil {
		c.mcpResources.Store(nil)
		return
	}
	c.mcpResources.Store(&probe)
}

// HasAllowedMCPResources reports whether the workspace's MCP runtime exposes a
// policy-permitted MCP resource. With no runtime probe installed it reports false,
// so a workspace without an MCP runtime never loads the resource-reading tool.
func (c *Catalog) HasAllowedMCPResources() bool {
	probe := c.mcpResources.Load()
	if probe == nil || *probe == nil {
		return false
	}

	return (*probe)()
}

func (c *Catalog) calculateAgentContext(ag *warp.Agent, resolved *warp.ResolvedAgent) api.ContextBreakdown {
	state := c.snapshot()
	contextFiles := state.workspaceTokens

	if ag == nil {
		return api.ContextBreakdown{ContextFiles: contextFiles}
	}

	globals := c.AgentRenderGlobals(resolved)
	agentPrompt, _ := ag.Render(&warp.AgentRenderOptions{
		Workspace: c.WorkspaceSpec(),
		Project:   c.Project(),
		Resolved:  resolved,
		Globals:   globals,
	})

	var skills, subagents, rules int

	projMatches := reProjectContext.FindAllString(agentPrompt, -1)
	for _, m := range projMatches {
		contextFiles += tokenizer.Estimate(m)
	}
	agentPrompt = reProjectContext.ReplaceAllString(agentPrompt, "")

	skillMatches := reSkillsSection.FindAllString(agentPrompt, -1)
	for _, m := range skillMatches {
		skills += tokenizer.Estimate(m)
	}
	agentPrompt = reSkillsSection.ReplaceAllString(agentPrompt, "")

	ruleMatches := reRulesSection.FindAllString(agentPrompt, -1)
	for _, m := range ruleMatches {
		rules += tokenizer.Estimate(m)
	}
	agentPrompt = reRulesSection.ReplaceAllString(agentPrompt, "")

	subagentMatches := reSubagentsSec.FindAllString(agentPrompt, -1)
	for _, m := range subagentMatches {
		subagents += tokenizer.Estimate(m)
	}
	agentPrompt = reSubagentsSec.ReplaceAllString(agentPrompt, "")

	systemPrompt := tokenizer.Estimate(strings.TrimSpace(agentPrompt))

	var systemTools, customTools, mcpTools int
	// Only eager tools are sent in the initial prompt; deferred tools are
	// discovered via tool_search and excluded from the static breakdown.
	partition := c.PartitionAgentTools(resolved)

	eagerSet := make(map[string]bool, len(partition.Eager)+1)
	for _, name := range partition.Eager {
		eagerSet[name] = true
	}
	// tool_search is auto-activated when the agent has deferred tools, so its
	// token cost belongs in the eager system-tools breakdown.
	if len(partition.Deferred) > 0 {
		eagerSet["tool_search"] = true
	}

	toolsList := c.Tools()
	for _, t := range toolsList {
		if resolved != nil && !eagerSet[t.Metadata.Name] {
			continue
		}

		toolTokens, ok := state.toolTokens[t.Metadata.Name]
		if !ok {
			toolTokens = tokenizer.Estimate(t.Metadata.Name) +
				tokenizer.Estimate(t.Metadata.Description) +
				tokenizer.Estimate(t.Spec.Instructions)
			if len(t.Spec.InputSchema) > 0 {
				if data, err := json.Marshal(t.Spec.InputSchema); err == nil {
					toolTokens += tokenizer.Estimate(string(data))
				}
			}
		}

		// MCP tools carry the namespace of the manifest that declares the server,
		// so membership is decided by the server name embedded in the tool name.
		if c.mcpServerForTool(t) != nil {
			mcpTools += toolTokens
			continue
		}

		ns := strings.ToLower(t.Namespace)
		if ns == warp.NamespaceSystem || ns == "system" || ns == "" {
			systemTools += toolTokens
		} else {
			customTools += toolTokens
		}
	}

	return api.ContextBreakdown{
		SystemPrompt: systemPrompt,
		ContextFiles: contextFiles,
		SystemTools:  systemTools,
		CustomTools:  customTools,
		MCPTools:     mcpTools,
		Skills:       skills,
		Subagents:    subagents,
		Rules:        rules,
	}
}

// newToolSnapshot materializes the API presentation of an effective tool,
// including its scope label, safety annotations, JSON schemas, and the token
// cost of the catalog entry it contributes to an agent's context.
func (c *Catalog) newToolSnapshot(t *warp.Tool) ToolSnapshot {
	scopeNamespace := c.ScopeNamespace(t.BaseResource)

	toolTokens := tokenizer.Estimate(t.Metadata.Name) +
		tokenizer.Estimate(t.Metadata.Description) +
		tokenizer.Estimate(t.Spec.Instructions)
	if len(t.Spec.InputSchema) > 0 {
		if data, err := json.Marshal(t.Spec.InputSchema); err == nil {
			toolTokens += tokenizer.Estimate(string(data))
		}
	}

	scope := FormatSkillScope(scopeNamespace)
	if server := c.mcpServerForTool(t); server != nil {
		scope = "MCP (" + server.Metadata.Name + ")"
	}

	tool := api.Tool{
		Name:         t.Metadata.Name,
		DisplayName:  t.Metadata.DisplayName,
		Description:  t.Metadata.Description,
		Namespace:    scopeNamespace,
		Scope:        scope,
		Command:      slices.Clone(t.Spec.Command),
		InputSchema:  maps.Clone(t.Spec.InputSchema),
		OutputSchema: maps.Clone(t.Spec.OutputSchema),
		Tokens:       toolTokens,
		// populate() overwrites this with the availability index verdict; the
		// default serves the resolveByKind fallback, which only ever resolves
		// enabled manifests.
		Enabled: true,
	}
	if t.Spec.Annotations != nil {
		tool.Annotations = api.ToolAnnotation{
			IsOpenWorld:  t.Spec.Annotations.IsOpenWorld,
			IsDangerous:  t.Spec.Annotations.IsDangerous,
			IsReadOnly:   t.Spec.Annotations.IsReadOnly,
			IsIdempotent: t.Spec.Annotations.IsIdempotent,
			UserHint:     t.Spec.Annotations.UserHint,
		}
	}

	return ToolSnapshot{Tool: tool, Def: t}
}

// newMCPSnapshot materializes the API presentation of an effective MCP server
// from what its manifest declares: scope, transport, rendered command or
// endpoint, and authentication scheme. Live connection state and discovered
// tools, prompts, and resources are overlaid by the workspace's MCPService.
func (c *Catalog) newMCPSnapshot(m *warp.MCP) MCPSnapshot {
	if m == nil {
		return MCPSnapshot{}
	}
	scopeNamespace := c.ScopeNamespace(m.BaseResource)

	transport := strings.TrimSpace(string(m.Spec.Type))
	if transport == "" {
		transport = string(warp.MCPTransportStdio)
	}

	server := api.MCPServer{
		Name:        m.Metadata.Name,
		DisplayName: m.Metadata.DisplayName,
		Description: m.Metadata.Description,
		Namespace:   scopeNamespace,
		Scope:       FormatSkillScope(scopeNamespace),
		Path:        m.GetPath(),
		Transport:   transport,
		Command:     slices.Clone(m.Spec.Command),
		Endpoint:    m.Spec.Endpoint,
		Status:      api.MCPStatusDisconnected,
		// populate() overwrites this with the availability index verdict; the
		// default serves the resolveByKind fallback, which only ever resolves
		// enabled manifests.
		Enabled: true,
	}
	if m.Spec.Auth != nil {
		server.AuthType = strings.TrimSpace(m.Spec.Auth.Type)
	}

	return MCPSnapshot{MCPServer: server, Def: m}
}
