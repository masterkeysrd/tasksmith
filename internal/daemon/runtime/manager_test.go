package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/mcp"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func newManager(t *testing.T, pool gateway.Pool, options ...func(*runtime.ManagerConfig)) *runtime.Manager {
	t.Helper()

	cfg := runtime.ManagerConfig{
		GatewayPool:           pool,
		Logger:                log.Default(),
		Publisher:             broker.New(),
		Metrics:               metrics.NewLive(nil, nil),
		DisableMCPAutoConnect: true,
	}
	for _, option := range options {
		option(&cfg)
	}

	m := runtime.NewManager(cfg)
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

type pausedGatewayPool struct {
	gateway.Pool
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

	return p.Pool.Acquire(ctx, cfg)
}

func TestWorkspaceOpenLifecycle(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprintf("shutdown=%t", shutdown), func(t *testing.T) {
			pool := &pausedGatewayPool{
				Pool:    gateway.NewPool(),
				entered: make(chan struct{}),
				release: make(chan struct{}),
			}

			d := newManager(t, pool)

			release := sync.OnceFunc(func() { close(pool.release) })
			defer func() {
				release()
				_ = d.Close()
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
				rt, openErr := d.Open(leaderCtx, dir)
				leaderRes <- result{rt: rt, err: openErr}
			}()

			<-pool.entered

			results := make(chan result, 8)
			for range cap(results) {
				go func() {
					rt, openErr := d.Open(t.Context(), dir)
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
			go func() { health <- d.Names() }()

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
				_, openErr := d.Open(t.Context(), other)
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

			if _, err := d.Open(ctx, dir); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled waiter: %v", err)
			}

			closed := make(chan error, 1)

			if shutdown {
				// Daemon.Close cancels openCtx so shutdown does not hang waiting for release().
				go func() { d.StopOpening(); closed <- d.Close() }()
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

				if len(d.Names()) != 0 {
					t.Fatal("workspace survived close")
				}
			}

			if pool.calls.Load() != 2 {
				t.Fatalf("gateway acquired %d times", pool.calls.Load())
			}
		})
	}
}

func TestManagerSnapshotsAndClose(t *testing.T) {
	m := newManager(t, gateway.NewPool())
	ctx := t.Context()

	if _, err := m.Open(ctx, " "); !errors.Is(err, runtime.ErrEmptyWorkspace) || !errs.IsKind(err, errs.Invalid) {
		t.Fatalf("empty workspace: %v", err)
	}

	rt, err := m.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := rt.Workspace().RootDir()

	names := m.Names()
	if len(names) != 1 || names[0] != root {
		t.Fatalf("open workspace names: %v", names)
	}
	names[0] = "changed"

	if next := m.Names(); len(next) != 1 || next[0] != root {
		t.Fatalf("snapshot mutation changed manager names: %v", next)
	}

	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := rt.MCPRuntime().RestartMCP(ctx, "notes"); !errors.Is(err, mcp.ErrManagerClosed) {
		t.Fatalf("MCP request holding a workspace across shutdown: %v", err)
	}

	if len(m.Names()) != 0 {
		t.Fatal("closed manager still lists workspaces")
	}

	if _, err := m.Open(ctx, root); !errors.Is(err, runtime.ErrClosed) || !errs.IsKind(err, errs.Internal) {
		t.Fatalf("open after close: %v", err)
	}
}

func TestSubprojectSessionSandbox(t *testing.T) {
	testutils.SetupXDG(t, "subproject-sandbox")
	m := newManager(t, gateway.NewPool())
	wsDir := t.TempDir()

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

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	subRT, err := m.Open(ctx, untrustedSubDir)
	if err != nil {
		t.Fatal(err)
	}

	rootRT, err := m.Open(ctx, wsDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := rootRT.SandboxConfig().
		Set(api.ScopeProject, api.SandboxSettings{AllowUnsandboxed: new(true)}); err != nil {
		t.Fatal(err)
	}

	subSess, _, err := subRT.CreateSession(ctx, api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	rootSess, _, err := rootRT.CreateSession(ctx, api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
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
}
