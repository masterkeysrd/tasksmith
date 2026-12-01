package session_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func closeTestResource(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func testCatalog(t *testing.T, ws workspace.View, entries ...warp.ProviderModel) func() session.ModelCatalog {
	t.Helper()
	reg := warp.NewRegistry(nil)
	p := &warp.ModelProvider{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindModelProvider,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "local"},
		Spec: warp.ModelProviderSpec{
			Type:   "ollama",
			Models: entries,
		},
	}
	reg.Set(p.QualifiedName(), p)
	cat := workspace.NewCatalog(reg, ws.RootDir(), ws.CWD())

	catalog, err := models.Build(cat, nil)
	if err != nil {
		t.Fatal(err)
	}

	return func() session.ModelCatalog { return catalog }
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type capturedTurn struct {
	model    string
	messages []message.Message
}

type fakeProvider struct {
	decisionCalls atomic.Int32
	mu            sync.Mutex
	turns         []capturedTurn
	handler       func(ctx context.Context, req *llm.Request) ([]string, string, error)
	chunkHandler  func(ctx context.Context, req *llm.Request) ([]message.AssistantChunk, error)
	profile       profile.Profile
	hasProfile    bool
}

func (p *fakeProvider) Name() string {
	return "fake"
}

func (p *fakeProvider) ListProfiles() []profile.Profile {
	return nil
}

func (p *fakeProvider) GetProfile(string) (profile.Profile, bool) {
	if p.hasProfile {
		return p.profile, true
	}

	return profile.Profile{}, false
}

func (p *fakeProvider) SearchProfiles(string) []profile.Profile {
	return nil
}

func (p *fakeProvider) OverrideProfile(string, profile.Profile) {}

func (p *fakeProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()

	clonedMsgs := make([]message.Message, len(req.Messages))
	for i, m := range req.Messages {
		clonedMsgs[i] = message.CloneMessage(m)
	}
	p.turns = append(p.turns, capturedTurn{
		model:    req.Model,
		messages: clonedMsgs,
	})
	handler := p.handler
	chunkHandler := p.chunkHandler
	p.mu.Unlock()

	if chunkHandler != nil {
		customChunks, err := chunkHandler(ctx, req)
		if err != nil {
			return nil, err
		}

		return func(yield func(message.AssistantChunk, error) bool) {
			for _, ch := range customChunks {
				if err := ctx.Err(); err != nil {
					yield(message.AssistantChunk{}, err)
					return
				}

				if !yield(ch, nil) {
					return
				}
			}
		}, nil
	}

	var chunks []string
	var respID string

	if handler != nil {
		var err error

		chunks, respID, err = handler(ctx, req)
		if err != nil {
			return nil, err
		}
	} else {
		chunks = []string{"Hello", " from ", "assistant!"}
		respID = uuid.NewString()
	}

	return func(yield func(message.AssistantChunk, error) bool) {
		for i, text := range chunks {
			if err := ctx.Err(); err != nil {
				yield(message.AssistantChunk{}, err)
				return
			}

			chunk := message.AssistantChunk{
				ID:    respID,
				Model: req.Model,
				Content: []message.Block{
					&message.TextBlock{Text: text},
				},
				Done: i == len(chunks)-1,
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}, nil
}

func (p *fakeProvider) recordedTurns() []capturedTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]capturedTurn, len(p.turns))
	copy(out, p.turns)

	return out
}

type fakeGateway struct {
	provider *fakeProvider
}

func newFakeGateway(p *fakeProvider) *fakeGateway {
	if p == nil {
		p = &fakeProvider{}
	}

	return &fakeGateway{provider: p}
}

func (g *fakeGateway) LLM(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*llm.Model, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return llm.NewModel(g.provider, string(model.ID), &cfg)
}

func (g *fakeGateway) Decision(context.Context, models.Model, llm.ModelConfig) (*decision.Model, error) {
	g.provider.decisionCalls.Add(1)
	return nil, gateway.ErrUnsupportedCapability
}

func (g *fakeGateway) Embedding(context.Context, models.Model) (*embedding.Model, error) {
	return nil, gateway.ErrUnsupportedCapability
}

