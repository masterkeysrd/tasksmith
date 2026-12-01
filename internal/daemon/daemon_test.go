package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

type fakeProvider struct {
	mu           sync.Mutex
	chunkHandler func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error)
	profiles     map[string]profile.Profile
}

func (p *fakeProvider) Name() string                    { return "fake" }
func (p *fakeProvider) ListProfiles() []profile.Profile { return nil }
func (p *fakeProvider) GetProfile(id string) (profile.Profile, bool) {
	if p.profiles != nil {
		if prof, ok := p.profiles[id]; ok {
			return prof, true
		}
	}

	return profile.Profile{}, false
}
func (p *fakeProvider) SearchProfiles(string) []profile.Profile { return nil }
func (p *fakeProvider) OverrideProfile(string, profile.Profile) {}

func (p *fakeProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	fn := p.chunkHandler
	p.mu.Unlock()

	if fn != nil {
		return fn(ctx, req)
	}

	chunks := []string{"Hello", " from ", "daemon!"}
	respID := uuid.NewString()

	return func(yield func(message.AssistantChunk, error) bool) {
		for i, text := range chunks {
			if err := ctx.Err(); err != nil {
				yield(message.AssistantChunk{}, err)
				return
			}

			ch := message.AssistantChunk{
				ID:    respID,
				Model: req.Model,
				Content: []message.Block{
					&message.TextBlock{Text: text},
				},
				Done: i == len(chunks)-1,
			}
			if !yield(ch, nil) {
				return
			}
		}
	}, nil
}

type fakeGateway struct {
	provider  *fakeProvider
	providers []gateway.ProviderInfo
	models    map[string][]profile.Profile
}

func (g *fakeGateway) LLM(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*llm.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return llm.NewModel(g.provider, string(model.ID), &cfg)
}

func (g *fakeGateway) Decision(context.Context, models.Model, llm.ModelConfig) (*decision.Model, error) {
	return nil, gateway.ErrUnsupportedCapability
}

func (g *fakeGateway) Embedding(context.Context, models.Model) (*embedding.Model, error) {
	return nil, gateway.ErrUnsupportedCapability
}

func (g *fakeGateway) ListProviders() []gateway.ProviderInfo {
	return g.providers
}

func (g *fakeGateway) ListModels(_ context.Context, provider string) ([]profile.Profile, bool, error) {
	models, ok := g.models[provider]
	return models, ok, nil
}

func (g *fakeGateway) GetProfile(qualifiedID string) (profile.Profile, bool) {
	id := models.ID(qualifiedID)
	if g.provider != nil {
		if prof, found := g.provider.GetProfile(id.Name()); found {
			return prof, true
		}

		if prof, found := g.provider.GetProfile(string(id)); found {
			return prof, true
		}
	}

	return profile.Profile{}, false
}

func (g *fakeGateway) Quota(context.Context, models.Model) (*api.ModelQuota, error) {
	return nil, nil
}

func (g *fakeGateway) QuotaSnapshots(context.Context) (*api.QuotaSnapshotResponse, error) {
	return &api.QuotaSnapshotResponse{}, nil
}

func (g *fakeGateway) QuotaCapable(models.Model) bool { return false }

func (g *fakeGateway) Close() error { return nil }

type fakeGatewayPool struct {
	gw       *fakeGateway
	closeErr error
}

func newFakeGatewayPool(prov *fakeProvider) *fakeGatewayPool {
	if prov == nil {
		prov = &fakeProvider{}
	}

	return &fakeGatewayPool{
		gw: &fakeGateway{provider: prov},
	}
}

func (p *fakeGatewayPool) Acquire(ctx context.Context, _ gateway.Config) (gateway.Gateway, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return p.gw, nil
}

func (p *fakeGatewayPool) Release(gateway.Gateway) error { return nil }

func (p *fakeGatewayPool) Close() error {
	return p.closeErr
}

func shortTempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("/tmp", "tsd-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}

	if eval, err := filepath.EvalSymlinks(dir); err == nil {
		dir = eval
	}
	dir = filepath.Clean(dir)
	t.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})

	return dir
}

