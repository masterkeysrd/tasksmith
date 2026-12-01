package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

func TestRefreshConcurrentClose(t *testing.T) {
	_, _, _, pub, mgr := setupTestEnv(t, &fakeProvider{})

	sess, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})

	done := make(chan struct{})
	go func() {
		defer close(done)
		close(started)
		sess.Refresh(t.Context())
	}()
	<-started

	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	pub.reset()
	sess.Refresh(t.Context())

	if len(pub.recorded()) != 0 {
		t.Fatal("Refresh published an event after Close")
	}
}

func TestSendAndHistory(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Hello", ", ", "TaskSmith!"}, "asst-msg-1", nil
		},
	}
	_, _, _, pub, mgr := setupTestEnv(t, prov)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Chat Loop"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// Validation checks on Send and History
	if err := sess.Send(ctx, api.SendRequest{}); !errors.Is(err, session.ErrEmptyMessage) {
		t.Errorf("Send nil input error = %v, want %v", err, session.ErrEmptyMessage)
	}

	pub.reset()

	if err := sess.Send(ctx, api.SendRequest{Content: "Greetings!"}); err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	msgs, err := sess.Timeline.Messages(ctx)
	if err != nil || len(msgs) < 2 {
		t.Fatalf("History error (%v) or too few messages (%d)", err, len(msgs))
	}

	reply, ok := msgs[1].(*message.Assistant)
	if !ok || reply == nil {
		t.Fatal("expected non-nil assistant reply")
	}

	if got := msgText(reply); got != "Hello, TaskSmith!" {
		t.Errorf("reply text = %q, want %q", got, "Hello, TaskSmith!")
	}

	if !uuid.Validate(reply.GetID()) {
		t.Errorf("reply.GetID() = %q, want valid UUIDv7", reply.GetID())
	}

	// Verify published event sequence via Publisher:
	// 0. StatusChangedEvent (StatusThinking)
	// 1. EntryAddedEvent (user message)
	// 2. StatusChangedEvent (StatusGenerating)
	// 3..5. ChunkEvent ("Hello", ", ", "TaskSmith!")
	// 6. EntryAddedEvent (assistant message)
	// 7. ContextUpdatedEvent (Context state)
	// 8. StatusChangedEvent (StatusIdle)
	// 9. CompletedEvent (assistant reply)
	events := pub.recorded()
	if len(events) != 10 {
		t.Fatalf("expected 10 published events, got %d: %+v", len(events), events)
	}

	for i, ev := range events {
		var sessionID string
		switch e := ev.(type) {
		case api.StatusChangedEvent:
			sessionID = e.SessionID
		case api.EntryAddedEvent:
			sessionID = e.SessionID
		case api.ChunkEvent:
			sessionID = e.SessionID
		case api.PermissionRequestedEvent:
			sessionID = e.SessionID
		case api.ContextUpdatedEvent:
			sessionID = e.SessionID
		case api.CompletedEvent:
			sessionID = e.SessionID
		}

		if sessionID != sess.ID {
			t.Errorf("events[%d].SessionID = %q, want %q", i, sessionID, sess.ID)
		}
	}

	sc0, ok := events[0].(api.StatusChangedEvent)
	if !ok || sc0.Status != api.StatusThinking {
		t.Errorf("events[0] = %+v, want StatusChangedEvent(StatusThinking)", events[0])
	}

	ev1, ok := events[1].(api.EntryAddedEvent)
	if !ok || ev1.Entry.Kind != api.TimelineKindMessage || ev1.Entry.Message == nil ||
		ev1.Entry.Message.Role != api.RoleUser ||
		apiMessageText(ev1.Entry.Message) != "Greetings!" {
		t.Errorf("events[1] = %+v, want user EntryAddedEvent", events[1])
	}

	if ev1.Entry.ID == "" || ev1.Entry.Message.ID == "" {
		t.Errorf("expected generated UUID on user message in events[1]")
	}

	sc2, ok := events[2].(api.StatusChangedEvent)
	if !ok || sc2.Status != api.StatusGenerating {
		t.Errorf("events[2] = %+v, want StatusChangedEvent(StatusGenerating)", events[2])
	}

	var chunkTexts []string
	for i := 3; i <= 5; i++ {
		chkEv, ok := events[i].(api.ChunkEvent)
		if !ok {
			t.Errorf("events[%d] = %+v, want ChunkEvent", i, events[i])
			continue
		}
		chunkTexts = append(chunkTexts, extractAPIBlocksText(chkEv.Chunk.Content))
	}

	wantChunks := []string{"Hello", ", ", "TaskSmith!"}
	if !reflect.DeepEqual(chunkTexts, wantChunks) {
		t.Errorf("chunkTexts = %v, want %v", chunkTexts, wantChunks)
	}

	ev6, ok := events[6].(api.EntryAddedEvent)
	if !ok || ev6.Entry.Kind != api.TimelineKindMessage || ev6.Entry.Message == nil ||
		ev6.Entry.Message.Role != api.RoleAssistant ||
		apiMessageText(ev6.Entry.Message) != "Hello, TaskSmith!" {
		t.Errorf("events[6] = %+v, want assistant EntryAddedEvent", events[6])
	}

	ctxEv7, ok := events[7].(api.ContextUpdatedEvent)
	if !ok || ctxEv7.SessionID != sess.ID || ctxEv7.Context.UsedTokens == 0 {
		t.Errorf("events[7] = %+v, want ContextUpdatedEvent", events[7])
	}

	sc8, ok := events[8].(api.StatusChangedEvent)
	if !ok || sc8.Status != api.StatusIdle {
		t.Errorf("events[8] = %+v, want StatusChangedEvent(StatusIdle)", events[8])
	}

	ev9, ok := events[9].(api.CompletedEvent)
	if !ok || ev9.SessionID != sess.ID {
		t.Errorf("events[9] = %+v, want CompletedEvent for session %q", events[9], sess.ID)
	}

	// Verify session.History returns [User, Assistant] from the messages table
	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History error: %v", err)
	}

	if len(history) != 2 {
		t.Fatalf("expected 2 messages in History, got %d", len(history))
	}

	if history[0].Role() != message.RoleUser || msgText(history[0]) != "Greetings!" {
		t.Errorf("history[0] = (%s, %q), want (user, \"Greetings!\")", history[0].Role(), msgText(history[0]))
	}

	if history[1].Role() != message.RoleAssistant || msgText(history[1]) != "Hello, TaskSmith!" ||
		history[1].GetID() != reply.GetID() {
		t.Errorf("history[1] = (%s, %q, %q), want (assistant, \"Hello, TaskSmith!\", %q)",
			history[1].Role(), msgText(history[1]), history[1].GetID(), reply.GetID())
	}

	if history[0].GetID() >= history[1].GetID() {
		t.Errorf(
			"expected UUIDv7 chronological order history[0].ID (%q) < history[1].ID (%q)",
			history[0].GetID(),
			history[1].GetID(),
		)
	}

	// Verify harness.LoadState returns [User, Assistant] from the checkpoints table
	state := loadHarnessState(t, mgr, sess.ID)
	if len(state.Messages) != 2 {
		t.Fatalf("expected 2 messages in harness checkpoint state, got %d", len(state.Messages))
	}

	if state.Messages[0].Role() != message.RoleUser || msgText(state.Messages[0]) != "Greetings!" {
		t.Errorf(
			"state.Messages[0] = (%s, %q), want (user, \"Greetings!\")",
			state.Messages[0].Role(),
			msgText(state.Messages[0]),
		)
	}

	if state.Messages[1].Role() != message.RoleAssistant || msgText(state.Messages[1]) != "Hello, TaskSmith!" {
		t.Errorf(
			"state.Messages[1] = (%s, %q), want (assistant, \"Hello, TaskSmith!\")",
			state.Messages[1].Role(),
			msgText(state.Messages[1]),
		)
	}
}

