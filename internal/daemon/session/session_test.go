package session_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func closeTestResource(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

type fakeGateway struct{ session.Gateway }

func newFakeGateway() *fakeGateway                                                { return &fakeGateway{} }
func (*fakeGateway) GetProfile(string) (profile.Profile, bool)                    { return profile.Profile{}, false }
func (*fakeGateway) Quota(context.Context, models.Model) (*api.ModelQuota, error) { return nil, nil }
func (*fakeGateway) QuotaCapable(models.Model) bool                               { return false }

func (*fakeGateway) QuotaSnapshots(context.Context) (*api.QuotaSnapshotResponse, error) {
	return &api.QuotaSnapshotResponse{}, nil
}

func (*fakeGateway) Close() error { return nil }

type testCoordinator struct {
	cfg      session.Config
	store    session.Store
	sessions *memdb.DB[*session.Session]
	loadMu   sync.Mutex
	createMu sync.Mutex
	bgCancel context.CancelFunc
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

func (c *testCoordinator) Create(
	ctx context.Context,
	req api.CreateSessionRequest,
) (*session.Session, bool, error) {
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

func TestConfigValidate(t *testing.T) {
	ws := newStateWorkspace()
	db := new(sql.DB)
	pub := &testPublisher{}
	logger := log.Default()
	permMgr := statePermissions{}
	gwFunc := func() session.Gateway { return newFakeGateway() }

	tests := []struct {
		name string
		cfg  session.Config
	}{
		{
			name: "missing DB",
			cfg: session.Config{
				Workspace:   ws,
				Gateway:     gwFunc,
				Publisher:   pub,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Workspace",
			cfg: session.Config{
				DB:          db,
				Gateway:     gwFunc,
				Publisher:   pub,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Gateway",
			cfg: session.Config{
				DB:          db,
				Workspace:   ws,
				Publisher:   pub,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Publisher",
			cfg: session.Config{
				DB:          db,
				Workspace:   ws,
				Gateway:     gwFunc,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Logger",
			cfg: session.Config{
				DB:          db,
				Workspace:   ws,
				Gateway:     gwFunc,
				Publisher:   pub,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Permissions",
			cfg: session.Config{
				DB:        db,
				Workspace: ws,
				Gateway:   gwFunc,
				Publisher: pub,
				Logger:    logger,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); !errors.Is(err, session.ErrInvalidConfig) {
				t.Errorf("Validate() error = %v, want %v", err, session.ErrInvalidConfig)
			}

			if _, err := session.New(context.Background(), tc.cfg); !errors.Is(err, session.ErrInvalidConfig) {
				t.Errorf("New() error = %v, want %v", err, session.ErrInvalidConfig)
			}
		})
	}
}

func TestTurnTimelineIsolationFromHarnessCheckpoints(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)
	h := &conversationHarness{reply: "Assistant reply", notice: "Notice from system"}
	mgr.cfg.Harness = h

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "System Notice Thread"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Hello agent"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	var published []string

	for _, record := range pub.recordedRecords() {
		event, ok := record.event.(api.EntryAddedEvent)
		if !ok || event.Entry.Message == nil || event.Entry.Message.Role != api.RoleSystem {
			continue
		}

		if record.topic != api.SessionStreamTopic(sess.ID) || event.Entry.Kind != api.TimelineKindMessage {
			t.Fatalf("unexpected notice publication on %s: %+v", record.topic, event)
		}

		published = append(published, event.Entry.Message.ID)
	}

	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History error: %v", err)
	}

	if len(history) != 3 {
		t.Fatalf("expected 3 messages in session.History, got %d", len(history))
	}

	if history[0].Role() != message.RoleUser || msgText(history[0]) != "Hello agent" {
		t.Errorf("history[0] = (%s, %q), want (user, \"Hello agent\")", history[0].Role(), msgText(history[0]))
	}

	if history[1].Role() != message.RoleAssistant || msgText(history[1]) != "Assistant reply" {
		t.Errorf("history[1] = (%s, %q), want (assistant, \"Assistant reply\")", history[1].Role(), msgText(history[1]))
	}

	if history[2].Role() != message.RoleSystem || msgText(history[2]) != "Notice from system" {
		t.Errorf("history[2] = (%s, %q), want (system, \"Notice from system\")", history[2].Role(), msgText(history[2]))
	}

	if history[2].GetID() == "" || !slices.Equal(published, []string{history[2].GetID()}) {
		t.Errorf("published notice IDs %v, stored ID %q", published, history[2].GetID())
	}

	state, err := sess.Harness.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(state.Messages) != 2 {
		t.Fatalf("expected 2 messages in harness checkpoint state, got %d: %+v", len(state.Messages), state.Messages)
	}

	for i, m := range state.Messages {
		if m.Role() == message.RoleSystem || strings.Contains(msgText(m), "Notice from system") {
			t.Errorf("harness checkpoint state.Messages[%d] was polluted with chat-only system message: %+v", i, m)
		}
	}
}

func TestQueueKindTaskFilteredAndNoEvent(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)

	var received []message.Message

	sess, release := startCoordinatorGatedTurn(t, mgr, func(s *session.Session) error {
		received = s.PopMessages()

		return nil
	})

	if err := sess.Send(ctx, api.SendRequest{Content: "Queued user message"}); err != nil {
		t.Fatalf("sess.Send queued: %v", err)
	}

	var queueUpdatedCountBefore int

	for _, ev := range pub.recorded() {
		if qe, ok := ev.(api.QueueUpdatedEvent); ok {
			queueUpdatedCountBefore++

			if len(qe.Queue) != 1 || qe.Queue[0].Kind != api.QueueKindMessage {
				t.Fatalf("expected 1 item in queue event, got %+v", qe.Queue)
			}
		}
	}

	if queueUpdatedCountBefore == 0 {
		t.Fatal("expected QueueUpdatedEvent for queued user message")
	}

	taskMsg := message.NewUserTextMeta(
		"task complete background",
		map[string]any{harness.MetaSystemKind: harness.SystemKindTask},
	)
	eventCount := len(pub.recorded())
	sess.Enqueue(taskMsg)

	vis := sess.VisibleQueue()
	if len(vis) != 1 {
		t.Fatalf("expected VisibleQueue to have only 1 item, got %d: %+v", len(vis), vis)
	}

	if vis[0].Kind != api.QueueKindMessage {
		t.Fatalf("expected VisibleQueue[0] to be QueueKindMessage, got %s", vis[0].Kind)
	}

	for _, ev := range pub.recorded()[eventCount:] {
		if q, ok := ev.(api.QueueUpdatedEvent); ok {
			t.Fatalf("task enqueue published a queue update: %+v", q)
		}
	}

	release()

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	if len(received) != 2 {
		t.Fatalf("harness received %d messages, want 2", len(received))
	}

	if got := msgText(received[0]); got != "Queued user message" {
		t.Errorf("first message = %q", got)
	}

	kind := harness.SystemKindOf(received[1])
	if got := msgText(received[1]); got != msgText(taskMsg) || kind != harness.SystemKindTask {
		t.Errorf("second message = %q (%s), want task notification", got, kind)
	}
}

func TestSessionRuleTimelineEntry(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)
	mgr.cfg.Harness = scriptedHarness{
		stream: func(_ context.Context, _ harness.Input) iter.Seq2[any, error] {
			return func(yield func(any, error) bool) {
				if !yield(harness.RuleLoaded{
					Rule:    "go-error-handling",
					Trigger: "manual",
					Matched: "@rule:go-error-handling",
					Path:    ".agents/rules/go-error-handling.rule.md",
				}, nil) {
					return
				}

				yield(harness.Completed{Message: message.NewAssistantText("done")}, nil)
			}
		},
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Rule Timeline"})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	pub.reset()

	if err := sess.Send(ctx, api.SendRequest{Content: "apply rule"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("sess.Timeline.List: %v", err)
	}

	var found *timeline.Entry

	for i := range entries {
		if entries[i].Kind == api.TimelineKindRule {
			found = &entries[i]

			break
		}
	}

	if found == nil {
		t.Fatalf("expected a TimelineKindRule entry in the timeline, got %+v", entries)
	}

	if found.Rule == nil ||
		found.Rule.Rule != "go-error-handling" ||
		found.Rule.Trigger != "manual" ||
		found.Rule.Matched != "@rule:go-error-handling" {
		t.Fatalf("unexpected rule record: %+v", found.Rule)
	}

	var publishedRule *api.RuleRecord

	for _, ev := range pub.recorded() {
		if eae, ok := ev.(api.EntryAddedEvent); ok && eae.Entry.Kind == api.TimelineKindRule {
			publishedRule = eae.Entry.Rule
		}
	}

	if publishedRule == nil ||
		publishedRule.Rule != "go-error-handling" ||
		publishedRule.Trigger != "manual" {
		t.Fatalf("expected a published EntryAddedEvent with Rule, got %+v", publishedRule)
	}
}

type stateMetadata struct {
	session.Store
	rows *memdb.DB[*session.Session]
}

func (m stateMetadata) Save(_ context.Context, s *session.Session) error {
	m.rows.Save(s.Clone())

	return nil
}

func (m stateMetadata) Get(_ context.Context, id string) (*session.Session, error) {
	if s, ok := m.rows.Snapshot().Get(id); ok {
		return s, nil
	}

	return nil, session.ErrSessionNotFound
}

func (m stateMetadata) List(context.Context, session.ListFilter) ([]*session.Session, error) {
	return m.rows.Snapshot().All(), nil
}

func (m stateMetadata) TouchUpdatedAt(context.Context, string, time.Time) error { return nil }

type stateSandbox struct{ sandbox.Sandbox }

func (stateSandbox) ReleaseIdle() error { return nil }

func (stateSandbox) Filesystem() sandbox.FilesystemPolicy            { return sandbox.FilesystemPolicy{} }
func (stateSandbox) Mode() sandbox.Mode                              { return sandbox.ModeLocal }
func (stateSandbox) SetReadOnly(bool)                                {}
func (stateSandbox) ReadOnly() bool                                  { return false }
func (stateSandbox) UnenforceablePaths() []sandbox.UnenforceableRule { return nil }
func (stateSandbox) SetEnv(map[string]string)                        {}
func (stateSandbox) SetFilesystemPolicy(sandbox.FilesystemPolicy)    {}
func (stateSandbox) SetNetworkPolicy(sandbox.NetworkPolicy) error    { return nil }
func (stateSandbox) Close() error                                    { return nil }

type stateTasks struct{ tasks.Store }

func (stateTasks) List() []api.Task { return nil }
func (stateTasks) Close() error     { return nil }

type stateHarness struct{ harness.Harness }

func (stateHarness) Configure(harness.NodeOptions) error              { return nil }
func (stateHarness) LoadState(context.Context) (harness.State, error) { return harness.State{}, nil }

type stateTimeline struct {
	timeline.Timeline
	mu      sync.Mutex
	entries []timeline.Entry
}

func (m *stateTimeline) Append(_ context.Context, e *timeline.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}

	if e.ID == "" && e.Message != nil {
		e.ID = e.Message.GetID()
	}

	if e.ID == "" {
		e.ID = uuid.NewString()
	}

	if e.Message != nil && e.Message.GetID() == "" {
		e.Message.SetID(e.ID)
	}

	m.entries = append(m.entries, *e)

	return nil
}

func (m *stateTimeline) List(context.Context) ([]timeline.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Clone(m.entries), nil
}

func (m *stateTimeline) Messages(context.Context) (message.MessageList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var msgs []message.Message

	for _, e := range m.entries {
		if e.Message != nil {
			msgs = append(msgs, e.Message)
		}
	}

	return msgs, nil
}

type stateWorkspace struct{ catalog *workspace.Catalog }

func newStateWorkspace() stateWorkspace {
	return stateWorkspace{catalog: workspace.NewCatalog(warp.NewRegistry(nil), "/workspace", "/workspace")}
}

func (w stateWorkspace) Catalog() *workspace.Catalog    { return w.catalog }
func (stateWorkspace) RootDir() string                  { return "/workspace" }
func (stateWorkspace) CWD() string                      { return "/workspace" }
func (stateWorkspace) IsRestricted() bool               { return false }
func (stateWorkspace) SubprocessEnv() map[string]string { return nil }
func (stateWorkspace) PortablePath(path string) string  { return path }

func (stateWorkspace) ResolveShell() (shell.ResolvedShell, error) {
	return shell.Resolve(shell.ResolverConfig{})
}

type stateSessionPermissions struct {
	grants   api.Permissions
	onChange func(api.Permissions) error
}

func (*stateSessionPermissions) Mode() api.PermissionMode                    { return api.ModeDefault }
func (*stateSessionPermissions) SetMode(api.PermissionMode)                  {}
func (p *stateSessionPermissions) Permissions() api.Permissions              { return p.grants.Clone() }
func (*stateSessionPermissions) Policies() *warp.Policies                    { return nil }
func (*stateSessionPermissions) SetPolicies(*warp.Policies)                  {}
func (*stateSessionPermissions) AgentPolicies() *warp.Policies               { return nil }
func (*stateSessionPermissions) SetAgentPolicies(*warp.Policies)             {}
func (*stateSessionPermissions) SetSafeWriteDirs(...string)                  {}
func (*stateSessionPermissions) SetSafeReadDirs(...string)                   {}
func (*stateSessionPermissions) SetRuntimePolicy(*permissions.RuntimePolicy) {}
func (*stateSessionPermissions) RuntimePolicy() *permissions.RuntimePolicy   { return nil }
func (*stateSessionPermissions) SetWorkspace(workspace.View)                 {}
func (p *stateSessionPermissions) ForSubagent() permissions.SessionManager   { return p }
func (*stateSessionPermissions) AddAllow(string) error                       { return nil }
func (*stateSessionPermissions) AddDeny(string) error                        { return nil }

func (p *stateSessionPermissions) Clear() error {
	p.grants = api.Permissions{}

	return p.onChange(p.grants)
}

func (*stateSessionPermissions) ApplyDecision(*api.PermissionRequest, api.PermissionDecision) error {
	return nil
}

func (*stateSessionPermissions) RecordApproval(*api.PermissionRequest, permissions.ApprovalSource) {}

func (*stateSessionPermissions) PriorApprovals(*api.PermissionRequest) permissions.PriorApprovals {
	return permissions.PriorApprovals{}
}

func (*stateSessionPermissions) Evaluate(*tools.Plan) (tools.AccessDecision, *api.PermissionRequest, error) {
	return tools.AccessAllow, nil, nil
}

type statePermissions struct{ permissions.Manager }

func (statePermissions) Effective() (api.Permissions, error) { return api.Permissions{}, nil }

func (statePermissions) Attach(
	_ api.PermissionMode,
	grants api.Permissions,
	onChange func(api.Permissions) error,
) permissions.SessionManager {
	return &stateSessionPermissions{grants: grants.Clone(), onChange: onChange}
}

func childSessionDB(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sqlite.Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func sessionConfig(t *testing.T) session.Config {
	t.Helper()

	ws := newStateWorkspace()

	return session.Config{
		Title:       "Test session",
		Workspace:   ws,
		WorkDir:     ws.CWD(),
		Permissions: statePermissions{},
		Gateway:     func() session.Gateway { return nil },
		Logger:      log.Default(),
		Reviewer:    &scriptedReviewer{},
		Publisher:   discardPublisher{},
		Session:     api.SessionConfig{Sandbox: api.SandboxLocal},
		Timeline:    &stateTimeline{},
		Journal:     struct{ journal.Journal }{},
		Harness:     stateHarness{},
		Sandbox:     stateSandbox{},
		Tasks:       stateTasks{},
		MediaStore:  struct{ session.MediaStore }{},
	}
}

func stateCoordinator(t *testing.T) *testCoordinator {
	t.Helper()

	return stateCoordinatorAt(t, "/session")
}

func stateCoordinatorAt(t *testing.T, root string) *testCoordinator {
	t.Helper()

	gw := newFakeGateway()
	store := stateMetadata{rows: memdb.New(func(s *session.Session) string { return s.ID })}
	cfg := sessionConfig(t)
	cfg.Root = root
	cfg.Gateway = func() session.Gateway { return gw }
	cfg.Catalog = quotaTestCatalog(t, cfg.Workspace)
	cfg.Publisher = &testPublisher{}
	cfg.OnDiscard = func(_ context.Context, id string) error {
		store.rows.Delete(id)

		return nil
	}

	mgr, err := coordinatorWithStore(cfg, store)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { closeTestResource(t, mgr) })

	return mgr
}

func TestInjectedStoresOpenWithoutDatabase(t *testing.T) {
	mgr := stateCoordinator(t)
	cfg := mgr.cfg
	cfg.OnDiscard = nil

	sess, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, sess)

	restored, err := session.Open(t.Context(), sess, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, restored)

	if restored.ID != sess.ID {
		t.Fatalf("restored ID = %q, want %q", restored.ID, sess.ID)
	}

	for _, s := range []*session.Session{sess, restored} {
		if s.Root != cfg.Root || s.Std != nil || s.Tools != nil {
			t.Fatal("injected harness unexpectedly initialized production dependencies")
		}

		if s.Timeline != cfg.Timeline ||
			s.Journal != cfg.Journal ||
			s.Harness != cfg.Harness ||
			s.Tasks != cfg.Tasks ||
			s.Sandbox != cfg.Sandbox {
			t.Fatal("session did not use injected subsystems")
		}
	}

	for name, omit := range map[string]func(*session.Config){
		"discard": func(c *session.Config) {
			c.OnUpdate = func(context.Context, *session.Session) error { return nil }
		},
		"journal":  func(c *session.Config) { c.Journal = nil },
		"timeline": func(c *session.Config) { c.Timeline = nil },
		"harness":  func(c *session.Config) { c.Harness = nil },
	} {
		t.Run(name, func(t *testing.T) {
			partial := cfg
			omit(&partial)

			if err := partial.Validate(); !errors.Is(err, session.ErrInvalidConfig) {
				t.Fatalf("missing %s: %v", name, err)
			}
		})
	}
}

func TestSessionIDAndMatches(t *testing.T) {
	cfg := stateCoordinator(t).cfg
	cfg.ID = uuid.NewString()
	cfg.Title = "Draft"

	s, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, s)

	if s.ID != cfg.ID || s.Title != cfg.Title || s.CreatedAt.IsZero() {
		t.Fatalf("unexpected session metadata: id=%q title=%q created=%v", s.ID, s.Title, s.CreatedAt)
	}

	for _, req := range []api.CreateSessionRequest{{ID: cfg.ID}, {ID: cfg.ID, Title: cfg.Title}} {
		if err := s.Matches(req); err != nil {
			t.Errorf("Matches(%+v): %v", req, err)
		}
	}

	for _, req := range []api.CreateSessionRequest{
		{Title: "Other"},
		{Config: api.SessionConfig{Agent: "some-other-agent"}},
	} {
		if err := s.Matches(req); !errors.Is(err, session.ErrSessionConflict) {
			t.Errorf("Matches(%+v) = %v, want conflict", req, err)
		}
	}

	if s.Title != cfg.Title {
		t.Errorf("Matches changed title to %q", s.Title)
	}
}

func TestNewValidatesSessionID(t *testing.T) {
	cfg := stateCoordinator(t).cfg

	for _, id := range []string{
		"not-a-uuid",
		"../../etc/passwd",
		"550e8400-e29b-41d4-a716-446655440000",
		"01234567-89AB-7CDE-8000-000000000000",
	} {
		cfg.ID = id
		if _, err := session.New(t.Context(), cfg); !errors.Is(err, session.ErrInvalidSessionID) {
			t.Errorf("New with id %q: %v, want invalid session id", id, err)
		}
	}

	cfg.ID = ""

	s, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, s)

	if !uuid.Validate(s.ID) {
		t.Errorf("generated id %q is not a canonical UUIDv7", s.ID)
	}
}

func TestStateAndSessionClone(t *testing.T) {
	st := session.NewState()
	if st.Status != api.StatusIdle {
		t.Fatalf("NewState().Status = %q, want %q", st.Status, api.StatusIdle)
	}

	if st.Running || len(st.PendingPermissions) > 0 {
		t.Fatalf("expected NewState not running, got running=%v waiting=%v", st.Running, len(st.PendingPermissions) > 0)
	}

	st.Status = api.StatusThinking
	st.Running = true
	st.StartedAt = time.Now().UTC()
	st.Error = "some error"

	clonedSt := st.Clone()
	if clonedSt.Status != api.StatusThinking || !clonedSt.Running || clonedSt.Error != "some error" {
		t.Fatalf("clonedSt mismatch: %+v", clonedSt)
	}

	emptySt := &session.State{}
	if emptySt.Clone().Status != api.StatusIdle {
		t.Errorf("emptySt.Clone().Status = %q, want %q", emptySt.Clone().Status, api.StatusIdle)
	}

	now := time.Now().UTC()
	sess := &session.Session{
		State: st,
		ID:    "01931f7a-8b83-7182-8924-a7192ba87123",
		Title: "Test Session",
		Config: api.SessionConfig{
			Agent: "test-agent",
			Model: "test-model",
		},
		CreatedAt: now,
		UpdatedAt: now,
		Root:      "/tmp/session-dir",
	}

	clonedSess := sess.Clone()
	if clonedSess.ID != sess.ID || clonedSess.Title != sess.Title || clonedSess.Status != api.StatusThinking {
		t.Fatalf("clonedSess mismatch: %+v", clonedSess)
	}

	clonedSess.Lock()
	clonedSess.Status = api.StatusIdle
	clonedSess.Running = false
	clonedSess.Title = "Mutated"
	clonedSess.Unlock()

	sess.Lock()
	defer sess.Unlock()

	if sess.Status != api.StatusThinking || !sess.Running || sess.Title != "Test Session" {
		t.Errorf("original sess modified after mutating clone: %+v", sess)
	}
}

func TestManagerStartTurnAndCancel(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)

	mgr.cfg.Harness = streamHarness{run: func(context.Context) error { return nil }}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Async Turn Test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{}); !errors.Is(err, session.ErrEmptyMessage) {
		t.Errorf("Send empty message err = %v, want %v", err, session.ErrEmptyMessage)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Hi"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	got, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Status != api.StatusIdle || got.Running {
		t.Errorf("got.Status = %q, Running = %v; want StatusIdle and not running", got.Status, got.Running)
	}

	var foundCompleted bool

	for _, ev := range pub.recorded() {
		if cev, ok := ev.(api.CompletedEvent); ok && cev.SessionID == sess.ID {
			foundCompleted = true

			break
		}
	}

	if !foundCompleted {
		t.Errorf("expected CompletedEvent to be published")
	}
}

