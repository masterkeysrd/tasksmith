package command

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// Sources snapshots the registered commands as headless autocomplete sources.
func (r *Registry) Sources() []autocomplete.Source {
	commands := r.List()
	var commandCandidates, skillCandidates []autocomplete.Candidate
	sources := []autocomplete.Source{{
		Name:      "commands",
		Trigger:   "/",
		StartOnly: true,
	}, {
		Name:        "files",
		Trigger:     "@",
		Passthrough: true,
		Complete:    r.completeFiles,
	}, {
		Name:     "rules",
		Trigger:  "@rule:",
		Complete: r.completeRules,
	}, {
		Name:     "skills",
		Trigger:  "@skill:",
		Complete: r.completeSkills,
	}, {
		// MCP prompts and resources are invoked by reference, so their trigger
		// includes the leading character and candidates insert only the body.
		Name:     "mcp-prompts",
		Trigger:  "/mcp:",
		Complete: r.completeMCPPrompts,
	}, {
		Name:     "mcp-resources",
		Trigger:  "@mcp:",
		Complete: r.completeMCPResources,
	}}

	for _, cmd := range commands {
		keys := []string{cmd.Name}

		seen := map[string]bool{cmd.Name: true}
		for _, alias := range cmd.Aliases {
			key := normalizeCommandKey(alias)
			if key != "" && !seen[key] {
				keys = append(keys, key)
				seen[key] = true
			}
		}

		candidate := autocomplete.Candidate{
			Value:       cmd.Name,
			Label:       cmd.Usage,
			Description: cmd.Description,
			Aliases:     keys[1:],
			Data:        cmd,
		}
		if cmd.Complete != nil {
			candidate.InsertText = cmd.Name + " "
		}

		if cmd.skill {
			skillCandidates = append(skillCandidates, candidate)
		} else {
			commandCandidates = append(commandCandidates, candidate)
		}

		if cmd.Complete == nil {
			continue
		}

		for _, key := range keys {
			sources = append(sources, autocomplete.Source{
				Name:      "commands:" + key,
				Trigger:   "/" + key + " ",
				StartOnly: true,
				Greedy:    cmd.CompleteGreedy,
				Match:     cmd.CompleteMatch,
				Complete:  cmd.Complete,
				Priority:  cmd.CompletePriority,
			})
		}
	}

	// The /mcp subcommands take a server name as their second argument, which the
	// command's own "/mcp " trigger cannot reach, so they register their own.
	sources = append(sources, r.mcpServerNameSources()...)

	for _, name := range []string{"workspace", "ws"} {
		for _, sub := range []string{"reload", "refresh"} {
			sources = append(sources, autocomplete.Source{
				Name: "commands:" + name + "-" + sub, Trigger: "/" + name + " " + sub + " ",
				StartOnly: true, Complete: autocomplete.Static(workspaceForceFlags...),
			})
		}
	}

	candidates := make([]autocomplete.Candidate, 0, len(commands))
	for i := 0; i < len(commandCandidates) || i < len(skillCandidates); i++ {
		if i < len(commandCandidates) {
			candidates = append(candidates, commandCandidates[i])
		}

		if i < len(skillCandidates) {
			candidates = append(candidates, skillCandidates[i])
		}
	}
	sources[0].Complete = autocomplete.Static(candidates...)

	return sources
}

func completeModes(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	options := modeOptionsWithActive("")

	candidates := make([]autocomplete.Candidate, len(options))
	for i, opt := range options {
		candidates[i] = autocomplete.Candidate{
			Value:       opt.Value,
			Label:       opt.Label,
			Description: opt.Description,
			Data:        api.PermissionMode(opt.Value),
		}
	}

	return candidates, nil
}

func (r *Registry) completeModels(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c := r.ctrl.Client()
	if c == nil {
		return nil, nil
	}

	models, err := c.ListModels(ctx)
	if err != nil {
		return nil, err
	}

	candidates := make([]autocomplete.Candidate, 0, len(models))
	aliasOwners := make(map[string]int)

	for _, m := range models {
		if !m.Capabilities.SupportsCompletion() {
			continue
		}

		label := m.ID
		if m.Label != "" {
			label = m.Label
		} else if m.Name != "" {
			label = m.Name
		}

		aliases := modelAliasRefs(m.Aliases)
		for _, alias := range aliases {
			key := strings.ToLower(alias)
			if owner, exists := aliasOwners[key]; exists && owner != len(candidates) {
				aliasOwners[key] = -1
			} else {
				aliasOwners[key] = len(candidates)
			}
		}
		candidates = append(candidates, autocomplete.Candidate{
			Value:       m.ID,
			Label:       label,
			Description: m.Provider,
			Aliases:     aliases,
		})
	}

	for i := range candidates {
		candidates[i].Aliases = slices.DeleteFunc(candidates[i].Aliases, func(alias string) bool {
			return aliasOwners[strings.ToLower(alias)] != i
		})
	}

	return candidates, nil
}