func TestModePermissionPreservesPendingQuestionCheckpoint(t *testing.T) {
	ctx := t.Context()
	sess, provider := newModePermissionTest(t, modePermissionWrite("mixed.txt"), &message.ToolCall{
		ID:   "ask",
		Name: "ask_question",
		Args: map[string]any{
			"questions": []any{map[string]any{"type": "text", "question": "Why?", "description": "Explain."}},
		},
	})
	modePermissionSend(t, sess)

	snapshot := sess.Clone()
	if len(snapshot.PendingPermissions) != 1 || len(snapshot.PendingQuestions) != 1 {
		t.Fatalf(
			"initial permissions = %+v, questions = %+v; want one of each",
			snapshot.PendingPermissions,
			snapshot.PendingQuestions,
		)
	}

	before, err := sess.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("load interrupted checkpoint: %v", err)
	}

	modePermissionUpdate(t, sess, api.ModeAcceptEdits)
	modePermissionWait(t, sess)

	if sess.Status != api.StatusWaitingQuestion || len(sess.PendingPermissions) != 0 ||
		!reflect.DeepEqual(sess.PendingQuestions, snapshot.PendingQuestions) ||
		len(provider.recordedTurns()) != 1 {
		t.Fatalf(
			"after accepting edits: status = %s, permissions = %+v, questions = %+v, provider calls "+
				"= %d; want original question only",
			sess.Status,
			sess.PendingPermissions,
			sess.PendingQuestions,
			len(provider.recordedTurns()),
		)
	}

	after, err := sess.Harness.LoadState(ctx)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("harness checkpoint changed while question was pending (load error: %v)", err)
	}
	modePermissionAssertDecisions(
		t,
		ctx,
		sess,
		map[string]api.DecisionKind{snapshot.PendingPermissions[0].ID: api.DecisionAllowOnce},
	)
	modePermissionAssertAbsent(t, sess, "mixed.txt")

	if err := sess.Send(ctx, api.SendRequest{Question: &api.QuestionResponse{
		RequestID: snapshot.PendingQuestions[0].ID,
		Answers:   []api.QuestionAnswer{{Question: "Why?", Text: "Because"}},
	}}); err != nil {
		t.Fatalf("answer question: %v", err)
	}
	modePermissionWait(t, sess)

	if sess.Status != api.StatusIdle || len(sess.PendingQuestions) != 0 || len(provider.recordedTurns()) != 2 {
		t.Fatalf(
			"after answering: status = %s, questions = %+v, provider calls = %d; want completed turn",
			sess.Status,
			sess.PendingQuestions,
			len(provider.recordedTurns()),
		)
	}
	modePermissionAssertWritten(t, sess, "mixed.txt")
}

