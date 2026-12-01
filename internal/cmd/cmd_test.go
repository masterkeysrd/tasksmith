package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/version"
)

type fakeProvider struct {
	mu              sync.Mutex
	chunkHandler    func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error)
	decisionHandler func(ctx context.Context, req *decision.Request) (*decision.Response, error)
}

func (p *fakeProvider) Name() string                              { return "fake" }
func (p *fakeProvider) ListProfiles() []profile.Profile           { return nil }
func (p *fakeProvider) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }
func (p *fakeProvider) SearchProfiles(string) []profile.Profile   { return nil }
func (p *fakeProvider) OverrideProfile(string, profile.Profile)   {}

func (p *fakeProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	h := p.chunkHandler
	p.mu.Unlock()

	if h != nil {
		return h(ctx, req)
	}

	return func(yield func(message.AssistantChunk, error) bool) {
		yield(message.AssistantChunk{
			ID:    uuid.NewString(),
			Model: req.Model,
			Content: []message.Block{
				&message.TextBlock{Text: "Hello from the Brain Daemon!"},
			},
			Done: true,
		}, nil)
	}, nil
}

func (p *fakeProvider) hasDecisionHandler() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.decisionHandler != nil
}

func (p *fakeProvider) Evaluate(ctx context.Context, req *decision.Request) (*decision.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	h := p.decisionHandler
	p.mu.Unlock()

	if h == nil {
		return nil, gateway.ErrUnsupportedCapability
	}

	return h(ctx, req)
}

type fakeGateway struct {
	provider *fakeProvider
}

func (g *fakeGateway) LLM(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*llm.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return llm.NewModel(g.provider, string(model.ID), &cfg)
}

func (g *fakeGateway) Decision(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*decision.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if g.provider == nil || !g.provider.hasDecisionHandler() {
		return nil, gateway.ErrUnsupportedCapability
	}

	return decision.NewModel(g.provider, string(model.ID), &decision.ModelConfig{Options: cfg.Options})
}

func (g *fakeGateway) Embedding(context.Context, models.Model) (*embedding.Model, error) {
	return nil, gateway.ErrUnsupportedCapability
}

func (g *fakeGateway) ListProviders() []gateway.ProviderInfo { return nil }

func (g *fakeGateway) ListModels(context.Context, string) ([]profile.Profile, bool, error) {
	return nil, false, nil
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
	gw *fakeGateway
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
	return nil
}

func setupCLITestDaemon(t *testing.T, prov *fakeProvider) (*daemon.Daemon, string, string) {
	t.Helper()

	coretestutils.SetupXDG(t, "tasksmith-cli-test")

	shortTmp, err := os.MkdirTemp("/tmp", "tscli-*")
	if err != nil {
		t.Fatalf("MkdirTemp /tmp: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(shortTmp)
	})
	sockPath := filepath.Join(shortTmp, "d.sock")
	lockPath := filepath.Join(shortTmp, "d.lock")

	srv, err := daemon.New(daemon.Config{
		SocketPath:  sockPath,
		LockPath:    lockPath,
		GatewayPool: newFakeGatewayPool(prov),
		Logger:      log.Default(),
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

	wsDir := filepath.Join(shortTmp, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll wsDir: %v", err)
	}

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatalf("TrustFolder: %v", err)
	}

	wsFile := filepath.Join(wsDir, "WORKSPACE.md")
	if err := os.WriteFile(wsFile, []byte("# Test Workspace\n"), 0o644); err != nil {
		t.Fatalf("WriteFile WORKSPACE.md: %v", err)
	}

	if _, err := workspace.EnsureMetadata(wsDir, version.Get()); err != nil {
		t.Fatalf("EnsureMetadata: %v", err)
	}

	return srv, sockPath, wsDir
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.b.String()
}

func execCLI(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var outBuf, errBuf syncBuffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := cmd.ExecuteContext(ctx)

	return outBuf.String(), errBuf.String(), err
}
