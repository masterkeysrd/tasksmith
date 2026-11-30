package cmd

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/backend"
	"github.com/masterkeysrd/kite/backend/mock"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/spf13/cobra"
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

func TestDaemonStatusStartAndStopCommands(t *testing.T) {
	// 1. Check status when daemon is not running
	shortTmp, err := os.MkdirTemp("/tmp", "tscli-stopped-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(shortTmp)
	})
	missingSock := filepath.Join(shortTmp, "none.sock")

	out, _, err := execCLI(t, "", "daemon", "status", "--socket", missingSock)
	if err != nil {
		t.Fatalf("daemon status (stopped) error: %v", err)
	}

	if !strings.Contains(out, "Daemon is not running") {
		t.Errorf("daemon status (stopped) output = %q, want 'Daemon is not running'", out)
	}

	// 2. Start in-process daemon and test `daemon start` and `daemon status`
	_, sockPath, wsDir := setupCLITestDaemon(t, nil)

	startOut, _, err := execCLI(t, "", "daemon", "start", "--socket", sockPath)
	if err != nil {
		t.Fatalf("daemon start error: %v", err)
	}

	if !strings.Contains(startOut, "Daemon running") || !strings.Contains(startOut, sockPath) {
		t.Errorf("daemon start output = %q, want 'Daemon running'", startOut)
	}

	// Open a workspace so status lists 1 open workspace (with 0 sessions created)
	c, err := client.New(sockPath, client.WithCWD(wsDir))
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	if _, err := c.GetWorkspace(context.Background()); err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}

	statusOut, _, err := execCLI(t, "", "daemon", "status", "--socket", sockPath)
	if err != nil {
		t.Fatalf("daemon status (running) error: %v", err)
	}

	if !strings.Contains(statusOut, "Daemon running") || !strings.Contains(statusOut, "workspaces=1") {
		t.Errorf("daemon status (running) output = %q, want 'Daemon running' and 'workspaces=1'", statusOut)
	}

	// 3. Test `daemon stop`
	stopOut, _, err := execCLI(t, "", "daemon", "stop", "--socket", sockPath)
	if err != nil {
		t.Fatalf("daemon stop error: %v", err)
	}

	if !strings.Contains(stopOut, "Daemon stopped.") {
		t.Errorf("daemon stop output = %q, want 'Daemon stopped.'", stopOut)
	}
}

func waitForMockCondition(ctx context.Context, cond func() bool) bool {
	if cond() {
		return true
	}

	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			if cond() {
				return true
			}
		}
	}
}

func composerText(surface string) string {
	lines := strings.Split(surface, "\n")
	bottom := -1

	for i, line := range slices.Backward(lines) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "───") && strings.Trim(trimmed, "─") == "" {
			if bottom == -1 {
				bottom = i
				continue
			}

			return strings.Join(lines[i+1:bottom], "\n")
		}
	}

	return ""
}

func feedMockREPLInput(ctx context.Context, b *mock.Backend, lines ...string) {
	go func() {
		// Wait until the REPL renders its initial frame so UseEffect has
		// attached composer focus and key listeners before events arrive.
		if !waitForMockCondition(ctx, func() bool {
			return b.LastFrame().Surface != nil && strings.Contains(composerText(testutils.SurfaceText(b)), ">")
		}) {
			return
		}

		for _, line := range lines {
			for _, r := range line {
				b.PostEvent(&backend.RawKeyEvent{
					Code: r, Text: string(r),
				})
			}

			if !waitForMockCondition(ctx, func() bool {
				_, _, restore, _ := b.Counts()
				return restore > 0 || strings.Contains(composerText(testutils.SurfaceText(b)), line)
			}) {
				return
			}

			// Retry Enter if the async slash-command completion query was
			// still in flight and swallowed the key press.
			for {
				b.PostEvent(&backend.RawKeyEvent{
					Code: key.KeyEnter,
				})
				attemptCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
				submitted := waitForMockCondition(attemptCtx, func() bool {
					_, _, restore, _ := b.Counts()
					return restore > 0 || !strings.Contains(composerText(testutils.SurfaceText(b)), line)
				})
				cancel()

				if submitted {
					break
				}

				if ctx.Err() != nil {
					return
				}
			}
		}
	}()
}

