package gateway

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	loomclaudecode "github.com/masterkeysrd/loom/providers/claudecode"
	loomcodex "github.com/masterkeysrd/loom/providers/codex"
	loomcopilot "github.com/masterkeysrd/loom/providers/copilot"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"golang.org/x/oauth2"
)

func TestSubscriptionGatewayProviders(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-subscription-gateway-test")
	binDir := t.TempDir()
	t.Setenv("PATH", binDir)
	t.Setenv("COPILOT_DISABLE_KEYTAR", "0")
	t.Setenv("ANTHROPIC_API_KEY", "host-fixture-key")
	t.Setenv("GH_TOKEN", "host-fixture-token")

	for _, tc := range []struct {
		name, binary, model, bucket string
		rawType                     reflect.Type
		decisionModel               string
	}{
		{
			providers.ClaudeCodeName,
			"claude",
			"claude-sonnet-5-5",
			"five_hour",
			reflect.TypeFor[*loomclaudecode.Provider](),
			"",
		},
		{
			providers.GitHubCopilotName,
			"copilot",
			"gpt-6.2-sol",
			"chat",
			reflect.TypeFor[*loomcopilot.Provider](),
			"fixture-decision",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()

			cfg := ProviderConfig{Name: tc.name, Type: tc.name, Auth: &auth.Config{Type: auth.TypeOAuth2}}

			manager := testAuthManager()
			if !manager.HasOAuth(tc.name) {
				t.Fatal("browser OAuth driver not registered")
			}

			unauthenticated, err := initProvider(ctx, cfg, nil, manager)
			if err != nil || !errors.Is(unauthenticated.authErr, ErrMissingCredential) {
				t.Fatalf("missing registration: %+v, %v", unauthenticated, err)
			}
			invalid := cfg

			invalid.Endpoint = "custom"
			if inst, err := initProvider(ctx, invalid, nil, manager); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("endpoint override: inst=%+v, err=%v", inst, err)
			}
			invalid = cfg

			invalid.Auth = &auth.Config{Type: auth.TypeOAuth2, Token: &auth.CredentialSource{Env: "FIXTURE_TOKEN"}}
			if inst, err := initProvider(ctx, invalid, nil, manager); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("credential override: inst=%+v, err=%v", inst, err)
			}

			testutils.LinkTestExecutable(t, binDir, tc.binary)

			root, err := xdg.SubDataDir("credentials", tc.name)
			if err != nil {
				t.Fatal(err)
			}

			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(
				filepath.Join(root, "active.json"),
				[]byte(`{"profile":"account-fixture","account":"fixture"}`),
				0o600,
			); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := manager.Close(); err != nil {
					t.Error(err)
				}
			})
			pool, peerPool := NewPool(WithAuthManager(manager)), NewPool(WithAuthManager(manager))
			t.Cleanup(func() {
				if err := errors.Join(pool.Close(), peerPool.Close()); err != nil {
					t.Error(err)
				}
			})
			config := Config{Providers: []ProviderConfig{cfg}}

			gw, err := pool.Acquire(ctx, config)
			if err != nil {
				t.Fatal(err)
			}

			peer, err := peerPool.Acquire(ctx, config)
			if err != nil {
				t.Fatal(err)
			}

			if gw == peer {
				t.Fatal("distinct pools acquired the same gateway")
			}
			inst := gw.(*gatewayImpl).providers[tc.name]

			raw := inst.llmProv
			if got := reflect.TypeOf(raw); got != tc.rawType {
				t.Fatalf("subscription provider type = %v; want %v", got, tc.rawType)
			}

			if other := peer.(*gatewayImpl).providers[tc.name].llmProv; other != raw {
				t.Fatalf("gateways did not share one raw provider: %p and %p", raw, other)
			}

			m := models.Model{ID: models.ID(tc.name + "/" + tc.model)}
			if inst.authErr != nil || !gw.QuotaCapable(m) || !inst.quotaBilled(m) {
				t.Fatalf("expected quota-billed provider, auth error %v", inst.authErr)
			}

			p, ok := gw.GetProfile(string(m.ID))
			if !ok || p.ID != tc.model || !p.Capabilities.Completion || !p.Capabilities.ToolCall ||
				p.Capabilities.Decision || p.Capabilities.Embedding || !p.Pricing.IsZero() || p.Limits.Context == 0 {
				t.Fatalf("model profile = %+v, found = %v", p, ok)
			}

			wantListed := 1
			if tc.decisionModel != "" {
				wantListed = 2
			}

			listed, available, err := gw.ListModels(ctx, tc.name)
			byID := func(id string) profile.Profile {
				i := slices.IndexFunc(listed, func(p profile.Profile) bool { return p.ID == id })
				if i < 0 {
					return profile.Profile{}
				}

				return listed[i]
			}

			chat := byID(tc.model)
			if err != nil || !available || len(listed) != wantListed || chat.ID != tc.model ||
				chat.Name != "Fixture Model" ||
				!chat.Pricing.IsZero() ||
				chat.Capabilities.Decision ||
				chat.Capabilities.Embedding {
				t.Fatalf("ListModels = %+v, available = %v, err = %v", listed, available, err)
			}

			if (inst.decisionProv != nil) != (tc.decisionModel != "") {
				t.Fatalf("decision provider = %v, want present = %v", inst.decisionProv, tc.decisionModel != "")
			}

			if tc.decisionModel != "" {
				dec := byID(tc.decisionModel)
				if dec.ID != tc.decisionModel || dec.Name != "Fixture Decision" ||
					!dec.Capabilities.Decision || dec.Capabilities.Completion ||
					!dec.Pricing.IsZero() {
					t.Fatalf("decision model listing = %+v", dec)
				}

				found, ok := gw.GetProfile(tc.name + "/" + tc.decisionModel)
				if !ok || !found.Capabilities.Decision || found.Capabilities.Completion {
					t.Fatalf("decision model profile = %+v, found = %v", found, ok)
				}

				native := models.Model{
					ID:           models.Normalize(tc.name, tc.decisionModel),
					Capabilities: models.Capabilities{Completion: new(false), Decision: new(true)},
				}

				decModel, err := gw.Decision(ctx, native, llm.ModelConfig{})
				if err != nil || decModel.Name() != tc.decisionModel {
					t.Fatalf("Decision(%q) = %v, %v; want native model %q", native.ID, decModel, err, tc.decisionModel)
				}
			}

			if copilot, ok := raw.(*loomcopilot.Provider); ok {
				original, err := copilot.ListModels(ctx)

				chatIdx := slices.IndexFunc(original, func(p profile.Profile) bool { return p.ID == tc.model })
				if err != nil || chatIdx < 0 || original[chatIdx].Capabilities.Decision {
					t.Fatalf(
						"raw Copilot ListModels = %+v, %v; want fixture chat model without Decision",
						original,
						err,
					)
				}
			}

			quota, err := gw.Quota(ctx, m)
			if err != nil || quota == nil || quota.Account != "fixture" ||
				quota.Model != string(m.ID) || quota.Provider != tc.name ||
				len(quota.Buckets) != 1 ||
				quota.Buckets[0].ID != tc.bucket ||
				quota.Buckets[0].RemainingFraction != 0.5 {
				t.Fatalf("model quota = %+v, %v", quota, err)
			}

			snapshots, err := gw.QuotaSnapshots(ctx)
			if err != nil || snapshots == nil || len(snapshots.Providers) != 1 {
				t.Fatalf("quota snapshots = %+v, %v", snapshots, err)
			}

			snap := snapshots.Providers[0]
			if snap.Account != "fixture" || snap.Provider != tc.name || snap.CollectedAt.IsZero() ||
				len(snap.Buckets) != 1 || snap.Buckets[tc.bucket].RemainingFraction != 0.5 {
				t.Fatalf("provider quota snapshot = %+v", snap)
			}

			if tc.name == providers.ClaudeCodeName && !slices.Equal(snap.Models[string(m.ID)], []string{tc.bucket}) {
				t.Fatalf("Claude model quota snapshot mapping = %+v", snap.Models)
			}

			if err := gw.Close(); err != nil {
				t.Fatal(err)
			}

			if _, _, err := gw.ListModels(ctx, tc.name); !errors.Is(err, ErrGatewayClosed) {
				t.Fatalf("ListModels on closed gateway: %v", err)
			}

			listed, available, err = peer.ListModels(ctx, tc.name)
			if err != nil || !available || len(listed) != wantListed ||
				!slices.ContainsFunc(listed, func(p profile.Profile) bool { return p.ID == tc.model }) {
				t.Fatalf("peer ListModels after gateway close = %+v, %v, %v", listed, available, err)
			}

			if err := pool.Close(); err != nil {
				t.Fatal(err)
			}

			listed, available, err = peer.ListModels(ctx, tc.name)
			if err != nil || !available || len(listed) != wantListed ||
				!slices.ContainsFunc(listed, func(p profile.Profile) bool { return p.ID == tc.model }) {
				t.Fatalf("peer ListModels after first pool close = %+v, %v, %v", listed, available, err)
			}

			if err := manager.Close(); err != nil {
				t.Fatal(err)
			}

			req := &llm.Request{Model: tc.model, Messages: []message.Message{message.NewUserText("hello")}}
			if _, err := raw.Stream(ctx, req); err == nil || !strings.Contains(err.Error(), "provider is closed") {
				t.Fatalf("raw provider Stream after driver close: %v; want Loom closed-provider error", err)
			}
		})
	}
}

