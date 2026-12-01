package session

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/journal"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

type stateMetadata struct {
	Store
	rows *memdb.DB[*Session]
}

func (m stateMetadata) Save(_ context.Context, s *Session) error {
	m.rows.Save(s.Clone())
	return nil
}

func (m stateMetadata) Get(_ context.Context, id string) (*Session, error) {
	if s, ok := m.rows.Snapshot().Get(id); ok {
		return s, nil
	}

	return nil, ErrSessionNotFound
}

func (m stateMetadata) List(context.Context, ListFilter) ([]*Session, error) {
	return m.rows.Snapshot().All(), nil
}

func (m stateMetadata) TouchUpdatedAt(context.Context, string, time.Time) error { return nil }

type stateSandbox struct{ sandbox.Sandbox }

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

	if e.Message != nil && e.Message.GetID() == "" {
		e.Message.SetID(uuid.NewString())
	}
	m.entries = append(m.entries, *e)

	return nil
}

func (m *stateTimeline) List(context.Context) ([]timeline.Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Clone(m.entries), nil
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

type statePermissions struct{ permissions.Manager }

func (statePermissions) Effective() (api.Permissions, error) { return api.Permissions{}, nil }

func (statePermissions) Attach(
	api.PermissionMode,
	api.Permissions,
	func(api.Permissions) error,
) permissions.SessionManager {
	return &askingPermManager{}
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

func stateCoordinator(t *testing.T) *testCoordinator {
	t.Helper()
	ws := newStateWorkspace()
	gw := newFakeGateway()
	store := stateMetadata{rows: memdb.New(func(s *Session) string { return s.ID })}
	cfg := Config{
		Root:        "/session",
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Catalog:     quotaTestCatalog(t, ws),
		Timeline:    &stateTimeline{},
		Sandbox:     stateSandbox{},
		Tasks:       stateTasks{},
		MediaStore:  struct{ MediaStore }{},
		Journal:     struct{ journal.Journal }{},
		Harness:     stateHarness{},
		Permissions: statePermissions{},
		Publisher:   &testPublisher{},
		Logger:      log.Default(),
		OnDiscard: func(_ context.Context, id string) error {
			store.rows.Delete(id)
			return nil
		},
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

	sess, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, sess)

	restored, err := Open(t.Context(), sess, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, restored)

	if restored.ID != sess.ID {
		t.Fatalf("restored ID = %q, want %q", restored.ID, sess.ID)
	}

	for _, s := range []*Session{sess, restored} {
		if s.Root != cfg.Root || s.Std != nil || s.Tools != nil || s.spiller != nil || s.permReviewer != nil {
			t.Fatal("injected harness unexpectedly initialized production dependencies")
		}

		if s.Timeline != cfg.Timeline ||
			s.Journal != cfg.Journal ||
			s.Harness != cfg.Harness ||
			s.Tasks != cfg.Tasks ||
			s.Sandbox != cfg.Sandbox ||
			s.mediaStore != cfg.MediaStore {
			t.Fatal("session did not use injected subsystems")
		}
	}

	for name, omit := range map[string]func(*Config){
		"discard": func(c *Config) {
			c.OnUpdate = func(context.Context, *Session) error { return nil }
		},
		"journal":  func(c *Config) { c.Journal = nil },
		"timeline": func(c *Config) { c.Timeline = nil },
		"harness":  func(c *Config) { c.Harness = nil },
	} {
		t.Run(name, func(t *testing.T) {
			partial := cfg
			omit(&partial)

			if err := partial.Validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("missing %s: %v", name, err)
			}
		})
	}
}

func newV7(t *testing.T) string {
	t.Helper()

	return uuid.NewString()
}

func TestEnsureCreatesWithCallerSuppliedID(t *testing.T) {
	mgr := stateCoordinator(t)
	ctx := context.Background()
	id := newV7(t)

	sess, created, err := mgr.Create(ctx, api.CreateSessionRequest{ID: id, Title: "Draft"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if !created || sess.ID != id || sess.Title != "Draft" || sess.CreatedAt.IsZero() {
		t.Fatalf("Create = %+v created=%v", sess, created)
	}

	got, err := mgr.Get(ctx, id)
	if err != nil || got.ID != id {
		t.Fatalf("Get after Create = %+v, %v", got, err)
	}
}

func TestEnsureIsIdempotentForMatchingParams(t *testing.T) {
	mgr := stateCoordinator(t)
	ctx := context.Background()
	id := newV7(t)

	first, created, err := mgr.Create(ctx, api.CreateSessionRequest{ID: id, Title: "Same"})
	if err != nil || !created {
		t.Fatalf("first Create = %+v created=%v err=%v", first, created, err)
	}

	for name, params := range map[string]api.CreateSessionRequest{
		"identical":      {ID: id, Title: "Same"},
		"omitted fields": {ID: id},
	} {
		again, created, err := mgr.Create(ctx, params)
		if err != nil {
			t.Fatalf("%s: Create: %v", name, err)
		}

		if created || again.ID != id || !again.CreatedAt.Equal(first.CreatedAt) {
			t.Errorf("%s: Create = %+v created=%v, want the existing session", name, again, created)
		}
	}

	list, err := mgr.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %d sessions, err=%v; want exactly 1", len(list), err)
	}
}

func TestEnsureConflictsOnDifferentParams(t *testing.T) {
	mgr := stateCoordinator(t)
	ctx := context.Background()

	id := newV7(t)
	if _, _, err := mgr.Create(ctx, api.CreateSessionRequest{ID: id, Title: "Original"}); err != nil {
		t.Fatal(err)
	}

	for name, params := range map[string]api.CreateSessionRequest{
		"title": {ID: id, Title: "Other"},
		"agent": {ID: id, Config: api.SessionConfig{Agent: "some-other-agent"}},
	} {
		if _, _, err := mgr.Create(ctx, params); !errors.Is(err, ErrSessionConflict) {
			t.Errorf("%s: err = %v, want ErrSessionConflict", name, err)
		}
	}

	got, err := mgr.Get(ctx, id)
	if err != nil || got.Title != "Original" {
		t.Errorf("conflicting Create modified the session: %+v, %v", got, err)
	}
}

func TestEnsureRejectsInvalidIDs(t *testing.T) {
	mgr := stateCoordinator(t)
	ctx := context.Background()
	v4 := "550e8400-e29b-41d4-a716-446655440000"

	upper := []byte(newV7(t))
	for i, b := range upper {
		if b >= 'a' && b <= 'f' {
			upper[i] = b - 32
		}
	}

	for name, id := range map[string]string{
		"not a uuid":     "not-a-uuid",
		"path traversal": "../../etc/passwd",
		"uuid v4":        v4,
		"uppercase v7":   string(upper),
	} {
		if _, _, err := mgr.Create(ctx, api.CreateSessionRequest{ID: id}); !errors.Is(err, ErrInvalidSessionID) {
			t.Errorf("%s: err = %v, want ErrInvalidSessionID", name, err)
		}
	}

	if list, err := mgr.List(ctx); err != nil || len(list) != 0 {
		t.Errorf("invalid IDs created sessions: %d, %v", len(list), err)
	}
}

func TestEnsureConcurrentCreatesOneSession(t *testing.T) {
	mgr := stateCoordinator(t)
	ctx := context.Background()
	id := newV7(t)

	var wg sync.WaitGroup
	results := make(chan bool, 8)

	for range 8 {
		wg.Go(func() {
			_, created, err := mgr.Create(ctx, api.CreateSessionRequest{ID: id, Title: "Race"})
			if err != nil {
				t.Errorf("Create: %v", err)
				return
			}
			results <- created
		})
	}
	wg.Wait()
	close(results)

	createdCount := 0

	for created := range results {
		if created {
			createdCount++
		}
	}

	if createdCount != 1 {
		t.Errorf("%d concurrent Create calls created the session, want exactly 1", createdCount)
	}
}

func TestCreateWithoutIDGeneratesV7(t *testing.T) {
	mgr := stateCoordinator(t)

	sess, created, err := mgr.Create(context.Background(), api.CreateSessionRequest{Title: "Generated"})
	if err != nil || !created {
		t.Fatalf("Create: %v, created=%v", err, created)
	}

	if !uuid.Validate(sess.ID) {
		t.Errorf("generated ID %q is not a canonical UUIDv7", sess.ID)
	}
}
