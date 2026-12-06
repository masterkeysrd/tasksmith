package permissions

import (
	"fmt"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

// maxPerPartUncovered is the largest number of uncovered programs that still
// get one choice each; four or more collapse into a single whole-command
// prompt so a long pipeline does not become a form.
const maxPerPartUncovered = 3

const partIDPrefix = "p"

// splitPrompt shapes the human prompt of a partially covered compound shell
// command around the programs no allow rule covers yet.
type splitPrompt struct {
	parts    []api.PermissionPart
	perPart  bool
	patterns []string
}

// splitPrompt breaks a shell plan into its programs. It reports false, leaving
// the whole-command prompt in place, when the plan is not a fully understood
// compound: dangerous combinations (splitting would hide the risk), unparsable
// or opaque scripts (eval, "sh -c", dynamic command names), plans the safety
// classifier already flagged unsafe (a covered program may be the reason),
// single-program scripts, and plans with nothing left uncovered.
func (m *planMatcher) splitPrompt(allowRules []string, grantTool string) (splitPrompt, bool) {
	if !m.shell || m.script.Opaque || m.script.Dangerous {
		return splitPrompt{}, false
	}

	if m.plan.Safety == api.SafetyUnsafe && !m.plan.BypassSandbox {
		return splitPrompt{}, false
	}

	unique := uniqueParticles(m.script.Particles)
	if len(unique) < 2 {
		return splitPrompt{}, false
	}

	patterns, wildcard := m.applicablePatterns(allowRules)
	if wildcard {
		return splitPrompt{}, false
	}

	var (
		out       splitPrompt
		uncovered int
	)

	for i, particle := range unique {
		part := api.PermissionPart{
			ID:      fmt.Sprintf("%s%d", partIDPrefix, i+1),
			Command: particle.Text,
			Covered: matchesAnyPattern(patterns, particle.Text),
		}

		if !part.Covered {
			uncovered++

			if particle.Grantable {
				part.GrantPatterns = grantRulesFor(grantTool, particle.Grant)
			}

			for _, pattern := range part.GrantPatterns {
				if !slices.Contains(out.patterns, pattern) {
					out.patterns = append(out.patterns, pattern)
				}
			}
		}

		out.parts = append(out.parts, part)
	}

	if uncovered == 0 {
		return splitPrompt{}, false
	}

	out.perPart = uncovered <= maxPerPartUncovered
	if !out.perPart {
		out.patterns = nil
	}

	return out, true
}

func uniqueParticles(in []shellguard.Particle) []shellguard.Particle {
	seen := make(map[string]bool, len(in))
	out := make([]shellguard.Particle, 0, len(in))

	for _, particle := range in {
		if seen[particle.Text] {
			continue
		}

		seen[particle.Text] = true

		out = append(out, particle)
	}

	return out
}

// ValidatePartDecision checks a decision's per-part choices against the pending
// request before anything is recorded or persisted. A decision without parts is
// the whole-command form and is always structurally valid; a decision with
// parts must answer exactly the uncovered parts of a per-part request, each with
// a known choice and, for a persistent grant, one of that part's own patterns.
func ValidatePartDecision(req *api.PermissionRequest, decision api.PermissionDecision) error {
	_, err := resolvePartDecision(req, decision)

	return err
}

type partGrant struct {
	command string
	scope   api.PermissionScope
	rule    string
}

type resolvedPartDecision struct {
	rejected []string
	grants   []partGrant
}

func resolvePartDecision(req *api.PermissionRequest, decision api.PermissionDecision) (resolvedPartDecision, error) {
	var out resolvedPartDecision

	if decision.Kind == api.DecisionReject {
		if req != nil {
			byID := make(map[string]api.PermissionPart, len(req.Parts))
			for _, part := range req.Parts {
				byID[part.ID] = part
			}

			for _, choice := range decision.Parts {
				if choice.Kind == api.DecisionReject {
					if part, ok := byID[choice.PartID]; ok {
						out.rejected = append(out.rejected, part.Command)
					}
				}
			}
		}

		return out, nil
	}

	if len(decision.Parts) == 0 {
		return out, nil
	}

	if req == nil || !req.PerPart {
		return out, fmt.Errorf("%w: the request has no per-part choices", ErrInvalidDecision)
	}

	if decision.Kind != api.DecisionAllowOnce {
		return out, fmt.Errorf(
			"%w: a per-part decision must use kind %q or %q, got %q",
			ErrInvalidDecision,
			api.DecisionAllowOnce,
			api.DecisionReject,
			decision.Kind,
		)
	}

	uncovered := make(map[string]api.PermissionPart, len(req.Parts))

	for _, part := range req.Parts {
		if !part.Covered {
			uncovered[part.ID] = part
		}
	}

	answered := make(map[string]bool, len(decision.Parts))

	for _, choice := range decision.Parts {
		part, ok := uncovered[choice.PartID]
		if !ok {
			return out, fmt.Errorf("%w: unknown or covered part %q", ErrInvalidDecision, choice.PartID)
		}

		if answered[choice.PartID] {
			return out, fmt.Errorf("%w: part %q answered twice", ErrInvalidDecision, choice.PartID)
		}

		answered[choice.PartID] = true

		switch choice.Kind {
		case api.DecisionAllowOnce:
		case api.DecisionReject:
			out.rejected = append(out.rejected, part.Command)
		case api.DecisionAllowSession:
			grant, err := resolvePartGrant(part, choice)
			if err != nil {
				return out, err
			}

			out.grants = append(out.grants, grant)
		default:
			return out, fmt.Errorf(
				"%w: part %q has unsupported kind %q",
				ErrInvalidDecision,
				choice.PartID,
				choice.Kind,
			)
		}
	}

	if len(answered) != len(uncovered) {
		return out, fmt.Errorf(
			"%w: %d of %d uncovered parts answered",
			ErrInvalidDecision,
			len(answered),
			len(uncovered),
		)
	}

	return out, nil
}

func resolvePartGrant(part api.PermissionPart, choice api.PermissionPartDecision) (partGrant, error) {
	rule := strings.TrimSpace(choice.GrantPattern)

	switch {
	case len(part.GrantPatterns) == 0:
		return partGrant{}, fmt.Errorf("%w: part %q has no pattern to grant", ErrInvalidDecision, part.ID)
	case rule == "":
		rule = part.GrantPatterns[0]
	case !slices.Contains(part.GrantPatterns, rule):
		return partGrant{}, fmt.Errorf(
			"%w: pattern %q is not one of part %q's patterns",
			ErrInvalidDecision,
			rule,
			part.ID,
		)
	}

	scope := api.PermissionScope(strings.TrimSpace(string(choice.Scope)))
	if scope == "" {
		scope = api.ScopeSession
	}

	switch scope {
	case api.ScopeSession, api.ScopeProject, api.ScopeGlobal:
	default:
		return partGrant{}, fmt.Errorf("%w: %w: %q", ErrInvalidDecision, ErrInvalidScope, choice.Scope)
	}

	return partGrant{command: part.Command, scope: scope, rule: rule}, nil
}

// applyPartDecisions enforces a per-part decision: any rejected part rejects the
// whole call and persists nothing; otherwise each explicitly chosen session or
// workspace grant persists that part's own rule, and allow-once rows persist
// nothing.
func (s *sessionManager) applyPartDecisions(req *api.PermissionRequest, decision api.PermissionDecision) error {
	resolved, err := resolvePartDecision(req, decision)
	if err != nil {
		return fmt.Errorf("%w: %w", tools.ErrPermissionDenied, err)
	}

	feedback := strings.TrimSpace(decision.Feedback)

	if decision.Kind == api.DecisionReject || len(resolved.rejected) > 0 {
		detail := feedback
		if detail == "" && len(resolved.rejected) > 0 {
			detail = "rejected: " + strings.Join(resolved.rejected, "; ")
		}

		if detail == "" {
			return tools.ErrPermissionDenied
		}

		return fmt.Errorf("%w: %s", tools.ErrPermissionDenied, detail)
	}

	for _, grant := range resolved.grants {
		if err := s.grant(grant.scope, grant.rule); err != nil {
			return err
		}
	}

	return nil
}