func TestSubscriptionGatewayNormalizesProfiles(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-subscription-profiles-test")

	pricing := profile.Pricing{
		Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, Reasoning: 5,
		TieredLimits: []profile.TierPricing{{Label: "Fixture Tier", Input: 6, Output: 7}},
	}
	newProfile := func(id, name string) profile.Profile {
		p := profile.Profile{
			ID:           id,
			Name:         name,
			Pricing:      pricing,
			Capabilities: profile.Capabilities{Completion: true, ToolCall: true, Decision: true, Embedding: true},
		}
		p.Pricing.TieredLimits = slices.Clone(pricing.TieredLimits)

		return p
	}

	snapshot := func(t *testing.T, p profile.Profile) profile.Profile {
		t.Helper()

		if p.Pricing.IsZero() || !p.Capabilities.Decision || !p.Capabilities.Embedding {
			t.Fatalf("source profile %q must have pricing, Decision, and Embedding: %+v", p.ID, p)
		}
		p.Pricing.TieredLimits = slices.Clone(p.Pricing.TieredLimits)

		return p
	}
	for _, tc := range []struct {
		name, providerType string
		subscription       bool
		keepsDecision      bool
	}{
		{name: "work-claude", providerType: providers.ClaudeCodeName, subscription: true},
		{name: "work-copilot", providerType: providers.GitHubCopilotName, subscription: true, keepsDecision: true},
		{name: providers.ClaudeCodeName, providerType: "openai"},
	} {
		t.Run(tc.providerType, func(t *testing.T) {
			wantProfile := func(p profile.Profile) profile.Profile {
				if tc.subscription {
					p.Pricing = profile.Pricing{}
					p.Capabilities.Embedding = false

					if !tc.keepsDecision {
						p.Capabilities.Decision = false
					}
				}

				return p
			}
			catalog := &subscriptionGatewayCatalog{profiles: []profile.Profile{newProfile("cached", "Cached Model")}}
			live := &subscriptionGatewayLiveCatalog{
				subscriptionGatewayCatalog: catalog,
				models: []profile.Profile{
					newProfile("discovered", "Discovered Model"),
					newProfile("another", "Another Model"),
				},
			}

			policy, err := providers.Open(t.Context(), providers.Spec{
				Manager: testAuthManager(),
				Name:    tc.providerType,
				Type:    tc.providerType,
				Auth:    &auth.Config{Type: auth.TypeOAuth2},
			})
			if err != nil {
				t.Fatal(err)
			}

			if policy.Cleanup != nil {
				t.Cleanup(policy.Cleanup)
			}
			inst := &providerInstance{
				manager:          testAuthManager(),
				sanitizeProfile:  policy.SanitizeProfile,
				cfg:              ProviderConfig{Name: tc.name, Type: tc.providerType},
				llmProv:          live,
				profileDiscovery: &profileDiscovery{lister: live},
			}
			gw := &gatewayImpl{providers: map[string]*providerInstance{tc.name: inst}}

			for _, source := range []*profile.Profile{&catalog.profiles[0], &live.models[0]} {
				original := snapshot(t, *source)
				id := string(models.Normalize(tc.name, original.ID))
				got, found := gw.GetProfile(id)

				want := wantProfile(original)
				if !found || !reflect.DeepEqual(got, want) {
					t.Errorf("GetProfile(%q) = %+v, %v; want %+v, true", id, got, found, want)
				}

				if !reflect.DeepEqual(*source, original) {
					t.Errorf("GetProfile(%q) changed provider profile to %+v; want %+v", id, *source, original)
				}
			}

			for _, listing := range []struct {
				name   string
				client llm.Provider
				source []profile.Profile
			}{
				{"live", live, live.models},
				{"static", catalog, catalog.profiles},
			} {
				t.Run(listing.name, func(t *testing.T) {
					inst.llmProv = listing.client
					inst.profileDiscovery = nil

					if lister, ok := listing.client.(profileLister); ok {
						inst.profileDiscovery = &profileDiscovery{lister: lister}
					}
					original := make([]profile.Profile, len(listing.source))

					want := make([]profile.Profile, len(listing.source))
					for i, p := range listing.source {
						original[i] = snapshot(t, p)
						want[i] = wantProfile(original[i])
					}

					got, available, err := gw.ListModels(t.Context(), tc.name)
					if err != nil || !available || !reflect.DeepEqual(got, want) {
						t.Errorf("ListModels() = %+v, %v, %v; want %+v, true, nil", got, available, err, want)
					}

					if !reflect.DeepEqual(listing.source, original) {
						t.Errorf("ListModels() changed provider profiles to %+v; want %+v", listing.source, original)
					}

					if tc.subscription && len(got) > 0 && &got[0] == &listing.source[0] {
						t.Error("ListModels() returned the provider's subscription slice instead of a clone")
					}
				})
			}
		})
	}
}