func TestManagerConcurrentTurnRejection(t *testing.T) {
	ctx := context.Background()
	releaseTurn := make(chan struct{})
	started := make(chan struct{})
	notify := sync.OnceFunc(func() { close(started) })
	mgr := stateCoordinator(t)

	mgr.cfg.Harness = streamHarness{run: func(ctx context.Context) error {
		notify()

		select {
		case <-releaseTurn:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Concurrency Test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "First"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	<-started

	got, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Status != api.StatusThinking || !got.Running {
		t.Errorf("got.Status = %q, Running = %v; want StatusThinking and Running=true", got.Status, got.Running)
	}

	err = sess.Send(ctx, api.SendRequest{Decision: &api.PermissionDecision{Kind: api.DecisionAllowOnce}})
	if !errors.Is(err, session.ErrSessionRunning) {
		t.Errorf("concurrent Send decision err = %v, want %v", err, session.ErrSessionRunning)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Second"}); err != nil {
		t.Errorf("concurrent Send message err = %v, want nil", err)
	}

	if len(sess.VisibleQueue()) != 1 {
		t.Errorf("expected 1 queued message in VisibleQueue, got %d", len(sess.VisibleQueue()))
	}

	queued := sess.PopMessages()
	if len(queued) != 1 || msgText(queued[0]) != "Second" {
		t.Fatalf("harness received queued messages %v", queued)
	}

	close(releaseTurn)

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait error: %v", err)
	}

	got, err = mgr.Get(ctx, sess.ID)
	if err != nil || got.Status != api.StatusIdle || got.Running {
		t.Fatalf("session failed to return to StatusIdle: %+v", got)
	}
}

func TestManagerTurnErrorPublishing(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)

	mgr.cfg.Harness = streamHarness{run: func(context.Context) error { return errors.New("simulated llm failure") }}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Error Turn Test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Fail please"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err == nil {
		t.Fatalf("expected error from sess.Wait")
	}

	got, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Status != api.StatusIdle || got.Running {
		t.Errorf("got.Status = %q, Running = %v; want StatusIdle and not running", got.Status, got.Running)
	}

	if got.Error == "" {
		t.Errorf("expected non-empty got.Error")
	}

	var foundErrorEvent bool

	for _, ev := range pub.recorded() {
		if eev, ok := ev.(api.ErrorEvent); ok && eev.SessionID == sess.ID {
			foundErrorEvent = true

			break
		}
	}

	if !foundErrorEvent {
		t.Errorf("expected ErrorEvent to be published: %+v", pub.recorded())
	}
}

