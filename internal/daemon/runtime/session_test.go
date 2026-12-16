package runtime_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/checkpoint"
	"github.com/masterkeysrd/loom/checkpoint/sqlite"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type gatedSessionStore struct {
	session.Store
	ctx    context.Context
	once   sync.Once
	read   chan struct{}
	resume chan struct{}
}

func (s *gatedSessionStore) Get(ctx context.Context, id string) (*session.Session, error) {
	sess, err := s.Store.Get(ctx, id)
	if ctx == s.ctx {
		s.once.Do(func() {
			close(s.read)
			<-s.resume
		})
	}

	return sess, err
}

func TestSessionDeleteDuringRestore(t *testing.T) {
	var dbHandle *sql.DB
	ctx := t.Context()

	gatedCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	gate := &gatedSessionStore{
		ctx:    gatedCtx,
		read:   make(chan struct{}),
		resume: make(chan struct{}),
	}

	srv := newManager(t, gateway.NewPool(), func(cfg *runtime.ManagerConfig) {
		cfg.IdleSessionTTL = testTTL
		cfg.NewSessionStore = func(ctx context.Context, db *sql.DB) (session.Store, error) {
			dbHandle = db

			store, err := session.NewStore(ctx, db)
			if err != nil {
				return nil, err
			}
			gate.Store = store

			return gate, nil
		}
	})
	dir := t.TempDir()

	rt, err := srv.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	parent, _, err := rt.CreateSession(ctx, api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	cp, err := sqlite.NewCheckpointer(dbHandle)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{parent.ID, "untouched"} {
		if err := cp.Record(ctx, checkpoint.Checkpoint{
			Location: checkpoint.Location{
				ThreadID:     id,
				CheckpointNS: "test",
				CheckpointID: "seed",
			},
			State: checkpoint.StateMap{"channel": []byte(`"seed"`)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	waitForEviction(t, parent)

	done := make(chan error, 1)

	go func() {
		_, err := rt.GetSession(gatedCtx, parent.ID)
		done <- err
	}()

	select {
	case <-gate.read:
	case <-time.After(5 * time.Second):
		close(gate.resume)
		t.Fatal("restore did not read the cold session")
	}

	err = rt.DeleteSession(ctx, parent.ID)
	close(gate.resume)

	if err != nil {
		t.Fatal(err)
	}

	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("session operation did not complete")
	}

	if !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("unexpected result: %v", err)
	}

	for _, id := range []string{parent.ID, "untouched"} {
		point, err := cp.Load(ctx, checkpoint.Location{
			ThreadID:     id,
			CheckpointNS: "test",
			CheckpointID: "seed",
		})
		if err != nil {
			t.Fatal(err)
		}

		if id == "untouched" {
			if point == nil || string(point.State["channel"]) != `"seed"` {
				t.Fatal("lost unrelated checkpoint")
			}

			continue
		}

		if point != nil {
			t.Fatalf("deleted checkpoint still loadable for %s", id)
		}

		if _, err := rt.GetSession(ctx, id); !errors.Is(err, session.ErrSessionNotFound) {
			t.Fatalf("deleted session %s: %v", id, err)
		}
	}

	rows, err := rt.ListSessions(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("remaining sessions = %v, err = %v", rows, err)
	}
}

const testTTL = 100 * time.Millisecond

func waitForEviction(t *testing.T, s *session.Session) {
	t.Helper()
	testutil.Eventually(t, 5*time.Second, "idle session evicted", func() error {
		if s.IsClosing() {
			return nil
		}

		return fmt.Errorf("session %s remains open", s.ID)
	})
}

func createSession(t *testing.T, rt *runtime.Workspace, title string) *session.Session {
	t.Helper()

	s, created, err := rt.CreateSession(t.Context(), api.CreateSessionRequest{Title: title})
	if err != nil || !created {
		t.Fatalf("create %s: created=%t, err=%v", title, created, err)
	}

	return s
}

type evictionMetrics struct {
	runtime.SessionMetrics
	mu  sync.Mutex
	ids []string
}

func (m *evictionMetrics) Evict(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ids = append(m.ids, id)
	m.SessionMetrics.Evict(id)
}

func TestSweepIdleEvictsMetricsOnlyForExpiredSessions(t *testing.T) {
	workDir := t.TempDir()
	metrics := &evictionMetrics{}
	m := newManager(t, gateway.NewPool(), func(cfg *runtime.ManagerConfig) {
		metrics.SessionMetrics = cfg.Metrics
		cfg.Metrics = metrics
		cfg.IdleSessionTTL = testTTL
	})

	rt, err := m.Open(t.Context(), workDir)
	if err != nil {
		t.Fatal(err)
	}
	recent := createSession(t, rt, "recent")
	recent.Lock()
	recent.UpdatedAt = time.Now().Add(time.Hour)
	recent.Unlock()
	idle := createSession(t, rt, "idle")
	waitForEviction(t, idle)
	next := createSession(t, rt, "next sweep")
	waitForEviction(t, next)

	got, err := rt.GetSession(t.Context(), recent.ID)
	if err != nil || got != recent || recent.IsClosing() {
		t.Fatalf("recent session did not remain resident: %v", err)
	}
	testutil.Eventually(t, 5*time.Second, "only expired metrics evicted", func() error {
		metrics.mu.Lock()
		defer metrics.mu.Unlock()

		if !slices.Equal(metrics.ids, []string{idle.ID, next.ID}) {
			return fmt.Errorf("evicted metrics: %v", metrics.ids)
		}

		return nil
	})
}

func TestConcurrentCreateSessionSameID(t *testing.T) {
	ctx := t.Context()
	workDir := t.TempDir()

	rt, err := newManager(t, gateway.NewPool()).Open(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	req := api.CreateSessionRequest{ID: uuid.NewString(), Title: "shared"}
	type result struct {
		session *session.Session
		created bool
		err     error
	}
	results := make(chan result, 2)
	ready := make(chan struct{}, 2)
	start := make(chan struct{})

	for range 2 {
		go func() {
			ready <- struct{}{}
			<-start
			s, created, err := rt.CreateSession(ctx, req)
			results <- result{
				session: s,
				created: created,
				err:     err,
			}
		}()
	}
	<-ready
	<-ready
	close(start)
	first := <-results

	second := <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("create errors: %v, %v", first.err, second.err)
	}

	if first.created == second.created || first.session != second.session || first.session.ID != req.ID {
		t.Fatalf("unexpected results: %+v, %+v", first, second)
	}

	rows, err := rt.ListSessions(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != req.ID {
		t.Fatalf("sessions: %v, err: %v", rows, err)
	}
}

func writeIndexMarker(t *testing.T, dir, name string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertIndexed(t *testing.T, rt *runtime.Workspace, id, name string) {
	t.Helper()

	files, err := rt.ListFiles(t.Context(), api.ListFilesRequest{SessionID: id, Query: name})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(files, func(file api.WorkspaceFile) bool { return file.Path == name }) {
		t.Fatalf("file %q missing from %s: %v", name, id, files)
	}
}

func TestColdSessionProjectionAndIdleEviction(t *testing.T) {
	workDir := t.TempDir()
	childWorkDir := t.TempDir()

	var store session.Store
	d := newManager(t, gateway.NewPool(), func(cfg *runtime.ManagerConfig) {
		cfg.IdleSessionTTL = testTTL
		cfg.NewSessionStore = func(ctx context.Context, db *sql.DB) (session.Store, error) {
			st, err := session.NewStore(ctx, db)
			store = st

			return st, err
		}
	})
	ctx := t.Context()

	rt, err := d.Open(ctx, workDir)
	if err != nil {
		t.Fatal(err)
	}
	active := createSession(t, rt, "original")
	active.Lock()
	active.Title = "live"
	active.Status = api.StatusThinking
	active.Running = true
	active.Unlock()

	waiting := createSession(t, rt, "waiting")
	waiting.Lock()
	waiting.Status = api.StatusWaitingQuestion
	waiting.Unlock()

	cold := createSession(t, rt, "cold")
	writeIndexMarker(t, rt.Dir(), "root.txt")

	for _, s := range []*session.Session{cold, active} {
		assertIndexed(t, rt, s.ID, "root.txt")

		s.Lock()
		hasIndex := s.FileIndex != nil
		s.Unlock()

		if hasIndex {
			t.Fatal("same-workspace session did not reuse the runtime index")
		}
	}

	// Updating sandbox.json must invalidate the shared runtime index so subsequent
	// sessions continue sharing an index built with the new policy.
	if err := rt.SandboxConfig().Set(api.ScopeProject, api.SandboxSettings{
		Filesystem: api.SandboxFilesystemSettings{DenyRead: []string{"secret.txt"}},
	}); err != nil {
		t.Fatal(err)
	}
	writeIndexMarker(t, rt.Dir(), "refreshed.txt")
	d.RefreshSandbox(rt, api.ScopeProject)

	assertIndexed(t, rt, active.ID, "refreshed.txt")

	if active.FileIndex != nil {
		t.Fatal("session did not share refreshed runtime index after UpdateSandbox")
	}

	waitForEviction(t, cold)

	if !cold.IsClosing() || active.IsClosing() || waiting.IsClosing() {
		t.Fatal("unexpected eviction of running or waiting session, or idle session retained")
	}

	child := &session.Session{
		ID:       uuid.NewString(),
		ParentID: cold.ID,
		Title:    "tree",
		WorkDir:  childWorkDir,
	}
	if err := store.Save(ctx, child); err != nil {
		t.Fatal(err)
	}

	list, err := rt.ListSessions(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("list returned %d roots: %v", len(list), err)
	}

	for _, row := range list {
		switch row.ID {
		case active.ID:
			if row.Title != "live" || row.Status != api.StatusThinking {
				t.Fatalf("missing live metadata: %+v", row)
			}
		case cold.ID:
			if len(row.Subagents) != 1 || row.Subagents[0].ID != child.ID {
				t.Fatalf("missing cold child: %+v", row.Subagents)
			}
		}
	}

	summary := api.UsageSummary{
		TopSessions: []api.UsageSession{
			{SessionID: cold.ID},
			{SessionID: active.ID},
			{SessionID: child.ID},
		},
	}
	rt.FillSessionTitles(ctx, &summary)

	for i, want := range []string{"cold", "live", "tree"} {
		if got := summary.TopSessions[i].Title; got != want {
			t.Fatalf("title %d = %q; want %q", i, got, want)
		}
	}

	child.Title = "updated while cold"
	if err := store.Save(ctx, child); err != nil {
		t.Fatal(err)
	}

	if err := store.TouchUpdatedAt(ctx, cold.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	reopened, err := rt.GetSession(ctx, cold.ID)
	if err != nil || reopened == cold || reopened.IsClosing() || reopened.Title != "cold" {
		t.Fatalf("idle session did not reopen: %v", err)
	}

	coldChild, ok := reopened.Child(child.ID)
	if !ok || coldChild.Title != child.Title {
		t.Fatal("restored tree is missing the updated child")
	}

	if coldChild.IsHydrated() {
		t.Fatal("completed historical child was eagerly hydrated on parent resume")
	}

	tree, err := rt.GetSession(ctx, child.ID)
	if err != nil {
		t.Fatalf("hydrate child on demand: %v", err)
	}

	if !tree.IsHydrated() {
		t.Fatal("GetSession did not hydrate child session")
	}

	if attached, ok := reopened.Child(child.ID); !ok || attached != tree {
		t.Fatal("hydrated child did not replace cold stub on parent")
	}
	tree.Lock()
	tree.Running = true
	tree.Unlock()
	reopened.Lock()
	reopened.UpdatedAt = time.Now().Add(-testTTL)
	reopened.Unlock()

	writeIndexMarker(t, child.WorkDir, "child.txt")
	assertIndexed(t, rt, child.ID, "child.txt")

	tree.Lock()
	hasIndex := tree.FileIndex != nil
	tree.Unlock()

	if !hasIndex {
		t.Fatal("distinct working directory did not get a separate file index")
	}
	waitForEviction(t, createSession(t, rt, "sweep witness"))

	if reopened.IsClosing() || tree.IsClosing() {
		t.Fatal("active child did not protect its session tree")
	}

	var tempDir string

	if tree.Sandbox.Mode() == sandbox.ModeNative {
		cmd := sandbox.Command{Name: "/usr/bin/printenv", Args: []string{"TMPDIR"}}
		if goruntime.GOOS == "windows" {
			cmd = sandbox.Command{
				Name: "cmd.exe",
				Args: []string{"/C", "echo", "%TMPDIR%"},
			}
		}

		res, err := tree.Sandbox.Proc().Exec(ctx, cmd)
		if err != nil {
			t.Fatal(err)
		}

		if res.ExitCode != 0 {
			t.Fatalf("native command: %s", res.Stderr)
		}

		tempDir = filepath.Dir(strings.TrimSpace(string(res.Stdout)))
		if _, err := os.Stat(tempDir); err != nil {
			t.Fatal(err)
		}
	}
	reopened.Lock()
	reopened.Running = true
	reopened.Unlock()
	tree.Lock()
	tree.Running = false
	tree.Unlock()
	testutil.Eventually(t, 5*time.Second, "idle child index reclaimed", func() error {
		tree.Lock()
		defer tree.Unlock()

		if tree.FileIndex != nil {
			return errors.New("child index remains open")
		}

		if tempDir != "" {
			if _, err := os.Stat(tempDir); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("child temp directory still present: %s: %v", tempDir, err)
			}
		}

		return nil
	})

	if child, ok := reopened.Child(tree.ID); !ok || child != tree || tree.IsClosing() {
		t.Fatal("reclaimed child no longer available")
	}
	reopened.Lock()
	reopened.Running = false
	reopened.Unlock()
	waitForEviction(t, reopened)

	if !reopened.IsClosing() || !tree.IsClosing() {
		t.Fatal("idle session tree was not closed")
	}

	restored, err := rt.GetSession(ctx, tree.ID)
	if err != nil || restored == tree || restored.IsClosing() {
		t.Fatalf("evicted child did not reopen: %v", err)
	}

	if err := d.Stop(); err != nil {
		t.Fatal(err)
	}

	if tempDir != "" {
		if _, err := os.Stat(filepath.Dir(tempDir)); err != nil {
			t.Fatalf("scope root after manager stop: %v", err)
		}
	}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	if tempDir != "" {
		root := filepath.Dir(tempDir)
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("scope root %q after manager close: %v, want not found", root, err)
		}
	}
}

func TestLazySubagentHydrationOnParentResume(t *testing.T) {
	var (
		store    session.Store
		dbHandle *sql.DB
	)

	d := newManager(t, gateway.NewPool(), func(cfg *runtime.ManagerConfig) {
		cfg.IdleSessionTTL = testTTL
		cfg.NewSessionStore = func(ctx context.Context, db *sql.DB) (session.Store, error) {
			dbHandle = db

			st, err := session.NewStore(ctx, db)
			store = st

			return st, err
		}
	})
	ctx := t.Context()

	dir := t.TempDir()

	rt, err := d.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	parent := createSession(t, rt, "parent")
	waitForEviction(t, parent)

	cp, err := sqlite.NewCheckpointer(dbHandle)
	if err != nil {
		t.Fatal(err)
	}

	doneChild := &session.Session{
		ID:       uuid.NewString(),
		ParentID: parent.ID,
		Title:    "completed-subagent",
		WorkDir:  dir,
		Config:   api.SessionConfig{Agent: "explore"},
	}
	if err := store.Save(ctx, doneChild); err != nil {
		t.Fatal(err)
	}

	if err := cp.Record(ctx, checkpoint.Checkpoint{
		Location: checkpoint.Location{
			ThreadID:     doneChild.ID,
			CheckpointID: uuid.NewString(),
		},
		State: checkpoint.StateMap{"messages": []byte(`[]`)},
	}); err != nil {
		t.Fatal(err)
	}

	tl, err := timeline.New(ctx, dbHandle, doneChild.ID)
	if err != nil {
		t.Fatal(err)
	}

	if err := tl.Append(ctx, timeline.NewMessageEntry(message.NewAssistantText("cold subagent answer"))); err != nil {
		t.Fatal(err)
	}

	pausedChild := &session.Session{
		ID:       uuid.NewString(),
		ParentID: parent.ID,
		Title:    "paused-subagent",
		WorkDir:  dir,
		Config:   api.SessionConfig{Agent: "explore"},
	}
	if err := store.Save(ctx, pausedChild); err != nil {
		t.Fatal(err)
	}

	if err := cp.Record(ctx, checkpoint.Checkpoint{
		Location: checkpoint.Location{
			ThreadID:     pausedChild.ID,
			CheckpointID: uuid.NewString(),
		},
		State: checkpoint.StateMap{"messages": []byte(`[]`)},
		Next:  []string{"tools"},
	}); err != nil {
		t.Fatal(err)
	}

	reopened, err := rt.GetSession(ctx, parent.ID)
	if err != nil {
		t.Fatalf("GetSession(parent): %v", err)
	}

	// Completed child stays cold; interrupted child is eagerly hydrated.
	gotDone, ok := reopened.Child(doneChild.ID)
	if !ok {
		t.Fatal("completed child missing from reopened parent")
	}

	if gotDone.IsHydrated() || gotDone.Sandbox != nil {
		t.Fatal("completed child should remain cold on parent resume")
	}

	gotPaused, ok := reopened.Child(pausedChild.ID)
	if !ok {
		t.Fatal("paused child missing from reopened parent")
	}

	if !gotPaused.IsHydrated() {
		t.Fatal("interrupted child with pending next nodes must be eagerly hydrated")
	}

	// ToAPISession and ManageSubagents list/status/kill work without hydrating doneChild.
	apiParent := session.ToAPISession(reopened)
	if len(apiParent.Subagents) != 2 {
		t.Fatalf("ToAPISession subagents = %d, want 2", len(apiParent.Subagents))
	}

	listOut, err := reopened.ManageSubagents(ctx, api.ManageAgentsInput{Action: "list"})
	if err != nil || len(listOut.Agents) != 2 {
		t.Fatalf("ManageSubagents(list): err=%v len=%d", err, len(listOut.Agents))
	}

	statusOut, err := reopened.ManageSubagents(ctx, api.ManageAgentsInput{
		Action:    "status",
		SessionID: doneChild.ID,
	})
	if err != nil {
		t.Fatalf("ManageSubagents(status) on cold child: %v", err)
	}

	if statusOut.Output != "cold subagent answer" {
		t.Fatalf("ManageSubagents(status) output = %q, want %q", statusOut.Output, "cold subagent answer")
	}

	if _, err := reopened.ManageSubagents(ctx, api.ManageAgentsInput{
		Action:    "kill",
		SessionID: doneChild.ID,
	}); err != nil {
		t.Fatalf("ManageSubagents(kill) on cold child: %v", err)
	}

	if stillCold, _ := reopened.Child(doneChild.ID); stillCold.IsHydrated() {
		t.Fatal("list/status/kill unexpectedly hydrated completed cold child")
	}

	// Direct GetSession on the cold child hydrates it on demand and replaces the stub.
	liveDone, err := rt.GetSession(ctx, doneChild.ID)
	if err != nil {
		t.Fatalf("GetSession(doneChild): %v", err)
	}

	if !liveDone.IsHydrated() {
		t.Fatal("GetSession(doneChild) did not hydrate child")
	}

	if attached, _ := reopened.Child(doneChild.ID); attached != liveDone {
		t.Fatal("hydrated child was not attached to parent")
	}
}