func TestTargetedSessionFixes(t *testing.T) {
	ctx := context.Background()

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.ToolCall{
							ID:   "call-write-1",
							Name: "write",
							Args: map[string]any{
								"path":    "demo.txt",
								"content": "hello",
							},
						},
					},
					Done: true,
				},
			}, nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)

	// 1. Verify sessionDir uses xdg.WorkspaceDir and does NOT create a sessions/ dir in ws.RootDir()
	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Test Fixes",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	wsDataDir, err := xdg.WorkspaceDir(ws.RootDir())
	if err != nil {
		t.Fatalf("xdg.WorkspaceDir: %v", err)
	}

	expectedRoot := filepath.Join(wsDataDir, "sessions", sess.ID)
	if sess.Root != expectedRoot {
		t.Errorf("sess.Root = %q, want %q", sess.Root, expectedRoot)
	}

	workspaceSessionsDir := filepath.Join(ws.RootDir(), "sessions")
	if _, err := os.Stat(workspaceSessionsDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected no sessions/ dir in workspace root, got stat err: %v", err)
	}

	// 3. Trigger permission interrupt and verify loadOrCacheSession restores StatusWaitingPermission
	if err := sess.Send(ctx, api.SendRequest{Content: "write demo.txt"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	if sess.Status != api.StatusWaitingPermission {
		t.Fatalf("expected StatusWaitingPermission, got %v", sess.Status)
	}

	// Load session via a new manager (simulating fresh loadOrCacheSession)
	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr2, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Publisher:   pub,
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("New mgr2: %v", err)
	}

	sess2, err := mgr2.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("mgr2.Get: %v", err)
	}

	if sess2.Status != api.StatusWaitingPermission {
		t.Errorf("sess2.Status = %v, want StatusWaitingPermission", sess2.Status)
	}

	if len(sess2.PendingPermissions) == 0 {
		t.Errorf("sess2.PendingPermissions is empty, want > 0")
	}

	// 4. Verify Sandbox initialized with ID
	if sess.Sandbox == nil {
		t.Fatalf("sess.Sandbox is nil")
	}

	if sess.Sandbox.ID() != sess.ID {
		t.Errorf("Sandbox.ID() = %q, want %q", sess.Sandbox.ID(), sess.ID)
	}

	if sess.Sandbox.Platform().WorkDir != ws.RootDir() {
		t.Errorf("Sandbox.WorkDir = %q, want %q", sess.Sandbox.Platform().WorkDir, ws.RootDir())
	}
}

