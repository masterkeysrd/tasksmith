package models

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/warp"
)

type stubCatalog struct {
	providers []*warp.ModelProvider
}

func (s *stubCatalog) Providers() []*warp.ModelProvider {
	return s.providers
}

func (s *stubCatalog) WorkspaceSpec() *warp.Workspace { return nil }

func (s *stubCatalog) ResolveModels(role warp.ModelRole, explicit ...string) []warp.ResolvedModel {
	if len(explicit) > 0 && explicit[0] != "" {
		return []warp.ResolvedModel{{QualifiedID: explicit[0]}}
	}

	for _, p := range s.providers {
		if def := p.Spec.DefaultModels.ForRole(role); def != "" {
			return []warp.ResolvedModel{{QualifiedID: Normalize(p.Metadata.Name, def).String()}}
		}

		if len(p.Spec.Models) > 0 {
			return []warp.ResolvedModel{{QualifiedID: Normalize(p.Metadata.Name, p.Spec.Models[0].ID).String()}}
		}
	}

	return nil
}

func testCatalogFromProviders(providers ...*warp.ModelProvider) *stubCatalog {
	return &stubCatalog{providers: providers}
}

type fakeBase struct {
	profiles map[ID]profile.Profile
	calls    int
}

func (b *fakeBase) GetProfile(id string) (profile.Profile, bool) {
	b.calls++
	p, ok := b.profiles[ID(id)]

	return p, ok
}

// quotaFakeBase additionally answers the catalog's quota capability check:
// every model under the "pool" provider reports subscription capacity.
type quotaFakeBase struct {
	fakeBase
}

func (b *quotaFakeBase) QuotaCapable(m Model) bool {
	return m.ID.Provider() == "pool"
}

type contextProfileLookup func(context.Context, string) (profile.Profile, bool)

func (contextProfileLookup) GetProfile(string) (profile.Profile, bool) {
	panic("expected context-aware lookup")
}

func (f contextProfileLookup) GetProfileContext(ctx context.Context, id string) (profile.Profile, bool) {
	return f(ctx, id)
}

