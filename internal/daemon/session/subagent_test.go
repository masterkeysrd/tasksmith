package session_test

import (
	"context"
	"errors"
	"iter"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func TestToAPISessionSubagents(t *testing.T) {
	ctx := context.Background()
	cfg := sessionConfig(t)

	parent, err := session.New(ctx, cfg)
	if err != nil {
		t.Fatalf("New parent failed: %v", err)
	}
	defer closeTestResource(t, parent)

	cfg.Parent = parent

	child, err := session.New(ctx, cfg)
	if err != nil {
		t.Fatalf("New child failed: %v", err)
	}
	parent.AddChild(child)

	apiParent := session.ToAPISession(parent)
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

type reclaimSandbox struct {
	stateSandbox
	reclaimed int
}

func (s *reclaimSandbox) ReleaseIdle() error {
	s.reclaimed++
	return nil
}

func TestReclaimIdleSubagents(t *testing.T) {
	cfg := sessionConfig(t)
	parent := openSession(t, cfg)
	childSandbox := &reclaimSandbox{}
	cfg.Sandbox = childSandbox
	cfg.Parent = parent

	child, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	parent.AddChild(child)
	cutoff := time.Now().Add(time.Minute)
	child.Running = true
	parent.ReclaimIdleSubagents(cutoff)
	child.Running = false
	child.State.Tasks = []api.Task{{Status: api.TaskStatusRunning}}
	parent.ReclaimIdleSubagents(cutoff)

	if childSandbox.reclaimed != 0 {
		t.Fatal("reclaimed sandbox while busy")
	}
	child.State.Tasks = nil
	parent.ReclaimIdleSubagents(cutoff)

	if childSandbox.reclaimed != 1 {
		t.Fatal("did not reclaim idle sandbox")
	}

	agents := session.ToAPISession(parent).Subagents
	if len(agents) != 1 || agents[0].ID != child.ID {
		t.Fatalf("lost subagent after reclamation: %v", agents)
	}
}

func TestReclaimIdleSubagentsDuringRefresh(t *testing.T) {
	childWorkDir := t.TempDir()
	cfg := sessionConfig(t)
	cfg.Catalog = quotaTestCatalog(t, cfg.Workspace)
	parent := openSession(t, cfg)
	cfg.Parent = parent
	cfg.WorkDir = childWorkDir

	sbx, err := sandbox.New(sandbox.Config{WorkDir: cfg.WorkDir, Mode: sandbox.ModeLocal})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sbx.Close() })
	cfg.Sandbox = sbx

	child, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	parent.AddChild(child)

	child.Std, err = std.New(std.Config{
		Sandbox: sbx,
		Tracker: cfg.Journal,
		Logger:  cfg.Logger,
	})
	if err != nil {
		t.Fatal(err)
	}

	getIndex := func() *std.FileIndex {
		t.Helper()

		idx, err := child.GetFileIndex()
		if err != nil || idx == nil {
			t.Fatalf("GetFileIndex() = %p, %v", idx, err)
		}

		return idx
	}
	cutoff := time.Now().Add(time.Hour)
	first := getIndex()
	parent.ReclaimIdleSubagents(cutoff)

	if getIndex() == first {
		t.Fatal("idle sweep retained the child's file index")
	}

	stop := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)

		for {
			select {
			case <-stop:
				return
			default:
				parent.ReclaimIdleSubagents(cutoff)
				runtime.Gosched()
			}
		}
	}()

	defer func() {
		close(stop)
		<-done
	}()

	for range 32 {
		child.Refresh(t.Context())
		getIndex()
	}
}

func TestUpdateActivityFromThoughtAndGenerating(t *testing.T) {
	cases := []struct {
		parentID   string
		thought    string
		generating string
	}{
		{parentID: "", thought: "", generating: "Generating"},
		{parentID: "parent", thought: "Inspecting store schema...", generating: "Generating"},
	}

	for _, tc := range cases {
		cfg := sessionConfig(t)
		cfg.ParentID = tc.parentID

		var s *session.Session
		var thought, generating string

		cfg.Harness = scriptedHarness{stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
			return func(yield func(any, error) bool) {
				thinkChunk := &message.AssistantChunk{
					Content: message.Content{
						&message.ThinkingBlock{Thinking: "Inspecting store schema.\nSecond line of thought"},
					},
				}
				if !yield(thinkChunk, nil) {
					return
				}

				thought = s.Clone().Activity

				textChunk := &message.AssistantChunk{
					Content: message.Content{&message.TextBlock{Text: "response"}},
				}
				if !yield(textChunk, nil) {
					return
				}

				generating = s.Clone().Activity
				yield(harness.Completed{}, nil)
			}
		}}
		s = openSession(t, cfg)

		if err := s.Send(t.Context(), api.SendRequest{Content: "start"}); err != nil {
			t.Fatal(err)
		}

		if err := s.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}

		if thought != tc.thought || generating != tc.generating {
			t.Errorf("activity = %q, %q, want %q, %q", thought, generating, tc.thought, tc.generating)
		}
	}
}

type waitingProvider struct{ llm.Provider }