func (g *fakeGateway) ListProviders() []gateway.ProviderInfo {
	return nil
}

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

func (*fakeGateway) Quota(context.Context, models.Model) (*api.ModelQuota, error) { return nil, nil }

func (g *fakeGateway) QuotaCapable(models.Model) bool { return false }

func (g *fakeGateway) QuotaSnapshots(context.Context) (*api.QuotaSnapshotResponse, error) {
	return &api.QuotaSnapshotResponse{}, nil
}

func (g *fakeGateway) Close() error {
	return nil
}

type pubRecord struct {
	topic string
	event broker.Event
}

type testPublisher struct {
	mu      sync.Mutex
	events  []broker.Event
	records []pubRecord
}

func (p *testPublisher) Publish(topic string, ev broker.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, ok := ev.(api.EventPayload); ok {
		p.events = append(p.events, ev)
		p.records = append(p.records, pubRecord{topic: topic, event: ev})
	}
}

func (p *testPublisher) DeleteTopic(_ string) {}

func (p *testPublisher) recorded() []broker.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]broker.Event, len(p.events))
	copy(out, p.events)

	return out
}

func (p *testPublisher) recordedRecords() []pubRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]pubRecord, len(p.records))
	copy(out, p.records)

	return out
}

func (p *testPublisher) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = nil
	p.records = nil
}

type testCoordinator struct {
	cfg      session.Config
	store    session.Store
	sessions *memdb.DB[*session.Session]
	loadMu   sync.Mutex
	createMu sync.Mutex
	bgCancel context.CancelFunc
}

func newTestCoordinator(cfg session.Config) (*testCoordinator, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	st, err := session.NewStore(context.Background(), cfg.DB)
	if err != nil {
		return nil, err
	}

	return coordinatorWithStore(cfg, st)
}

func coordinatorWithStore(cfg session.Config, st session.Store) (*testCoordinator, error) {
	if cfg.ReloadLock == nil {
		cfg.ReloadLock = &sync.RWMutex{}
	}

	if cfg.Catalog == nil {
		profiles, _ := cfg.Gateway().(profile.Provider)

		catalog, err := models.Build(cfg.Workspace.Catalog(), profiles)
		if err != nil {
			return nil, fmt.Errorf("session: build model catalog: %w", err)
		}
		cfg.Catalog = func() session.ModelCatalog { return catalog }
	}

	var cancel context.CancelFunc
	if cfg.Context == nil {
		cfg.Context, cancel = context.WithCancel(context.Background())
	}

	if cfg.WaitGroup == nil {
		cfg.WaitGroup = &sync.WaitGroup{}
	}

	return &testCoordinator{
		cfg:      cfg,
		store:    st,
		sessions: memdb.New(func(s *session.Session) string { return s.ID }),
		bgCancel: cancel,
	}, nil
}

func (c *testCoordinator) getLive(ctx context.Context, id string) (*session.Session, error) {
	if sess, ok := c.sessions.Snapshot().Get(id); ok {
		return sess, nil
	}

	dbSess, err := c.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	cfg := c.cfg
	cfg.OnUpdate = func(ctx context.Context, s *session.Session) error {
		return s.CheckpointTo(ctx, c.store)
	}

	sess, err := session.Open(ctx, dbSess, cfg)
	if err != nil {
		return nil, err
	}

	c.loadMu.Lock()
	if existing, ok := c.sessions.Snapshot().Get(sess.ID); ok {
		c.loadMu.Unlock()
		_ = sess.Close()

		return existing, nil
	}
	c.sessions.Save(sess)
	c.loadMu.Unlock()

	return sess, nil
}