func setupDaemonTest(t *testing.T, prov *fakeProvider) (*Daemon, *client.Client, string) {
	t.Helper()

	testutils.SetupXDG(t, "tasksmith-daemon-test")

	runDir := shortTempDir(t)
	sockPath := filepath.Join(runDir, "b.sock")
	lockPath := filepath.Join(runDir, "b.lock")

	srv, err := New(Config{
		SocketPath:  sockPath,
		LockPath:    lockPath,
		GatewayPool: newFakeGatewayPool(prov),
		Logger:      log.Default(),
		// Workspace manifests in these tests declare real MCP commands and
		// endpoints; connecting them would spawn processes and reach the network.
		DisableMCPAutoConnect: true,
	})
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}

	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.Close(context.Background())
	})

	wsDir := shortTempDir(t)
	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	cli, err := client.New(sockPath, client.WithCWD(wsDir))
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	return srv, cli, wsDir
}

func TestDaemonPprofRoutes(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			testutils.SetupXDG(t, "daemon-pprof")

			dir := t.TempDir()

			d, err := New(Config{
				SocketPath:  filepath.Join(dir, "b.sock"),
				LockPath:    filepath.Join(dir, "b.lock"),
				GatewayPool: newFakeGatewayPool(nil),
				Logger:      log.Default(),
				EnablePprof: enabled,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = d.Close(t.Context()) }()

			for _, path := range []string{"/debug/pprof/", "/debug/pprof/goroutineleak?debug=1"} {
				rec := httptest.NewRecorder()
				d.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

				if !enabled {
					if rec.Code != http.StatusNotFound {
						t.Errorf("GET %s = %d, want 404", path, rec.Code)
					}

					continue
				}

				if rec.Code != http.StatusOK {
					t.Fatalf("GET %s = %d, want 200", path, rec.Code)
				}

				if strings.Contains(path, "?debug=1") {
					var total int

					_, err := fmt.Sscanf(rec.Body.String(), "goroutineleak profile: total %d", &total)
					if err != nil || total < 0 {
						t.Fatalf("unexpected goroutineleak profile: %s", rec.Body)
					}
				}
			}
		})
	}
}

func TestDaemonShutdownGoroutineLeaks(t *testing.T) {
	labels := pprof.Labels("daemon-cycle", t.Name())
	t.Run("cycle", func(t *testing.T) {
		pprof.Do(t.Context(), labels, func(ctx context.Context) {
			d, cli, _ := setupDaemonTest(t, nil)
			if _, err := cli.Health(ctx); err != nil {
				t.Fatal(err)
			}

			if err := d.Close(ctx); err != nil {
				t.Fatal(err)
			}
		})
	})

	var leaks strings.Builder
	if err := pprof.Lookup("goroutineleak").WriteTo(&leaks, 1); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(leaks.String(), `"daemon-cycle":"`+t.Name()+`"`) {
		t.Fatalf("goroutines leaked by daemon cycle:\n%s", leaks.String())
	}
}

type closeTestOAuthDriver struct {
	auth.BrowserOAuthDriver
	closeErr error
	closes   int
}

func (d *closeTestOAuthDriver) Close() error {
	d.closes++
	return d.closeErr
}

type waitingGatewayPool struct {
	gateway.Pool
	driverStarted <-chan struct{}
}

func (p waitingGatewayPool) Close() error {
	select {
	case <-p.driverStarted:
		return nil
	case <-time.After(time.Second):
		return errors.New("OAuth driver did not start closing alongside the gateway pool")
	}
}

type signalingDriver struct {
	auth.BrowserOAuthDriver
	started chan struct{}
}

func (d signalingDriver) Close() error {
	close(d.started)
	return nil
}

func TestDaemonCloseOverlapsSubsystemsAndReleasesLock(t *testing.T) {
	d, _, _ := setupDaemonTest(t, nil)
	started := make(chan struct{})
	d.cfg.GatewayPool = waitingGatewayPool{Pool: d.cfg.GatewayPool, driverStarted: started}
	d.auth = auth.NewManager(auth.ManagerConfig{
		BrowserDrivers: map[string]auth.BrowserOAuthDriver{
			"test": signalingDriver{started: started},
		},
	})

	start := time.Now()

	if err := d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	lock, err := sys.AcquireLock(d.cfg.LockPath)
	if err != nil {
		t.Fatalf("lock unavailable after shutdown: %v", err)
	}

	if err := sys.ReleaseLock(lock); err != nil {
		t.Fatal(err)
	}

	if elapsed := time.Since(start); elapsed >= lockRetryTimeout {
		t.Fatalf("shutdown exceeded replacement daemon's handoff budget: %v", elapsed)
	}
}