func (r *Registry) completeAgents(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c := r.ctrl.Client()
	if c == nil {
		return nil, nil
	}

	agents, err := c.ListAgents(ctx)
	if err != nil {
		return nil, err
	}

	candidates := make([]autocomplete.Candidate, len(agents))
	for i, a := range agents {
		candidates[i] = autocomplete.Candidate{
			Value:       a.Name,
			Label:       a.Name,
			Description: agentDescription(a),
		}
	}

	return candidates, nil
}

// completeRules suggests workspace rules for the @rule: attachment trigger,
// inserting @rule:<name> so the agent auto-injects the rule's instructions.
func (r *Registry) completeRules(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c := r.ctrl.Client()
	if c == nil {
		return nil, nil
	}

	rules, err := c.ListRules(ctx)
	if err != nil {
		return nil, err
	}

	candidates := make([]autocomplete.Candidate, 0, len(rules))
	for _, r := range rules {
		candidates = append(candidates, autocomplete.Candidate{
			Value:       r.Name,
			Label:       r.Name,
			Description: cmp.Or(r.Description, r.Scope),
			InsertText:  r.Name + " ",
			Data:        r,
		})
	}

	return candidates, nil
}

// completeSkills suggests workspace skills for the @skill: attachment trigger,
// inserting @skill:<name> so the agent auto-injects the skill's instructions.
func (r *Registry) completeSkills(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c := r.ctrl.Client()
	if c == nil {
		return nil, nil
	}

	skills, err := c.ListSkills(ctx)
	if err != nil {
		return nil, err
	}

	candidates := make([]autocomplete.Candidate, 0, len(skills))
	for _, sk := range skills {
		candidates = append(candidates, autocomplete.Candidate{
			Value:       sk.Name,
			Label:       sk.Name,
			Description: cmp.Or(sk.Description, sk.Scope),
			InsertText:  sk.Name + " ",
			Data:        sk,
		})
	}

	return candidates, nil
}

// completeFiles suggests workspace files and directories for the @ attachment trigger.
func (r *Registry) completeFiles(ctx context.Context, req autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	c := r.ctrl.Client()
	if c == nil {
		return nil, nil
	}

	var sessionID string
	if sessState := r.ctrl.Session.Get(); sessState.Session != nil {
		sessionID = sessState.Session.ID
	}

	query := strings.TrimPrefix(req.Query, "file:")
	query = strings.Trim(query, "\"'")

	files, err := c.ListWorkspaceFiles(ctx, api.ListFilesRequest{
		Query:     query,
		SessionID: sessionID,
		Limit:     50,
	})
	if err != nil {
		return nil, nil
	}

	candidates := make([]autocomplete.Candidate, 0, len(files))
	for _, f := range files {
		label := f.Name
		if f.IsDir {
			label = strings.TrimSuffix(label, "/") + "/"
		}

		if !f.Allowed {
			label += " [Prohibited]"
		}

		desc := f.Dir
		if f.Recent {
			if desc != "" {
				desc += " · recent"
			} else {
				desc = "· recent"
			}
		}

		short := f.ShortPath
		if short == "" {
			short = f.Path
			if f.IsDir && !strings.HasSuffix(short, "/") {
				short += "/"
			}
		}

		candidates = append(candidates, autocomplete.Candidate{
			Value:       f.Path,
			Label:       label,
			Description: desc,
			InsertText:  autocomplete.Quote(short) + " ",
			Data:        f,
		})
	}

	return candidates, nil
}

func (r *Registry) completeEffort(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	model, err := r.ctrl.CurrentThinkingModel(ctx)
	if err != nil {
		return nil, nil
	}
	var candidates []autocomplete.Candidate

	for _, capability := range model.Thinking {
		if capability.Type == "effort" {
			for _, value := range capability.Values {
				candidates = append(
					candidates,
					autocomplete.Candidate{Value: value.Value, Label: value.Value, Description: value.Description},
				)
			}
			candidates = append(candidates, autocomplete.Candidate{Value: "default", Label: "default"})
		}
	}

	return candidates, nil
}

// completeThinking offers the thinking strategies the active model declares, so
// an adaptive-only model does not suggest on/off and vice versa.
func (r *Registry) completeThinking(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	model, err := newThinkingModel(r.ctrl, ctx)
	if err != nil {
		return nil, nil
	}

	var candidates []autocomplete.Candidate
	if _, ok := model.capability("toggle"); ok {
		candidates = append(candidates,
			autocomplete.Candidate{Value: "on", Label: "on", Description: "Enable thinking"},
			autocomplete.Candidate{Value: "off", Label: "off", Description: "Disable thinking"},
		)
	}

	if _, ok := model.capability("adaptive"); ok {
		candidates = append(
			candidates,
			autocomplete.Candidate{Value: "adaptive", Label: "adaptive", Description: "Let the model decide"},
		)
	}

	return append(candidates, autocomplete.Candidate{Value: "default", Label: "default"}), nil
}

func completeThemes(ctx context.Context, _ autocomplete.Request) ([]autocomplete.Candidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	themes := theme.List()

	candidates := make([]autocomplete.Candidate, len(themes))
	for i, name := range themes {
		candidates[i] = autocomplete.Candidate{
			Value: name,
			Label: name,
		}
	}

	return candidates, nil
}