func TestManagerSavesMalformedToolCallArguments(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	mgr := stateCoordinatorAt(t, root)

	raw := `{"command": "ls"} n trailing ` + strings.Repeat("x", 500)
	mgr.cfg.Harness = streamHarness{run: func(context.Context) error {
		return fmt.Errorf("harness: invoke llm: %w", &message.ToolCallArgsError{
			Index:   1,
			ID:      "call_1",
			Name:    "bash",
			RawArgs: raw,
			Err:     &json.SyntaxError{Offset: 19},
		})
	}}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Malformed Args"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "run it"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err == nil {
		t.Fatalf("expected error from sess.Wait")
	}

	got, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	files, err := filepath.Glob(filepath.Join(root, "diagnostics", "toolcall-bash-*.args.txt"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one saved arguments file, got %v (err=%v)", files, err)
	}

	saved, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read saved arguments: %v", err)
	}

	if string(saved) != raw {
		t.Fatalf("saved arguments differ from the raw arguments: %q", saved)
	}

	info, err := os.Stat(files[0])
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("expected a 0600 file, got %v (err=%v)", info, err)
	}

	if !strings.Contains(got.Error, files[0]) || !strings.Contains(got.Error, `"bash"`) {
		t.Fatalf("expected the error to name the tool and the saved file, got %q", got.Error)
	}

	if strings.Contains(got.Error, strings.Repeat("x", 200)) {
		t.Fatalf("expected a short excerpt, not the full arguments: %q", got.Error)
	}
}