func (waitingProvider) Name() string                              { return "fake" }
func (waitingProvider) ListProfiles() []profile.Profile           { return nil }
func (waitingProvider) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }
func (waitingProvider) Stream(ctx context.Context, _ *llm.Request) (llm.StreamResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type childGateway struct{ session.Gateway }

func (childGateway) LLM(_ context.Context, m models.Model, c llm.ModelConfig) (*llm.Model, error) {
	return llm.NewModel(waitingProvider{}, string(m.ID), &c)
}
func modelParent(t *testing.T, ws workspace.View, cat *models.Catalog, model string) *session.Session {
	t.Helper()

	cfg := sessionConfig(t)
	cfg.DB = childSessionDB(t)
	cfg.WorkDir = t.TempDir()
	cfg.Workspace = ws
	cfg.Catalog = func() session.ModelCatalog { return cat }
	cfg.Session.Model = model
	cfg.Gateway = func() session.Gateway { return childGateway{} }
	cfg.Harness = scriptedHarness{
		stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
			return func(func(any, error) bool) {}
		},
	}

	return openSession(t, cfg)
}

func invokeModel(t *testing.T, parent *session.Session, agent, model string) (string, error) {
	t.Helper()

	out, err := parent.InvokeSubagent(t.Context(), api.InvokeAgentInput{
		Title:  "Test child",
		Prompt: "test",
		Agent:  agent,
		Model:  model,
	})
	if err != nil {
		return "", err
	}

	for _, child := range parent.Children() {
		if child.ID == out.SessionID {
			return child.Clone().Config.Model, nil
		}
	}
	t.Fatalf("invoked child %s is missing", out.SessionID)

	return "", nil
}

// setupTierTestEnv builds a workspace whose fake provider declares the
// standard tier aliases (@fast, @balanced) plus a project subagent with a
// narrow spec.models allowlist, alongside the built-in explore (@fast,
// @inherit) and general (@inherit, *) subagents.
func modelWorkspace(t *testing.T, providers map[string][]warp.ProviderModel) (catalogWorkspace, *models.Catalog) {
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
	base := newStateWorkspace()
	ws := catalogWorkspace{View: base, catalog: workspace.NewCatalog(reg, base.RootDir(), base.CWD())}

	cat, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatal(err)
	}

	return ws, cat
}

func setupTierTestEnv(t *testing.T) (catalogWorkspace, *models.Catalog) {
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

	parent := modelParent(t, ws, cat, "fake/fake-balanced-model")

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
			got, err := invokeModel(t, parent, tc.agent, tc.requested)
			if tc.wantErr {
				if !errors.Is(err, session.ErrInvalidConfig) {
					t.Fatalf(
						"resolveSubagentModel(%q, %q) err = %v, want session.ErrInvalidConfig",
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

func TestNewValidatesCatalogGetter(t *testing.T) {
	cfg := sessionConfig(t)
	ws, _ := setupTierTestEnv(t)
	cfg.Workspace = ws
	cfg.Session.Model = "fake/fake-fast-model"
	cfg.Catalog = func() session.ModelCatalog { return nil }

	if s, err := session.New(t.Context(), cfg); s != nil || !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "catalog getter returned nil") {
		t.Fatalf("New with nil catalog result = (%v, %v)", s, err)
	}

	cfg.Catalog = nil

	s, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, s)

	if model, _, ok := s.ResolvedModel(); !ok || string(model.ID) != cfg.Session.Model {
		t.Errorf("default catalog resolved (%q, %t), want %q", model.ID, ok, cfg.Session.Model)
	}
}

func TestOpenValidatesCatalogGetter(t *testing.T) {
	cfg := sessionConfig(t)
	ws, _ := setupTierTestEnv(t)
	cfg.Workspace = ws
	cfg.Session.Model = "fake/fake-fast-model"

	s, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, s)

	badCfg := cfg
	badCfg.Catalog = func() session.ModelCatalog { return nil }

	opened, err := session.Open(t.Context(), s, badCfg)
	if opened != nil ||
		!errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "catalog getter returned nil") {
		t.Fatalf("Open with nil catalog result = (%v, %v)", opened, err)
	}
}

