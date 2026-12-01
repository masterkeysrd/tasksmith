package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func closeTestResource(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func testAppendMessage(ctx context.Context, sess *Session, msg message.Message) error {
	if msg == nil {
		return ErrNilMessage
	}

	return sess.appendTimeline(ctx, timeline.NewMessageEntry(msg))
}

func testCatalog(t *testing.T, ws workspace.View, entries ...warp.ProviderModel) func() ModelCatalog {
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

	return func() ModelCatalog { return catalog }
}

func TestWaitingForInteractionLocked(t *testing.T) {
	tests := []struct {
		name        string
		status      api.SessionStatus
		perms       []api.PermissionRequest
		questions   []api.QuestionRequest
		planReviews []api.PlanReviewRequest
		want        bool
	}{
		{name: "idle", status: api.StatusIdle},
		{name: "pending permissions", status: api.StatusIdle, perms: []api.PermissionRequest{{ID: "p1"}}, want: true},
		{name: "pending questions", status: api.StatusIdle, questions: []api.QuestionRequest{{ID: "q1"}}, want: true},
		{
			name:        "pending plan reviews",
			status:      api.StatusIdle,
			planReviews: []api.PlanReviewRequest{{ID: "pr1"}},
			want:        true,
		},
		{name: "permission handoff", status: api.StatusWaitingPermission, want: true},
		{name: "question handoff", status: api.StatusWaitingQuestion, want: true},
		{name: "plan review handoff", status: api.StatusWaitingPlanReview, want: true},
		{
			name:      "both pending",
			status:    api.StatusWaitingPermission,
			perms:     []api.PermissionRequest{{ID: "p1"}},
			questions: []api.QuestionRequest{{ID: "q1"}},
			want:      true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Session{
				State: &State{
					Status:             tt.status,
					PendingPermissions: tt.perms,
					PendingQuestions:   tt.questions,
					PendingPlanReviews: tt.planReviews,
				},
			}
			s.Lock()
			got := s.waitingForInteractionLocked()
			s.Unlock()

			if got != tt.want {
				t.Errorf("waitingForInteractionLocked() = %v, want %v", got, tt.want)
			}
		})
	}
}

type fakeGateway struct {
	gateway.Gateway
	mu         sync.Mutex
	quotaCalls int
	quotaResp  *api.ModelQuota
	quotaErr   error
	quotaGate  <-chan struct{}
}

func newFakeGateway() *fakeGateway                             { return &fakeGateway{} }
func (*fakeGateway) GetProfile(string) (profile.Profile, bool) { return profile.Profile{}, false }
func (g *fakeGateway) Quota(ctx context.Context, _ models.Model) (*api.ModelQuota, error) {
	g.mu.Lock()
	gate, resp, err := g.quotaGate, g.quotaResp, g.quotaErr
	g.quotaCalls++
	g.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	return resp, err
}

func (g *fakeGateway) quotaCallCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.quotaCalls
}

func (g *fakeGateway) setQuota(resp *api.ModelQuota, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.quotaResp, g.quotaErr = resp, err
}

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
	cfg      Config
	store    Store
	sessions *memdb.DB[*Session]
	loadMu   sync.Mutex
	createMu sync.Mutex
	bgCancel context.CancelFunc
}

func coordinatorWithStore(cfg Config, st Store) (*testCoordinator, error) {
	if cfg.ReloadLock == nil {
		cfg.ReloadLock = &sync.RWMutex{}
	}

	if cfg.Catalog == nil {
		catalog, err := models.Build(cfg.Workspace.Catalog(), cfg.Gateway())
		if err != nil {
			return nil, fmt.Errorf("session: build model catalog: %w", err)
		}
		cfg.Catalog = func() ModelCatalog { return catalog }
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
		sessions: memdb.New(func(s *Session) string { return s.ID }),
		bgCancel: cancel,
	}, nil
}

