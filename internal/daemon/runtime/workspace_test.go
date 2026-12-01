package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/warp"
)

func testManager(t *testing.T, pool gateway.Pool, opts ...func(*ManagerConfig)) *Manager {
	t.Helper()

	cfg := ManagerConfig{
		GatewayPool:           pool,
		Logger:                log.Default(),
		Publisher:             broker.New(),
		Metrics:               metrics.NewLive(nil, nil),
		DisableMCPAutoConnect: true,
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	m := NewManager(cfg)
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}

		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})

	return m
}

func TestRuntimeSharesGatewayAcrossModelOverrides(t *testing.T) {
	ctx := context.Background()
	testutils.SetupXDG(t, "tasksmith-catalog-pool-test")
	pool := gateway.NewPool()

	d := testManager(t, pool)

	var runtimes []*Workspace

	for _, limit := range []int{8000, 16000} {
		root := t.TempDir()

		dir := filepath.Join(root, ".agents")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}

		manifest := fmt.Sprintf(
			"apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: local\nspec:\n"+
				"  type: ollama\n  models:\n    - id: sample\n      limits:\n        context: %d\n",
			limit,
		)
		if err := os.WriteFile(filepath.Join(dir, "local.provider.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		rt, err := d.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		runtimes = append(runtimes, rt)

		model, ok := rt.Catalog().Get("local/sample")
		if !ok || model.Limits.Context != limit {
			t.Fatalf("catalog limit: %+v", model)
		}
	}

	shared := runtimes[0].Gateway()
	if shared != runtimes[1].Gateway() {
		t.Fatal("identical providers did not share a gateway")
	}

	for i, rt := range runtimes {
		manifest := filepath.Join(rt.dir, ".agents", "local.provider.yaml")
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}

		if err := rt.Reload(ctx); err != nil {
			t.Fatal(err)
		}

		if rt.Gateway() == shared {
			t.Fatal("reload retained a superseded gateway")
		}

		_, err := shared.Quota(ctx, models.Model{})
		if closed := errors.Is(err, gateway.ErrGatewayClosed); closed != (i == 1) {
			t.Fatalf("after reload %d: gateway closed = %v, error = %v", i, closed, err)
		}
	}
}