func TestCatalogLookupCancellation(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{Metadata: warp.Metadata{Name: "test"}},
		Spec:         warp.ModelProviderSpec{Models: []warp.ProviderModel{{ID: "listed"}}},
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	p := contextProfileLookup(func(ctx context.Context, id string) (profile.Profile, bool) {
		if id != "test/listed" {
			t.Errorf("lookup id = %q", id)
		}
		cancel()

		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("lookup context error = %v", ctx.Err())
		}

		return profile.Profile{}, false
	})
	if c, err := BuildContext(ctx, cat, p); c != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildContext = %v, %v", c, err)
	}

	ctx, cancelLookup := context.WithCancel(t.Context())
	defer cancelLookup()
	calls := 0

	c, err := BuildContext(
		t.Context(),
		testCatalogFromProviders(),
		contextProfileLookup(func(ctx context.Context, _ string) (profile.Profile, bool) {
			calls++
			if calls == 1 {
				cancelLookup()

				if !errors.Is(ctx.Err(), context.Canceled) {
					t.Errorf("lookup context error = %v", ctx.Err())
				}

				return profile.Profile{}, false
			}

			return profile.Profile{Name: "Recovered"}, true
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := c.ResolveContext(ctx, RoleCompletion, "test/unlisted"); ok {
		t.Fatal("canceled lookup resolved a model")
	}

	if m, ok := c.GetContext(t.Context(), "test/unlisted"); !ok || m.Name != "Recovered" || calls != 2 {
		t.Fatalf("uncanceled lookup = %+v, %v; calls = %d", m, ok, calls)
	}
}

func TestCatalogUnlistedMissCanRecover(t *testing.T) {
	id := ID("provider/model")
	p := &fakeBase{profiles: make(map[ID]profile.Profile)}

	c, err := Build(nil, p)
	if err != nil {
		t.Fatal(err)
	}

	if m, ok := c.Get(id); !ok || m.Name != id.Name() {
		t.Fatalf("fallback = %+v, %v", m, ok)
	}

	p.profiles[id] = profile.Profile{Name: "Discovered"}
	for range 2 {
		if m, ok := c.Get(id); !ok || m.Name != "Discovered" || p.calls != 2 {
			t.Fatalf("live model = %+v, %v; calls = %d", m, ok, p.calls)
		}
	}
}

func TestCatalogStampsQuotaBilled(t *testing.T) {
	cat := testCatalogFromProviders(
		&warp.ModelProvider{
			BaseResource: warp.BaseResource{
				APIVersion: warp.APIVersion,
				Kind:       warp.KindModelProvider,
				Metadata:   warp.Metadata{Name: "pool"},
			},
			Spec: warp.ModelProviderSpec{
				Type:   "antigravity",
				Models: []warp.ProviderModel{{ID: "free"}, {ID: "paid"}},
			},
		},
		&warp.ModelProvider{
			BaseResource: warp.BaseResource{
				APIVersion: warp.APIVersion,
				Kind:       warp.KindModelProvider,
				Metadata:   warp.Metadata{Name: "openai"},
			},
			Spec: warp.ModelProviderSpec{Type: "openai", Models: []warp.ProviderModel{{ID: "gpt"}}},
		},
	)

	c, err := Build(cat, &quotaFakeBase{fakeBase: fakeBase{profiles: map[ID]profile.Profile{
		"pool/paid": {Pricing: profile.Pricing{Input: 1}},
	}}})
	if err != nil {
		t.Fatal(err)
	}

	free, _ := c.Get("pool/free")
	if !free.QuotaBilled {
		t.Fatal("nil-priced model on a quota provider must be quota-billed")
	}

	paid, _ := c.Get("pool/paid")
	if paid.QuotaBilled {
		t.Fatal("a priced model stays per-token billed even on a quota provider")
	}

	gpt, _ := c.Get("openai/gpt")
	if gpt.QuotaBilled {
		t.Fatal("model on a non-quota provider must not be quota-billed")
	}

	// The lazy fallback (an alias resolving to an unlisted model) applies the
	// same billing rule as the listed path.
	unlisted, ok := c.Get("pool/held-back")
	if !ok {
		t.Fatal("unlisted model on a known provider should resolve lazily")
	}

	if !unlisted.QuotaBilled {
		t.Fatal("unlisted nil-priced model on a quota provider must be quota-billed")
	}

	openaiUnlisted, ok := c.Get("openai/held-back")
	if !ok || openaiUnlisted.QuotaBilled {
		t.Fatalf("unlisted model on a non-quota provider must stay per-token: %+v", openaiUnlisted)
	}
}

func TestCatalogLazyAndListedOnly(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "local"},
		},
		Spec: warp.ModelProviderSpec{
			Type:   "ollama",
			Models: []warp.ProviderModel{{ID: "listed"}},
		},
	})
	base := &fakeBase{}

	c, err := Build(cat, base)
	if err != nil {
		t.Fatal(err)
	}
	// Listed models are merged eagerly at Build time.
	if base.calls != 1 {
		t.Fatalf("build queried profiles %d times, want 1", base.calls)
	}

	if _, ok := c.Get("invalid"); ok {
		t.Fatal("invalid id accepted")
	}

	for range 2 {
		m, ok := c.Get("local/listed")
		if !ok || m.ProviderType != "ollama" {
			t.Fatalf("listed model: %+v, %v", m, ok)
		}
	}
	// Calling Get on pre-built listed model does not query profile again.
	if base.calls != 1 {
		t.Fatalf("listed model queried %d times, want 1", base.calls)
	}
	c.Get("local/unlisted")

	list := c.List()
	if len(list) != 1 || list[0].ID != "local/listed" {
		t.Fatalf("unexpected list: %+v", list)
	}
	// Unlisted model queries profile on demand.
	if base.calls != 2 {
		t.Fatalf("unexpected profile calls: %d, want 2", base.calls)
	}
}

func TestCatalogReturnsIndependentModels(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "local"},
		},
		Spec: warp.ModelProviderSpec{
			Type:   "ollama",
			Models: []warp.ProviderModel{{ID: "listed"}},
		},
	})
	base := &fakeBase{
		profiles: map[ID]profile.Profile{
			"local/listed": {
				Capabilities: profile.Capabilities{
					Temperature:      true,
					ReasoningOptions: []profile.ReasoningOption{{Type: "effort", Values: []string{"high"}}},
				},
				Pricing: profile.Pricing{Input: 1},
			},
		},
	}

	c, err := Build(cat, base)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := c.Get("local/listed")
	*m.Capabilities.Temperature = false
	m.Capabilities.Thinking[0].Values[0] = "low"
	m.Pricing.Input = 5

	next, _ := c.Get("local/listed")
	if !*next.Capabilities.Temperature || next.Capabilities.Thinking[0].Values[0] != "high" || next.Pricing.Input != 1 {
		t.Fatalf("cached model was mutated: %+v", next)
	}
}

