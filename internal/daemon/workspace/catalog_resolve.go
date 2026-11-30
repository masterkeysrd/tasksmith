package workspace

import (
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/tokenizer"
	"github.com/masterkeysrd/warp"
)

// Resolver returns the effective WARP resolver for this catalog's cwd
// (a project-scoped ScopedRegistry when cwd is inside a project, or the
// root Registry otherwise).
func (c *Catalog) Resolver() warp.Resolver {
	return c.resolver()
}

func (c *Catalog) resolver() warp.Resolver {
	if c.registry == nil {
		return nil
	}

	if proj, ok := c.registry.ProjectFromPath(c.cwd); ok {
		return c.registry.Project(proj.Name)
	}

	return c.registry
}

func (c *Catalog) resolveByKind(kind warp.Kind, name string) (warp.Resource, bool) {
	resolver := c.resolver()
	if resolver == nil || strings.TrimSpace(name) == "" {
		return nil, false
	}

	if strings.Contains(name, "/") {
		if res, ok := resolver.ResolveResource(name); ok && res.GetKind() == kind {
			return res, true
		}
	}

	resources := resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{kind},
		Effective: true,
	})
	for _, r := range resources {
		if r.GetName() == name || r.QualifiedName() == name {
			return r, true
		}
	}

	return nil, false
}

func (c *Catalog) resolveWarpAgent(name string) (*warp.Agent, *warp.ResolvedAgent, bool) {
	res, ok := c.resolveByKind(warp.KindAgent, name)
	if !ok {
		return nil, nil, false
	}

	baseAgent, ok := res.(*warp.Agent)
	if !ok {
		return nil, nil, false
	}

	resolver := c.resolver()
	var resolved *warp.ResolvedAgent
	switch r := resolver.(type) {
	case *warp.ScopedRegistry:
		resolved, _ = r.ResolveAgent(baseAgent.QualifiedName())
	case *warp.Registry:
		resolved, _ = r.ResolveAgent(baseAgent.QualifiedName())
	}

	if resolved != nil && resolved.Agent != nil {
		return resolved.Agent, resolved, true
	}

	return baseAgent, nil, true
}

// Agents returns all effective agent snapshots in scope, sorted by metadata name.
func (c *Catalog) Agents() []AgentSnapshot {
	return c.agents.Snapshot().All()
}