func TestSessionAutoGenerateTitle(t *testing.T) {
	ctx := t.Context()

	var mu sync.Mutex
	prov := &fakeProvider{
		chunkHandler: func(ctx context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			mu.Lock()
			defer mu.Unlock()
			isTitleGen := false

			for _, m := range req.Messages {
				if m.Role() == message.RoleSystem {
					for _, b := range m.GetContent() {
						if tb, ok := b.(*message.TextBlock); ok && strings.Contains(tb.Text, "short title") {
							isTitleGen = true
						}
					}
				}
			}

			if isTitleGen {
				return []message.AssistantChunk{
					{
						ID: uuid.NewString(),
						Content: []message.Block{
							&message.TextBlock{Text: "\"Database Refactoring\"\nExtra explanation to ignore"},
						},
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID: uuid.NewString(),
					Content: []message.Block{
						&message.TextBlock{Text: "I will help refactor the database."},
					},
				},
			}, nil
		},
	}
	db, _, _, pub, mgr := setupTestEnv(t, prov)

	// 1. Create a session with Title: ""
	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if sess.Title != "" {
		t.Fatalf("expected initial title to be empty, got %q", sess.Title)
	}

	// 2. Send first user message
	err = sess.Send(ctx, api.SendRequest{
		Content: "Help me refactor the database layer",
	})
	if err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// Wait for background title generator to complete
	mgr.cfg.WaitGroup.Wait()
	var foundUpdatedEvent bool

	for _, r := range pub.recordedRecords() {
		uev, ok := r.event.(api.SessionUpdatedEvent)
		if ok &&
			r.topic == api.TopicSessions &&
			uev.Session.ID == sess.ID &&
			uev.Session.Title == "Database Refactoring" {
			foundUpdatedEvent = true
			break
		}
	}

	// 3. Verify sess.Title updated in memory and sanitized
	sess.Lock()
	titleInMemory := sess.Title
	sess.Unlock()

	if titleInMemory != "Database Refactoring" {
		t.Fatalf("expected in-memory title %q, got %q", "Database Refactoring", titleInMemory)
	}

	// Verify title in SQLite DB
	var dbTitle string

	err = db.QueryRowContext(ctx, "SELECT title FROM sessions WHERE id = ?", sess.ID).Scan(&dbTitle)
	if err != nil {
		t.Fatalf("failed to query session title from DB: %v", err)
	}

	if dbTitle != "Database Refactoring" {
		t.Fatalf("expected DB title %q, got %q", "Database Refactoring", dbTitle)
	}

	// Verify UpdatedEvent was published on api.TopicSessions
	if !foundUpdatedEvent {
		t.Fatal("expected UpdatedEvent with generated title on TopicSessions")
	}

	// 4. Verify subsequent Send does not overwrite title
	pub.reset()

	err = sess.Send(ctx, api.SendRequest{
		Content: "Another follow-up prompt",
	})
	if err != nil {
		t.Fatalf("sess.Send follow-up: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait follow-up: %v", err)
	}
	mgr.cfg.WaitGroup.Wait()
	sess.Lock()
	titleAfterFollowUp := sess.Title
	sess.Unlock()

	if titleAfterFollowUp != "Database Refactoring" {
		t.Fatalf("expected title to remain %q, got %q", "Database Refactoring", titleAfterFollowUp)
	}

	// Verify manual update or explicit initial title is not overwritten
	sessManual, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Manual Title"})
	if err != nil {
		t.Fatalf("mgr.Create sessManual: %v", err)
	}

	err = sessManual.Send(ctx, api.SendRequest{
		Content: "First prompt in manual session",
	})
	if err != nil {
		t.Fatalf("sessManual.Send: %v", err)
	}

	if err := sessManual.Wait(ctx); err != nil {
		t.Fatalf("sessManual.Wait: %v", err)
	}
	mgr.cfg.WaitGroup.Wait()
	sessManual.Lock()
	manualTitle := sessManual.Title
	sessManual.Unlock()

	if manualTitle != "Manual Title" {
		t.Fatalf("expected manual title to remain %q, got %q", "Manual Title", manualTitle)
	}
}

// TestSessionTitleRetriesAfterFailure verifies that a failed title-generation
// attempt does not permanently leave the session untitled: because the in-flight
// latch is released when a generation produces no title, a later user message
// retries the generation and succeeds.
func TestSessionTitleRetriesAfterFailure(t *testing.T) {
	ctx := t.Context()

	var mu sync.Mutex
	var titleGenAttempts int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			mu.Lock()
			isTitleGen := false

			for _, m := range req.Messages {
				if m.Role() == message.RoleSystem {
					for _, b := range m.GetContent() {
						if tb, ok := b.(*message.TextBlock); ok && strings.Contains(tb.Text, "short title") {
							isTitleGen = true
						}
					}
				}
			}

			if isTitleGen {
				titleGenAttempts++
				attempt := titleGenAttempts
				mu.Unlock()
				// Simulate a transient failure (e.g. a slow local model timing
				// out) on the first attempt, then succeed on the retry.
				if attempt == 1 {
					return nil, errors.New("simulated title generation failure")
				}

				return []message.AssistantChunk{
					{
						ID:      uuid.NewString(),
						Content: []message.Block{&message.TextBlock{Text: "\"Database Refactoring\""}},
						Done:    true,
					},
				}, nil
			}
			mu.Unlock()

			return []message.AssistantChunk{
				{
					ID:      uuid.NewString(),
					Content: []message.Block{&message.TextBlock{Text: "I will help refactor the database."}},
					Done:    true,
				},
			}, nil
		},
	}
	db, _, _, _, mgr := setupTestEnv(t, prov)
	_ = db

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if sess.Title != "" {
		t.Fatalf("expected initial title to be empty, got %q", sess.Title)
	}

	// 1. First message: the title generator fails on its first attempt.
	if err := sess.Send(ctx, api.SendRequest{Content: "Help me refactor the database layer"}); err != nil {
		t.Fatalf("sess.Send (1): %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait (1): %v", err)
	}

	// Wait for the first (failed) attempt to fully settle, including the latch
	// release, so the next message is guaranteed to retry.
	mgr.cfg.WaitGroup.Wait()
	sess.Lock()
	gotTitle := sess.Title
	sess.Unlock()
	mu.Lock()
	attempts := titleGenAttempts
	mu.Unlock()

	if attempts != 1 {
		t.Fatalf("first title attempt: attempts=%d", attempts)
	}

	if gotTitle != "" {
		t.Fatalf("expected empty title after failed generation, got %q", gotTitle)
	}

	// 2. Second message: because the latch was released, title generation retries
	// and succeeds.
	if err := sess.Send(ctx, api.SendRequest{Content: "Continue"}); err != nil {
		t.Fatalf("sess.Send (2): %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait (2): %v", err)
	}

	mgr.cfg.WaitGroup.Wait()
	sess.Lock()
	gotTitle = sess.Title
	sess.Unlock()

	if gotTitle != "Database Refactoring" {
		mu.Lock()
		attempts := titleGenAttempts
		mu.Unlock()
		t.Fatalf("expected title to be generated on retry, got %q (attempts=%d)", gotTitle, attempts)
	}
}