func TestCatalogBuildListed(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "anthropic"},
		},
		Spec: warp.ModelProviderSpec{
			Type: "anthropic",
			Models: []warp.ProviderModel{
				{ID: "claude-3", Name: "Claude 3", Limits: warp.ProviderModelLimits{Context: 100000, Output: 8192}},
			},
		},
	})
	base := &fakeBase{
		profiles: map[ID]profile.Profile{
			ID("anthropic/claude-3"): {
				Name:         "Claude 3",
				Limits:       profile.Limits{Context: 200000, Output: 4096},
				Capabilities: profile.Capabilities{Temperature: true},
			},
		},
	}

	c, err := Build(cat, base)
	if err != nil {
		t.Fatal(err)
	}

	m, ok := c.Get(ID("anthropic/claude-3"))
	if !ok {
		t.Fatal("listed model not found")
	}
	// Manifest limits win over base.
	if m.Limits.Context != 100000 || m.Limits.Output != 8192 {
		t.Fatalf("manifest limits should win: %+v", m.Limits)
	}
	// Base fills the temperature capability.
	if m.Capabilities.Temperature == nil || !*m.Capabilities.Temperature {
		t.Fatalf("base temperature should fill: %+v", m.Capabilities.Temperature)
	}

	if m.ProviderType != "anthropic" {
		t.Fatalf("provider type: %q", m.ProviderType)
	}

	if !m.Source.Manifest || !m.Source.BuiltIn {
		t.Fatalf("source: %+v", m.Source)
	}

	list := c.List()
	if len(list) != 1 || list[0].ID != ID("anthropic/claude-3") {
		t.Fatalf("list: %+v", list)
	}
}

func TestCatalogUnlistedFromBase(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "ollama"},
		},
		Spec: warp.ModelProviderSpec{Type: "ollama"},
	})
	base := &fakeBase{
		profiles: map[ID]profile.Profile{
			ID("ollama/llama3.2"): {Name: "Llama 3.2", Limits: profile.Limits{Context: 8000, Output: 1000}},
		},
	}

	c, err := Build(cat, base)
	if err != nil {
		t.Fatal(err)
	}
	// Not in the manifest, but known to the provider: built on demand.
	m, ok := c.Get(ID("ollama/llama3.2"))
	if !ok {
		t.Fatal("unlisted model not found")
	}

	if m.Limits.Context != 8000 || m.Limits.Output != 1000 {
		t.Fatalf("unlisted from base: %+v", m.Limits)
	}

	if !m.Source.BuiltIn || m.Source.Manifest {
		t.Fatalf("source: %+v", m.Source)
	}
	// Memoized: a second Get returns the same value.
	if _, ok := c.Get(ID("ollama/llama3.2")); !ok {
		t.Fatal("memoized get failed")
	}
}

func TestCatalogUnknown(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "anthropic"},
		},
		Spec: warp.ModelProviderSpec{Type: "anthropic"},
	})
	base := &fakeBase{}

	c, err := Build(cat, base)
	if err != nil {
		t.Fatal(err)
	}

	m, ok := c.Get(ID("anthropic/does-not-exist"))
	if !ok {
		t.Fatal("unknown model should still return")
	}

	if m.Limits.Context != 128000 || m.Limits.Output != 16384 {
		t.Fatalf("unknown fallback limits: %+v", m.Limits)
	}

	if m.Pricing != nil {
		t.Fatalf("unknown pricing should be nil")
	}

	if m.Capabilities.Completion != nil {
		t.Fatalf("unknown capabilities should be nil")
	}

	if m.ProviderType != "anthropic" {
		t.Fatalf("provider type: %q", m.ProviderType)
	}
}