func TestDaemonCloseAggregatesPoolAndOAuthDriverErrors(t *testing.T) {
	const provider = providers.ClaudeCodeName

	original, ok := auth.GetBrowserOAuthDriver(provider)
	if !ok {
		t.Fatalf("browser OAuth driver %q not registered", provider)
	}
	driver := &closeTestOAuthDriver{
		BrowserOAuthDriver: original,
		closeErr:           errors.New("browser OAuth driver close failed"),
	}
	auth.RegisterBrowserOAuthDriver(provider, driver)
	t.Cleanup(func() { auth.RegisterBrowserOAuthDriver(provider, original) })

	dir := t.TempDir()
	t.Cleanup(xdg.ClearCache)
	t.Setenv("XDG_DATA_HOME", dir)
	xdg.ClearCache()

	pool := newFakeGatewayPool(nil)
	pool.closeErr = errors.New("gateway pool close failed")

	d, err := New(Config{
		SocketPath:  filepath.Join(dir, "daemon.sock"),
		LockPath:    filepath.Join(dir, "daemon.lock"),
		GatewayPool: pool,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	err = d.Close(t.Context())
	for _, want := range []error{pool.closeErr, driver.closeErr} {
		if !errors.Is(err, want) {
			t.Errorf("Close() = %v, want it to contain %v", err, want)
		}
	}

	if again := d.Close(t.Context()); again != err {
		t.Errorf("second Close() = %v, want the original result %v", again, err)
	}

	if driver.closes != 1 {
		t.Errorf("driver close count = %d, want 1", driver.closes)
	}
}

func TestConfigValidateAndDefaultPaths(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-daemon-cfg-test")

	sockPath, err := DefaultSocketPath()
	if err != nil || sockPath == "" {
		t.Fatalf("DefaultSocketPath() = (%q, %v)", sockPath, err)
	}

	lockPath, err := DefaultLockPath()
	if err != nil || lockPath == "" {
		t.Fatalf("DefaultLockPath() = (%q, %v)", lockPath, err)
	}

	pool := newFakeGatewayPool(nil)
	logger := log.Default()

	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "missing SocketPath",
			cfg: Config{
				LockPath:    lockPath,
				GatewayPool: pool,
				Logger:      logger,
			},
		},
		{
			name: "missing LockPath",
			cfg: Config{
				SocketPath:  sockPath,
				GatewayPool: pool,
				Logger:      logger,
			},
		},
		{
			name: "missing GatewayPool",
			cfg: Config{
				SocketPath: sockPath,
				LockPath:   lockPath,
				Logger:     logger,
			},
		},
		{
			name: "missing Logger",
			cfg: Config{
				SocketPath:  sockPath,
				LockPath:    lockPath,
				GatewayPool: pool,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("Validate() error = %v, want %v", err, ErrInvalidConfig)
			}

			if _, err := New(tc.cfg); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("New() error = %v, want %v", err, ErrInvalidConfig)
			}
		})
	}
}

