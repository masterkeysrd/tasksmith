package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/warp"
)

func TestRuntimeSharesGatewayAcrossModelOverrides(t *testing.T) {
	ctx := context.Background()
	pool := gateway.NewPool()

	d := newManager(t, pool)

	var runtimes []*runtime.Workspace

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
		manifest := filepath.Join(rt.Dir(), ".agents", "local.provider.yaml")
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

	d := newManager(t, pool)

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

	d := newManager(t, pool)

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

type providerConfigPool struct {
	failingReloadPool
	config gateway.Config
}

func (p *providerConfigPool) Acquire(ctx context.Context, cfg gateway.Config) (gateway.Gateway, error) {
	p.config = cfg
	return p.failingReloadPool.Acquire(ctx, cfg)
}

func TestWorkspaceProviderAuth(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, ".agents", "providers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	absolute := filepath.Join(t.TempDir(), "token")

	cases := []struct {
		name   string
		driver string
		kind   auth.Type
		token  string
		want   *auth.CredentialSource
	}{
		{
			name:   "home",
			driver: "openai",
			kind:   auth.TypeBearer,
			token:  "${file:~/token}",
			want:   &auth.CredentialSource{File: filepath.Join(home, "token")},
		},
		{
			name:   "relative",
			driver: "openai",
			kind:   auth.TypeBearer,
			token:  "${file:./tokens/upstream}",
			want:   &auth.CredentialSource{File: filepath.Join(dir, "tokens", "upstream")},
		},
		{
			name:   "absolute",
			driver: "openai",
			kind:   auth.TypeBearer,
			token:  "${file:" + absolute + "}",
			want:   &auth.CredentialSource{File: absolute},
		},
		{
			name:   "oauth",
			driver: "antigravity",
			kind:   auth.TypeOAuth2,
		},
		{
			name:   "bearer",
			driver: "antigravity",
			kind:   auth.TypeBearer,
			token:  "${env:ANTIGRAVITY_TOKEN}",
			want:   &auth.CredentialSource{Env: "ANTIGRAVITY_TOKEN"},
		},
	}
	for _, tc := range cases {
		manifest := fmt.Sprintf("apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: %s\nspec:\n"+
			"  type: %s\n  auth:\n    type: %s\n", tc.name, tc.driver, tc.kind)
		if tc.token != "" {
			manifest += fmt.Sprintf("    token: %q\n", tc.token)
		}

		if err := os.WriteFile(filepath.Join(dir, tc.name+".provider.yaml"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	pool := &providerConfigPool{}
	if _, err := newManager(t, pool).Open(t.Context(), root); err != nil {
		t.Fatal(err)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, provider := range pool.config.Providers {
				if provider.Name != tc.name {
					continue
				}

				got := provider.Auth
				if got == nil {
					t.Fatal("gateway provider missing auth configuration")
				}

				if got.Type != tc.kind || !reflect.DeepEqual(got.Token, tc.want) {
					t.Fatalf("auth = %s %+v, want %s %+v", got.Type, got.Token, tc.kind, tc.want)
				}

				return
			}
			t.Fatal("provider missing from gateway configuration")
		})
	}
}

func TestGatewayAuthBlankToken(t *testing.T) {
	got := runtime.GatewayAuth(&warp.ProviderAuth{Type: warp.AuthTypeBearer, Token: "   "}, t.TempDir())
	if got == nil || got.Type != auth.TypeBearer || got.Token != nil {
		t.Fatalf("blank bearer credential: %+v", got)
	}
}
