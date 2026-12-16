package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"

	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestSessionCRUD(t *testing.T) {
	ctx := context.Background()
	db, _, _, _, mgr := setupTestEnv(t, nil)

	// Initially empty list
	initial, err := mgr.List(ctx)
	if err != nil {
		t.Fatalf("List initial error: %v", err)
	}

	if len(initial) != 0 {
		t.Fatalf("expected 0 initial sessions, got %d", len(initial))
	}

	// Create session 1
	s1, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "First Session"})
	if err != nil {
		t.Fatalf("Create s1 error: %v", err)
	}

	if s1.ID == "" {
		t.Fatal("expected non-empty s1.ID")
	}

	if s1.Title != "First Session" {
		t.Errorf("s1.Title = %q, want %q", s1.Title, "First Session")
	}

	if s1.Config.Agent == "" {
		t.Errorf("expected default s1.Agent to be resolved from workspace, got empty")
	}

	if s1.CreatedAt.IsZero() || s1.UpdatedAt.IsZero() {
		t.Errorf("expected non-zero timestamps on s1: %+v", s1)
	}

	// Ensure slightly later timestamp for s2
	time.Sleep(2 * time.Millisecond)

	// Create session 2
	s2, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Second Session"})
	if err != nil {
		t.Fatalf("Create s2 error: %v", err)
	}

	// Get s1
	got1, err := mgr.Get(ctx, s1.ID)
	if err != nil {
		t.Fatalf("Get s1 error: %v", err)
	}

	if got1.ID != s1.ID || got1.Title != s1.Title || got1.Config.Agent != s1.Config.Agent ||
		got1.Config.Model != s1.Config.Model ||
		!got1.CreatedAt.Equal(s1.CreatedAt) {
		t.Errorf("Get(s1) = %+v, want %+v", got1, s1)
	}

	// Get validation errors
	if _, err := mgr.Get(ctx, ""); !errors.Is(err, session.ErrEmptySessionID) {
		t.Errorf("Get empty ID error = %v, want %v", err, session.ErrEmptySessionID)
	}

	if _, err := mgr.Get(ctx, "   "); !errors.Is(err, session.ErrEmptySessionID) {
		t.Errorf("Get whitespace ID error = %v, want %v", err, session.ErrEmptySessionID)
	}

	if _, err := mgr.Get(ctx, "non-existent-id"); !errors.Is(err, session.ErrSessionNotFound) {
		t.Errorf("Get non-existent ID error = %v, want %v", err, session.ErrSessionNotFound)
	}

	// List should return [s2, s1] ordered by updated_at DESC
	list, err := mgr.List(ctx)
	if err != nil {
		t.Fatalf("List error: %v", err)
	}

	if len(list) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(list))
	}

	if list[0].ID != s2.ID || list[1].ID != s1.ID {
		t.Errorf("List order = [%s, %s], want [%s, %s]", list[0].ID, list[1].ID, s2.ID, s1.ID)
	}

	// Append a message to s1 so its updated_at becomes newer than s2
	time.Sleep(2 * time.Millisecond)

	if err := s1.Send(ctx, api.SendRequest{Content: "Hello on s1"}); err != nil {
		t.Fatalf("appendMessage s1 error: %v", err)
	}

	if err := s1.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	listAfterUpdate, err := mgr.List(ctx)
	if err != nil {
		t.Fatalf("List after update error: %v", err)
	}

	if listAfterUpdate[0].ID != s1.ID || listAfterUpdate[1].ID != s2.ID {
		t.Errorf("List order after s1 update = [%s, %s], want [%s, %s]",
			listAfterUpdate[0].ID, listAfterUpdate[1].ID, s1.ID, s2.ID)
	}

	// Delete validation errors
	if err := mgr.Delete(ctx, ""); !errors.Is(err, session.ErrEmptySessionID) {
		t.Errorf("Delete empty ID error = %v, want %v", err, session.ErrEmptySessionID)
	}

	if err := mgr.Delete(ctx, "unknown-session"); !errors.Is(err, session.ErrSessionNotFound) {
		t.Errorf("Delete unknown ID error = %v, want %v", err, session.ErrSessionNotFound)
	}

	// Delete s1 and verify both session and its timeline entries are gone
	if err := mgr.Delete(ctx, s1.ID); err != nil {
		t.Fatalf("Delete s1 error: %v", err)
	}

	if _, err := mgr.Get(ctx, s1.ID); !errors.Is(err, session.ErrSessionNotFound) {
		t.Errorf("Get deleted s1 error = %v, want %v", err, session.ErrSessionNotFound)
	}

	var msgCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM timeline WHERE session_id = ?`, s1.ID).
		Scan(&msgCount); err != nil {
		t.Fatalf("count timeline entries for deleted s1: %v", err)
	}

	if msgCount != 0 {
		t.Errorf("expected 0 timeline entries for deleted session s1, got %d", msgCount)
	}
}

func TestCreateWorkspaceDefaultsAndConcurrentSessionOverrides(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-session-ws-test")

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ws-test.db")

	db, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	wsDir := t.TempDir()

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: test-ws
spec:
  defaultAgent: custom-default-agent
  defaultProvider: openai
---
WORKSPACE_SHARED_PROMPT_MARKER
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	providerDir := filepath.Join(agentsDir, "providers")
	if err := os.MkdirAll(providerDir, 0o755); err != nil {
		t.Fatal(err)
	}

	providerManifest := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai
  models:
    - id: gpt-5.5-default
`
	if err := os.WriteFile(filepath.Join(providerDir, "openai.yaml"), []byte(providerManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	defaultAgentManifest := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: custom-default-agent
  description: Default agent
spec:
  models:
    - gpt-5.5-default
---
DEFAULT_AGENT_PROMPT_MARKER
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "custom-default-agent.agent.md"),
		[]byte(defaultAgentManifest),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	shellToolManifest := `---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: shell
  description: Shell tool
spec:
  command:
    - sh
---
Run shell commands.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "shell.tool.md"), []byte(shellToolManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	overrideAgentManifest := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: override-agent
  description: Override agent
spec:
  tools:
    - shell
---
OVERRIDE_AGENT_PROMPT_MARKER {{ if call .HasTool "shell" }}HAS_SHELL_TOOL{{ end }}
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "override-agent.agent.md"),
		[]byte(overrideAgentManifest),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, wsDir, workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"OK"}, uuid.NewString(), nil
		},
	}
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
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("newTestCoordinator: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	// Session A: uses workspace defaults for Agent and Model
	sessDefault, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Default Session"})
	if err != nil {
		t.Fatalf("Create default session error: %v", err)
	}

	if sessDefault.Config.Agent != "custom-default-agent" {
		t.Errorf("sessDefault.Agent = %q, want %q", sessDefault.Config.Agent, "custom-default-agent")
	}

	if sessDefault.Config.Model != "openai/gpt-5.5-default" {
		t.Errorf("sessDefault.Model = %q, want %q", sessDefault.Config.Model, "openai/gpt-5.5-default")
	}

	// Session B: explicit Agent and Model overrides in the same workspace
	sessOverride, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Override Session",
		Config: api.SessionConfig{
			Agent: "override-agent",
			Model: "anthropic/claude-4-sonnet",
		},
	})
	if err != nil {
		t.Fatalf("Create override session error: %v", err)
	}

	if sessOverride.Config.Agent != "override-agent" {
		t.Errorf("sessOverride.Agent = %q, want %q", sessOverride.Config.Agent, "override-agent")
	}

	if sessOverride.Config.Model != "anthropic/claude-4-sonnet" {
		t.Errorf("sessOverride.Model = %q, want %q", sessOverride.Config.Model, "anthropic/claude-4-sonnet")
	}

	// Send on both concurrent sessions and verify each uses its own Agent prompt and Model
	if err := sessDefault.Send(ctx, api.SendRequest{Content: "Hello default"}); err != nil {
		t.Fatalf("Send sessDefault error: %v", err)
	}

	if err := sessDefault.Wait(ctx); err != nil {
		t.Fatalf("Wait sessDefault error: %v", err)
	}

	if err := sessOverride.Send(ctx, api.SendRequest{Content: "Hello override"}); err != nil {
		t.Fatalf("Send sessOverride error: %v", err)
	}

	if err := sessOverride.Wait(ctx); err != nil {
		t.Fatalf("Wait sessOverride error: %v", err)
	}

	turns := prov.recordedTurns()
	if len(turns) != 2 {
		t.Fatalf("expected 2 LLM turns, got %d", len(turns))
	}

	// Verify Turn 1 (sessDefault)
	if turns[0].model != "openai/gpt-5.5-default" {
		t.Errorf("turns[0].model = %q, want %q", turns[0].model, "openai/gpt-5.5-default")
	}

	sys0 := msgText(turns[0].messages[0])
	if !strings.Contains(sys0, "WORKSPACE_SHARED_PROMPT_MARKER") ||
		!strings.Contains(sys0, "DEFAULT_AGENT_PROMPT_MARKER") {
		t.Errorf("turns[0] system prompt = %q, missing expected default markers", sys0)
	}

	// Verify Turn 2 (sessOverride)
	if turns[1].model != "anthropic/claude-4-sonnet" {
		t.Errorf("turns[1].model = %q, want %q", turns[1].model, "anthropic/claude-4-sonnet")
	}

	sys1 := msgText(turns[1].messages[0])
	if !strings.Contains(sys1, "WORKSPACE_SHARED_PROMPT_MARKER") ||
		!strings.Contains(sys1, "OVERRIDE_AGENT_PROMPT_MARKER") ||
		!strings.Contains(sys1, "HAS_SHELL_TOOL") {
		t.Errorf("turns[1] system prompt = %q, missing expected override markers", sys1)
	}

	// Update Session A: update title, agent, and bare model (resolving with defaultProvider openai)
	updatedA, err := mgr.Update(ctx, sessDefault.ID, api.UpdateSessionRequest{
		Title: "Renamed Default Session",
		Config: api.SessionConfig{
			Agent: "override-agent",
			Model: "gpt-5.5-default",
		},
	})
	if err != nil {
		t.Fatalf("Update session error: %v", err)
	}

	if updatedA.Title != "Renamed Default Session" {
		t.Errorf("updatedA.Title = %q, want %q", updatedA.Title, "Renamed Default Session")
	}

	if updatedA.Config.Agent != "override-agent" {
		t.Errorf("updatedA.Agent = %q, want %q", updatedA.Config.Agent, "override-agent")
	}

	if updatedA.Config.Model != "openai/gpt-5.5-default" {
		t.Errorf("updatedA.Model = %q, want %q", updatedA.Config.Model, "openai/gpt-5.5-default")
	}

	// Update Session A again with fully qualified model
	updatedA2, err := mgr.Update(ctx, sessDefault.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{
			Model: "anthropic/claude-4-sonnet",
		},
	})
	if err != nil {
		t.Fatalf("Update session model: %v", err)
	}

	if updatedA2.Config.Model != "anthropic/claude-4-sonnet" {
		t.Errorf("updatedA2.Model = %q, want %q", updatedA2.Config.Model, "anthropic/claude-4-sonnet")
	}

	// Verify persistence via Get
	fetchedA, err := mgr.Get(ctx, sessDefault.ID)
	if err != nil {
		t.Fatalf("Get updated session: %v", err)
	}

	if fetchedA.Title != updatedA2.Title || fetchedA.Config.Agent != updatedA2.Config.Agent ||
		fetchedA.Config.Model != updatedA2.Config.Model {
		t.Errorf("Get mismatch after update: got %+v, want %+v", fetchedA, updatedA2)
	}

	// Error cases
	if _, err := mgr.Update(ctx, "", api.UpdateSessionRequest{Title: "X"}); !errors.Is(err, session.ErrEmptySessionID) {
		t.Errorf("Update empty ID: got %v, want ErrEmptySessionID", err)
	}

	if _, err := mgr.Update(
		ctx,
		"non-existent-id",
		api.UpdateSessionRequest{Title: "X"},
	); !errors.Is(
		err,
		session.ErrSessionNotFound,
	) {
		t.Errorf("Update nonexistent ID: got %v, want ErrSessionNotFound", err)
	}
}

func TestSessionPermissionsPersistence(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, &fakeProvider{})

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Perm Test Session",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if len(sess.Permissions.Allow) != 0 || len(sess.Permissions.Deny) != 0 {
		t.Fatalf("expected empty permissions initially, got %+v", sess.Permissions)
	}

	if sess.PermManager == nil {
		t.Fatalf("expected non-nil PermManager")
	}

	if err := sess.PermManager.AddAllow("write(internal/**)"); err != nil {
		t.Fatalf("PermManager.AddAllow: %v", err)
	}

	sess.Lock()
	hasAllow := slices.Contains(sess.Permissions.Allow, "write(internal/**)")
	sess.Unlock()

	if !hasAllow {
		t.Fatalf("expected sess.Permissions to reflect added allow rule")
	}

	// Verify directly in SQLite store
	st, err := session.NewStore(ctx, db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	dbSess, err := st.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("st.Get: %v", err)
	}

	if !slices.Contains(dbSess.Permissions.Allow, "write(internal/**)") {
		t.Fatalf("expected persisted permissions in store to contain allow rule, got %+v", dbSess.Permissions)
	}

	// Load via a fresh manager instance
	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr2, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Publisher:   pub,
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("New mgr2: %v", err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })

	sess2, err := mgr2.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("mgr2.Get: %v", err)
	}

	if !slices.Contains(sess2.Permissions.Allow, "write(internal/**)") {
		t.Fatalf("expected sess2 to restore permissions, got %+v", sess2.Permissions)
	}

	// Update permissions directly via store helper
	newPerms := api.Permissions{
		Allow: []string{"write(internal/**)"},
		Deny:  []string{"bash(*)"},
	}

	dbSess.Permissions = newPerms
	if err := st.Save(ctx, dbSess); err != nil {
		t.Fatalf("st.Save: %v", err)
	}

	dbSess2, err := st.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("st.Get after update: %v", err)
	}

	if !slices.Contains(dbSess2.Permissions.Deny, "bash(*)") {
		t.Fatalf("expected updated deny rule in store, got %+v", dbSess2.Permissions)
	}
}

func TestSessionTodosRestoreOnLoad(t *testing.T) {
	ctx := context.Background()

	var turn int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			turn++
			if turn == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.ToolCall{
								ID:   "call-todos-1",
								Name: "todos",
								Args: map[string]any{
									"todos": []any{
										map[string]any{
											"content":     "Task A",
											"active_text": "Working on Task A",
											"status":      "in_progress",
										},
										map[string]any{
											"content":     "Task B",
											"active_text": "Task B queued",
											"status":      "pending",
										},
									},
								},
							},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "Checklist updated."},
					},
					Done: true,
				},
			}, nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Todos Test",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Make checklist"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	sess.Lock()
	if len(sess.Todos) != 2 {
		t.Fatalf("expected 2 todos in sess.Todos, got %d", len(sess.Todos))
	}

	if sess.Todos[0].Content != "Task A" || sess.Todos[0].Status != string(api.TodoStatusInProgress) {
		t.Fatalf("unexpected sess.Todos[0]: %+v", sess.Todos[0])
	}
	sess.Unlock()

	// Verify TodosUpdatedEvent was published
	var foundTodosEvent bool

	for _, ev := range pub.recorded() {
		if te, ok := ev.(api.TodosUpdatedEvent); ok {
			foundTodosEvent = true

			if len(te.Todos) != 2 {
				t.Fatalf("expected 2 todos in published event, got %d", len(te.Todos))
			}
		}
	}

	if !foundTodosEvent {
		t.Fatal("expected TodosUpdatedEvent to be published")
	}

	// Create a new manager to test fresh loadOrCacheSession
	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr2, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Publisher:   pub,
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("New mgr2: %v", err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })

	sess2, err := mgr2.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("mgr2.Get: %v", err)
	}
	sess2.Lock()
	defer sess2.Unlock()

	if len(sess2.Todos) != 2 {
		t.Fatalf("expected 2 todos restored in sess2.Todos, got %d", len(sess2.Todos))
	}

	if sess2.Todos[0].ActiveText != "Working on Task A" || sess2.Todos[1].Status != string(api.TodoStatusPending) {
		t.Fatalf("unexpected restored todos in sess2: %+v", sess2.Todos)
	}
}

func TestSessionForkSurvivesRestore(t *testing.T) {
	ctx := context.Background()

	_, _, _, _, mgr := setupTestEnv(t, nil)
	defer func() { _ = mgr.Close() }()

	source, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Persist"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	forked, err := source.Fork(ctx, "Persist branch")
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	t.Cleanup(func() { _ = forked.Close() })

	if err := forked.CheckpointTo(ctx, mgr.store); err != nil {
		t.Fatalf("CheckpointTo: %v", err)
	}

	dbSess, err := mgr.store.Get(ctx, forked.ID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}

	if dbSess.ForkedFrom != source.ID {
		t.Errorf("persisted ForkedFrom = %q, want %q", dbSess.ForkedFrom, source.ID)
	}

	latest, err := mgr.store.Latest(ctx, session.LatestFilter{})
	if err != nil {
		t.Fatalf("store.Latest: %v", err)
	}

	if latest.ID != forked.ID {
		t.Errorf("Latest = %q, want fork %q", latest.ID, forked.ID)
	}
}

func TestStoreLatestSkipsSubagentsAndOrdersByUpdate(t *testing.T) {
	ctx := context.Background()

	_, _, _, _, mgr := setupTestEnv(t, nil)
	defer func() { _ = mgr.Close() }()

	store := mgr.store

	if _, err := store.Latest(ctx, session.LatestFilter{}); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("Latest on empty store = %v, want ErrSessionNotFound", err)
	}

	old, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Old"})
	if err != nil {
		t.Fatalf("Create old: %v", err)
	}

	recent, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Recent"})
	if err != nil {
		t.Fatalf("Create recent: %v", err)
	}

	updated := recent.UpdatedAt.Add(time.Minute)
	if err := store.TouchUpdatedAt(ctx, recent.ID, updated); err != nil {
		t.Fatal(err)
	}

	persisted, err := store.Get(ctx, recent.ID)
	if err != nil || !persisted.UpdatedAt.Equal(updated) || persisted.Title != "Recent" {
		t.Fatalf("touched session = %+v, %v", persisted, err)
	}

	// Backdate the older session so updated_at ordering is deterministic.
	oldDB, err := store.Get(ctx, old.ID)
	if err != nil {
		t.Fatalf("Get old: %v", err)
	}

	oldDB.UpdatedAt = oldDB.UpdatedAt.Add(-time.Hour)
	if err := store.Save(ctx, oldDB); err != nil {
		t.Fatalf("Save old: %v", err)
	}

	child := &session.Session{
		ID:        uuid.NewString(),
		Title:     "child",
		ParentID:  recent.ID,
		CreatedAt: time.Now().UTC().Add(time.Hour),
		UpdatedAt: time.Now().UTC().Add(time.Hour),
	}
	if err := store.Save(ctx, child); err != nil {
		t.Fatalf("Save child: %v", err)
	}

	got, err := store.Latest(ctx, session.LatestFilter{})
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}

	if got.ID != recent.ID {
		t.Errorf("Latest = %q, want most recently updated top-level session %q", got.ID, recent.ID)
	}

	if got.ForkedFrom != "" {
		t.Errorf("ForkedFrom = %q, want empty", got.ForkedFrom)
	}
}

func TestStoreLatestScopesByWorkDir(t *testing.T) {
	ctx := context.Background()

	_, ws, _, _, mgr := setupTestEnv(t, nil)
	defer func() { _ = mgr.Close() }()

	store := mgr.store
	rootDir := ws.RootDir()
	subA := filepath.Join(rootDir, "repo-a")
	subB := filepath.Join(rootDir, "repo-b")
	subEmpty := filepath.Join(rootDir, "repo-c")

	now := time.Now().UTC()
	legacyRoot := &session.Session{
		ID:        uuid.NewString(),
		Title:     "legacy-root",
		WorkDir:   "",
		CreatedAt: now.Add(-3 * time.Hour),
		UpdatedAt: now.Add(-3 * time.Hour),
	}
	explicitRoot := &session.Session{
		ID:        uuid.NewString(),
		Title:     "explicit-root",
		WorkDir:   rootDir,
		CreatedAt: now.Add(-2 * time.Hour),
		UpdatedAt: now.Add(-2 * time.Hour),
	}
	sessA := &session.Session{
		ID:        uuid.NewString(),
		Title:     "repo-a",
		WorkDir:   subA,
		CreatedAt: now.Add(-time.Hour),
		UpdatedAt: now.Add(-time.Hour),
	}

	sessB := &session.Session{
		ID:        uuid.NewString(),
		Title:     "repo-b",
		WorkDir:   subB,
		CreatedAt: now,
		UpdatedAt: now,
	}
	for _, s := range []*session.Session{legacyRoot, explicitRoot, sessA, sessB} {
		if err := store.Save(ctx, s); err != nil {
			t.Fatalf("Save(%s): %v", s.Title, err)
		}
	}

	if got, err := store.Latest(ctx, session.LatestFilter{WorkDir: subA}); err != nil || got.ID != sessA.ID {
		t.Errorf("Latest(subA) = (%v, %v), want %q", got, err, sessA.ID)
	}

	if got, err := store.Latest(ctx, session.LatestFilter{WorkDir: subB}); err != nil || got.ID != sessB.ID {
		t.Errorf("Latest(subB) = (%v, %v), want %q", got, err, sessB.ID)
	}

	if _, err := store.Latest(
		ctx,
		session.LatestFilter{WorkDir: subEmpty},
	); !errors.Is(
		err,
		session.ErrSessionNotFound,
	) {
		t.Errorf("Latest(subEmpty) = %v, want ErrSessionNotFound", err)
	}

	if got, err := store.Latest(
		ctx,
		session.LatestFilter{WorkDir: rootDir, IncludeEmptyWorkDir: true},
	); err != nil ||
		got.ID != explicitRoot.ID {
		t.Errorf("Latest(rootDir) = (%v, %v), want %q", got, err, explicitRoot.ID)
	}

	// Legacy empty work_dir rows still match root queries when no explicit root session is newer.
	if err := store.Delete(ctx, explicitRoot.ID); err != nil {
		t.Fatalf("Delete explicitRoot: %v", err)
	}

	if got, err := store.Latest(
		ctx,
		session.LatestFilter{WorkDir: rootDir, IncludeEmptyWorkDir: true},
	); err != nil ||
		got.ID != legacyRoot.ID {
		t.Errorf("Latest(rootDir legacy fallback) = (%v, %v), want %q", got, err, legacyRoot.ID)
	}
}
