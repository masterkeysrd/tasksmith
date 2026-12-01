package driver

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type Environment struct{ manifest string }

func NewEnvironment() *Environment {
	return &Environment{manifest: "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"}
}

type TestEnv struct {
	ws  *testutil.Workspace
	llm *FakeLLM
}

func (e *TestEnv) Workspace() *testutil.Workspace { return e.ws }

func (e *TestEnv) LLM() *FakeLLM { return e.llm }

type Driver struct {
	env         TestEnv
	daemon      Daemon
	diagnostics diagnostics
	sessionDirs sync.Map
}

func (d *Driver) Env() *TestEnv { return &d.env }

func (d *Driver) Daemon() *Daemon { return &d.daemon }

func (d *Driver) Sessions() Sessions { return Sessions{d} }

func (d *Driver) Workspaces() Workspaces { return Workspaces{d.daemon.cli} }

type options struct {
	cfg         daemon.Config
	ws          *testutil.Workspace
	trusted     bool
	existingXDG bool
}

type Option func(*options)

func WithPprof(v bool) Option { return func(o *options) { o.cfg.EnablePprof = v } }

func WithWorkspace(w *testutil.Workspace) Option { return func(o *options) { o.ws = w } }

func WithTrustedWorkspace(v bool) Option { return func(o *options) { o.trusted = v } }

func WithDisableMCPAutoConnect(v bool) Option {
	return func(o *options) { o.cfg.DisableMCPAutoConnect = v }
}

func WithIdleSessionTTL(v time.Duration) Option { return func(o *options) { o.cfg.IdleSessionTTL = v } }

func WithGatewayPool(p gateway.Pool) Option { return func(o *options) { o.cfg.GatewayPool = p } }

func IsolateXDG(t testing.TB) Option {
	t.Helper()
	testutils.SetupXDG(t, "tasksmith-integration")

	return func(o *options) { o.existingXDG = true }
}

func New(t testing.TB, shared *Environment, opts ...Option) *Driver {
	t.Helper()
	d := &Driver{}
	fake := &FakeLLM{}
	path := testutil.ShortSocketPath(t, "brain.sock")

	o := options{
		trusted: true,
		cfg: daemon.Config{
			SocketPath:            path,
			LockPath:              path + ".lock",
			GatewayPool:           fake,
			Logger:                log.New(&d.diagnostics, log.LevelDebug),
			DisableMCPAutoConnect: true,
		},
	}
	for _, opt := range opts {
		opt(&o)
	}

	if !o.existingXDG {
		testutils.SetupXDG(t, "tasksmith-integration")
	}

	if o.ws == nil {
		o.ws = testutil.NewWorkspace(t).WithManifest(shared.manifest)
	}

	if o.trusted {
		if err := workspace.TrustFolder(o.ws.Dir(), api.TrustScopeFolder); err != nil {
			t.Fatal(err)
		}
	}

	if custom, ok := o.cfg.GatewayPool.(*FakeLLM); ok {
		fake = custom
	}
	d.env = TestEnv{ws: o.ws, llm: fake}
	t.Cleanup(func() {
		if t.Failed() {
			d.dump(t)
		}
	})

	httpClient := unixHTTPClient(path)

	cli, err := client.New(path, client.WithCWD(o.ws.Dir()), client.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}

	srv, err := daemon.New(o.cfg)
	if err != nil {
		t.Fatal(err)
	}
	d.daemon = Daemon{
		cli:        cli,
		raw:        srv,
		httpClient: httpClient,
	}
	done := make(chan error, 1)

	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		httpClient.CloseIdleConnections()
		cancel()

		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}

		if err := srv.Close(context.Background()); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	testutil.Eventually(
		t,
		5*time.Second,
		"daemon health",
		func() error { _, err := cli.Health(t.Context()); return err },
	)

	return d
}
