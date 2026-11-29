package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func newTestDaemon(t *testing.T, pool gateway.Pool) *Daemon {
	t.Helper()
	runDir := shortTempDir(t)
	sockPath := filepath.Join(runDir, "b.sock")
	lockPath := filepath.Join(runDir, "b.lock")
	d, err := New(Config{
		SocketPath:  sockPath,
		LockPath:    lockPath,
		GatewayPool: pool,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	t.Cleanup(func() {
		_ = d.Close(context.Background())
	})
	return d
}

func TestResidentWorkspaceTrustTransitions(t *testing.T) {
	testutils.SetupXDG(t, "resident-trust")
	root := t.TempDir()
	child := filepath.Join(root, "subproject")
	if err := os.WriteFile(filepath.Join(root, "WORKSPACE.md"), []byte("# Workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newTestDaemon(t, gateway.NewPool())
	var residents []*workspaceRuntime
	for _, dir := range []string{filepath.Join(root, "sibling"), child} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		rt, err := d.workspace(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		residents = append(residents, rt)
	}
	check := func(want bool) {
		t.Helper()
		for _, rt := range residents {
			if rt.ws.IsRestricted() != want {
				t.Fatalf("%s restricted: want %v", rt.dir, want)
			}
		}
	}
	trust := func() {
		t.Helper()
		if err := d.TrustWorkspace(t.Context(), api.TrustFolderRequest{Path: root, Scope: api.TrustScopeParent}); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	trust()
	check(false)
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("TEST=changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.ReloadWorkspace(t.Context(), child); err != nil {
		t.Fatal(err)
	}
	check(true)
	trust()
	check(false)
	if err := d.RevokeTrust(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestTrustWorkspaceRollsBackTrustOnReloadFailure(t *testing.T) {
	testutils.SetupXDG(t, "trust-rollback")

	dir := t.TempDir()
	d := newTestDaemon(t, gateway.NewPool())
	if _, err := d.workspace(t.Context(), dir); err != nil {
		t.Fatal(err)
	}

	// A syntactically invalid .env hashes fine in TrustFolder but fails PrepareReload.
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("BROKEN=\"unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := d.TrustWorkspace(t.Context(), api.TrustFolderRequest{Path: dir, Scope: api.TrustScopeFolder}); err == nil {
		t.Fatal("expected TrustWorkspace to fail when reload fails on invalid .env")
	}

	trusted, _, err := workspace.IsTrusted(dir)
	if err != nil {
		t.Fatalf("IsTrusted: %v", err)
	}
	if trusted {
		t.Fatal("workspace remained persisted as trusted after failed TrustWorkspace reload")
	}

	var apiErr *errs.Error
	err = d.TrustWorkspace(t.Context(), api.TrustFolderRequest{Path: dir, Scope: api.TrustScope("invalid")})
	if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Fatalf("invalid trust scope: got %v, want 400 APIError", err)
	}
}

func TestTrustWorkspaceParentRollbackRestrictsResidentSibling(t *testing.T) {
	testutils.SetupXDG(t, "parent-trust-rollback")
	parent := t.TempDir()
	d := newTestDaemon(t, gateway.NewPool())
	openChild := func(name string) *workspaceRuntime {
		t.Helper()
		dir := filepath.Join(parent, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		rt, err := d.workspace(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	good := openChild("good")
	broken := openChild("broken")
	if err := os.WriteFile(filepath.Join(broken.dir, ".env"), []byte("BROKEN=\"unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	req := api.TrustFolderRequest{Path: parent, Scope: api.TrustScopeParent}
	if err := d.TrustWorkspace(t.Context(), req); err == nil {
		t.Fatal("expected parent trust to fail on broken workspace reload")
	}
	if _, found, err := workspace.LookupTrustEntry(parent); err != nil || found {
		t.Errorf("persisted parent trust: found=%v err=%v, want false and nil", found, err)
	}
	if !good.Workspace().IsRestricted() {
		t.Error("healthy resident sibling remained unrestricted after rollback")
	}
}

func TestRuntimeSharesGatewayAcrossModelOverrides(t *testing.T) {
	ctx := context.Background()
	testutils.SetupXDG(t, "tasksmith-catalog-pool-test")
	pool := gateway.NewPool()
	defer checkClose(t, pool)
	d := newTestDaemon(t, pool)

	var runtimes []*workspaceRuntime
	for _, limit := range []int{8000, 16000} {
		root := t.TempDir()
		dir := filepath.Join(root, ".agents")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := fmt.Sprintf("apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: local\nspec:\n  type: ollama\n  models:\n    - id: sample\n      limits:\n        context: %d\n", limit)
		if err := os.WriteFile(filepath.Join(dir, "local.provider.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		rt, err := d.workspace(ctx, root)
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
	workspaceManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: catalog-test\nspec:\n  projects: [\".\"]\n---\n"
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
		content := fmt.Sprintf("apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: local\nspec:\n  type: ollama\n  defaultModels:\n    completion: sample\n  models:\n    - id: sample\n      limits:\n        context: %d\n        output: 1000\n", context)
		if err := os.WriteFile(provider, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeProvider(8000)

	pool := gateway.NewPool()
	defer checkClose(t, pool)
	d := newTestDaemon(t, pool)

	rt, err := d.workspace(ctx, root)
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

type failingReloadPool struct {
	gateway.Pool
	fail bool
}

func (p *failingReloadPool) Acquire(ctx context.Context, cfg gateway.Config) (gateway.Gateway, error) {
	if p.fail {
		return nil, fmt.Errorf("provider unavailable")
	}
	return p.Pool.Acquire(ctx, cfg)
}

func TestReloadRefreshesModelDiagnostics(t *testing.T) {
	ctx := context.Background()
	testutils.SetupXDG(t, "tasksmith-runtime-test")
	root := t.TempDir()
	workspaceManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: reload-test\nspec:\n  projects: [\".\", \"sub\"]\n---\n"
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
		content := fmt.Sprintf("apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: local\nspec:\n  type: ollama\n  defaultModels:\n    completion: sample\n  models:\n    - id: sample\n      capabilities:\n        completion: true\n        temperature: %t\n", supported)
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
		content := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: custom\nspec:\n" + spec + "---\nHelpful.\n"
		if err := os.WriteFile(agent, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeAgent(true)
	writeProvider(false)
	pool := &failingReloadPool{Pool: gateway.NewPool()}
	defer checkClose(t, pool)
	d := newTestDaemon(t, pool)

	rt, err := d.workspace(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := d.workspace(ctx, subdir)
	if err != nil {
		t.Fatal(err)
	}
	if sibling.SessionRuntime() != rt || rt.SessionRuntime() != rt {
		t.Fatal("shared sessions must use the owning runtime")
	}
	sess, _, err := rt.CreateSession(ctx, api.CreateSessionRequest{Title: "test", Config: api.SessionConfig{Agent: "custom", Model: "local/sample"}})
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
	if !ok || oldAgent.Def == nil || oldAgent.Def.Spec.Temperature == nil || !found || oldModel.Capabilities.Temperature == nil || *oldModel.Capabilities.Temperature || len(sess.Diagnostics) != 1 {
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
			created, _, err := rt.CreateSession(ctx, api.CreateSessionRequest{Title: "concurrent", Config: api.SessionConfig{Agent: "custom", Model: "local/sample"}})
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
	if gotBearer.Auth == nil || gotBearer.Auth.Type != auth.TypeBearer || gotBearer.Auth.Token == nil || gotBearer.Auth.Token.Env != "ANTIGRAVITY_TOKEN" {
		t.Fatalf("expected bearer auth with Token.Env=ANTIGRAVITY_TOKEN, got %+v", gotBearer.Auth)
	}
}