func TestResolveSubagentModelInheritRejectedWhenNotAllowed(t *testing.T) {
	ws, cat := setupTierTestEnv(t)

	parent := modelParent(t, ws, cat, "fake/fake-balanced-model")

	if _, err := invokeModel(t, parent, "fastonly", "@inherit"); !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf("@inherit on allowlist without @inherit entry: err = %v, want session.ErrInvalidConfig", err)
	}

	if _, err := invokeModel(t, parent, "fastonly", "@fast"); err != nil {
		t.Fatalf("@fast on fastonly: unexpected err: %v", err)
	}
	// The parent's own model must never widen the allowlist: running the
	// parent on an allowed model does not make disallowed requests legal.
	parent = modelParent(t, ws, cat, "fake/fake-fast-model")
	if _, err := invokeModel(t, parent, "fastonly", "@balanced"); !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf("@balanced on fastonly with parent on allowed model: err = %v, want session.ErrInvalidConfig", err)
	}

	if _, err := invokeModel(t, parent, "explore", "@balanced"); !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf("@balanced on explore with parent on allowed model: err = %v, want session.ErrInvalidConfig", err)
	}

	if _, err := invokeModel(
		t,
		parent,
		"explore",
		"fake/fake-balanced-model",
	); !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf(
			"disallowed provider/model on explore with parent on allowed model: err = %v, want ErrInvalidConfig",
			err,
		)
	}
	parent = modelParent(t, ws, cat, "fake/fake-balanced-model")
	// @inherit as the leading spec.models entry makes the parent's model the
	// default even without an explicit request.
	got, err := invokeModel(t, parent, "inheritfirst", "")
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
func setupMultiTierTestEnv(t *testing.T) (catalogWorkspace, *models.Catalog) {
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

	parent := modelParent(t, ws, cat, "beta/beta-balanced-model")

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
			got, err := invokeModel(t, parent, tc.agent, tc.requested)
			if tc.wantErr {
				if !errors.Is(err, session.ErrInvalidConfig) {
					t.Fatalf(
						"resolveSubagentModel(%q, %q) err = %v, want session.ErrInvalidConfig",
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
// session.ErrInvalidConfig instead of spawning a child bound to a literal "@fast".
func TestResolveSubagentModelUnresolvableAliasRejected(t *testing.T) {
	ws, cat := modelWorkspace(t, map[string][]warp.ProviderModel{"plain": {{ID: "plain-model"}}})
	parent := modelParent(t, ws, cat, "plain/plain-model")

	if _, err := invokeModel(t, parent, "explore", "@fast"); !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf("explicit @fast with no fast alias: err = %v, want session.ErrInvalidConfig", err)
	}
	// With nothing resolvable in the allowlist, the default falls back to the
	// empty string so the child uses workspace defaults, never a literal alias.
	got, err := invokeModel(t, parent, "explore", "")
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
// - unknown/typo model requests return session.ErrInvalidConfig with up to 3 "did you mean" hints.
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
	parent := modelParent(t, ws, cat, "alpha/alpha-fast")

	got, err := invokeModel(t, parent, "general", "")
	if err != nil {
		t.Fatalf("general default: unexpected err: %v", err)
	}

	if got != "alpha/alpha-fast" {
		t.Errorf("general default = %q, want parent model alpha/alpha-fast", got)
	}

	// general accepts arbitrary non-tiered models via "*".
	got, err = invokeModel(t, parent, "general", "ollama/mimo-v2.6")
	if err != nil {
		t.Fatalf("general non-tiered override: unexpected err: %v", err)
	}

	if got != "ollama/mimo-v2.6" {
		t.Errorf("general override = %q, want ollama/mimo-v2.6", got)
	}

	// Provider-scoped glob "ollama/*" accepts matching models and rejects others/negated ones.
	got, err = invokeModel(t, parent, "localcoder", "ollama/qwen3.8")
	if err != nil {
		t.Fatalf("localcoder ollama/qwen3.8: unexpected err: %v", err)
	}

	if got != "ollama/qwen3.8" {
		t.Errorf("localcoder = %q, want ollama/qwen3.8", got)
	}

	if _, err := invokeModel(t, parent, "localcoder", "alpha/alpha-fast"); !errors.Is(err, session.ErrInvalidConfig) {
		t.Errorf("localcoder alpha/alpha-fast err = %v, want session.ErrInvalidConfig", err)
	}

	if _, err := invokeModel(
		t,
		parent,
		"localcoder",
		"ollama/nemotron-3.5",
	); !errors.Is(err, session.ErrInvalidConfig) {
		t.Errorf("localcoder negated model err = %v, want session.ErrInvalidConfig", err)
	}

	// Unknown / typo requests return session.ErrInvalidConfig with "did you mean" hints (<= 3).
	for _, tc := range []struct {
		req      string
		wantHint string
	}{
		{req: "@fas", wantHint: "alpha/alpha-fast"},
		{req: "qwen3", wantHint: "ollama/qwen3.8"},
		{req: "ollam/mimo-v2.6", wantHint: "ollama/mimo-v2.6"},
	} {
		_, err := invokeModel(t, parent, "general", tc.req)
		if !errors.Is(err, session.ErrInvalidConfig) {
			t.Fatalf("resolveSubagentModel(general, %q) err = %v, want session.ErrInvalidConfig", tc.req, err)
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

	cfg := sessionConfig(t)
	cfg.Workspace = ws
	cfg.Catalog = func() session.ModelCatalog { return cat }

	cfg.Session.Model = workspace.ModelAliasInherit
	if _, err := session.New(t.Context(), cfg); !errors.Is(
		err,
		session.ErrInvalidConfig,
	) {
		t.Fatalf("resolveConfig(@inherit) err = %v, want session.ErrInvalidConfig", err)
	}

	if _, _, _, _, err := session.Preview(
		context.Background(),
		ws,
		cat,
		api.SessionConfig{Agent: "main", Model: "@inherit"},
	); !errors.Is(
		err,
		session.ErrInvalidConfig,
	) {
		t.Fatalf("Preview(@inherit) err = %v, want session.ErrInvalidConfig", err)
	}
}