func TestManagerCancelTurn(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	mgr := stateCoordinator(t)
	mgr.cfg.Harness = cancellationHarness{started: started}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Cancel Test",
		Config: api.SessionConfig{Model: "pool/free"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Hang"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	<-started

	cancelCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if err := sess.Cancel(cancelCtx); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	got, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Status != api.StatusIdle || got.Running {
		t.Errorf("after Cancel: got.Status = %q, Running = %v", got.Status, got.Running)
	}
}

func TestManagerUpdateInvalidatesHarness(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Harness Invalidation"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	h1 := sess.Harness
	if h1 == nil {
		t.Fatalf("expected sess.Harness to be initialized")
	}

	if _, err := mgr.Update(ctx, sess.ID, api.UpdateSessionRequest{Title: "New Title"}); err != nil {
		t.Fatalf("Update title: %v", err)
	}

	if sess.Harness == nil {
		t.Fatalf("expected sess.Harness to remain non-nil after title update")
	}

	if _, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Model: "custom-model"}},
	); err != nil {
		t.Fatalf("Update model: %v", err)
	}

	if sess.Harness == nil || sess.Harness != h1 {
		t.Errorf("expected sess.Harness to remain the same instance, got %v", sess.Harness)
	}
}

func TestSessionEnqueueAndInbox(t *testing.T) {
	ctx := t.Context()

	t.Run("while running", func(t *testing.T) {
		mgr := stateCoordinator(t)

		sess, release := startCoordinatorGatedTurn(t, mgr, func(*session.Session) error { return nil })
		defer release()

		sess.Enqueue(message.NewUserText("msg1"))
		sess.Enqueue(message.NewUserText("msg2"))

		queued := sess.PopMessages()
		if len(queued) != 2 {
			t.Fatalf("expected 2 messages in inbox, got %d", len(queued))
		}

		if msgText(queued[0]) != "msg1" || msgText(queued[1]) != "msg2" {
			t.Fatalf("unexpected messages in inbox: %+v", queued)
		}

		if after := sess.PopMessages(); len(after) != 0 {
			t.Fatalf("expected empty inbox after pop, got %d", len(after))
		}
	})

	t.Run("while waiting permission", func(t *testing.T) {
		mgr := stateCoordinator(t)
		mgr.cfg.Harness = scriptedHarness{
			stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
				return func(yield func(any, error) bool) {
					yield(harness.Interrupted{
						Permissions: []api.PermissionRequest{{ID: "perm-1"}},
					}, nil)
				}
			},
		}

		sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Waiting Permission"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		if err := sess.Send(ctx, api.SendRequest{Content: "trigger"}); err != nil {
			t.Fatalf("Send: %v", err)
		}

		if err := sess.Wait(ctx); err != nil {
			t.Fatalf("Wait: %v", err)
		}

		sess.Enqueue(message.NewUserText("msg3"))

		queued := sess.PopMessages()
		if len(queued) != 1 || msgText(queued[0]) != "msg3" {
			t.Fatalf("expected msg3 in inbox when waiting permission, got %+v", queued)
		}
	})
}