func TestRuntimeBuildsAndSwapsCatalog(t *testing.T) {
	ctx := context.Background()
	testutils.SetupXDG(t, "tasksmith-catalog-test")
	root := t.TempDir()

	workspaceManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n" +
		"  name: catalog-test\nspec:\n  projects: [\".\"]\n---\n"
	if err := os.WriteFile(filepath.Join(root, "WORKSPACE.md"), []byte(workspaceManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, ".agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := filepath.Join(dir, "local.provider.yaml")
	writeProvider := func(context int) {
		t.Helper()

		content := fmt.Sprintf(
			"apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: local\nspec:\n"+
				"  type: ollama\n  defaultModels:\n    completion: sample\n  models:\n    - id: sample\n"+
				"      limits:\n        context: %d\n        output: 1000\n",
			context,
		)
		if err := os.WriteFile(provider, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeProvider(8000)

	pool := gateway.NewPool()

	d := testManager(t, pool)

	rt, err := d.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}

	cat := rt.Catalog()
	if cat == nil {
		t.Fatal("catalog is nil")
	}

	m, ok := cat.Get(models.ID("local/sample"))
	if !ok {
		t.Fatal("model not found in catalog")
	}

	if m.Limits.Context != 8000 || m.Limits.Output != 1000 {
		t.Fatalf("unexpected limits: %+v", m.Limits)
	}

	if !m.Source.Manifest {
		t.Fatalf("source should record manifest: %+v", m.Source)
	}

	if m, ok := cat.Resolve(models.RoleCompletion); !ok || m.ID != models.ID("local/sample") {
		t.Fatalf("resolve: %+v ok=%v", m, ok)
	}

	writeProvider(16000)

	if err := rt.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	if m, ok := rt.Catalog().Get(models.ID("local/sample")); !ok || m.Limits.Context != 16000 {
		t.Fatalf("reloaded catalog: %+v ok=%v", m, ok)
	}

	if m, ok := cat.Get(models.ID("local/sample")); !ok || m.Limits.Context != 8000 {
		t.Fatalf("old catalog changed after reload: %+v ok=%v", m, ok)
	}
}

type reloadProvider struct{ llm.Provider }

func (reloadProvider) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }

type reloadGateway struct{ gateway.Gateway }

func (g reloadGateway) GetProfileContext(_ context.Context, id string) (profile.Profile, bool) {
	return g.GetProfile(id)
}

func (reloadGateway) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }
func (reloadGateway) QuotaCapable(models.Model) bool            { return false }
func (reloadGateway) LLM(_ context.Context, m models.Model, cfg llm.ModelConfig) (*llm.Model, error) {
	return llm.NewModel(reloadProvider{}, string(m.ID), &cfg)
}

type failingReloadPool struct {
	fail bool
}

func (p *failingReloadPool) Acquire(context.Context, gateway.Config) (gateway.Gateway, error) {
	if p.fail {
		return nil, fmt.Errorf("provider unavailable")
	}

	return reloadGateway{}, nil
}

func (*failingReloadPool) Release(gateway.Gateway) error { return nil }
func (*failingReloadPool) Close() error                  { return nil }

func TestReloadRefreshesModelDiagnostics(t *testing.T) {
	ctx := context.Background()
	testutils.SetupXDG(t, "tasksmith-runtime-test")
	root := t.TempDir()

	workspaceManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: reload-test\n" +
		"spec:\n  projects: [\".\", \"sub\"]\n---\n"
	if err := os.WriteFile(filepath.Join(root, "WORKSPACE.md"), []byte(workspaceManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	subdir := filepath.Join(root, "sub")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, ".agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := filepath.Join(dir, "local.provider.yaml")
	writeProvider := func(supported bool) {
		t.Helper()

		content := fmt.Sprintf(
			"apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: local\nspec:\n"+
				"  type: ollama\n  defaultModels:\n    completion: sample\n  models:\n    - id: sample\n"+
				"      capabilities:\n        completion: true\n        temperature: %t\n",
			supported,
		)
		if err := os.WriteFile(provider, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	agent := filepath.Join(dir, "custom.agent.md")
	writeAgent := func(temperature bool) {
		t.Helper()

		spec := "  temperature: 0.3\n"
		if !temperature {
			spec = "  description: no temperature\n"
		}

		content := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: custom\nspec:\n" +
			spec + "---\nHelpful.\n"
		if err := os.WriteFile(agent, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeAgent(true)
	writeProvider(false)
	pool := &failingReloadPool{}

	d := testManager(t, pool)

	rt, err := d.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}

	sibling, err := d.Open(ctx, subdir)
	if err != nil {
		t.Fatal(err)
	}

	if sibling.SessionRuntime() != rt || rt.SessionRuntime() != rt {
		t.Fatal("shared sessions must use the owning runtime")
	}

	sess, _, err := rt.CreateSession(
		ctx,
		api.CreateSessionRequest{Title: "test", Config: api.SessionConfig{Agent: "custom", Model: "local/sample"}},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(sess.Diagnostics) != 1 || sess.Diagnostics[0].Code != "temperature_unsupported" {
		t.Fatalf("initial diagnostics: %+v", sess.Diagnostics)
	}
	writeAgent(false)
	writeProvider(true)
	pool.fail = true

	if err := sibling.Reload(ctx); err == nil {
		t.Fatal("reload unexpectedly succeeded")
	}
	oldAgent, ok := rt.Workspace().Catalog().GetAgent("custom")

	oldModel, found := rt.Catalog().Get("local/sample")
	if !ok || oldAgent.Def == nil || oldAgent.Def.Spec.Temperature == nil || !found ||
		oldModel.Capabilities.Temperature == nil ||
		*oldModel.Capabilities.Temperature ||
		len(sess.Diagnostics) != 1 {
		t.Fatalf("failed reload changed active configuration: %+v, %+v, %+v", oldAgent, oldModel, sess.Diagnostics)
	}
	pool.fail = false
	writeProvider(false)

	if err := sibling.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	if len(sess.Diagnostics) != 0 {
		t.Fatalf("diagnostics after agent reload: %+v", sess.Diagnostics)
	}
	writeAgent(true)
	writeProvider(true)

	if err := sibling.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	if len(sess.Diagnostics) != 0 {
		t.Fatalf("diagnostics after reload: %+v", sess.Diagnostics)
	}

	resolved, found := rt.Catalog().Get("local/sample")
	if !found || resolved.Capabilities.Temperature == nil || !*resolved.Capabilities.Temperature {
		t.Fatalf("reloaded model: %+v", resolved)
	}

	results := make(chan error, 1)

	go func() {
		for range 20 {
			created, _, err := rt.CreateSession(
				ctx,
				api.CreateSessionRequest{
					Title:  "concurrent",
					Config: api.SessionConfig{Agent: "custom", Model: "local/sample"},
				},
			)
			if err != nil {
				results <- err
				return
			}

			if diagnostics := created.Clone().Diagnostics; len(diagnostics) != 0 {
				results <- fmt.Errorf("mixed reload configuration: %+v", diagnostics)
				return
			}
		}
		results <- nil
	}()

	for i := range 8 {
		supported := i%2 == 0
		writeAgent(supported)
		writeProvider(supported)

		if err := sibling.Reload(ctx); err != nil {
			t.Fatal(err)
		}
	}

	if err := <-results; err != nil {
		t.Fatal(err)
	}
}

func TestToGatewayProviderExpandsCredentialFilePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	providerDir := filepath.Join(home, "projects", "app", ".agents", "providers")

	provider := &warp.ModelProvider{
		Spec: warp.ModelProviderSpec{
			Type: "openai",
			Auth: &warp.ProviderAuth{Type: "bearer", Token: "${file:~/secrets/token}"},
		},
	}
	provider.Directory = providerDir

	got := toGatewayProvider(provider)
	if got.Auth == nil || got.Auth.Token == nil {
		t.Fatal("expected auth token config to be carried over")
	}

	want := filepath.Join(home, "secrets", "token")
	if got.Auth.Token.File != want {
		t.Fatalf("auth file = %q, want %q", got.Auth.Token.File, want)
	}
}

func TestToGatewayProviderResolvesRelativeCredentialFileNextToManifest(t *testing.T) {
	providerDir := filepath.Join(string(filepath.Separator), "workspace", "app", ".agents", "providers")

	provider := &warp.ModelProvider{
		Spec: warp.ModelProviderSpec{
			Type: "openai",
			Auth: &warp.ProviderAuth{Type: "bearer", Token: "${file:./tokens/upstream}"},
		},
	}
	provider.Directory = providerDir

	got := toGatewayProvider(provider)

	want := filepath.Join(providerDir, "tokens", "upstream")
	if got.Auth == nil || got.Auth.Token == nil || got.Auth.Token.File != want {
		t.Fatalf("auth token = %+v, want file %q", got.Auth, want)
	}
}

func TestToGatewayProviderKeepsAbsolutePathAndEmptyFile(t *testing.T) {
	absolute := filepath.Join(string(filepath.Separator), "etc", "tasksmith", "token")

	provider := &warp.ModelProvider{
		Spec: warp.ModelProviderSpec{
			Type: "openai",
			Auth: &warp.ProviderAuth{Type: "bearer", Token: "${file:" + absolute + "}"},
		},
	}
	provider.Directory = "/workspace/app/.agents/providers"

	if got := toGatewayProvider(provider); got.Auth == nil || got.Auth.Token == nil || got.Auth.Token.File != absolute {
		t.Fatalf("absolute auth file was rewritten: %+v", got.Auth)
	}

	provider.Spec.Auth.Token = "   "
	if got := toGatewayProvider(provider); got.Auth.Token != nil {
		t.Fatalf("blank auth token = %+v, want nil", got.Auth.Token)
	}
}

func TestToGatewayProviderOAuth2DoesNotInjectAntigravityToken(t *testing.T) {
	oauthProv := &warp.ModelProvider{
		Spec: warp.ModelProviderSpec{
			Type: "antigravity",
			Auth: &warp.ProviderAuth{Type: warp.AuthTypeOAuth2},
		},
	}

	gotOAuth := toGatewayProvider(oauthProv)
	if gotOAuth.Auth == nil || gotOAuth.Auth.Type != auth.TypeOAuth2 || gotOAuth.Auth.Token != nil {
		t.Fatalf("expected oauth2 auth with nil Token, got %+v", gotOAuth.Auth)
	}

	bearerProv := &warp.ModelProvider{
		Spec: warp.ModelProviderSpec{
			Type: "antigravity",
			Auth: &warp.ProviderAuth{Type: warp.AuthTypeBearer, Token: "${env:ANTIGRAVITY_TOKEN}"},
		},
	}

	gotBearer := toGatewayProvider(bearerProv)
	if gotBearer.Auth == nil || gotBearer.Auth.Type != auth.TypeBearer || gotBearer.Auth.Token == nil ||
		gotBearer.Auth.Token.Env != "ANTIGRAVITY_TOKEN" {
		t.Fatalf("expected bearer auth with Token.Env=ANTIGRAVITY_TOKEN, got %+v", gotBearer.Auth)
	}
}
