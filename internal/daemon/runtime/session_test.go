package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/checkpoint/sqlite"
	"github.com/masterkeysrd/loom/graph"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/memdb"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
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
		s.once.Do(func() { close(s.read); <-s.resume })
	}

	return sess, err
}

func TestSessionDeleteDuringRestore(t *testing.T) {
	for _, tree := range []bool{false, true} {
		t.Run(fmt.Sprintf("tree=%t", tree), func(t *testing.T) {
			testutils.SetupXDG(t, "delete-restore")
			ctx := t.Context()

			gatedCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			gate := &gatedSessionStore{
				ctx:    gatedCtx,
				read:   make(chan struct{}),
				resume: make(chan struct{}),
			}

			srv := testManager(t, gateway.NewPool(), func(cfg *ManagerConfig) {
				cfg.NewSessionStore = func(ctx context.Context, db *sql.DB) (session.Store, error) {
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
			var childID string

			if tree {
				child, _, err := rt.CreateSession(ctx, api.CreateSessionRequest{})
				if err != nil {
					t.Fatal(err)
				}
				child.ParentID = parent.ID

				childID = child.ID
				if err := child.CheckpointTo(ctx, rt.sessionStore); err != nil {
					t.Fatal(err)
				}
			}

			cp, err := sqlite.NewCheckpointer(rt.db)
			if err != nil {
				t.Fatal(err)
			}

			for _, id := range []string{parent.ID, childID, "untouched"} {
				if id == "" {
					continue
				}

				if err := cp.Record(ctx, graph.Checkpoint{
					Location: graph.Location{ThreadID: id, CheckpointNS: "test", CheckpointID: "seed"},
					State:    graph.StateMap{"channel": []byte(`"seed"`)},
				}); err != nil {
					t.Fatal(err)
				}
			}
			rt.sessions.Delete(parent.ID)

			if err := parent.Close(); err != nil {
				t.Fatal(err)
			}

			done := make(chan error, 1)

			go func() {
				if tree {
					done <- rt.DeleteSession(gatedCtx, parent.ID)
					return
				}
				_, err := rt.GetSession(gatedCtx, parent.ID)
				done <- err
			}()
			<-gate.read

			if tree {
				writer := make(chan struct{})

				go func() {
					rt.reloadMu.Lock()
					rt.refreshSessions()
					rt.reloadMu.Unlock()
					close(writer)
				}()
				testutil.Eventually(t, 5*time.Second, "reload writer queued", func() error {
					if !rt.reloadMu.TryRLock() {
						return nil
					}
					rt.reloadMu.RUnlock()

					return errors.New("reload lock still accepts readers")
				})
				close(gate.resume)

				select {
				case <-writer:
				case <-time.After(5 * time.Second):
					t.Fatal("reload blocked by recursive deletion")
				}
			} else {
				err := rt.DeleteSession(ctx, parent.ID)
				close(gate.resume)

				if err != nil {
					t.Fatal(err)
				}
			}

			err = <-done
			if tree && err != nil || !tree && !errors.Is(err, session.ErrSessionNotFound) {
				t.Fatalf("unexpected result: %v", err)
			}

			for _, table := range []string{"checkpoints", "checkpoint_writes", "checkpoint_blobs"} {
				var remaining, untouched int

				query := "SELECT count(*), count(*) FILTER (WHERE thread_id = 'untouched') FROM " + table
				if err := rt.db.QueryRowContext(ctx, query).Scan(&remaining, &untouched); err != nil {
					t.Fatal(err)
				}

				if remaining != 1 || untouched != 1 {
					t.Fatalf("%s: %d remaining, %d untouched", table, remaining, untouched)
				}
			}

			for _, id := range []string{parent.ID, childID} {
				if id == "" {
					continue
				}

				if _, ok := rt.sessions.Snapshot().Get(id); ok {
					t.Fatalf("cached deleted session %s", id)
				}

				if _, err := rt.sessionStore.Get(ctx, id); !errors.Is(err, session.ErrSessionNotFound) {
					t.Fatalf("deleted session %s: %v", id, err)
				}
			}
		})
	}
}

type evictionMetrics struct {
	SessionMetrics
	ids []string
}

func (m *evictionMetrics) Evict(id string) { m.ids = append(m.ids, id) }

func TestSweepIdleEvictsMetricsOnlyForExpiredSessions(t *testing.T) {
	metrics := &evictionMetrics{}
	rt := &Workspace{
		metrics:  metrics,
		sessions: memdb.New(func(s *session.Session) string { return s.ID }),
	}
	cutoff := time.Unix(100, 0)
	idle := &session.Session{ID: "idle", State: session.NewState()}
	recent := &session.Session{
		ID:        "recent",
		State:     session.NewState(),
		UpdatedAt: cutoff,
	}
	rt.sessions.Save(idle)
	rt.sessions.Save(recent)

	rt.sweepIdle(cutoff)
	rt.sweepIdle(cutoff)

	if len(metrics.ids) != 1 || metrics.ids[0] != idle.ID {
		t.Fatalf("evicted metrics = %v; want [idle]", metrics.ids)
	}

	if resident := rt.sessions.Snapshot().All(); len(resident) != 1 || resident[0] != recent {
		t.Fatalf("resident sessions = %v; want only recent", resident)
	}

	if !idle.IsClosing() || recent.IsClosing() {
		t.Fatal("only the expired session should have closed")
	}
}

func TestColdSessionProjectionAndIdleEviction(t *testing.T) {
	testutils.SetupXDG(t, "cold-session-projection")
	d := testManager(t, gateway.NewPool())
	ctx := t.Context()

	rt, err := d.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	create := func(title string) *session.Session {
		t.Helper()

		s, _, err := rt.CreateSession(ctx, api.CreateSessionRequest{Title: title})
		if err != nil {
			t.Fatal(err)
		}

		return s
	}

	cold := create("cold")
	active := create("original")
	waiting := create("waiting")

	for _, s := range []*session.Session{cold, active} {
		if _, err := rt.ListFiles(ctx, api.ListFilesRequest{SessionID: s.ID}); err != nil {
			t.Fatal(err)
		}

		if s.FileIndex != nil || rt.fileIndex == nil {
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
	d.RefreshSandbox(rt, api.ScopeProject)

	if rt.fileIndex != nil {
		t.Fatal("UpdateSandbox left stale runtime fileIndex open")
	}

	if _, err := rt.ListFiles(ctx, api.ListFilesRequest{SessionID: active.ID}); err != nil {
		t.Fatal(err)
	}

	if active.FileIndex != nil || rt.fileIndex == nil {
		t.Fatal("session did not share refreshed runtime index after UpdateSandbox")
	}

	active.Lock()
	active.Title = "live"
	active.Status = api.StatusThinking
	active.Running = true
	active.Unlock()

	waiting.Lock()
	waiting.Status = api.StatusWaitingQuestion
	waiting.Unlock()

	rt.sweepIdle(time.Now().Add(time.Hour))

	if !cold.IsClosing() || active.IsClosing() || waiting.IsClosing() {
		t.Fatal("unexpected eviction of running or waiting session, or idle session retained")
	}

	child := &session.Session{
		ID:       uuid.NewString(),
		ParentID: cold.ID,
		Title:    "tree",
		WorkDir:  t.TempDir(),
	}
	if err := rt.sessionStore.Save(ctx, child); err != nil {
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

	if n := len(rt.sessions.Snapshot().All()); n != 2 {
		t.Fatalf("metadata reads left %d sessions resident; want 2", n)
	}

	reopened, err := rt.GetSession(ctx, cold.ID)
	if err != nil || reopened == cold || reopened.IsClosing() || reopened.Title != "cold" {
		t.Fatalf("idle session did not reopen: %v", err)
	}

	if _, err := rt.ListFiles(ctx, api.ListFilesRequest{SessionID: child.ID}); err != nil {
		t.Fatal(err)
	}

	tree, ok := reopened.Child(child.ID)
	if !ok || tree.FileIndex == nil || tree.FileIndex == rt.fileIndex {
		t.Fatal("distinct working directory did not get a separate file index")
	}

	tree.Lock()
	tree.Running = true
	tree.Unlock()
	rt.sweepIdle(time.Now().Add(time.Hour))

	if reopened.IsClosing() || tree.IsClosing() {
		t.Fatal("active child did not protect its session tree")
	}

	tree.Lock()
	tree.Running = false
	tree.Unlock()
	rt.sweepIdle(time.Now().Add(time.Hour))

	if !reopened.IsClosing() || !tree.IsClosing() {
		t.Fatal("idle session tree was not closed")
	}

	if _, ok := rt.sessions.Snapshot().Get(tree.ID); ok {
		t.Fatal("evicted child remained in the resident map")
	}
}