type taskDeliveryGatePublisher struct {
	*testPublisher
	targetSessionID string
	hitOnce         sync.Once
	hit             chan struct{}
	release         chan struct{}
}

func (p *taskDeliveryGatePublisher) Publish(topic string, ev broker.Event) {
	p.testPublisher.Publish(topic, ev)

	if tu, ok := ev.(api.TaskUpdatedEvent); ok &&
		tu.SessionID == p.targetSessionID &&
		tu.Task.Status == api.TaskStatusCompleted {
		p.hitOnce.Do(func() {
			close(p.hit)
			<-p.release
		})
	}
}

func TestSubagentPendingDeliveryBlocksPrematureSettlement(t *testing.T) {
	ctx := context.Background()
	parentNotifications := make(chan string, 4)
	mgr := stateCoordinator(t)
	basePub := &testPublisher{}
	gatePub := &taskDeliveryGatePublisher{
		testPublisher: basePub,
		hit:           make(chan struct{}),
		release:       make(chan struct{}),
	}
	mgr.cfg.Publisher = gatePub
	mgr.cfg.Root = t.TempDir()

	parentH := &conversationHarness{reply: "Ack.", observed: parentNotifications}
	mgr.cfg.Harness = parentH

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}

	parent, _ := mgr.Get(ctx, parentMeta.ID)

	mgr.cfg.Harness = &conversationHarness{reply: "Final turn after delivery."}
	mgr.cfg.Tasks = nil
	mgr.cfg.Root = t.TempDir()

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Worker"})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}

	child, _ := mgr.Get(ctx, childMeta.ID)
	gatePub.targetSessionID = child.ID
	parentH.queue = parent
	child.Harness.(*conversationHarness).queue = child
	child.SetParent(parent)
	parent.AddChild(child)

	finishTask := make(chan struct{})
	task := &tasks.Task{
		ID:    "t-1",
		Kind:  "bash",
		Title: "bg",
		Fn: func(_ context.Context, out io.Writer, _ io.Reader) (int, error) {
			<-finishTask
			_, _ = io.WriteString(out, "ok")

			return 0, nil
		},
	}

	if err := child.Tasks.Add(task); err != nil {
		t.Fatalf("child.Tasks.Add: %v", err)
	}

	if err := task.Run(ctx); err != nil {
		t.Fatalf("task.Run: %v", err)
	}

	close(finishTask)

	select {
	case <-gatePub.hit:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for task completion delivery window")
	}

	if err := child.Send(ctx, api.SendRequest{Content: "turn 1"}); err != nil {
		close(gatePub.release)
		t.Fatalf("child.Send: %v", err)
	}

	if err := child.Wait(ctx); err != nil {
		close(gatePub.release)
		t.Fatalf("child.Wait turn 1: %v", err)
	}

	if got := session.ToAPISession(child).Status; got == api.StatusIdle {
		close(gatePub.release)
		t.Fatalf("child settled to idle while pending delivery was in flight")
	}

	select {
	case premature := <-parentNotifications:
		close(gatePub.release)
		t.Fatalf("premature completion sent during pending delivery gap: %q", premature)
	default:
	}

	close(gatePub.release)

	select {
	case msg := <-parentNotifications:
		if !strings.Contains(msg, "Final turn after delivery.") {
			t.Fatalf("unexpected final notification: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for single final notification")
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	if got := session.ToAPISession(child).Status; got != api.StatusIdle {
		t.Fatalf("child final status = %q, want idle", got)
	}

	var lastChildStatus api.SessionStatus
	var completedCount int

	for _, ev := range basePub.recorded() {
		switch e := ev.(type) {
		case api.StatusChangedEvent:
			if e.SessionID == child.ID {
				lastChildStatus = e.Status
			}
		case api.CompletedEvent:
			if e.SessionID == child.ID {
				completedCount++
			}
		}
	}

	if lastChildStatus != api.StatusIdle {
		t.Fatalf("last StatusChangedEvent = %q, want idle", lastChildStatus)
	}

	if completedCount != 1 {
		t.Fatalf("CompletedEvent count = %d, want 1", completedCount)
	}
}

type conversationHarness struct {
	stateHarness
	reply    string
	notice   string
	queue    *session.Session
	observed chan string
	messages []message.Message
}

func (h *conversationHarness) LoadState(context.Context) (harness.State, error) {
	return harness.State{Messages: slices.Clone(h.messages)}, nil
}

func (h *conversationHarness) Stream(_ context.Context, in harness.Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		var msgs []message.Message
		if in.Message != nil {
			msgs = append(msgs, in.Message)
		}

		if h.queue != nil {
			msgs = append(msgs, h.queue.PopMessages()...)
		}

		for _, m := range msgs {
			h.messages = append(h.messages, m)
			if h.observed != nil {
				h.observed <- msgText(m)
			}

			if !yield(m, nil) {
				return
			}
		}

		reply := message.NewAssistantText(h.reply)
		h.messages = append(h.messages, reply)

		if !yield(reply, nil) {
			return
		}

		if h.notice != "" && !yield(message.NewSystemText(h.notice), nil) {
			return
		}

		yield(harness.Completed{Message: reply}, nil)
	}
}