func TestCatalogResolve(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "anthropic"},
		},
		Spec: warp.ModelProviderSpec{
			Type:          "anthropic",
			DefaultModels: &warp.ModelDefaults{Completion: "claude-3"},
			Models:        []warp.ProviderModel{{ID: "claude-3"}},
		},
	})
	base := &fakeBase{}

	c, err := Build(cat, base)
	if err != nil {
		t.Fatal(err)
	}

	m, ok := c.Resolve(RoleCompletion)
	if !ok {
		t.Fatal("resolve failed")
	}

	if m.ID != ID("anthropic/claude-3") {
		t.Fatalf("resolved id: %s", m.ID)
	}

	// Empty catalog: Resolve returns false.
	emptyCat := &stubCatalog{}

	cEmpty, err := Build(emptyCat, base)
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := cEmpty.Resolve(RoleCompletion); ok {
		t.Fatal("resolve should fail when resolver returns nothing")
	}
}

func TestCatalogNilBase(t *testing.T) {
	cat := testCatalogFromProviders(&warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "ollama"},
		},
		Spec: warp.ModelProviderSpec{
			Type:   "ollama",
			Models: []warp.ProviderModel{{ID: "llama3.2", Limits: warp.ProviderModelLimits{Context: 8000}}},
		},
	})

	c, err := Build(cat, nil)
	if err != nil {
		t.Fatal(err)
	}

	m, ok := c.Get(ID("ollama/llama3.2"))
	if !ok || m.Limits.Context != 8000 {
		t.Fatalf("manifest-only build: %+v ok=%v", m, ok)
	}
	// Unknown model with nil base still returns a permissive model.
	if m, ok := c.Get(ID("ollama/unknown")); !ok || m.Limits.Context != 128000 {
		t.Fatalf("unknown with nil base: %+v ok=%v", m, ok)
	}
}

// aliasStub is a WorkspaceCatalog that resolves aliases/shorthands to a canonical
// provider/model-id qualified ID, mimicking warp's ResolveModels behavior.
type aliasStub struct {
	providers []*warp.ModelProvider
	aliases   map[string]string
	workspace *warp.Workspace
}

func (s *aliasStub) Providers() []*warp.ModelProvider {
	return s.providers
}

func (s *aliasStub) WorkspaceSpec() *warp.Workspace { return s.workspace }

func (s *aliasStub) ResolveModels(role warp.ModelRole, explicit ...string) []warp.ResolvedModel {
	if len(explicit) > 0 && explicit[0] != "" {
		ref := explicit[0]
		if target, ok := s.aliases[ref]; ok {
			return []warp.ResolvedModel{{QualifiedID: target}}
		}

		return []warp.ResolvedModel{{QualifiedID: ref}}
	}

	for _, p := range s.providers {
		if def := p.Spec.DefaultModels.ForRole(role); def != "" {
			return []warp.ResolvedModel{{QualifiedID: Normalize(p.Metadata.Name, def).String()}}
		}

		if len(p.Spec.Models) > 0 {
			return []warp.ResolvedModel{{QualifiedID: Normalize(p.Metadata.Name, p.Spec.Models[0].ID).String()}}
		}
	}

	return nil
}

// TestCatalogAliasResolution verifies that Get and Resolve delegate
// alias/shorthand resolution ("@fast", "@default", "provider/@alias") to the
// workspace catalog's ResolveModels instead of treating them as literal IDs.
func TestCatalogAliasResolution(t *testing.T) {
	prov := &warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "openai"},
		},
		Spec: warp.ModelProviderSpec{
			Type: "openai",
			Models: []warp.ProviderModel{
				{
					ID:      "gpt-5.5",
					Name:    "GPT 5.5",
					Aliases: []string{"fast"},
					Limits:  warp.ProviderModelLimits{Context: 128000},
				},
			},
		},
	}
	cat := &aliasStub{
		providers: []*warp.ModelProvider{prov},
		aliases: map[string]string{
			"@fast":        "openai/gpt-5.5",
			"@default":     "openai/gpt-5.5",
			"openai/@fast": "openai/gpt-5.5",
		},
	}

	c, err := Build(cat, &fakeBase{})
	if err != nil {
		t.Fatal(err)
	}

	// Get canonicalizes each alias/shorthand to the provider/model-id qualified ID.
	for _, ref := range []string{"@fast", "@default", "openai/@fast"} {
		m, ok := c.Get(ID(ref))
		if !ok {
			t.Errorf("Get(%q) not found", ref)
			continue
		}

		if m.ID != ID("openai/gpt-5.5") {
			t.Errorf("Get(%q) = %s, want openai/gpt-5.5", ref, m.ID)
		}
	}

	// Resolve also delegates alias resolution.
	if m, ok := c.Resolve(RoleCompletion, "@fast"); !ok || m.ID != ID("openai/gpt-5.5") {
		t.Errorf("Resolve(@fast) = %s, %v; want openai/gpt-5.5", m.ID, ok)
	}

	// A bare alias that warp cannot resolve is not accepted as a valid model.
	if _, ok := c.Get(ID("@missing")); ok {
		t.Errorf("Get(@missing) should not resolve")
	}
}

