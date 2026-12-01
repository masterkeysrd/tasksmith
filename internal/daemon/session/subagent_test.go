package session

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func TestToAPISessionSubagents(t *testing.T) {
	ctx := context.Background()
	cfg := stateCoordinator(t).cfg

	parent, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("New parent failed: %v", err)
	}
	defer closeTestResource(t, parent)

	cfg.Parent = parent

	child, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("New child failed: %v", err)
	}
	parent.AddChild(child)

	apiParent := ToAPISession(parent)
	if len(apiParent.Subagents) != 1 {
		t.Fatalf("expected 1 subagent in API session, got %d", len(apiParent.Subagents))
	}

	if apiParent.Subagents[0].ID != child.ID {
		t.Errorf("apiParent.Subagents[0].ID = %q, want %q", apiParent.Subagents[0].ID, child.ID)
	}

	if apiParent.Subagents[0].ParentID != parent.ID {
		t.Errorf("apiParent.Subagents[0].ParentID = %q, want %q", apiParent.Subagents[0].ParentID, parent.ID)
	}
}

func TestUpdateActivityFromThoughtAndGenerating(t *testing.T) {
	ctx := context.Background()
	cfg := stateCoordinator(t).cfg

	root, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("New root failed: %v", err)
	}
	defer closeTestResource(t, root)

	// Root session should immediately return without setting Activity
	root.updateActivityFromThought("Thinking about steps...")

	if root.Activity != "" {
		t.Fatalf("expected root session Activity to remain empty, got %q", root.Activity)
	}

	cfg.Parent = root

	child, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("New child failed: %v", err)
	}
	defer closeTestResource(t, child)

	// Only the first line (with ... if multiline) is kept for thought activity
	child.updateActivityFromThought("Inspecting store schema.\nSecond line of thought")
	child.Lock()
	act := child.Activity
	child.Unlock()

	if act != "Inspecting store schema..." {
		t.Fatalf("expected child Activity 'Inspecting store schema...', got %q", act)
	}

	// Transitioning to StatusGenerating sets Activity to "Generating"
	child.setStatus(api.StatusGenerating)
	child.Lock()
	genAct := child.Activity
	child.Unlock()

	if genAct != "Generating" {
		t.Fatalf("expected child Activity 'Generating', got %q", genAct)
	}
}

// setupTierTestEnv builds a workspace whose fake provider declares the
// standard tier aliases (@fast, @balanced) plus a project subagent with a
// narrow spec.models allowlist, alongside the built-in explore (@fast,
// @inherit) and general (@inherit, *) subagents.
func modelWorkspace(t *testing.T, providers map[string][]warp.ProviderModel) (stateWorkspace, *models.Catalog) {
	t.Helper()
	reg := warp.NewRegistry(nil)

	for name, refs := range map[string][]string{
		"explore":       {"@fast", "@inherit"},
		"code-reviewer": {"@code-reviewer", "@smart", "@inherit", "*"},
		"general":       {"@inherit", "*"},
		"localcoder":    {"ollama/*", "!ollama/nemotron-3.5"},
		"fastonly":      {"@fast"},
		"inheritfirst":  {"@inherit", "@fast"},
	} {
		agent := &warp.Agent{
			Kind:       warp.KindAgent,
			APIVersion: warp.APIVersion,
			Metadata:   warp.Metadata{Name: name},
			Namespace:  warp.NamespaceWorkspace,
			Spec:       warp.AgentSpec{Models: refs},
		}
		reg.Set(agent.QualifiedName(), agent)
	}

	for name, entries := range providers {
		prov := &warp.ModelProvider{
			Kind:       warp.KindModelProvider,
			APIVersion: warp.APIVersion,
			Metadata:   warp.Metadata{Name: name},
			Namespace:  warp.NamespaceWorkspace,
			Spec:       warp.ModelProviderSpec{Type: "fake", Models: entries},
		}
		reg.Set(prov.QualifiedName(), prov)
	}
	ws := stateWorkspace{catalog: workspace.NewCatalog(reg, "/workspace", "/workspace")}

	cat, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatal(err)
	}

	return ws, cat
}

func setupTierTestEnv(t *testing.T) (stateWorkspace, *models.Catalog) {
	t.Helper()

	return modelWorkspace(
		t,
		map[string][]warp.ProviderModel{
			"fake": {
				{ID: "fake-fast-model", Aliases: []string{"fast", "smart"}},
				{ID: "fake-balanced-model", Aliases: []string{"balanced"}},
			},
		},
	)
}