// quotaProfiles answers the catalog's quota capability check for the "pool"
// provider so built models come out subscription-billed.
type quotaProfiles struct{}

func (quotaProfiles) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }
func (quotaProfiles) QuotaCapable(m models.Model) bool          { return m.ID.Provider() == "pool" }

func quotaTestCatalog(t *testing.T, ws workspace.View) func() session.ModelCatalog {
	t.Helper()

	reg := warp.NewRegistry(nil)
	p := &warp.ModelProvider{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindModelProvider,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "pool"},
		Spec: warp.ModelProviderSpec{
			Type:   "fake",
			Models: []warp.ProviderModel{{ID: "free"}},
		},
	}
	reg.Set(p.QualifiedName(), p)
	cat := workspace.NewCatalog(reg, ws.RootDir(), ws.CWD())

	catalog, err := models.Build(cat, quotaProfiles{})
	if err != nil {
		t.Fatal(err)
	}

	return func() session.ModelCatalog { return catalog }
}

func startCoordinatorGatedTurn(
	t *testing.T,
	mgr *testCoordinator,
	run func(*session.Session) error,
) (*session.Session, func()) {
	t.Helper()

	started := make(chan struct{}, 1)
	gate := make(chan struct{})

	var sess *session.Session

	mgr.cfg.Harness = streamHarness{run: func(ctx context.Context) error {
		select {
		case started <- struct{}{}:
		default:
		}

		select {
		case <-gate:
			return run(sess)
		case <-ctx.Done():
			return ctx.Err()
		}
	}}

	sess, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if err := sess.Send(t.Context(), api.SendRequest{Content: "Start turn"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("harness did not start")
	}

	return sess, func() { close(gate) }
}

func TestSessionRegistersBrokerEventSizers(t *testing.T) {
	b := broker.New()
	topic := api.SessionStreamTopic("s1")

	live := broker.NewSubscriber("live")
	if err := b.Add(live); err != nil {
		t.Fatalf("Add(live): %v", err)
	}

	if _, err := live.Subscribe(topic); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	receiveID := func(sub *broker.Subscriber) string {
		t.Helper()

		select {
		case msg := <-sub.Ch():
			return msg.ID
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for broker message")
			return ""
		}
	}

	// EntryAddedEvent (~1.5 MiB) + ChunkEvent (~1.5 MiB) fit within the 4 MiB ring cap.
	b.Publish(topic, api.EntryAddedEvent{
		SessionID: "s1",
		Entry: api.TimelineEntry{
			ID:   "e1",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:   "m1",
				Role: api.RoleAssistant,
				Content: []api.Block{
					{
						Type: api.BlockText,
						Text: strings.Repeat("a", 1536<<10),
					},
				},
			},
		},
	})
	idEntry := receiveID(live)

	b.Publish(topic, api.ChunkEvent{
		SessionID: "s1",
		Chunk: api.Chunk{
			ID: "c1",
			Content: []api.Block{
				{
					Type: api.BlockText,
					Text: strings.Repeat("b", 1536<<10),
				},
			},
		},
	})
	idChunk := receiveID(live)

	// PermissionRequestedEvent (~2 MiB) pushes total past 4 MiB and evicts idEntry,
	// while idChunk and idPerm remain replayable.
	b.Publish(topic, api.PermissionRequestedEvent{
		SessionID: "s1",
		Permissions: []api.PermissionRequest{
			{
				ID:   "p1",
				Diff: strings.Repeat("+", 2<<20),
			},
		},
	})
	idPerm := receiveID(live)

	staleEntry := broker.NewSubscriber("stale-entry")
	if err := b.Add(staleEntry); err != nil {
		t.Fatalf("Add(stale-entry): %v", err)
	}

	if _, err := staleEntry.SubscribeSince(idEntry, topic); !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(idEntry) err = %v, want ErrNeedSync", err)
	}

	replayChunk := broker.NewSubscriber("replay-chunk")
	if err := b.Add(replayChunk); err != nil {
		t.Fatalf("Add(replay-chunk): %v", err)
	}

	if _, err := replayChunk.SubscribeSince(idChunk, topic); err != nil {
		t.Fatalf("SubscribeSince(idChunk) err = %v, want nil", err)
	}

	if got := receiveID(replayChunk); got != idPerm {
		t.Fatalf("replayed ID = %q, want %q", got, idPerm)
	}

	// PlanReviewRequestedEvent (~3 MiB) evicts idChunk and idPerm.
	b.Publish(topic, api.PlanReviewRequestedEvent{
		SessionID: "s1",
		PlanReviews: []api.PlanReviewRequest{
			{
				ID:      "pr1",
				Content: strings.Repeat("#", 3<<20),
			},
		},
	})
	idPlan := receiveID(live)

	stalePerm := broker.NewSubscriber("stale-perm")
	if err := b.Add(stalePerm); err != nil {
		t.Fatalf("Add(stale-perm): %v", err)
	}

	if _, err := stalePerm.SubscribeSince(idPerm, topic); !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(idPerm) err = %v, want ErrNeedSync", err)
	}

	caughtUp := broker.NewSubscriber("caught-up")
	if err := b.Add(caughtUp); err != nil {
		t.Fatalf("Add(caught-up): %v", err)
	}

	if _, err := caughtUp.SubscribeSince(idPlan, topic); err != nil {
		t.Fatalf("SubscribeSince(idPlan) err = %v, want nil", err)
	}

	// SessionUpdatedEvent (~3 MiB nested subagent payload) evicts idPlan.
	b.Publish(topic, api.SessionUpdatedEvent{
		Workspace: "/repo",
		Session: api.Session{
			ID: "s1",
			Subagents: []api.Session{
				{
					ID: "sub-1",
					PendingPlanReviews: []api.PlanReviewRequest{
						{
							ID:      "sub-pr",
							Content: strings.Repeat("p", 3<<20),
						},
					},
				},
			},
		},
	})
	idSession := receiveID(live)

	stalePlan := broker.NewSubscriber("stale-plan")
	if err := b.Add(stalePlan); err != nil {
		t.Fatalf("Add(stale-plan): %v", err)
	}

	if _, err := stalePlan.SubscribeSince(idPlan, topic); !errors.Is(err, broker.ErrNeedSync) {
		t.Fatalf("SubscribeSince(idPlan) after session update err = %v, want ErrNeedSync", err)
	}

	caughtUpSession := broker.NewSubscriber("caught-up-session")
	if err := b.Add(caughtUpSession); err != nil {
		t.Fatalf("Add(caught-up-session): %v", err)
	}

	if _, err := caughtUpSession.SubscribeSince(idSession, topic); err != nil {
		t.Fatalf("SubscribeSince(idSession) err = %v, want nil", err)
	}
}