func (c *testCoordinator) getLive(ctx context.Context, id string) (*Session, error) {
	if sess, ok := c.sessions.Snapshot().Get(id); ok {
		return sess, nil
	}

	dbSess, err := c.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	cfg := c.cfg
	cfg.OnUpdate = func(ctx context.Context, s *Session) error {
		return s.CheckpointTo(ctx, c.store)
	}

	sess, err := Open(ctx, dbSess, cfg)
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

func (c *testCoordinator) Create(ctx context.Context, req api.CreateSessionRequest) (*Session, bool, error) {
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
		case !errors.Is(err, ErrSessionNotFound):
			return nil, false, err
		}
	}

	cfg := c.cfg
	cfg.ID = id
	cfg.Title = req.Title
	cfg.Session = req.Config
	cfg.OnUpdate = func(ctx context.Context, s *Session) error {
		return s.CheckpointTo(ctx, c.store)
	}

	newSession, err := New(ctx, cfg)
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
		Session:   ToAPISession(newSession),
	})

	return newSession, true, nil
}

func (c *testCoordinator) Get(ctx context.Context, id string) (*Session, error) {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrEmptySessionID
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return c.getLive(ctx, id)
}

func (c *testCoordinator) List(ctx context.Context) ([]*Session, error) {
	c.cfg.ReloadLock.RLock()
	defer c.cfg.ReloadLock.RUnlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	list, err := c.store.List(ctx, ListFilter{})
	if err != nil {
		return nil, err
	}

	out := make([]*Session, len(list))
	for i, dbSess := range list {
		live, err := c.getLive(ctx, dbSess.ID)
		if err != nil {
			return nil, err
		}
		out[i] = live
	}

	return out, nil
}

func (c *testCoordinator) Update(ctx context.Context, id string, req api.UpdateSessionRequest) (*Session, error) {
	sess, err := c.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	if err := sess.Update(ctx, req); err != nil {
		return nil, err
	}

	return sess, nil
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
	gwFunc := func() gateway.Gateway { return newFakeGateway() }
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "missing DB",
			cfg: Config{
				Workspace:   ws,
				Gateway:     gwFunc,
				Publisher:   pub,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Workspace",
			cfg: Config{
				DB:          db,
				Gateway:     gwFunc,
				Publisher:   pub,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Gateway",
			cfg: Config{
				DB:          db,
				Workspace:   ws,
				Publisher:   pub,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Publisher",
			cfg: Config{
				DB:          db,
				Workspace:   ws,
				Gateway:     gwFunc,
				Logger:      logger,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Logger",
			cfg: Config{
				DB:          db,
				Workspace:   ws,
				Gateway:     gwFunc,
				Publisher:   pub,
				Permissions: permMgr,
			},
		},
		{
			name: "missing Permissions",
			cfg: Config{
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
			if err := tc.cfg.Validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("Validate() error = %v, want %v", err, ErrInvalidConfig)
			}

			if _, err := New(context.Background(), tc.cfg); !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("New() error = %v, want %v", err, ErrInvalidConfig)
			}
		})
	}
}