func (c *testCoordinator) Create(ctx context.Context, req api.CreateSessionRequest) (*session.Session, bool, error) {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	id := strings.TrimSpace(req.ID)
	if id != "" {
		c.createMu.Lock()
		defer c.createMu.Unlock()

		existing, err := c.getLive(ctx, id)
		switch {
		case err == nil:
			if err := existing.Matches(req); err != nil {
				return nil, false, err
			}

			return existing, false, nil
		case !errors.Is(err, session.ErrSessionNotFound):
			return nil, false, err
		}
	}

	cfg := c.cfg
	cfg.ID = id
	cfg.Title = req.Title
	cfg.Session = req.Config
	cfg.OnUpdate = func(ctx context.Context, s *session.Session) error {
		return s.CheckpointTo(ctx, c.store)
	}

	newSession, err := session.New(ctx, cfg)
	if err != nil {
		return nil, false, err
	}

	if err := newSession.CheckpointTo(ctx, c.store); err != nil {
		_ = newSession.Close()
		return nil, false, err
	}

	c.sessions.Save(newSession)

	c.cfg.Publisher.Publish(api.TopicSessions, api.SessionCreatedEvent{
		Workspace: c.cfg.Workspace.RootDir(),
		Session:   session.ToAPISession(newSession),
	})

	return newSession, true, nil
}