func TestSubagentCompletedTimelineEntries(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := &testPublisher{}
	mgr.cfg.Publisher = pub
	mgr.cfg.Root = t.TempDir()

	parentH := &conversationHarness{reply: "Ack."}
	mgr.cfg.Harness = parentH

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}

	parent, _ := mgr.Get(ctx, parentMeta.ID)
	parentH.queue = parent

	// 1. Completed subagent
	mgr.cfg.Harness = &conversationHarness{reply: "Done inspecting."}
	mgr.cfg.Tasks = nil
	mgr.cfg.Root = t.TempDir()

	okMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Inspect auth flow",
		Config: api.SessionConfig{Agent: "explore"},
	})
	if err != nil {
		t.Fatalf("Create completed child: %v", err)
	}

	okChild, _ := mgr.Get(ctx, okMeta.ID)
	okChild.Harness.(*conversationHarness).queue = okChild
	okChild.SetParent(parent)
	parent.AddChild(okChild)

	if err := okChild.Send(ctx, api.SendRequest{Content: "inspect"}); err != nil {
		t.Fatalf("okChild.Send: %v", err)
	}

	if err := okChild.Wait(ctx); err != nil {
		t.Fatalf("okChild.Wait: %v", err)
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait after okChild: %v", err)
	}

	// 2. Failed subagent
	mgr.cfg.Harness = &failingStreamHarness{err: errors.New("provider returned 429")}
	mgr.cfg.Tasks = nil
	mgr.cfg.Root = t.TempDir()

	failMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Review diff",
		Config: api.SessionConfig{Agent: "code-reviewer"},
	})
	if err != nil {
		t.Fatalf("Create failed child: %v", err)
	}

	failChild, _ := mgr.Get(ctx, failMeta.ID)
	failChild.SetParent(parent)
	parent.AddChild(failChild)

	if err := failChild.Send(ctx, api.SendRequest{Content: "review"}); err != nil {
		t.Fatalf("failChild.Send: %v", err)
	}

	if err := failChild.Wait(ctx); err == nil {
		t.Fatal("failChild.Wait = nil, want provider error")
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait after failChild: %v", err)
	}

	// 3. Canceled subagent
	started := make(chan struct{})
	mgr.cfg.Harness = &blockingStreamHarness{started: started}
	mgr.cfg.Tasks = nil
	mgr.cfg.Root = t.TempDir()

	cancelMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Refactor tests",
		Config: api.SessionConfig{Agent: "general"},
	})
	if err != nil {
		t.Fatalf("Create canceled child: %v", err)
	}

	cancelChild, _ := mgr.Get(ctx, cancelMeta.ID)
	cancelChild.SetParent(parent)
	parent.AddChild(cancelChild)

	if err := cancelChild.Send(ctx, api.SendRequest{Content: "refactor"}); err != nil {
		t.Fatalf("cancelChild.Send: %v", err)
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for canceled child to start")
	}

	if err := cancelChild.Cancel(ctx); err != nil {
		t.Fatalf("cancelChild.Cancel: %v", err)
	}

	entries, err := parent.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("parent.Timeline.List: %v", err)
	}

	got := make(map[string]api.SubagentCompletedRecord)

	for _, e := range entries {
		if e.Kind == api.TimelineKindSubagentCompleted && e.SubagentCompleted != nil {
			got[e.SubagentCompleted.SessionID] = *e.SubagentCompleted
		}
	}

	if len(got) != 3 {
		t.Fatalf("subagent_completed entries = %d, want 3 (%+v)", len(got), got)
	}

	if rec := got[okChild.ID]; rec.Status != api.SubagentStatusCompleted ||
		rec.Agent != "explore" ||
		rec.Title != "Inspect auth flow" ||
		rec.Error != "" ||
		rec.Output != "Done inspecting." {
		t.Errorf("completed subagent record = %+v", rec)
	}

	if rec := got[failChild.ID]; rec.Status != api.SubagentStatusFailed ||
		rec.Agent != "code-reviewer" ||
		rec.Title != "Review diff" ||
		!strings.Contains(rec.Error, "provider returned 429") {
		t.Errorf("failed subagent record = %+v", rec)
	}

	if rec := got[cancelChild.ID]; rec.Status != api.SubagentStatusCanceled ||
		rec.Agent != "general" ||
		rec.Title != "Refactor tests" ||
		rec.Error != "" {
		t.Errorf("canceled subagent record = %+v", rec)
	}
}