func TestLockfileSingleInstanceProtection(t *testing.T) {
	runDir := shortTempDir(t)
	sock1 := filepath.Join(runDir, "1.sock")
	sock2 := filepath.Join(runDir, "2.sock")
	lockPath := filepath.Join(runDir, "shared.lock")

	srv1, err := New(Config{
		SocketPath:  sock1,
		LockPath:    lockPath,
		GatewayPool: newFakeGatewayPool(nil),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New srv1: %v", err)
	}

	if err := srv1.Start(context.Background()); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer func() {
		_ = srv1.Close(context.Background())
	}()

	srv2, err := New(Config{
		SocketPath:  sock2,
		LockPath:    lockPath,
		GatewayPool: newFakeGatewayPool(nil),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New srv2: %v", err)
	}

	if err := srv2.Start(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("srv2.Start error = %v, want %v", err, ErrAlreadyRunning)
	}

	// After closing srv1, srv2 can acquire the lock and start cleanly.
	if err := srv1.Close(context.Background()); err != nil {
		t.Fatalf("srv1.Close: %v", err)
	}

	if err := srv2.Start(context.Background()); err != nil {
		t.Fatalf("srv2.Start after srv1 closed: %v", err)
	}
	_ = srv2.Close(context.Background())
}

func TestLockPathForSocket(t *testing.T) {
	tests := []struct {
		socket string
		want   string
	}{
		{"/run/tasksmith/brain.sock", "/run/tasksmith/brain.lock"},
		{"relative/brain.sock", "relative/brain.lock"},
		{"/run/tasksmith/custom.sock", "/run/tasksmith/custom.lock"},
		{"/run/tasksmith/odd", "/run/tasksmith/odd.lock"},
	}
	for _, tt := range tests {
		if got := LockPathForSocket(tt.socket); got != tt.want {
			t.Errorf("LockPathForSocket(%q) = %q, want %q", tt.socket, got, tt.want)
		}
	}
}

// TestStartRetriesLockDuringTeardown simulates the version-upgrade handoff: the
// previous daemon already closed its socket but still holds brain.lock while it
// finishes teardown. A replacement daemon must wait briefly for the lock and
// then start cleanly instead of exiting with ErrAlreadyRunning.
func TestStartRetriesLockDuringTeardown(t *testing.T) {
	runDir := shortTempDir(t)
	sock := filepath.Join(runDir, "handoff.sock")
	lockPath := filepath.Join(runDir, "handoff.lock")

	staleLock, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock (simulated outgoing daemon): %v", err)
	}

	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = sys.ReleaseLock(staleLock)
	}()

	srv, err := New(Config{
		SocketPath:  sock,
		LockPath:    lockPath,
		GatewayPool: newFakeGatewayPool(nil),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	start := time.Now()

	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start during teardown handoff: %v", err)
	}

	if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
		t.Errorf("Start returned after %v, expected it to wait for the lock handoff", elapsed)
	}
	_ = srv.Close(context.Background())
}

// TestStartFailsFastWhenSocketAlive verifies that when a daemon is both holding
// the lock and serving the socket, a second Start fails immediately with
// ErrAlreadyRunning annotated with the holder pid instead of burning the retry window.
func TestStartFailsFastWhenSocketAlive(t *testing.T) {
	runDir := shortTempDir(t)
	sock := filepath.Join(runDir, "alive.sock")
	lockPath := filepath.Join(runDir, "alive.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	defer func() {
		_ = sys.ReleaseLock(held)
	}()

	ln, err := sys.ListenUnix(context.Background(), sock)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer func() {
		_ = ln.Close()
	}()

	srv, err := New(Config{
		SocketPath:  sock,
		LockPath:    lockPath,
		GatewayPool: newFakeGatewayPool(nil),
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	start := time.Now()

	err = srv.Start(context.Background())
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("Start error = %v, want %v", err, ErrAlreadyRunning)
	}

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Start took %v with a live socket holder, want fast failure", elapsed)
	}

	if !strings.Contains(err.Error(), fmt.Sprintf("held by pid=%d", os.Getpid())) {
		t.Errorf("Start error = %q, want it to name the holder pid", err)
	}
}