func TestREPLPromptAndSlashCommands(t *testing.T) {
	_, sockPath, wsDir := setupCLITestDaemon(t, nil)

	c, err := client.New(sockPath, client.WithCWD(wsDir))
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	// 1. Verify starting REPL and running slash commands without sending a prompt creates 0 sessions
	ctx1, cancel1 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel1()
	b1 := mock.New(80, 24)
	feedMockREPLInput(ctx1, b1,
		"/mode plan",
		"/new claude-opus-4-6",
		"/exit",
	)

	res, err := cli.Run(ctx1, cli.Options{
		Client:    c,
		Workspace: wsDir,
		Backend:   b1,
	})
	if err != nil {
		t.Fatalf("repl no-prompt run failed: %v", err)
	}

	if sess := res.Session; sess != nil {
		t.Errorf("expected nil result session after exiting draft REPL, got %+v", sess)
	}

	initialSessions, err := c.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}

	if len(initialSessions) != 0 {
		t.Fatalf("expected 0 sessions before first user prompt, got %d", len(initialSessions))
	}

	// 2. Create a session via client, then resume and mutate it via repl.Options
	sess, err := c.CreateSession(context.Background(), api.CreateSessionRequest{
		Title: "Initial Session",
		Config: api.SessionConfig{
			Model: "claude-sonnet-4-6",
		},
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ctx2, cancel2 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel2()
	b2 := mock.New(80, 24)
	feedMockREPLInput(ctx2, b2, "/exit")

	res, err = cli.Run(ctx2, cli.Options{
		Client:    c,
		Workspace: wsDir,
		SessionID: sess.ID,
		Title:     "Resumed Mutated Session",
		Model:     "claude-haiku-4-5",
		Backend:   b2,
	})
	if err != nil {
		t.Fatalf("repl resume failed: %v", err)
	}

	if b2.InsertedAboveCount() == 0 {
		t.Errorf("resumed session missing header banner in scrollback")
	}

	// Verify model and title were mutated on resume
	resumedSess, err := c.GetSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("GetSession sess.ID: %v", err)
	}

	if resumedSess.Config.Model != "claude-haiku-4-5" {
		t.Errorf("resumed session model = %q, want 'claude-haiku-4-5'", resumedSess.Config.Model)
	}

	if resumedSess.Title != "Resumed Mutated Session" {
		t.Errorf("resumed session title = %q, want 'Resumed Mutated Session'", resumedSess.Title)
	}

	if active := res.Session; active == nil || active.ID != sess.ID {
		t.Errorf("expected result session ID = %q, got %+v", sess.ID, active)
	}

	// 3. Verify runREPL prints resume command summary on exit of active session and prints nothing on draft exit
	rootOpts := &rootOptions{
		workspace: wsDir,
		socket:    sockPath,
	}

	ctx3, cancel3 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel3()
	var bufActive bytes.Buffer
	cmdActive := &cobra.Command{}
	cmdActive.SetOut(&bufActive)
	cmdActive.SetContext(ctx3)
	b3 := mock.New(80, 24)
	feedMockREPLInput(ctx3, b3, "/exit")

	if err := runREPL(cmdActive, rootOpts, &replOptions{sessionID: sess.ID, backend: b3}); err != nil {
		t.Fatalf("runREPL active session: %v", err)
	}

	exitOut := bufActive.String()
	if !strings.Contains(exitOut, fmt.Sprintf("tasksmith --session %s", sess.ID)) {
		t.Errorf("expected exit summary to contain resume command, got:\n%s", exitOut)
	}

	for _, row := range []string{"Changes", "Cost", "Tokens", "Resume"} {
		if !strings.Contains(exitOut, row) {
			t.Errorf("expected exit summary to contain %q row, got:\n%s", row, exitOut)
		}
	}

	ctx4, cancel4 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel4()
	var bufDraft bytes.Buffer
	cmdDraft := &cobra.Command{}
	cmdDraft.SetOut(&bufDraft)
	cmdDraft.SetContext(ctx4)
	b4 := mock.New(80, 24)
	feedMockREPLInput(ctx4, b4, "/exit")

	if err := runREPL(cmdDraft, rootOpts, &replOptions{backend: b4}); err != nil {
		t.Fatalf("runREPL draft session: %v", err)
	}

	if strings.Contains(bufDraft.String(), "tasksmith --session") {
		t.Errorf("expected no resume message on draft session exit, got:\n%s", bufDraft.String())
	}
}

func TestDaemonServeCommandLifecycle(t *testing.T) {
	coretestutils.SetupXDG(t, "tasksmith-cli-serve-test")

	shortTmp, err := os.MkdirTemp("/tmp", "tsserve-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(shortTmp)
	})

	for _, tc := range []struct {
		name       string
		pprof      bool
		wantStatus int
	}{
		{name: "default", wantStatus: http.StatusNotFound},
		{
			name:       "pprof",
			pprof:      true,
			wantStatus: http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sockPath := filepath.Join(shortTmp, tc.name+".sock")
			lockPath := filepath.Join(shortTmp, tc.name+".lock")

			args := []string{"daemon", "serve", "--socket", sockPath, "--lock", lockPath}
			if tc.pprof {
				args = append(args, "--pprof")
			}

			cmd := NewRootCmd()
			cmd.SetArgs(args)

			ctx, cancel := context.WithCancel(t.Context())
			serveDone := make(chan error, 1)

			go func() {
				serveDone <- cmd.ExecuteContext(ctx)
			}()

			t.Cleanup(func() {
				cancel()

				select {
				case err := <-serveDone:
					if err != nil {
						t.Errorf("daemon serve returned error on cancel: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Error("timed out waiting for daemon serve to exit")
				}
			})

			hc := &http.Client{
				Transport: &http.Transport{
					DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
						return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
					},
				},
				Timeout: 3 * time.Second,
			}
			defer hc.CloseIdleConnections()

			c, err := client.New(sockPath, client.WithHTTPClient(hc))
			if err != nil {
				t.Fatalf("client.New: %v", err)
			}

			deadline := time.Now().Add(3 * time.Second)
			for {
				_, err := c.Health(ctx)
				if err == nil {
					break
				}

				if time.Now().After(deadline) {
					t.Fatalf("daemon serve did not become healthy: %v", err)
				}

				time.Sleep(15 * time.Millisecond)
			}

			const url = "http://unix/debug/pprof/goroutineleak?debug=1"

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				t.Fatal(err)
			}

			resp, err := hc.Do(req)
			if err != nil {
				t.Fatalf("get goroutineleak profile: %v", err)
			}

			body, err := io.ReadAll(resp.Body)
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("close profile response: %v", closeErr)
			}

			if err != nil {
				t.Fatalf("read profile response: %v", err)
			}

			if resp.StatusCode != tc.wantStatus {
				t.Errorf("profile status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}

			if tc.pprof && !bytes.Contains(body, []byte("goroutineleak profile:")) {
				t.Errorf("missing goroutineleak profile header in %q", body)
			}
		})
	}
}