func TestResolveSubagentModelTiers(t *testing.T) {
	ws, cat := setupTierTestEnv(t)

	parent := &Session{workspace: ws, catalog: func() ModelCatalog { return cat }}
	parent.Config.Model = "fake/fake-balanced-model"

	tests := []struct {
		name      string
		agent     string
		requested string
		want      string
		wantErr   bool
	}{
		{name: "unassigned review alias falls through to @smart", agent: "code-reviewer", want: "fake/fake-fast-model"},
		{name: "explore defaults to @fast", agent: "explore", want: "fake/fake-fast-model"},
		{
			name:      "explicit @inherit uses parent model",
			agent:     "explore",
			requested: "@inherit",
			want:      "fake/fake-balanced-model",
		},
		{
			name:      "@inherit is case-insensitive",
			agent:     "explore",
			requested: "@INHERIT",
			want:      "fake/fake-balanced-model",
		},
		{name: "alias in allowlist canonicalizes", agent: "explore", requested: "@fast", want: "fake/fake-fast-model"},
		{
			name:      "provider-scoped alias canonicalizes",
			agent:     "explore",
			requested: "fake/@fast",
			want:      "fake/fake-fast-model",
		},
		{
			name:      "canonical id matches allowlist entry",
			agent:     "explore",
			requested: "fake/fake-fast-model",
			want:      "fake/fake-fast-model",
		},
		{name: "tier outside allowlist is rejected", agent: "explore", requested: "@balanced", wantErr: true},
		{
			name:      "general accepts explicit override via wildcard",
			agent:     "general",
			requested: "@fast",
			want:      "fake/fake-fast-model",
		},
		{name: "general defaults to @inherit", agent: "general", want: "fake/fake-balanced-model"},
		{name: "unknown agent defers", agent: "nope", requested: "@whatever", want: "@whatever"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parent.resolveSubagentModel(tc.agent, tc.requested)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidConfig) {
					t.Fatalf(
						"resolveSubagentModel(%q, %q) err = %v, want ErrInvalidConfig",
						tc.agent,
						tc.requested,
						err,
					)
				}

				return
			}

			if err != nil {
				t.Fatalf("resolveSubagentModel(%q, %q) unexpected err: %v", tc.agent, tc.requested, err)
			}

			if got != tc.want {
				t.Fatalf("resolveSubagentModel(%q, %q) = %q, want %q", tc.agent, tc.requested, got, tc.want)
			}
		})
	}

	cfg := Config{Workspace: ws, Gateway: func() gateway.Gateway { return newFakeGateway() }}
	if err := cfg.applyDefaults(); err != nil || cfg.Catalog == nil {
		t.Fatalf("missing catalog getter was not defaulted: %v", err)
	}

	bareParent := &Session{workspace: ws, catalog: func() ModelCatalog { return nil }}
	bareParent.Config.Model = "fake/fake-balanced-model"

	got, err := bareParent.resolveSubagentModel("explore", "@fast")
	if err != nil || got != "fake/fake-fast-model" {
		t.Fatalf("bareParent resolveSubagentModel(@fast) = (%q, %v), want (%q, nil)", got, err, "fake/fake-fast-model")
	}
}

func TestResolveSubagentModelInheritRejectedWhenNotAllowed(t *testing.T) {
	ws, cat := setupTierTestEnv(t)

	parent := &Session{workspace: ws, catalog: func() ModelCatalog { return cat }}
	parent.Config.Model = "fake/fake-balanced-model"

	if _, err := parent.resolveSubagentModel("fastonly", "@inherit"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("@inherit on allowlist without @inherit entry: err = %v, want ErrInvalidConfig", err)
	}

	if _, err := parent.resolveSubagentModel("fastonly", "@fast"); err != nil {
		t.Fatalf("@fast on fastonly: unexpected err: %v", err)
	}
	// The parent's own model must never widen the allowlist: running the
	// parent on an allowed model does not make disallowed requests legal.
	parent.Config.Model = "fake/fake-fast-model"
	if _, err := parent.resolveSubagentModel("fastonly", "@balanced"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("@balanced on fastonly with parent on allowed model: err = %v, want ErrInvalidConfig", err)
	}

	if _, err := parent.resolveSubagentModel("explore", "@balanced"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("@balanced on explore with parent on allowed model: err = %v, want ErrInvalidConfig", err)
	}

	if _, err := parent.resolveSubagentModel("explore", "fake/fake-balanced-model"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf(
			"disallowed provider/model on explore with parent on allowed model: err = %v, want ErrInvalidConfig",
			err,
		)
	}
	parent.Config.Model = "fake/fake-balanced-model"
	// @inherit as the leading spec.models entry makes the parent's model the
	// default even without an explicit request.
	got, err := parent.resolveSubagentModel("inheritfirst", "")
	if err != nil {
		t.Fatalf("inheritfirst default: unexpected err: %v", err)
	}

	if got != "fake/fake-balanced-model" {
		t.Fatalf("inheritfirst default model = %q, want fake/fake-balanced-model", got)
	}
}