func TestSubprojectSandboxTrustIsolation(t *testing.T) {
	ctx := context.Background()
	srv, cli, wsDir := setupDaemonTest(t, nil)

	untrustedSubDir := filepath.Join(wsDir, "packages", "untrusted")
	if err := os.MkdirAll(untrustedSubDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(wsDir, "WORKSPACE.md"),
		[]byte(
			"---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: trust-iso\nspec:\n"+
				"  projects: [\".\", \"packages/untrusted\"]\n---\n",
		),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// Open the UNTRUSTED subproject FIRST to ensure it does not taint the trusted root,
	// and trusted root does not taint the untrusted subproject.
	subCLI := cli.WithCWD(untrustedSubDir)
	rootCLI := cli.WithCWD(wsDir)

	subWS, err := subCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("subCLI.GetWorkspace: %v", err)
	}

	if !subWS.IsRestricted {
		t.Fatalf("expected untrusted subproject IsRestricted=true, got false")
	}

	subSbx, err := subCLI.GetSandbox(ctx)
	if err != nil {
		t.Fatalf("subCLI.GetSandbox: %v", err)
	}

	if !subSbx.Restricted {
		t.Fatalf("expected untrusted subproject Sandbox.Restricted=true, got false")
	}

	rootWS, err := rootCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("rootCLI.GetWorkspace: %v", err)
	}

	if rootWS.IsRestricted {
		t.Fatalf("expected trusted root IsRestricted=false even after untrusted subproject opened first")
	}

	rootSbx, err := rootCLI.GetSandbox(ctx)
	if err != nil {
		t.Fatalf("rootCLI.GetSandbox: %v", err)
	}

	if rootSbx.Restricted {
		t.Fatalf("expected trusted root Sandbox.Restricted=false even after untrusted subproject opened first")
	}

	// Update sandbox settings with allowUnsandboxed=true on trusted root:
	// trusted root keeps allowUnsandboxed=true, untrusted subproject keeps it forced false.
	trueVal := true
	if _, err := rootCLI.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeProject,
		Settings: api.SandboxSettings{AllowUnsandboxed: &trueVal},
	}); err != nil {
		t.Fatalf("rootCLI.UpdateSandbox: %v", err)
	}

	subSess, err := subCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "untrusted-sub"})
	if err != nil {
		t.Fatalf("subCLI.CreateSession: %v", err)
	}

	rootSess, err := rootCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "trusted-root"})
	if err != nil {
		t.Fatalf("rootCLI.CreateSession: %v", err)
	}

	subRT, err := srv.workspace(ctx, untrustedSubDir)
	if err != nil {
		t.Fatalf("srv.workspace(untrustedSubDir): %v", err)
	}

	rootRT, err := srv.workspace(ctx, wsDir)
	if err != nil {
		t.Fatalf("srv.workspace(wsDir): %v", err)
	}

	subEff, err := subRT.SandboxConfig().Effective()
	if err != nil {
		t.Fatalf("subRT.SandboxConfig().Effective: %v", err)
	}

	rootEff, err := rootRT.SandboxConfig().Effective()
	if err != nil {
		t.Fatalf("rootRT.SandboxConfig().Effective: %v", err)
	}

	if subEff.AllowUnsandboxed {
		t.Errorf("untrusted subproject AllowUnsandboxed = true, want false")
	}

	if !rootEff.AllowUnsandboxed {
		t.Errorf("trusted root AllowUnsandboxed = false, want true")
	}

	liveSub, err := subRT.GetSession(ctx, subSess.ID)
	if err != nil || !liveSub.Sandbox.ReadOnly() {
		t.Errorf("liveSub.Sandbox.ReadOnly = (%v, %v), want true", liveSub != nil && liveSub.Sandbox.ReadOnly(), err)
	}

	liveRoot, err := rootRT.GetSession(ctx, rootSess.ID)
	if err != nil || liveRoot.Sandbox.ReadOnly() {
		t.Errorf(
			"liveRoot.Sandbox.ReadOnly = (%v, %v), want false",
			liveRoot != nil && liveRoot.Sandbox.ReadOnly(),
			err,
		)
	}

	// Reloading root must leave root unrestricted and untrusted subproject restricted.
	if err := rootCLI.ReloadWorkspace(ctx); err != nil {
		t.Fatalf("rootCLI.ReloadWorkspace: %v", err)
	}

	if sbxNow, err := rootCLI.GetSandbox(ctx); err != nil || sbxNow.Restricted {
		t.Fatalf("rootCLI.GetSandbox = (%+v, %v), want Restricted=false", sbxNow, err)
	}

	if subSbxNow, err := subCLI.GetSandbox(ctx); err != nil || !subSbxNow.Restricted {
		t.Fatalf("subCLI.GetSandbox = (%+v, %v), want Restricted=true", subSbxNow, err)
	}
}