func TestBackgroundTaskCompletedTimelineEntries(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := &testPublisher{}
	mgr.cfg.Publisher = pub
	mgr.cfg.Root = t.TempDir()

	parentH := &conversationHarness{reply: "Ack."}
	mgr.cfg.Harness = parentH
	mgr.cfg.Tasks = nil

	meta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Main"})
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}

	sess, _ := mgr.Get(ctx, meta.ID)
	parentH.queue = sess

	// 1. Completed background task
	okDone := make(chan struct{})
	okTask := &tasks.Task{
		ID:      "task-ok",
		Kind:    "bash",
		Title:   "Run unit tests",
		Command: "go test ./...",
		Fn: func(_ context.Context, out io.Writer, _ io.Reader) (int, error) {
			<-okDone
			_, _ = io.WriteString(out, "ok")

			return 0, nil
		},
	}

	if err := sess.Tasks.Add(okTask); err != nil {
		t.Fatalf("Add okTask: %v", err)
	}

	if err := okTask.Run(ctx); err != nil {
		t.Fatalf("Run okTask: %v", err)
	}

	close(okDone)
	<-okTask.Done()

	// 2. Failed background task
	failDone := make(chan struct{})
	failTask := &tasks.Task{
		ID:      "task-fail",
		Kind:    "bash",
		Title:   "Build binary",
		Command: "go build ./cmd/tasksmith",
		Fn: func(_ context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-failDone

			return 2, errors.New("exit status 2")
		},
	}

	if err := sess.Tasks.Add(failTask); err != nil {
		t.Fatalf("Add failTask: %v", err)
	}

	if err := failTask.Run(ctx); err != nil {
		t.Fatalf("Run failTask: %v", err)
	}

	close(failDone)
	<-failTask.Done()

	// 3. Canceled background task
	cancelTask := &tasks.Task{
		ID:      "task-cancel",
		Kind:    "bash",
		Title:   "Dev server",
		Command: "npm run dev",
		Fn: func(tctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-tctx.Done()

			return 0, tctx.Err()
		},
	}

	if err := sess.Tasks.Add(cancelTask); err != nil {
		t.Fatalf("Add cancelTask: %v", err)
	}

	if err := cancelTask.Run(ctx); err != nil {
		t.Fatalf("Run cancelTask: %v", err)
	}

	cancelTask.Cancel()
	<-cancelTask.Done()

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// Task.Done closes before onUpdate invokes s.onTaskUpdate for canceled tasks,
	// so poll briefly until all three terminal timeline records land.
	deadline := time.Now().Add(2 * time.Second)
	got := make(map[string]api.TaskCompletedRecord)

	for {
		entries, err := sess.Timeline.List(ctx)
		if err != nil {
			t.Fatalf("sess.Timeline.List: %v", err)
		}

		clear(got)

		for _, e := range entries {
			if e.Kind == api.TimelineKindTaskCompleted && e.TaskCompleted != nil {
				got[e.TaskCompleted.TaskID] = *e.TaskCompleted
			}
		}

		if len(got) == 3 || time.Now().After(deadline) {
			break
		}

		time.Sleep(5 * time.Millisecond)
	}

	if len(got) != 3 {
		t.Fatalf("task_completed entries = %d, want 3 (%+v)", len(got), got)
	}

	if rec := got["task-ok"]; rec.Status != api.TaskStatusCompleted ||
		rec.Title != "Run unit tests" ||
		rec.Command != "go test ./..." ||
		rec.ExitCode != 0 ||
		rec.Error != "" {
		t.Errorf("completed task record = %+v", rec)
	}

	if rec := got["task-fail"]; rec.Status != api.TaskStatusFailed ||
		rec.Title != "Build binary" ||
		rec.Command != "go build ./cmd/tasksmith" ||
		rec.ExitCode != 2 ||
		rec.Error != "exit status 2" {
		t.Errorf("failed task record = %+v", rec)
	}

	if rec := got["task-cancel"]; rec.Status != api.TaskStatusCanceled ||
		rec.Title != "Dev server" ||
		rec.Command != "npm run dev" ||
		rec.Error != "" {
		t.Errorf("canceled task record = %+v", rec)
	}
}

type failingStreamHarness struct {
	stateHarness
	err error
}

func (h *failingStreamHarness) Stream(_ context.Context, _ harness.Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		yield(nil, h.err)
	}
}

type blockingStreamHarness struct {
	stateHarness
	started chan struct{}
}

func (h *blockingStreamHarness) Stream(ctx context.Context, _ harness.Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		select {
		case <-h.started:
		default:
			close(h.started)
		}
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}
