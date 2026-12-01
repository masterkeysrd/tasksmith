package session_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestManagerTurnErrorLogging(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return nil, "", errors.New("simulated fatal llm turn failure")
		},
	}
	var logBuf bytes.Buffer
	testLogger := log.New(&logBuf, log.LevelDebug)

	testutils.SetupXDG(t, "tasksmith-session-log-test")

	dbPath := filepath.Join(t.TempDir(), "test.db")

	db, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer closeTestResource(t, db)

	ws, err := workspace.Open(ctx, t.TempDir(), workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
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
		Gateway:     func() gateway.Gateway { return gw },
		Publisher:   pub,
		Logger:      testLogger,
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("newTestCoordinator: %v", err)
	}
	defer closeTestResource(t, mgr)

	sess, _, err := mgr.Create(
		ctx,
		api.CreateSessionRequest{
			Title:  "Turn Error Log Test",
			Config: api.SessionConfig{Model: "fake/fake-default-model"},
		},
	)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "Fail turn"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = sess.Wait(ctx)

	logOutput := logBuf.String()
	if !strings.Contains(logOutput, "session turn failed") {
		t.Errorf("expected log output to contain 'session turn failed', got:\n%s", logOutput)
	}

	if !strings.Contains(logOutput, "simulated fatal llm turn failure") {
		t.Errorf("expected log output to contain 'simulated fatal llm turn failure', got:\n%s", logOutput)
	}

	if !strings.Contains(logOutput, sess.ID) {
		t.Errorf("expected log output to contain session id %q, got:\n%s", sess.ID, logOutput)
	}
}

func TestManagerRespondPermissionAsync(t *testing.T) {
	ctx := context.Background()
	step := 0
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.ToolCall{
								ID:   "call-write-1",
								Name: "write",
								Args: map[string]any{"path": "foo.txt", "content": "bar"},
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
						&message.TextBlock{Text: "All done!"},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, _, _, pub, mgr := setupTestEnv(t, prov)
	defer closeTestResource(t, mgr)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Async Perm Test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Send stops when interrupted
	err = sess.Send(ctx, api.SendRequest{Content: "Write foo.txt"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	_ = sess.Wait(ctx)

	// Check status is StatusWaitingPermission
	got, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Status != api.StatusWaitingPermission || got.Running {
		t.Errorf("got.Status = %q, Running = %v; want StatusWaitingPermission",
			got.Status, got.Running)
	}

	if len(got.PendingPermissions) != 1 {
		t.Fatalf("expected 1 pending permission, got %d", len(got.PendingPermissions))
	}

	// Respond to permission via sess.Send with Decision
	err = sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: got.PendingPermissions[0].ID,
			Kind:      api.DecisionAllowOnce,
		},
	})
	if err != nil {
		t.Fatalf("Send decision error: %v", err)
	}
	_ = sess.Wait(ctx)

	// Status should now be StatusIdle
	gotAfter, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get after resume: %v", err)
	}

	if gotAfter.Status != api.StatusIdle || gotAfter.Running {
		t.Errorf("gotAfter = %+v; want StatusIdle", gotAfter)
	}

	// Verify CompletedEvent published
	var completedCount int

	for _, ev := range pub.recorded() {
		if _, ok := ev.(api.CompletedEvent); ok {
			completedCount++
		}
	}

	if completedCount != 1 {
		t.Errorf("expected 1 CompletedEvent, got %d", completedCount)
	}
}