type subscriptionGatewayCatalog struct {
	mockStreamProvider
	profiles []profile.Profile
}

func (c *subscriptionGatewayCatalog) GetProfile(id string) (profile.Profile, bool) {
	for _, p := range c.profiles {
		if p.ID == id {
			return p, true
		}
	}

	return profile.Profile{}, false
}

func (c *subscriptionGatewayCatalog) ListProfiles() []profile.Profile { return c.profiles }

type subscriptionGatewayLiveCatalog struct {
	*subscriptionGatewayCatalog
	models []profile.Profile
}

func (c *subscriptionGatewayLiveCatalog) ListModels(context.Context) ([]profile.Profile, error) {
	return c.models, nil
}

func (c *subscriptionGatewayLiveCatalog) GetModel(_ context.Context, id string) (profile.Profile, error) {
	for _, p := range c.models {
		if p.ID == id {
			return p, nil
		}
	}

	return profile.Profile{}, ErrModelNotFound
}

func TestGatewayQuotaAccountSources(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-quota-account-test")
	const browserAccount = "browser@example.test"

	const tokenAccount = "token@example.test"
	for _, tc := range []struct {
		name, providerType, want string
		registration             bool
	}{
		{"browser-first", providers.CodexName, browserAccount, true},
		{"browser-unavailable", providers.CodexName, "", false},
		{"legacy-oauth", "antigravity", tokenAccount, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.registration {
				saveCodexRegistration(t, loomcodex.Credentials{Email: browserAccount})
				manager := testAuthManager()
				t.Cleanup(func() {
					if _, err := manager.Logout(auth.ProviderRef{Name: tc.name, Type: tc.providerType}); err != nil {
						t.Error(err)
					}
				})
			}

			if err := auth.NewCredentialStore("").
				SaveProviderToken(tc.name, &oauth2.Token{AccessToken: "fixture"}, tokenAccount); err != nil {
				t.Fatal(err)
			}
			gw := &gatewayImpl{providers: map[string]*providerInstance{
				tc.name: {
					manager: testAuthManager(),
					cfg:     ProviderConfig{Name: tc.name, Type: tc.providerType},
					llmProv: &quotaCapableProvider{
						quota: llm.QuotaBuckets{
							{ID: "fixture"},
						},
						found: true,
					},
				},
			}}
			m := models.Model{ID: models.Normalize(tc.name, "fixture-model")}

			q, err := gw.Quota(t.Context(), m)
			if err != nil || q == nil || q.Account != tc.want {
				t.Fatalf("Quota() = %+v, %v; want account %q", q, err, tc.want)
			}

			snap, err := gw.QuotaSnapshots(t.Context())
			if err != nil || snap == nil || len(snap.Providers) != 1 || snap.Providers[0].Account != tc.want {
				t.Fatalf("QuotaSnapshots() = %+v, %v; want account %q", snap, err, tc.want)
			}
		})
	}
}