func TestStructuredContentConversionFailure(t *testing.T) {
	tool := &message.Tool{
		ID: "result", ToolCallID: "call",
		StructuredContent: make(chan int),
	}
	converted, err := session.ToAPIMessage(tool)

	var unsupported *json.UnsupportedTypeError
	if converted != nil || !errors.As(err, &unsupported) {
		t.Fatalf("ToAPIMessage = (%+v, %v), want an unsupported type error", converted, err)
	}
	entry := timeline.NewMessageEntry(tool)

	_, entryErr := session.ToAPITimelineEntry(*entry)
	if entryErr == nil || !errors.As(entryErr, &unsupported) {
		t.Fatalf("ToAPITimelineEntry = %v, want unsupported type error", entryErr)
	}
}

func TestInvalidProviderManifestIsolatedInDaemon(t *testing.T) {
	ctx := context.Background()
	xdgDir := shortTempDir(t)
	t.Cleanup(xdg.ClearCache)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdgDir, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdgDir, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(xdgDir, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(xdgDir, "run"))
	t.Setenv("HEALTHY_TEST_KEY", "sk-healthy-daemon")
	xdg.ClearCache()

	runDir := shortTempDir(t)
	sockPath := filepath.Join(runDir, "daemon.sock")
	lockPath := filepath.Join(runDir, "daemon.lock")

	pool := gateway.NewPool()

	srv, err := New(Config{
		SocketPath:            sockPath,
		LockPath:              lockPath,
		GatewayPool:           pool,
		Logger:                log.Default(),
		DisableMCPAutoConnect: true,
	})
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}

	if err := srv.Start(ctx); err != nil {
		t.Fatalf("daemon.Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	wsDir := shortTempDir(t)
	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	wsManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: fault-isolation\n" +
		"spec:\n  defaultProvider: healthy\n  defaultModels:\n    completion: gpt-4o\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	brokenManifest := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: broken-anthropic
spec:
  type: anthropic
  auth:
    type: env
    token: "${env:ANTHROPIC_API_KEY}"
  models:
    - id: claude-sonnet-5-5
      name: claude-sonnet-5-5
`
	healthyManifest := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: healthy
spec:
  type: openai
  auth:
    type: bearer
    token: "${env:HEALTHY_TEST_KEY}"
  models:
    - id: gpt-4o
      name: gpt-4o
`

	if err := os.WriteFile(
		filepath.Join(provDir, "broken-anthropic.provider.yaml"),
		[]byte(brokenManifest),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(provDir, "healthy.provider.yaml"),
		[]byte(healthyManifest),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	cli, err := client.New(sockPath, client.WithCWD(wsDir))
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	wsProviders, err := cli.ListWorkspaceProviders(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaceProviders failed: %v", err)
	}

	statusByName := make(map[string]api.WorkspaceProvider)
	for _, p := range wsProviders {
		statusByName[p.Name] = p
	}

	if got := statusByName["broken-anthropic"]; got.Status != "invalid_config" || got.HasKey {
		t.Errorf("broken-anthropic provider = %+v, want Status=invalid_config HasKey=false", got)
	}

	if got := statusByName["healthy"]; got.Status != "active" || !got.HasKey {
		t.Errorf("healthy provider = %+v, want Status=active HasKey=true", got)
	}

	if _, err := cli.GetWorkspaceStatus(ctx); err != nil {
		t.Fatalf("GetWorkspaceStatus failed: %v", err)
	}

	wsInfo, err := cli.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("GetWorkspace failed: %v", err)
	}

	if !slices.ContainsFunc(wsInfo.Warnings, func(w string) bool {
		return strings.Contains(w, "broken-anthropic") && strings.Contains(w, "unknown auth type")
	}) {
		t.Errorf(
			"GetWorkspace warnings = %q, want warning naming broken-anthropic and unknown auth type",
			wsInfo.Warnings,
		)
	}

	modelList, err := cli.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}

	if !slices.ContainsFunc(modelList, func(m api.Model) bool { return m.ID == "healthy/gpt-4o" }) {
		t.Errorf("ListModels = %+v, want healthy/gpt-4o present", modelList)
	}

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Config: api.SessionConfig{Model: "healthy/gpt-4o"}})
	if err != nil {
		t.Fatalf("CreateSession targeting healthy provider failed: %v", err)
	}

	if sess.ID == "" {
		t.Fatal("CreateSession returned empty ID")
	}

	// Directly targeting the broken provider through the workspace gateway returns ErrInvalidConfig.
	rt, err := srv.workspace(ctx, wsDir)
	if err != nil {
		t.Fatalf("srv.workspace: %v", err)
	}

	if _, err := rt.Gateway().
		LLM(
			ctx,
			models.Model{ID: "broken-anthropic/claude-sonnet-5-5", ProviderType: "anthropic"},
			llm.ModelConfig{},
		); !errors.Is(
		err,
		gateway.ErrInvalidConfig,
	) {
		t.Errorf("gateway.LLM(broken-anthropic) = %v, want ErrInvalidConfig", err)
	}
}