// setupMultiTierTestEnv builds a workspace with two providers that both
// declare the standard tier aliases, so a bare "@fast" resolves once per
// provider and provider-scoped references must match allowlist entries across
// both providers.
func setupMultiTierTestEnv(t *testing.T) (stateWorkspace, *models.Catalog) {
	t.Helper()

	return modelWorkspace(t, map[string][]warp.ProviderModel{
		"alpha": {
			{ID: "alpha-fast-model", Aliases: []string{"fast", "code-reviewer"}},
			{ID: "alpha-balanced-model", Aliases: []string{"balanced"}},
		},
		"beta": {
			{ID: "beta-fast-model", Aliases: []string{"fast", "smart"}},
			{ID: "beta-balanced-model", Aliases: []string{"balanced"}},
		},
	})
}

// TestResolveSubagentModelMultiProvider verifies allowlist matching against
// every provider's tier candidates (not just the first resolution), provider
// preference for the parent's provider on defaults, and synchronous rejection
// of references that cannot resolve while the agent restricts spec.models.
func TestResolveSubagentModelMultiProvider(t *testing.T) {
	ws, cat := setupMultiTierTestEnv(t)

	parent := &Session{workspace: ws, catalog: func() ModelCatalog { return cat }}
	parent.Config.Model = "beta/beta-balanced-model"

	tests := []struct {
		name      string
		agent     string
		requested string
		want      string
		wantErr   bool
	}{
		{name: "review alias wins across providers", agent: "code-reviewer", want: "alpha/alpha-fast-model"},
		{name: "default prefers parent provider", agent: "explore", want: "beta/beta-fast-model"},
		{
			name:      "provider-scoped second provider allowed",
			agent:     "explore",
			requested: "beta/@fast",
			want:      "beta/beta-fast-model",
		},
		{
			name:      "second provider canonical id allowed",
			agent:     "explore",
			requested: "beta/beta-fast-model",
			want:      "beta/beta-fast-model",
		},
		{
			name:      "first provider canonical id allowed",
			agent:     "explore",
			requested: "alpha/alpha-fast-model",
			want:      "alpha/alpha-fast-model",
		},
		{
			name:      "parent id allowed when inherit listed",
			agent:     "explore",
			requested: "beta/beta-balanced-model",
			want:      "beta/beta-balanced-model",
		},
		{name: "tier outside allowlist rejected", agent: "explore", requested: "beta/@balanced", wantErr: true},
		{
			name:      "unknown model rejected when restricted",
			agent:     "explore",
			requested: "gamma/gamma-model",
			wantErr:   true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parent.resolveSubagentModel(tc.agent, tc.requested)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidConfig) {
					t.Fatalf(
						"resolveSubagentModel(%q, %q) err = %v, want ErrInvalidConfig",
						tc.agent,
						tc.requested,
						err,
					)
				}

				return
			}

			if err != nil {
				t.Fatalf("resolveSubagentModel(%q, %q) unexpected err: %v", tc.agent, tc.requested, err)
			}

			if got != tc.want {
				t.Fatalf("resolveSubagentModel(%q, %q) = %q, want %q", tc.agent, tc.requested, got, tc.want)
			}
		})
	}
}

// TestResolveSubagentModelUnresolvableAliasRejected verifies that requesting a
// tier alias the workspace cannot resolve fails synchronously with
// ErrInvalidConfig instead of spawning a child bound to a literal "@fast".
func TestResolveSubagentModelUnresolvableAliasRejected(t *testing.T) {
	ws, cat := modelWorkspace(t, map[string][]warp.ProviderModel{"plain": {{ID: "plain-model"}}})
	parent := &Session{workspace: ws, catalog: func() ModelCatalog { return cat }}
	parent.Config.Model = "plain/plain-model"

	if _, err := parent.resolveSubagentModel("explore", "@fast"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("explicit @fast with no fast alias: err = %v, want ErrInvalidConfig", err)
	}
	// With nothing resolvable in the allowlist, the default falls back to the
	// empty string so the child uses workspace defaults, never a literal alias.
	got, err := parent.resolveSubagentModel("explore", "")
	if err != nil {
		t.Fatalf("explore default: unexpected err: %v", err)
	}

	if strings.HasPrefix(got, "@") {
		t.Fatalf("explore default model = %q, want resolvable reference or empty", got)
	}
}