// TestSessionCommandForkContextCopiesAllChannels verifies that a context: fork
// command copies every checkpoint channel (Messages, Todos, Context) from the
// parent session into the forked child, not just the conversation messages.
func TestSessionCommandForkContextCopiesAllChannels(t *testing.T) {
	ctx := context.Background()

	var turn int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			turn++
			// The first turn (the parent) produces a todos tool call so the
			// parent's checkpoint carries a non-message channel.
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
											"content":     "Parent task",
											"active_text": "Working on parent task",
											"status":      "in_progress",
										},
									},
								},
							},
						},
						Done: true,
					},
				}, nil
			}
			// Subsequent turns (the todos follow-up and the child's command turn)
			// produce a plain assistant reply without touching the todos channel.
			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "Done."},
					},
					Done: true,
				},
			}, nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	forkContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: fork-cmd
spec:
  context: fork
---
Run in a forked subagent.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "fork-cmd.command.md"),
		[]byte(forkContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Fork All Channels",
		Config: api.SessionConfig{Agent: "main"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Seed the parent with a turn that produces a todos channel.
	if err := sess.Send(ctx, api.SendRequest{Content: "make checklist"}); err != nil {
		t.Fatalf("parent Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent Wait: %v", err)
	}

	parentState, err := sess.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("parent.Harness.LoadState: %v", err)
	}

	if len(parentState.Todos) == 0 {
		t.Fatal("expected parent to have a non-empty Todos channel")
	}

	// Invoke the fork command.
	if err := sess.Send(ctx, api.SendRequest{Content: "/fork-cmd"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent sess.Wait: %v", err)
	}

	var child *session.Session

	for _, c := range sess.Children() {
		if c.ParentID == sess.ID {
			child = c
			break
		}
	}

	if child == nil {
		t.Fatal("expected a child subagent session for context: fork command")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	// The child must inherit every channel from the parent, not just messages.
	childState, err := child.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("child.Harness.LoadState: %v", err)
	}

	if len(childState.Messages) < len(parentState.Messages)+1 {
		t.Fatalf(
			"expected child to have parent history + command (>= %d messages), got %d",
			len(parentState.Messages)+1,
			len(childState.Messages),
		)
	}
	// The Todos channel must be copied from the parent and survive the child's
	// command turn (which does not invoke the todos tool).
	if len(childState.Todos) != 1 {
		t.Fatalf("expected child to inherit 1 parent todo, got %d", len(childState.Todos))
	}

	if childState.Todos[0].Content != "Parent task" || childState.Todos[0].Status != string(api.TodoStatusInProgress) {
		t.Errorf("unexpected forked todos: %+v", childState.Todos)
	}
	// The Context channel must also be inherited (non-zero token accounting).
	if childState.Context.UsedTokens == 0 {
		t.Errorf("expected child to inherit a non-zero Context channel, got %+v", childState.Context)
	}
}

func TestDirectSessionPackageAPIs(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, _ := setupTestEnv(t, nil)

	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	// 1. Test SessionDir
	dir, err := session.SessionDir(ws.RootDir(), "test-sess-123")
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}

	if !strings.HasSuffix(dir, filepath.Join("sessions", "test-sess-123")) {
		t.Errorf("unexpected SessionDir: %s", dir)
	}

	// 2. Test Preview
	cat := ws.Catalog()

	catalog, err := models.Build(cat, gw)
	if err != nil {
		t.Fatalf("models.Build: %v", err)
	}

	cfg, model, diags, found, err := session.Preview(ctx, ws, catalog, api.SessionConfig{
		Agent: "main",
		Model: "fake/fake-default-model",
	})
	if err != nil {
		t.Fatalf("Preview error: %v", err)
	}

	if cfg.Agent != "main" || cfg.Model != "fake/fake-default-model" {
		t.Errorf("unexpected preview config: %+v", cfg)
	}

	if !found || model.ID != "fake/fake-default-model" {
		t.Errorf("unexpected preview model: found=%v, id=%s", found, model.ID)
	}

	if len(diags) != 1 || diags[0].Code != "temperature_unknown" {
		t.Errorf("unexpected preview diagnostics: %+v", diags)
	}

	// 3. Test New
	store, err := session.NewStore(ctx, db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	sess, err := session.New(ctx, session.Config{
		Title:       "Direct Session",
		Session:     api.SessionConfig{Agent: "main", Model: "fake/fake-default-model"},
		DB:          db,
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Catalog:     func() session.ModelCatalog { return catalog },
		Permissions: permMgr,
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	defer closeTestResource(t, sess)

	if sess.ID == "" {
		t.Fatal("expected non-empty session ID")
	}

	if sess.Timeline == nil || sess.Journal == nil || sess.Harness == nil {
		t.Fatal("expected initialized Timeline, Journal, and Harness")
	}

	// 4. Test Matches
	if err := sess.Matches(
		api.CreateSessionRequest{
			Title:  "Direct Session",
			Config: api.SessionConfig{Agent: "main", Model: "fake/fake-default-model"},
		},
	); err != nil {
		t.Errorf("Matches expected nil error, got: %v", err)
	}

	if err := sess.Matches(
		api.CreateSessionRequest{Title: "Different Title"},
	); !errors.Is(
		err,
		session.ErrSessionConflict,
	) {
		t.Errorf("Matches expected ErrSessionConflict on different title, got: %v", err)
	}

	// 5. Test Update
	if err := sess.Update(ctx, api.UpdateSessionRequest{
		Title: "Updated Direct Title",
		Config: api.SessionConfig{
			Mode: api.ModeAuto,
		},
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if sess.Title != "Updated Direct Title" {
		t.Errorf("expected updated title, got %s", sess.Title)
	}

	if sess.Config.Mode != api.ModeAuto {
		t.Errorf("expected updated mode, got %s", sess.Config.Mode)
	}

	// 6. Test Refresh
	sess.Refresh(ctx)

	// 7. Test CheckpointTo and Open
	if err := sess.CheckpointTo(ctx, store); err != nil {
		t.Fatalf("CheckpointTo: %v", err)
	}

	dbSess, err := store.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}

	opened, err := session.Open(ctx, dbSess, session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Catalog:     func() session.ModelCatalog { return catalog },
		Permissions: permMgr,
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer closeTestResource(t, opened)

	if opened.ID != sess.ID {
		t.Errorf("opened.ID = %s, want %s", opened.ID, sess.ID)
	}

	if opened.Title != "Updated Direct Title" {
		t.Errorf("opened.Title = %s, want %s", opened.Title, "Updated Direct Title")
	}
}

func TestSessionSendValidation(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{}
	_, _, _, _, mgr := setupTestEnv(t, prov)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Validation Test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// 1. Uninitialized session
	var nilSess *session.Session
	if err := nilSess.Send(
		ctx,
		api.SendRequest{Content: "test"},
	); err == nil ||
		!strings.Contains(err.Error(), "uninitialized session") {
		t.Errorf("nil session Send err = %v, want uninitialized error", err)
	}

	// 2. Empty message
	if err := sess.Send(ctx, api.SendRequest{}); !errors.Is(err, session.ErrEmptyMessage) {
		t.Errorf("empty Send err = %v, want %v", err, session.ErrEmptyMessage)
	}

	// 3. Invalid UUIDv7 ID
	if err := sess.Send(
		ctx,
		api.SendRequest{ID: "invalid-uuid", Content: "hello"},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "invalid message id") {
		t.Errorf("invalid id err = %v, want ErrInvalidConfig", err)
	}

	// 4. Question combined with ID
	validID := uuid.NewString()
	if err := sess.Send(
		ctx,
		api.SendRequest{ID: validID, Question: &api.QuestionResponse{RequestID: "q1"}},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "cannot combine question/decision with id") {
		t.Errorf("question with id err = %v, want ErrInvalidConfig", err)
	}

	// 5. Decision combined with ID
	if err := sess.Send(
		ctx,
		api.SendRequest{ID: validID, Decision: &api.PermissionDecision{RequestID: "p1", Kind: api.DecisionAllowOnce}},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "cannot combine question/decision with id") {
		t.Errorf("decision with id err = %v, want ErrInvalidConfig", err)
	}

	// 6. Compact combined with other input
	if err := sess.Send(
		ctx,
		api.SendRequest{Compact: &api.CompactRequest{}, Content: "text"},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "cannot combine compaction request with other input") {
		t.Errorf("compact with content err = %v, want ErrInvalidConfig", err)
	}

	// 7. Question combined with other input
	if err := sess.Send(
		ctx,
		api.SendRequest{Question: &api.QuestionResponse{RequestID: "q1"}, Command: "ls"},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "cannot combine question response with other input") {
		t.Errorf("question with command err = %v, want ErrInvalidConfig", err)
	}

	// 8. Decision combined with other input
	if err := sess.Send(
		ctx,
		api.SendRequest{Decision: &api.PermissionDecision{RequestID: "p1"}, Command: "ls"},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "cannot specify both message and decision") {
		t.Errorf("decision with command err = %v, want ErrInvalidConfig", err)
	}

	// 9. Command combined with message
	if err := sess.Send(
		ctx,
		api.SendRequest{Command: "ls", Content: "hello"},
	); !errors.Is(err, session.ErrInvalidConfig) ||
		!strings.Contains(err.Error(), "cannot specify both message and command") {
		t.Errorf("command with content err = %v, want ErrInvalidConfig", err)
	}

	// 10. Unsupported block types in user message
	for _, block := range []api.Block{
		{Type: "image"},
		{Type: api.BlockReasoning, Text: "thought"},
		{Type: api.BlockToolCall, ToolCall: &api.ToolCall{ID: "tc1", Name: "view"}},
	} {
		err := sess.Send(ctx, api.SendRequest{Content: "text", Blocks: []api.Block{block}})
		if !errors.Is(err, session.ErrInvalidConfig) || !strings.Contains(err.Error(), "block 0") {
			t.Errorf("invalid block %+v err = %v, want ErrInvalidConfig block 0", block, err)
		}
	}

	// 11. Empty text block
	emptyBlock := api.Block{Type: api.BlockText, Text: ""}

	err = sess.Send(ctx, api.SendRequest{Blocks: []api.Block{emptyBlock}})
	if !errors.Is(err, session.ErrInvalidConfig) || !strings.Contains(err.Error(), "invalid or unsupported block 0") {
		t.Errorf("empty text block err = %v, want ErrInvalidConfig block 0", err)
	}

	// 12. Valid Send with explicit UUIDv7 ID
	if err := sess.Send(ctx, api.SendRequest{ID: validID, Content: "valid message with ID"}); err != nil {
		t.Fatalf("valid Send err: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait err: %v", err)
	}

	hist, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History err: %v", err)
	}

	if len(hist) < 1 || hist[0].GetID() != validID {
		t.Errorf("expected first message ID %s, got %+v", validID, hist)
	}
}

func TestSessionSendFileMentionAccess(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{}
	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "File Mention Test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// 1. Pasted prose containing @file:.env in SendRequest.Content WITHOUT Attachments succeeds as ordinary
	//    text and does NOT 403!
	err = sess.Send(ctx, api.SendRequest{Content: "Here is a log with @file:.env embedded in text."})
	if err != nil {
		t.Fatalf("expected prose containing @file:.env without Attachments to succeed, got: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait err: %v", err)
	}

	// 2. Structured SendRequest.Attachments targeting .env returns 403 Forbidden
	err = sess.Send(ctx, api.SendRequest{
		Content: "Please review",
		Attachments: []api.Attachment{
			{Kind: api.AttachmentFile, Ref: "@file:.env", Target: ".env"},
		},
	})

	var apiErr *errs.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindPermission {
		t.Fatalf("expected 403 APIError for .env attachment, got: %v", err)
	}

	// 3. Structured SendRequest.Attachments targeting escaping path returns 403 Forbidden
	err = sess.Send(ctx, api.SendRequest{
		Content: "Read outside",
		Attachments: []api.Attachment{
			{Kind: api.AttachmentFile, Ref: "@../outside.txt", Target: "../outside.txt"},
		},
	})
	if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindPermission {
		t.Fatalf("expected 403 APIError for ../outside.txt attachment, got: %v", err)
	}

	// 4. Structured SendRequest.Attachments targeting repo internal returns 403 Forbidden
	err = sess.Send(ctx, api.SendRequest{
		Content: "Read git config",
		Attachments: []api.Attachment{
			{Kind: api.AttachmentFile, Ref: "@.git/config", Target: ".git/config"},
		},
	})
	if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindPermission {
		t.Fatalf("expected 403 APIError for .git/config attachment, got: %v", err)
	}

	// 5. Valid structured Attachments succeed and round-trip through timeline (SQLite)
	testAtts := []api.Attachment{
		{Kind: api.AttachmentFile, Ref: "@app.go", Target: "app.go", StartLine: 10, EndLine: 20},
		{Kind: api.AttachmentRule, Ref: "@rule:test-rule", Target: "test-rule"},
	}

	err = sess.Send(ctx, api.SendRequest{
		Content:     "Check @app.go#L10-L20 and @rule:test-rule",
		Attachments: testAtts,
	})
	if err != nil {
		t.Fatalf("expected valid SendRequest with Attachments to succeed, got: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait err: %v", err)
	}

	// 6. Timeline reload preserves Message.Attachments after SQLite round-trip
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline.List: %v", err)
	}
	var foundMsgEntry *timeline.Entry

	for i := range entries {
		if entries[i].Kind == api.TimelineKindMessage && entries[i].Message != nil &&
			entries[i].Message.Role() == "user" {
			text := entries[i].Message.GetContent().Text()
			if strings.Contains(text, "Check @app.go#L10-L20") {
				foundMsgEntry = &entries[i]
				break
			}
		}
	}

	if foundMsgEntry == nil {
		t.Fatalf("expected to find timeline message entry for user prompt")
	}

	apiEntry, err := session.ToAPITimelineEntry(*foundMsgEntry)
	if err != nil {
		t.Fatalf("ToAPITimelineEntry: %v", err)
	}

	if apiEntry.Message == nil {
		t.Fatalf("expected non-nil apiEntry.Message")
	}

	if len(apiEntry.Message.Attachments) != 2 {
		t.Fatalf(
			"expected 2 attachments preserved after SQLite round-trip, got %d: %+v",
			len(apiEntry.Message.Attachments),
			apiEntry.Message.Attachments,
		)
	}

	if apiEntry.Message.Attachments[0].Ref != "@app.go" || apiEntry.Message.Attachments[0].StartLine != 10 {
		t.Errorf("attachment 0 mismatch: %+v", apiEntry.Message.Attachments[0])
	}

	if apiEntry.Message.Attachments[1].Target != "test-rule" {
		t.Errorf("attachment 1 mismatch: %+v", apiEntry.Message.Attachments[1])
	}

	// Also verify re-opening session coordinator against the same DB preserves Message.Attachments
	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	mgr2, err := newTestCoordinator(session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Publisher:   pub,
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("newTestCoordinator (reopen): %v", err)
	}
	t.Cleanup(func() { _ = mgr2.Close() })

	reopenedSess, err := mgr2.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("mgr2.Get: %v", err)
	}

	reopenedEntries, err := reopenedSess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("reopened Timeline.List: %v", err)
	}
	var foundReopened *timeline.Entry

	for i := range reopenedEntries {
		if reopenedEntries[i].Kind == api.TimelineKindMessage && reopenedEntries[i].Message != nil &&
			reopenedEntries[i].Message.Role() == "user" {
			text := reopenedEntries[i].Message.GetContent().Text()
			if strings.Contains(text, "Check @app.go#L10-L20") {
				foundReopened = &reopenedEntries[i]
				break
			}
		}
	}

	if foundReopened == nil {
		t.Fatalf("expected to find reopened timeline message entry")
	}

	reopenedAPIEntry, err := session.ToAPITimelineEntry(*foundReopened)
	if err != nil {
		t.Fatalf("ToAPITimelineEntry on reopened: %v", err)
	}

	if len(reopenedAPIEntry.Message.Attachments) != 2 {
		t.Fatalf("expected 2 attachments in reopened session, got %d", len(reopenedAPIEntry.Message.Attachments))
	}
}