func (c *testCoordinator) Get(ctx context.Context, id string) (*session.Session, error) {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	id = strings.TrimSpace(id)
	if id == "" {
		return nil, session.ErrEmptySessionID
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return c.getLive(ctx, id)
}

func (c *testCoordinator) List(ctx context.Context) ([]*session.Session, error) {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	list, err := c.store.List(ctx, session.ListFilter{})
	if err != nil {
		return nil, err
	}

	out := make([]*session.Session, len(list))
	for i, dbSess := range list {
		live, err := c.getLive(ctx, dbSess.ID)
		if err != nil {
			return nil, err
		}
		out[i] = live
	}

	return out, nil
}

func (c *testCoordinator) Update(
	ctx context.Context,
	id string,
	req api.UpdateSessionRequest,
) (*session.Session, error) {
	sess, err := c.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := sess.Update(ctx, req); err != nil {
		return nil, err
	}

	return sess, nil
}

func (c *testCoordinator) Delete(ctx context.Context, id string) error {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	id = strings.TrimSpace(id)
	if id == "" {
		return session.ErrEmptySessionID
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	sess, _ := c.sessions.Snapshot().Get(id)
	c.sessions.Delete(id)

	if sess == nil {
		if live, err := c.getLive(ctx, id); err == nil {
			sess = live
			c.sessions.Delete(id)
		}
	}

	if sess != nil {
		_ = sess.Cancel(ctx)

		_ = sess.Close()
		if sess.Timeline != nil {
			_ = sess.Timeline.Delete(ctx)
		}

		if sess.Journal != nil {
			_ = sess.Journal.Delete(ctx)
		}
	}

	if err := c.store.Delete(ctx, id); err != nil {
		return err
	}

	sessDir, err := session.SessionDir(c.cfg.Workspace.RootDir(), id)
	if err == nil {
		_ = os.RemoveAll(sessDir)
	}

	c.cfg.Publisher.Publish(api.TopicSessions, api.SessionDeletedEvent{
		Workspace: c.cfg.Workspace.RootDir(),
		SessionID: id,
	})
	c.cfg.Publisher.DeleteTopic(api.SessionStreamTopic(id))

	return nil
}

func (c *testCoordinator) Preview(
	ctx context.Context,
	config api.SessionConfig,
) (api.SessionConfig, models.Model, []api.SessionDiagnostic, bool, error) {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	return session.Preview(ctx, c.cfg.Workspace, c.cfg.Catalog(), config)
}

func (c *testCoordinator) Refresh() {
	ctx := c.cfg.Context
	if ctx == nil {
		ctx = context.Background()
	}

	for _, sess := range c.sessions.Snapshot().All() {
		sess.Refresh(ctx)
	}
}

func (c *testCoordinator) Close() error {
	if c.bgCancel != nil {
		c.bgCancel()
	}

	for _, sess := range c.sessions.Snapshot().All() {
		_ = sess.Close()
	}

	if c.cfg.WaitGroup != nil {
		c.cfg.WaitGroup.Wait()
	}

	return nil
}

func setupTestEnv(
	t *testing.T,
	prov *fakeProvider,
) (*sql.DB, *workspace.Workspace, *fakeGateway, *testPublisher, *testCoordinator) {
	t.Helper()

	testutils.SetupXDG(t, "tasksmith-session-test")

	dbPath := filepath.Join(t.TempDir(), "test.db")

	db, err := sqlite.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	wsDir := t.TempDir()

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(context.Background(), wsDir, workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	logger := log.Default()
	gw := newFakeGateway(prov)
	pub := &testPublisher{}

	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Publisher:   pub,
		Logger:      logger,
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	return db, ws, gw, pub, mgr
}

func loadHarnessState(t *testing.T, mgr *testCoordinator, sessionID string) harness.State {
	t.Helper()

	sess, err := mgr.Get(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("mgr.Get: %v", err)
	}

	state, err := sess.Harness.LoadState(context.Background())
	if err != nil {
		t.Fatalf("h.LoadState: %v", err)
	}

	return state
}

func extractBlocksText(blocks []message.Block) string {
	var sb strings.Builder

	for _, b := range blocks {
		if tb, ok := b.(*message.TextBlock); ok && tb != nil {
			sb.WriteString(tb.Text)
		}
	}

	return sb.String()
}

func msgText(m message.Message) string {
	if m == nil {
		return ""
	}

	return extractBlocksText(m.GetContent())
}

// countToolRefBlocks counts the ToolReferenceBlocks targeting toolName across the
// given message list.
func countToolRefBlocks(msgs message.MessageList, toolName string) int {
	n := 0

	for _, m := range msgs {
		if m == nil {
			continue
		}

		for _, b := range m.GetContent() {
			if ref, ok := b.(*message.ToolReferenceBlock); ok && ref.ToolName == toolName {
				n++
			}
		}
	}

	return n
}

func extractAPIBlocksText(blocks []api.Block) string {
	var sb strings.Builder

	for _, b := range blocks {
		if b.Type == api.BlockText {
			sb.WriteString(b.Text)
		}
	}

	return sb.String()
}

func apiMessageText(m *api.Message) string {
	if m == nil {
		return ""
	}

	return extractAPIBlocksText(m.Content)
}

const modePermissionFileContent = "mode permission test\n"

func newModePermissionTest(t *testing.T, calls ...message.Block) (*session.Session, *fakeProvider) {
	t.Helper()
	var step atomic.Int32
	provider := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			blocks := []message.Block{&message.TextBlock{Text: "Completed."}}
			if step.Add(1) == 1 {
				blocks = calls
			}

			return []message.AssistantChunk{
				{ID: uuid.NewString(), Model: req.Model, Content: blocks, Done: true},
			}, nil
		},
	}
	_, _, _, _, mgr := setupTestEnv(t, provider)
	t.Cleanup(func() { _ = mgr.Close() })

	sess, _, err := mgr.Create(
		t.Context(),
		api.CreateSessionRequest{Title: "Permission mode regression", Config: api.SessionConfig{Mode: api.ModeDefault}},
	)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	return sess, provider
}

func modePermissionWrite(path string) *message.ToolCall {
	return &message.ToolCall{
		ID:   "write-" + path,
		Name: "write",
		Args: map[string]any{"path": path, "content": modePermissionFileContent},
	}
}

func modePermissionSend(t *testing.T, sess *session.Session) {
	t.Helper()

	if err := sess.Send(t.Context(), api.SendRequest{Content: "Start"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	modePermissionWait(t, sess)
}

func modePermissionWait(t *testing.T, sess *session.Session) {
	t.Helper()

	if err := sess.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

func modePermissionUpdate(t *testing.T, sess *session.Session, mode api.PermissionMode) {
	t.Helper()

	if err := sess.Update(t.Context(), api.UpdateSessionRequest{Config: api.SessionConfig{Mode: mode}}); err != nil {
		t.Fatalf("Update mode to %s: %v", mode, err)
	}

	if got := sess.Clone().Config.Mode; got != mode {
		t.Fatalf("session mode = %s, want %s", got, mode)
	}
}

func modePermissionAssertDecisions(
	t *testing.T,
	ctx context.Context,
	sess *session.Session,
	want map[string]api.DecisionKind,
) {
	t.Helper()

	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("list timeline: %v", err)
	}
	seen := make(map[string]bool, len(want))

	for _, entry := range entries {
		if entry.Kind != api.TimelineKindPermission {
			continue
		}
		record := entry.Permission

		id := record.Request.ID
		if seen[id] || want[id] != record.Decision.Kind || record.Decision.RequestID != id ||
			record.Decision.ToolCallID != record.Request.ToolCallID {
			t.Fatalf("unexpected permission timeline record: %+v; want decisions %+v", record, want)
		}
		seen[id] = true
	}

	if len(seen) != len(want) {
		t.Errorf("timeline contains decisions for %v, want %v", seen, want)
	}
}

func modePermissionAssertAbsent(t *testing.T, sess *session.Session, path string) {
	t.Helper()

	if _, err := os.Stat(filepath.Join(sess.WorkDir, path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s should not exist yet: stat error = %v", path, err)
	}
}

func modePermissionAssertWritten(t *testing.T, sess *session.Session, path string) {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(sess.WorkDir, path))
	if err != nil || string(got) != modePermissionFileContent {
		t.Errorf("read %s = %q, %v; want %q", path, got, err, modePermissionFileContent)
	}
}

// setupTwoModelEnv writes a workspace with a fake provider exposing two
// completion models (fake-default-model and fast-model) so that a command's
// spec.models can select a model distinct from the session default.
func setupTwoModelEnv(
	t *testing.T,
	prov *fakeProvider,
) (*sql.DB, *workspace.Workspace, *fakeGateway, *testPublisher, *testCoordinator) {
	t.Helper()

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)

	agentsDir := filepath.Join(ws.RootDir(), ".agents")

	provDir := filepath.Join(agentsDir, "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fakeProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: fake
spec:
  type: fake
  models:
    - id: fake-default-model
      name: fake-default-model
      capabilities:
        completion: true
    - id: fast-model
      name: fast-model
      capabilities:
        completion: true
`
	if err := os.WriteFile(filepath.Join(provDir, "fake.yaml"), []byte(fakeProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(context.Background()); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	return db, ws, gw, pub, mgr
}

// newSandboxPolicyCoordinator builds an isolated workspace/coordinator whose
// WORKSPACE.md optionally declares workspace-level policies.tools.readOnly and
// whose .agents directory optionally carries a strict-agent with the same
// policy, so tests can create sessions under each read-only trigger.
func newSandboxPolicyCoordinator(t *testing.T, wsPolicies string, restricted bool) *testCoordinator {
	t.Helper()

	testutils.SetupXDG(t, "tasksmith-session-sandbox-policy-test")

	dbPath := filepath.Join(t.TempDir(), "sandbox-policy.db")

	db, err := sqlite.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	wsDir := t.TempDir()

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: sandbox-policy\n" +
		"spec:\n  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n" +
		"" + wsPolicies + "---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	strictAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: strict-agent\n" +
		"  description: Read-only agent\nspec:\n  triggers:\n    - human\n  subagents:\n" +
		"    - child-agent\n  policies:\n    tools:\n      readOnly: true\n---\nSTRICT_AGENT_PROMPT_MARKER\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "strict-agent.agent.md"), []byte(strictAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	plainAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: plain-agent\n" +
		"  description: Plain agent\nspec:\n  triggers:\n    - human\n  subagents:\n" +
		"    - child-agent\n---\nPLAIN_AGENT_PROMPT_MARKER\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "plain-agent.agent.md"), []byte(plainAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	childAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: child-agent\n" +
		"  description: Subagent without explicit policies\nspec:\n  triggers:\n    - subagent\n" +
		"---\nCHILD_AGENT_PROMPT_MARKER\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "child-agent.agent.md"), []byte(childAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(context.Background(), wsDir,
		workspace.WithBuiltinFS(builtin.FS()),
		workspace.WithRestrictedMode(restricted),
	)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return newFakeGateway(&fakeProvider{}) },
		Publisher:   &testPublisher{},
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("newTestCoordinator: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	return mgr
}