// TestResolveSubagentModelWildcardsAndFuzzyHints verifies:
// - general defaults to @inherit (parent's active model) when model is omitted,
// - general accepts non-tiered models via "*",
// - provider-scoped globs ("ollama/*") permit matching models and reject others,
// - unknown/typo model requests return ErrInvalidConfig with up to 3 "did you mean" hints.
func TestResolveSubagentModelWildcardsAndFuzzyHints(t *testing.T) {
	ws, cat := modelWorkspace(
		t,
		map[string][]warp.ProviderModel{
			"alpha": {
				{ID: "alpha-fast", Aliases: []string{"fast"}},
				{ID: "alpha-balanced", Aliases: []string{"balanced"}},
			},
			"ollama": {{ID: "qwen3.8"}, {ID: "mimo-v2.6"}, {ID: "nemotron-3.5"}},
		},
	)
	parent := &Session{workspace: ws, catalog: func() ModelCatalog { return cat }}
	// Parent is on a non-default model; general must inherit it when model is omitted.
	parent.Config.Model = "alpha/alpha-fast"

	got, err := parent.resolveSubagentModel("general", "")
	if err != nil {
		t.Fatalf("general default: unexpected err: %v", err)
	}

	if got != "alpha/alpha-fast" {
		t.Errorf("general default = %q, want parent model alpha/alpha-fast", got)
	}

	// general accepts arbitrary non-tiered models via "*".
	got, err = parent.resolveSubagentModel("general", "ollama/mimo-v2.6")
	if err != nil {
		t.Fatalf("general non-tiered override: unexpected err: %v", err)
	}

	if got != "ollama/mimo-v2.6" {
		t.Errorf("general override = %q, want ollama/mimo-v2.6", got)
	}

	// Provider-scoped glob "ollama/*" accepts matching models and rejects others/negated ones.
	got, err = parent.resolveSubagentModel("localcoder", "ollama/qwen3.8")
	if err != nil {
		t.Fatalf("localcoder ollama/qwen3.8: unexpected err: %v", err)
	}

	if got != "ollama/qwen3.8" {
		t.Errorf("localcoder = %q, want ollama/qwen3.8", got)
	}

	if _, err := parent.resolveSubagentModel("localcoder", "alpha/alpha-fast"); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("localcoder alpha/alpha-fast err = %v, want ErrInvalidConfig", err)
	}

	if _, err := parent.resolveSubagentModel("localcoder", "ollama/nemotron-3.5"); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("localcoder negated model err = %v, want ErrInvalidConfig", err)
	}

	// Unknown / typo requests return ErrInvalidConfig with "did you mean" hints (<= 3).
	for _, tc := range []struct {
		req      string
		wantHint string
	}{
		{req: "@fas", wantHint: "alpha/alpha-fast"},
		{req: "qwen3", wantHint: "ollama/qwen3.8"},
		{req: "ollam/mimo-v2.6", wantHint: "ollama/mimo-v2.6"},
	} {
		_, err := parent.resolveSubagentModel("general", tc.req)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("resolveSubagentModel(general, %q) err = %v, want ErrInvalidConfig", tc.req, err)
		}

		if !strings.Contains(err.Error(), "did you mean") || !strings.Contains(err.Error(), tc.wantHint) {
			t.Errorf(
				"resolveSubagentModel(general, %q) err = %q, want 'did you mean' with %q",
				tc.req,
				err.Error(),
				tc.wantHint,
			)
		}
	}
}

// TestResolveConfigRejectsInherit verifies a top-level session config cannot
// bind directly to the reserved "@inherit" alias.
func TestResolveConfigRejectsInherit(t *testing.T) {
	ws, cat := setupTierTestEnv(t)

	if _, err := resolveConfig(
		ws,
		cat,
		api.SessionConfig{Agent: "main", Model: workspace.ModelAliasInherit},
	); !errors.Is(
		err,
		ErrInvalidConfig,
	) {
		t.Fatalf("resolveConfig(@inherit) err = %v, want ErrInvalidConfig", err)
	}

	if _, _, _, _, err := Preview(
		context.Background(),
		ws,
		cat,
		api.SessionConfig{Agent: "main", Model: "@inherit"},
	); !errors.Is(
		err,
		ErrInvalidConfig,
	) {
		t.Fatalf("Preview(@inherit) err = %v, want ErrInvalidConfig", err)
	}
}