// TestCatalogCaseInsensitiveResolution verifies a reference that differs from a
// listed model only in casing resolves to the declared model instead of
// synthesizing an unlisted one and discarding its limits and pricing.
func TestCatalogCaseInsensitiveResolution(t *testing.T) {
	prov := &warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "anthropic"},
		},
		Spec: warp.ModelProviderSpec{
			Type: "anthropic",
			Models: []warp.ProviderModel{
				{
					ID:     "claude-sonnet-4-6",
					Name:   "claude-sonnet-4-6",
					Limits: warp.ProviderModelLimits{Context: 200000, Output: 64000},
					Cost:   &warp.ProviderModelCost{Input: 3, Output: 15},
				},
			},
		},
	}

	c, err := Build(testCatalogFromProviders(prov), &fakeBase{})
	if err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{
		"anthropic/claude-sonnet-4-6",
		"Anthropic/Claude-Sonnet-4-6",
		"ANTHROPIC/CLAUDE-SONNET-4-6",
	} {
		m, ok := c.Get(ID(ref))
		if !ok {
			t.Errorf("Get(%q) not found", ref)
			continue
		}

		if m.ID != ID("anthropic/claude-sonnet-4-6") {
			t.Errorf("Get(%q) = %s, want canonical anthropic/claude-sonnet-4-6", ref, m.ID)
		}

		if m.Limits.Context != 200000 || m.Pricing == nil {
			t.Errorf("Get(%q) lost declared metadata: ctx=%d pricing=%v", ref, m.Limits.Context, m.Pricing)
		}
	}
}

// TestCatalogShortNameResolution verifies a model referenced by its WARP short
// Name resolves to the canonical wire ID with the declared metadata intact.
func TestCatalogShortNameResolution(t *testing.T) {
	prov := &warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "anthropic"},
		},
		Spec: warp.ModelProviderSpec{
			Type: "anthropic",
			Models: []warp.ProviderModel{
				{
					ID:      "claude-3-7-sonnet-20250219",
					Name:    "claude-3-7-sonnet",
					Aliases: []string{"sonnet", "@alias-form"},
					Limits:  warp.ProviderModelLimits{Context: 200000},
				},
			},
		},
	}

	c, err := Build(testCatalogFromProviders(prov), &fakeBase{})
	if err != nil {
		t.Fatal(err)
	}

	for _, ref := range []string{
		"anthropic/claude-3-7-sonnet",
		"anthropic/claude-3-7-sonnet-20250219",
		"Anthropic/Claude-3-7-Sonnet",
	} {
		m, ok := c.Get(ID(ref))
		if !ok {
			t.Errorf("Get(%q) not found", ref)
			continue
		}

		if m.ID != ID("anthropic/claude-3-7-sonnet-20250219") {
			t.Errorf("Get(%q) = %s, want canonical wire ID", ref, m.ID)
		}

		if m.Limits.Context != 200000 {
			t.Errorf("Get(%q) lost declared limits: %+v", ref, m.Limits)
		}
	}
	// Manifest aliases reach both the catalog model and its API projection.
	m, ok := c.Get(ID("anthropic/claude-3-7-sonnet-20250219"))
	if !ok {
		t.Fatal("canonical model unavailable")
	}

	want := []string{"sonnet", "alias-form"}
	if !slices.Equal(m.Aliases, want) {
		t.Errorf("manifest aliases = %v, want %v", m.Aliases, want)
	}

	if got := m.ToAPI(); !slices.Equal(got.Aliases, want) {
		t.Errorf("api aliases = %v, want %v", got.Aliases, want)
	}
	// Mutating a returned copy must not corrupt the catalog.
	m.Aliases[0] = "clobbered"
	if again, _ := c.Get(ID("anthropic/claude-3-7-sonnet-20250219")); again.Aliases[0] != "sonnet" {
		t.Errorf("catalog aliases mutated: %v", again.Aliases)
	}
}