func TestScanGlobalMCPsIncludesHomeAgents(t *testing.T) {
	home := t.TempDir()
	xdgCfg := filepath.Join(home, "xdg-config")
	t.Cleanup(xdg.ClearCache)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdgCfg)
	t.Setenv("TASKSMITH_APPNAME", "tasksmith")
	xdg.ClearCache()

	xdgMCPDir := filepath.Join(xdgCfg, "tasksmith", "agents", "mcps")

	homeMCPDir := filepath.Join(home, ".agents", "mcps")
	for _, dir := range []string{xdgMCPDir, homeMCPDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	for _, path := range []string{
		filepath.Join(xdgMCPDir, "alpha.mcp.yaml"),
		filepath.Join(xdgMCPDir, "shared.mcp.yaml"),
		filepath.Join(homeMCPDir, "shared.mcp.yaml"),
		filepath.Join(homeMCPDir, "beta.yaml"),
	} {
		if err := os.WriteFile(path, []byte("name: test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := (&Daemon{}).scanGlobalMCPs()

	want := []string{"alpha", "beta", "shared"}
	if !slices.Equal(got, want) {
		t.Fatalf("scanGlobalMCPs() = %v, want %v", got, want)
	}
}

type pausedGatewayPool struct {
	*fakeGatewayPool
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (p *pausedGatewayPool) Acquire(ctx context.Context, cfg gateway.Config) (gateway.Gateway, error) {
	if p.calls.Add(1) == 1 {
		close(p.entered)

		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return p.fakeGatewayPool.Acquire(ctx, cfg)
}

func TestWorkspaceOpenLifecycle(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprintf("shutdown=%t", shutdown), func(t *testing.T) {
			testutils.SetupXDG(t, "open-lifecycle")

			pool := &pausedGatewayPool{
				fakeGatewayPool: newFakeGatewayPool(nil),
				entered:         make(chan struct{}),
				release:         make(chan struct{}),
			}

			d, err := New(Config{
				SocketPath:            "brain.sock",
				LockPath:              "brain.lock",
				GatewayPool:           pool,
				Logger:                log.Default(),
				DisableMCPAutoConnect: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			release := sync.OnceFunc(func() { close(pool.release) })
			defer func() {
				release()
				_ = d.Close(t.Context())
			}()

			type result struct {
				rt  *runtime.Workspace
				err error
			}

			dir := t.TempDir()

			leaderCtx, cancelLeader := context.WithCancel(t.Context())
			defer cancelLeader()

			leaderRes := make(chan result, 1)

			go func() {
				rt, openErr := d.workspace(leaderCtx, dir)
				leaderRes <- result{rt: rt, err: openErr}
			}()

			<-pool.entered

			results := make(chan result, 8)
			for range cap(results) {
				go func() {
					rt, openErr := d.workspace(t.Context(), dir)
					results <- result{rt: rt, err: openErr}
				}()
			}

			// Canceling the leader request must not abort the shared open for healthy waiters.
			cancelLeader()

			select {
			case got := <-leaderRes:
				if !errors.Is(got.err, context.Canceled) {
					t.Fatalf("canceled leader: %v", got.err)
				}
			case <-time.After(time.Second):
				t.Fatal("leader did not unblock on cancellation")
			}

			health := make(chan []string, 1)
			go func() { health <- d.Workspaces() }()

			select {
			case paths := <-health:
				if len(paths) != 0 {
					t.Fatal(paths)
				}
			case <-time.After(time.Second):
				t.Fatal("health blocked on open")
			}

			other := t.TempDir()
			independent := make(chan error, 1)

			go func() {
				_, openErr := d.workspace(t.Context(), other)
				independent <- openErr
			}()

			select {
			case err := <-independent:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("unrelated workspace waited on slow open")
			}

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			if _, err := d.workspace(ctx, dir); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled waiter: %v", err)
			}

			closed := make(chan error, 1)

			if shutdown {
				// Daemon.Close cancels openCtx so shutdown does not hang waiting for release().
				go func() { closed <- d.Close(t.Context()) }()
			} else {
				release()
			}

			var first *runtime.Workspace

			for range cap(results) {
				got := <-results
				if shutdown {
					if got.err == nil {
						t.Fatal("open succeeded during close")
					}

					continue
				}

				if got.err != nil {
					t.Fatal(got.err)
				}

				if first != nil && first != got.rt {
					t.Fatal("distinct runtimes for one path")
				}
				first = got.rt
			}

			if shutdown {
				select {
				case err := <-closed:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("Close hung on in-flight workspace open")
				}

				if len(d.Workspaces()) != 0 {
					t.Fatal("workspace survived close")
				}
			}

			if pool.calls.Load() != 2 {
				t.Fatalf("gateway acquired %d times", pool.calls.Load())
			}
		})
	}
}

func TestDeleteSessionCancelsTitleGenerationWithoutDeadlock(t *testing.T) {
	testutils.SetupXDG(t, "delete-title-deadlock")

	titleStarted := make(chan struct{})
	titleCanceled := make(chan struct{})
	var titleOnce sync.Once

	provider := &fakeProvider{
		chunkHandler: func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			for _, msg := range req.Messages {
				if msg.Role() != message.RoleSystem {
					continue
				}

				for _, b := range msg.GetContent() {
					if tb, ok := b.(*message.TextBlock); ok && strings.Contains(strings.ToLower(tb.Text), "title") {
						titleOnce.Do(func() { close(titleStarted) })
						<-ctx.Done()
						close(titleCanceled)

						return nil, ctx.Err()
					}
				}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "ok"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d, err := New(Config{
		SocketPath:            "brain.sock",
		LockPath:              "brain.lock",
		GatewayPool:           newFakeGatewayPool(provider),
		Logger:                log.Default(),
		DisableMCPAutoConnect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(t.Context()) }()

	dir := t.TempDir()
	if err := workspace.TrustFolder(dir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	s, _, err := d.CreateSession(t.Context(), dir, api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if err := d.Send(t.Context(), dir, s.ID, api.SendRequest{Content: "hello world"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-titleStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("title generation did not start")
	}

	reloadDone := make(chan error, 1)
	go func() {
		reloadDone <- d.ReloadWorkspace(t.Context(), dir)
	}()

	deleteDone := make(chan error, 1)
	go func() {
		deleteDone <- d.DeleteSession(t.Context(), dir, s.ID)
	}()

	select {
	case <-titleCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("DeleteSession did not cancel in-flight title generation")
	}

	select {
	case err := <-deleteDone:
		if err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("DeleteSession deadlocked")
	}

	select {
	case err := <-reloadDone:
		if err != nil {
			t.Fatalf("ReloadWorkspace: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReloadWorkspace deadlocked")
	}
}

func TestUsageWhileRenamingSession(t *testing.T) {
	testutils.SetupXDG(t, "usage-rename")

	d, err := New(Config{
		SocketPath:            "brain.sock",
		LockPath:              "brain.lock",
		GatewayPool:           newFakeGatewayPool(nil),
		Logger:                log.Default(),
		DisableMCPAutoConnect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(t.Context()) }()

	dir := t.TempDir()
	if err := workspace.TrustFolder(dir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	s, _, err := d.CreateSession(t.Context(), dir, api.CreateSessionRequest{Title: "initial"})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)

	go func() {
		for i := range 30 {
			req := api.UpdateSessionRequest{Title: fmt.Sprint(i)}
			if _, err := d.UpdateSession(t.Context(), dir, s.ID, req); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()

	for range 30 {
		if _, err := d.Usage(t.Context(), dir, api.UsageRequest{}); err != nil {
			t.Fatal(err)
		}
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