// GetAgent resolves an agent snapshot by name or qualified name.
func (c *Catalog) GetAgent(name string) (AgentSnapshot, bool) {
	if snap, ok := c.agents.Snapshot().Get(name); ok {
		return snap, true
	}

	if strings.Contains(name, "/") {
		for _, s := range c.agents.Snapshot().All() {
			if s.Def != nil && (s.Def.QualifiedName() == name || s.Def.Metadata.Name == name) {
				return s, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindAgent, name); ok {
			if ag, ok := res.(*warp.Agent); ok {
				baseAgent, resolved, _ := c.resolveWarpAgent(ag.QualifiedName())
				if baseAgent == nil {
					baseAgent = ag
				}
				ctxBreakdown := c.calculateAgentContext(baseAgent, resolved)

				return AgentSnapshot{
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
				}, true
			}
		}
	}

	return AgentSnapshot{}, false
}

// ResolveAgent resolves the fully merged agent definition and capabilities for name.
func (c *Catalog) ResolveAgent(name string) (*warp.ResolvedAgent, error) {
	if name == "" {
		name = c.DefaultAgentName()
	}

	snap, ok := c.GetAgent(name)
	if !ok {
		return nil, fmt.Errorf("workspace: agent %q not found", name)
	}

	if snap.Resolved != nil {
		return snap.Resolved, nil
	}

	return &warp.ResolvedAgent{
		Agent: snap.Def,
	}, nil
}

// Skills returns all effective skill snapshots in scope, sorted by metadata name.
func (c *Catalog) Skills() []SkillSnapshot {
	return c.skills.Snapshot().All()
}

// GetSkill resolves a skill snapshot by name or qualified name.
func (c *Catalog) GetSkill(name string) (SkillSnapshot, bool) {
	if snap, ok := c.skills.Snapshot().Get(name); ok {
		return snap, true
	}

	if strings.Contains(name, "/") {
		for _, s := range c.skills.Snapshot().All() {
			if s.Def != nil && s.Def.QualifiedName() == name {
				return s, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindSkill, name); ok {
			if sk, ok := res.(*warp.Skill); ok {
				scopeNamespace := c.ScopeNamespace(sk.BaseResource)

				return SkillSnapshot{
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
				}, true
			}
		}
	}

	return SkillSnapshot{}, false
}

// Rules returns all effective rule snapshots in scope, sorted by metadata name.
func (c *Catalog) Rules() []RuleSnapshot {
	return c.rules.Snapshot().All()
}

// GetRule resolves a rule snapshot by name or qualified name.
func (c *Catalog) GetRule(name string) (RuleSnapshot, bool) {
	if snap, ok := c.rules.Snapshot().Get(name); ok {
		return snap, true
	}

	if strings.Contains(name, "/") {
		for _, s := range c.rules.Snapshot().All() {
			if s.Def != nil && s.Def.QualifiedName() == name {
				return s, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindRule, name); ok {
			if rl, ok := res.(*warp.Rule); ok {
				scopeNamespace := c.ScopeNamespace(rl.BaseResource)

				return RuleSnapshot{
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
				}, true
			}
		}
	}

	return RuleSnapshot{}, false
}

// GetDecision resolves an effective Decision by name or qualified name across
// the standard 4-tier WARP hierarchy (local > workspace > user > system), so a
// workspace-committed .agents/decisions/<name>.decision.md overrides the
// built-in system manifest of the same name.
func (c *Catalog) GetDecision(name string) (DecisionSnapshot, bool) {
	res, ok := c.resolveByKind(warp.KindDecision, name)
	if !ok {
		return DecisionSnapshot{}, false
	}

	dec, ok := res.(*warp.Decision)
	if !ok {
		return DecisionSnapshot{}, false
	}

	return DecisionSnapshot{
		Def:   dec,
		Scope: c.ScopeNamespace(dec.BaseResource),
	}, true
}

// HasConditionalRules reports whether the resolved agent has at least one rule
// that is not unconditionally active (i.e. !triggers.always). Such rules are
// surfaced to the agent via the load_rule tool and the <available_rules>
// discovery directory rather than being statically injected into the system
// prompt. It returns false when resolved is nil or all rules are always-active.
func (c *Catalog) HasConditionalRules(resolved *warp.ResolvedAgent) bool {
	if resolved == nil {
		return false
	}

	for _, rl := range resolved.Rules {
		if !rl.Spec.Triggers.Always {
			return true
		}
	}

	return false
}

// templateRule is the view model exposed to agent templates for a conditional
// (non-always) workspace rule. It carries the rule's trigger fields and its
// rendered instructions so the <available_rules> discovery directory can advise
// the agent on when to load the rule via load_rule.
type templateRule struct {
	Name         string
	Description  string
	UseWhen      string
	Keywords     []string
	Globs        []string
	Tools        []string
	Always       bool
	Priority     int
	Instructions string
}

// ConditionalTemplateRules returns the view models for the resolved agent's
// conditional (non-always) rules, sorted by priority descending then name
// ascending. Always-active rules are excluded because they are statically
// injected into <workspace_rules> instead of being surfaced for on-demand
// loading.
func (c *Catalog) ConditionalTemplateRules(resolved *warp.ResolvedAgent) []templateRule {
	if resolved == nil {
		return nil
	}

	var out []templateRule

	for i := range resolved.Rules {
		rl := &resolved.Rules[i]
		if rl.Spec.Triggers.Always {
			continue
		}

		rendered, err := rl.Render(&warp.RuleRenderOptions{
			Workspace: c.WorkspaceSpec(),
			Project:   c.Project(),
			Agent:     resolved.Agent,
		})
		if err != nil {
			rendered = rl.Spec.Instructions
		}
		out = append(out, templateRule{
			Name:         rl.Metadata.Name,
			Description:  rl.Metadata.Description,
			UseWhen:      rl.Spec.Triggers.UseWhen,
			Keywords:     slices.Clone(rl.Spec.Triggers.Keywords),
			Globs:        slices.Clone(rl.Spec.Triggers.Globs),
			Tools:        slices.Clone(rl.Spec.Triggers.Tools),
			Always:       rl.Spec.Triggers.Always,
			Priority:     rl.Spec.Priority,
			Instructions: rendered,
		})
	}

	slices.SortFunc(out, func(a, b templateRule) int {
		if a.Priority != b.Priority {
			return b.Priority - a.Priority
		}

		if a.Name < b.Name {
			return -1
		}

		if a.Name > b.Name {
			return 1
		}

		return 0
	})

	return out
}

// ToolsForSkill resolves the tools declared by the skill referenced by skillRef
// for the named agent (or the workspace default agent when agentName is empty),
// enforcing both the workspace tool policy ceiling and the agent's full policy
// ceiling (include, exclude, dangerous, openWorld, readOnly). When no agent is
// active (agentless workspace), it resolves the skill's tools against the
// workspace policy ceiling only.
func (c *Catalog) ToolsForSkill(agentName, skillRef string) ([]*warp.Tool, error) {
	if c == nil {
		return nil, fmt.Errorf("catalog: nil catalog")
	}

	resolver := c.resolver()
	if resolver == nil {
		return nil, fmt.Errorf("catalog: no resolver available")
	}

	if agentName == "" {
		agentName = c.DefaultAgentName()
	}

	if agentName != "" {
		if resolved, err := c.ResolveAgent(agentName); err == nil && resolved != nil {
			return resolved.ToolsForSkill(resolver, skillRef)
		}
	}

	switch r := resolver.(type) {
	case *warp.ScopedRegistry:
		return r.ToolsForSkill(skillRef)
	case *warp.Registry:
		return r.ToolsForSkill(skillRef)
	}

	return nil, fmt.Errorf("catalog: resolver does not support ToolsForSkill")
}

// Commands returns all effective command snapshots in scope, sorted by metadata name.
func (c *Catalog) Commands() []CommandSnapshot {
	return c.commands.Snapshot().All()
}

// GetCommand resolves a command snapshot by name or qualified name.
func (c *Catalog) GetCommand(name string) (CommandSnapshot, bool) {
	if snap, ok := c.commands.Snapshot().Get(name); ok {
		return snap, true
	}

	if strings.Contains(name, "/") {
		for _, s := range c.commands.Snapshot().All() {
			if s.Def != nil && s.Def.QualifiedName() == name {
				return s, true
			}
		}

		if res, ok := c.resolveByKind(warp.KindCommand, name); ok {
			if cmd, ok := res.(*warp.Command); ok {
				return CommandSnapshot{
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
				}, true
			}
		}
	}

	return CommandSnapshot{}, false
}

// ResolveCommand resolves the fully merged command for cmdRef for the named
// agent (or the workspace default agent when agentName is empty). It verifies
// command enablement against the agent's spec.commands (unless the command
// declares an explicit spec.agent override) and eagerly resolves its skills,
// rules, and effective tools against the workspace and agent tool policy
// ceilings. When no agent is active (agentless workspace), it delegates to the
// underlying registry's resolver.
func (c *Catalog) ResolveCommand(agentName, cmdRef string) (*warp.ResolvedCommand, error) {
	if c == nil {
		return nil, fmt.Errorf("catalog: nil catalog")
	}

	resolver := c.resolver()
	if resolver == nil {
		return nil, fmt.Errorf("catalog: no resolver available")
	}

	if agentName == "" {
		agentName = c.DefaultAgentName()
	}

	if agentName != "" {
		if resolved, err := c.ResolveAgent(agentName); err == nil && resolved != nil {
			return resolved.ResolveCommand(resolver, cmdRef)
		}
	}

	switch r := resolver.(type) {
	case *warp.ScopedRegistry:
		return r.ResolveCommand(cmdRef)
	case *warp.Registry:
		return r.ResolveCommand(cmdRef)
	}

	return nil, fmt.Errorf("catalog: resolver does not support ResolveCommand")
}

// ResolveModels returns the prioritized list of resolved models for role.
func (c *Catalog) ResolveModels(role warp.ModelRole, explicit ...string) []warp.ResolvedModel {
	resolver := c.resolver()
	if resolver == nil {
		return nil
	}

	return resolver.ResolveModels(role, explicit...)
}

// ResolveModel resolves the highest-priority model reference for role and explicit overrides.
func (c *Catalog) ResolveModel(role warp.ModelRole, explicit ...string) (*warp.ResolvedModel, bool) {
	resolved := c.ResolveModels(role, explicit...)
	if len(resolved) == 0 {
		return nil, false
	}

	return &resolved[0], true
}