func TestAppendMessageIsolationFromHarnessCheckpoints(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)
	h := &conversationHarness{reply: "Assistant reply"}
	mgr.cfg.Harness = h

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "System Notice Thread"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// Validation checks on appendMessage
	if err := testAppendMessage(ctx, sess, nil); !errors.Is(err, ErrNilMessage) {
		t.Errorf("appendMessage nil message error = %v, want %v", err, ErrNilMessage)
	}

	// 1. Run a conversational turn via Send
	if err := sess.Send(ctx, api.SendRequest{Content: "Hello agent"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	pub.reset()

	// 2. Append a chat-only system message via appendMessage
	if err := testAppendMessage(ctx, sess, message.NewSystemText("Notice from system")); err != nil {
		t.Fatalf("appendMessage error: %v", err)
	}

	// Verify Publisher received EventEntryAdded for the appended system message
	appendedEvents := pub.recorded()
	if len(appendedEvents) != 1 {
		t.Fatalf("expected 1 event, got %d", len(appendedEvents))
	}

	appEv, ok := appendedEvents[0].(api.EntryAddedEvent)
	if !ok || appEv.Entry.Kind != api.TimelineKindMessage || appEv.Entry.Message == nil ||
		appEv.Entry.Message.Role != api.RoleSystem {
		t.Fatalf("expected 1 EntryAddedEvent for system message, got %+v", appendedEvents)
	}

	// 3. Verify the RoleSystem message appears in session.History (messages table)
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

	if history[2].GetID() == "" {
		t.Errorf("expected generated UUID on appended system message")
	}

	// 4. Verify harness.LoadState (checkpoints table) is NOT polluted with the chat-only system message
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

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Task Queue Filter Test",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	sess.Running = true

	// 2. Enqueue a user message while running -> should emit QueueUpdatedEvent
	if err := sess.Send(ctx, api.SendRequest{Content: "Queued user message"}); err != nil {
		t.Fatalf("sess.Send queued: %v", err)
	}

	// Verify QueueUpdatedEvent was published for the user message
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

	// 3. Enqueue a task message -> should NOT emit QueueUpdatedEvent and should NOT be in VisibleQueue
	taskMsg := message.NewUserTextMeta(
		"task complete background",
		map[string]any{harness.MetaSystemKind: harness.SystemKindTask},
	)
	sess.Enqueue(taskMsg)

	// Verify task item is NOT in VisibleQueue
	vis := sess.VisibleQueue()
	if len(vis) != 1 {
		t.Fatalf("expected VisibleQueue to have only 1 item, got %d: %+v", len(vis), vis)
	}

	if vis[0].Kind != api.QueueKindMessage {
		t.Fatalf("expected VisibleQueue[0] to be QueueKindMessage, got %s", vis[0].Kind)
	}

	// Verify internal queue has 2 items: 1 message + 1 task
	sess.Lock()
	qLen := len(sess.queue)
	var hasTaskKind bool

	for _, it := range sess.queue {
		if it.Kind == api.QueueKindTask {
			hasTaskKind = true
		}
	}
	sess.Unlock()

	if qLen != 2 || !hasTaskKind {
		t.Fatalf("expected 2 items in internal queue with QueueKindTask, got qLen=%d hasTaskKind=%v", qLen, hasTaskKind)
	}

	// Verify NO additional QueueUpdatedEvent was published for the task enqueue
	var queueUpdatedCountAfter int

	for _, ev := range pub.recorded() {
		if _, ok := ev.(api.QueueUpdatedEvent); ok {
			queueUpdatedCountAfter++
		}
	}

	if queueUpdatedCountAfter != queueUpdatedCountBefore {
		t.Fatalf(
			"unexpected QueueUpdatedEvent received for QueueKindTask (before=%d, after=%d)",
			queueUpdatedCountBefore,
			queueUpdatedCountAfter,
		)
	}
}

func TestSessionRuleTimelineEntry(t *testing.T) {
	ctx := context.Background()
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)
	t.Cleanup(func() { _ = mgr.Close() })

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Rule Timeline"})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}
	defer func() { _ = sess.Close() }()

	pub.reset()

	record := api.RuleRecord{
		Rule:    "go-error-handling",
		Trigger: "manual",
		Matched: "@rule:go-error-handling",
		Path:    ".agents/rules/go-error-handling.rule.md",
	}

	entry := timeline.NewRuleEntry(record)
	if err := sess.appendTimeline(ctx, entry); err != nil {
		t.Fatalf("appendTimeline: %v", err)
	}

	// Verify the timeline contains the entry.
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

	if found.Rule == nil || found.Rule.Rule != "go-error-handling" || found.Rule.Trigger != "manual" ||
		found.Rule.Matched != "@rule:go-error-handling" {
		t.Fatalf("unexpected rule record: %+v", found.Rule)
	}

	// Verify the published EntryAddedEvent carries the Rule field.
	var publishedRule *api.RuleRecord

	for _, ev := range pub.recorded() {
		if eae, ok := ev.(api.EntryAddedEvent); ok && eae.Entry.Kind == api.TimelineKindRule {
			publishedRule = eae.Entry.Rule
		}
	}

	if publishedRule == nil || publishedRule.Rule != "go-error-handling" || publishedRule.Trigger != "manual" {
		t.Fatalf("expected a published EntryAddedEvent with Rule, got %+v", publishedRule)
	}
}

func TestAsyncErrorPublishesQueueWipe(t *testing.T) {
	mgr := stateCoordinator(t)

	pub := mgr.cfg.Publisher.(*testPublisher)
	defer closeTestResource(t, mgr)

	s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{Title: "queue"})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.enqueueItem(queueItem{Kind: api.QueueKindCommand, Command: "pwd"}); err != nil {
		t.Fatal(err)
	}

	s.handleAsyncError(t.Context(), errors.New("turn failed"))

	for _, e := range pub.recorded() {
		if q, ok := e.(api.QueueUpdatedEvent); ok && q.SessionID == s.ID && len(q.Queue) == 0 {
			return
		}
	}
	t.Fatal("missing queue wipe event")
}