// TestCatalogWorkspaceAliases verifies workspace.spec.modelAliases are attached
// to the models they resolve to, alongside any manifest aliases.
func TestCatalogWorkspaceAliases(t *testing.T) {
	prov := &warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: "openai"},
		},
		Spec: warp.ModelProviderSpec{
			Type:   "openai",
			Models: []warp.ProviderModel{{ID: "gpt-5.5", Aliases: []string{"fast"}}},
		},
	}
	ws := &warp.Workspace{Def: &warp.WorkspaceDef{
		BaseResource: warp.BaseResource{APIVersion: warp.APIVersion, Kind: warp.KindWorkspace},
		Spec: warp.WorkspaceDefSpec{ModelAliases: map[string]string{
			"quick":    "openai/gpt-5.5",
			"@named":   "openai/gpt-5.5",
			"dangling": "missing/model",
		}},
	}}
	cat := &aliasStub{
		providers: []*warp.ModelProvider{prov},
		workspace: ws,
		aliases: map[string]string{
			"@quick":    "openai/gpt-5.5",
			"@named":    "openai/gpt-5.5",
			"@dangling": "missing/model",
		},
	}

	c, err := Build(cat, &fakeBase{})
	if err != nil {
		t.Fatal(err)
	}

	m, ok := c.Get(ID("openai/gpt-5.5"))
	if !ok {
		t.Fatal("model unavailable")
	}

	if want := []string{"fast", "named", "quick"}; !slices.Equal(m.Aliases, want) {
		t.Errorf("merged aliases = %v, want %v", m.Aliases, want)
	}
}

// warpRegistryCatalog wraps a real *warp.Registry as a WorkspaceCatalog so
// tests exercise WARP's actual ResolveModels behavior.
type warpRegistryCatalog struct {
	reg *warp.Registry
}

func (w *warpRegistryCatalog) Providers() []*warp.ModelProvider {
	var out []*warp.ModelProvider

	for _, r := range w.reg.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindModelProvider},
		Effective: true,
	}) {
		if mp, ok := r.(*warp.ModelProvider); ok {
			out = append(out, mp)
		}
	}

	return out
}

func (w *warpRegistryCatalog) WorkspaceSpec() *warp.Workspace {
	return w.reg.WorkspaceSpec()
}

func (w *warpRegistryCatalog) ResolveModels(role warp.ModelRole, explicit ...string) []warp.ResolvedModel {
	return w.reg.ResolveModels(role, explicit...)
}

// TestCatalogRejectsUnresolvedProviderScopedAlias verifies a provider-qualified
// or bare alias reference that WARP cannot match ("fake/@missing", "@missing")
// is rejected instead of synthesizing a bogus model.
func TestCatalogRejectsUnresolvedProviderScopedAlias(t *testing.T) {
	prov := &warp.ModelProvider{
		BaseResource: warp.BaseResource{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Namespace:  warp.NamespaceWorkspace,
			Metadata:   warp.Metadata{Name: "fake"},
		},
		Spec: warp.ModelProviderSpec{
			Type:   "fake",
			Models: []warp.ProviderModel{{ID: "fake-model", Aliases: []string{"known"}}},
		},
	}
	reg := warp.NewRegistry(&warp.Workspace{
		Def: &warp.WorkspaceDef{
			BaseResource: warp.BaseResource{APIVersion: warp.APIVersion, Kind: warp.KindWorkspace},
			Spec:         warp.WorkspaceDefSpec{DefaultProvider: "fake"},
		},
	})
	reg.Set(prov.QualifiedName(), prov)

	c, err := Build(&warpRegistryCatalog{reg: reg}, &fakeBase{})
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := c.Get(ID("fake/@missing")); ok {
		t.Errorf("Get(fake/@missing) should not resolve")
	}

	if _, ok := c.Resolve(RoleCompletion, "fake/@missing"); ok {
		t.Errorf("Resolve(fake/@missing) should not resolve")
	}

	if _, ok := c.Get(ID("@missing")); ok {
		t.Errorf("Get(@missing) should not resolve")
	}

	if _, ok := c.Resolve(RoleCompletion, "@missing"); ok {
		t.Errorf("Resolve(@missing) should not resolve")
	}

	if m, ok := c.Get(ID("fake/@known")); !ok || m.ID != ID("fake/fake-model") {
		t.Errorf("Get(fake/@known) = %+v, ok=%v; want fake/fake-model", m, ok)
	}
}
