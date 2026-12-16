package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func extractAPIMessageText(msg api.Message) string {
	var sb strings.Builder

	for _, b := range msg.Content {
		if b.Type == api.BlockText {
			sb.WriteString(b.Text)
		}
	}

	return sb.String()
}

func TestHealthAndSessionCRUD(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// 1. Health before any workspace is opened
	health1, err := d.Daemon().Health(t)
	if err != nil {
		t.Fatalf("Health 1: %v", err)
	}

	if health1.PID != os.Getpid() {
		t.Errorf("Health PID = %d, want %d", health1.PID, os.Getpid())
	}

	if health1.Version != version.Get() {
		t.Errorf("Health Version = %q, want %q", health1.Version, version.Get())
	}

	if len(health1.Workspaces) != 0 {
		t.Errorf("expected 0 open workspaces initially, got %v", health1.Workspaces)
	}

	// 2. CreateSession
	s1, err := cli.CreateSession(ctx, api.CreateSessionRequest{
		Title: "Session One",
	})
	if err != nil {
		t.Fatalf("CreateSession s1: %v", err)
	}

	if s1.ID == "" || s1.Title != "Session One" || s1.Status != api.StatusIdle {
		t.Errorf("unexpected s1: %+v", s1)
	}

	// Health now lists wsDir
	health2, err := d.Daemon().Health(t)
	if err != nil {
		t.Fatalf("Health 2: %v", err)
	}

	if len(health2.Workspaces) != 1 || health2.Workspaces[0] != wsDir {
		t.Fatalf("expected 1 open workspace (%s), got %v", wsDir, health2.Workspaces)
	}

	time.Sleep(2 * time.Millisecond)

	s2, err := cli.CreateSession(ctx, api.CreateSessionRequest{
		Title: "Session Two",
		Config: api.SessionConfig{
			Model: "anthropic/claude-4-sonnet",
		},
	})
	if err != nil {
		t.Fatalf("CreateSession s2: %v", err)
	}

	// 3. GetSession
	got1, err := d.Sessions().Get(t, s1.ID)
	if err != nil {
		t.Fatalf("GetSession s1: %v", err)
	}

	if got1.ID != s1.ID || got1.Title != "Session One" || got1.Status != api.StatusIdle {
		t.Errorf("GetSession s1 = %+v", got1)
	}

	// 3b. UpdateSession
	up1, err := cli.UpdateSession(ctx, s1.ID, api.UpdateSessionRequest{
		Title: "Session One Renamed",
		Config: api.SessionConfig{
			Model: "anthropic/claude-4-sonnet",
		},
	})
	if err != nil {
		t.Fatalf("UpdateSession s1: %v", err)
	}

	if up1.Title != "Session One Renamed" || up1.Config.Model != "anthropic/claude-4-sonnet" {
		t.Errorf("UpdateSession s1 = %+v", up1)
	}

	// 4. ListSessions (ordered by updated_at DESC -> s1 updated after s2)
	list, err := d.Sessions().List(t, wsDir)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}

	if len(list) != 2 || list[0].ID != s1.ID || list[1].ID != s2.ID {
		t.Fatalf("ListSessions = %+v, want [%s, %s]", list, s1.ID, s2.ID)
	}

	// 5. DeleteSession
	if err := cli.DeleteSession(ctx, s1.ID); err != nil {
		t.Fatalf("DeleteSession s1: %v", err)
	}

	var apiErr *api.Error
	if _, err := d.Sessions().Get(t, s1.ID); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindNotFound {
		t.Errorf("GetSession deleted s1 error = %v, want 404 APIError", err)
	}
}

func TestSSESubscribeAndStreamingTurn(t *testing.T) {
	d := driver.New(t, testEnv)
	d.Env().LLM().NextTurn().Reply("Alpha", " Beta", " Gamma")

	manifest := d.Env().Workspace().ReadFile(t, "WORKSPACE.md")

	ws, err := d.Workspaces().CreateTrusted(t, testutil.NewWorkspace(t).WithManifest(manifest))
	if err != nil {
		t.Fatal(err)
	}

	sess, err := d.Sessions().Create(t, ws.Dir(), driver.WithTitle("SSE Session"))
	if err != nil {
		t.Fatal(err)
	}

	stream, err := d.Sessions().Watch(t, sess.ID)
	if err != nil {
		t.Fatal(err)
	}

	if err := d.Sessions().Send(t, sess.ID, "Stream me"); err != nil {
		t.Fatal(err)
	}
	var received []api.Event
	for {
		ev, err := stream.NextEvent(t)
		if err != nil {
			t.Fatal(err)
		}

		if ev.Type == api.EventConnected {
			continue
		}

		received = append(received, ev)
		if ev.Type == api.EventCompleted {
			break
		}
	}

	// Expected sequence:
	// 0. status_changed (thinking)
	// 1. entry_added (user message)
	// 2. status_changed (generating)
	// 3..5. chunk ("Alpha", " Beta", " Gamma")
	// 6. entry_added (assistant message)
	// 7. context_updated (context)
	// 8. status_changed (idle)
	// 9. completed
	if len(received) != 10 {
		t.Fatalf("expected 10 SSE events, got %d: %+v", len(received), received)
	}

	if received[0].Type != api.EventStatusChanged {
		t.Errorf("received[0] = %+v, want status_changed", received[0])
	}

	if p, ok := received[0].Payload.(api.StatusChangedEvent); !ok || p.Status != api.StatusThinking {
		t.Errorf("received[0].Payload = %+v, want StatusThinking", received[0].Payload)
	}

	p1, ok := received[1].Payload.(api.EntryAddedEvent)
	if received[1].Type != api.EventEntryAdded || !ok || p1.Entry.Message == nil ||
		p1.Entry.Message.Role != api.RoleUser {
		t.Errorf("received[1] = %+v, want user entry_added", received[1])
	}

	if received[2].Type != api.EventStatusChanged {
		t.Errorf("received[2] = %+v, want status_changed", received[2])
	}

	if p, ok := received[2].Payload.(api.StatusChangedEvent); !ok || p.Status != api.StatusGenerating {
		t.Errorf("received[2].Payload = %+v, want StatusGenerating", received[2].Payload)
	}
	var streamed strings.Builder
	for i := 3; i <= 5; i++ {
		chPayload, ok := received[i].Payload.(api.ChunkEvent)
		if received[i].Type != api.EventChunk || !ok {
			t.Errorf("received[%d] = %+v, want chunk", i, received[i])
			continue
		}

		for _, b := range chPayload.Chunk.Content {
			streamed.WriteString(b.Text)
		}
	}

	if streamed.String() != "Alpha Beta Gamma" {
		t.Errorf("streamed chunks = %q, want \"Alpha Beta Gamma\"", streamed.String())
	}

	p6, ok := received[6].Payload.(api.EntryAddedEvent)
	if received[6].Type != api.EventEntryAdded || !ok || p6.Entry.Message == nil ||
		p6.Entry.Message.Role != api.RoleAssistant {
		t.Errorf("received[6] = %+v, want assistant entry_added", received[6])
	}

	if received[7].Type != api.EventContextUpdated {
		t.Errorf("received[7] = %+v, want context_updated", received[7])
	}

	if received[8].Type != api.EventStatusChanged {
		t.Errorf("received[8] = %+v, want status_changed", received[8])
	}

	if p, ok := received[8].Payload.(api.StatusChangedEvent); !ok || p.Status != api.StatusIdle {
		t.Errorf("received[8].Payload = %+v, want StatusIdle", received[8].Payload)
	}

	if received[9].Type != api.EventCompleted {
		t.Errorf("received[9] = %+v, want completed", received[9])
	}
}

func TestBackgroundTurnSurvivesClientDisconnect(t *testing.T) {
	ctx := context.Background()

	turnStarted := make(chan struct{})
	releaseTurn := make(chan struct{})

	var startOnce sync.Once
	prov := &driver.FakeLLM{
		Handler: func(runCtx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			startOnce.Do(func() {
				close(turnStarted)
			})

			select {
			case <-releaseTurn:
			case <-runCtx.Done():
				return nil, runCtx.Err()
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      "bg-reply-1",
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "Completed in background!"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Background Turn"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Start a turn with a short-lived client context that disconnects while the turn is running!
	shortCtx, cancelShort := context.WithCancel(ctx)

	sendDone := make(chan error, 1)
	go func() {
		sendDone <- cli.Send(shortCtx, sess.ID, api.SendRequest{
			Content: "Run in background",
		})
	}()

	select {
	case <-turnStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn to start")
	}

	// Verify GetSession reports active status (thinking) while turn is active
	runningSess, err := cli.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession while running: %v", err)
	}

	if runningSess.Status != api.StatusThinking {
		t.Errorf("GetSession.Status = %q, want %q", runningSess.Status, api.StatusThinking)
	}

	// Concurrent Decision while running must return 409 Conflict
	var apiErr *api.Error
	if err := cli.Send(
		ctx,
		sess.ID,
		api.SendRequest{Decision: &api.PermissionDecision{Kind: api.DecisionAllowOnce}},
	); !errors.As(err, &apiErr) ||
		apiErr.Kind != api.ErrKindConflict {
		t.Errorf("concurrent Decision error = %v, want 409 Conflict", err)
	}

	// Disconnect the client HTTP request mid-turn!
	cancelShort()

	if err := <-sendDone; err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("send during disconnect: %v", err)
	}

	// Release the LLM turn and verify it completes and persists to SQLite even after client disconnect!
	close(releaseTurn)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, err := cli.GetSession(ctx, sess.ID)
		if err == nil && st.Status == api.StatusIdle {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	afterSess, err := cli.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after completion: %v", err)
	}

	if afterSess.Status != api.StatusIdle {
		t.Fatalf("afterSess.Status = %q, want %q", afterSess.Status, api.StatusIdle)
	}

	timelineEntries, err := cli.Timeline(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	var messages []api.Message

	for _, entry := range timelineEntries {
		if entry.Kind == api.TimelineKindMessage && entry.Message != nil {
			messages = append(messages, *entry.Message)
		}
	}

	if len(messages) != 2 {
		t.Fatalf(
			"expected 2 persisted messages in Timeline after client disconnect, got %d: %+v",
			len(messages),
			messages,
		)
	}

	if messages[1].Role != api.RoleAssistant || extractAPIMessageText(messages[1]) != "Completed in background!" {
		t.Errorf("messages[1] = %+v, want 'Completed in background!'", messages[1])
	}
}

func TestCancelRunningTurn(t *testing.T) {
	ctx := context.Background()

	turnStarted := make(chan struct{})
	prov := &driver.FakeLLM{
		Handler: func(runCtx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: message.Content{
						&message.ThinkingBlock{Thinking: "Analyzing request..."},
						&message.TextBlock{Text: "Partial response before cancel"},
					},
					Done: false,
				}, nil)
				close(turnStarted)
				<-runCtx.Done()
				yield(message.AssistantChunk{}, runCtx.Err())
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Cancelable Turn"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()
	ready := make(chan struct{})
	eventsCh := make(chan api.Event, 32)

	go func() {
		for ev, err := range cli.EventsWithReady(
			subCtx, "", "", func(string) { close(ready) },
			api.SessionStreamTopic(sess.ID),
		) {
			if err != nil {
				return
			}
			eventsCh <- ev
		}
	}()
	<-ready

	if err := cli.Send(ctx, sess.ID, api.SendRequest{
		Content: "Hang forever",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case <-turnStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn to start")
	}

	if err := cli.Cancel(ctx, sess.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	afterSess, err := cli.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession after Cancel: %v", err)
	}

	if afterSess.Status != api.StatusIdle {
		t.Errorf("Status after Cancel = %q, want %q", afterSess.Status, api.StatusIdle)
	}

	// Verify SSE events received for partial message and interrupted entry
	var gotPartialMsg, gotInterruptedEvent bool
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (!gotPartialMsg || !gotInterruptedEvent) {
		select {
		case ev := <-eventsCh:
			if ev.Type == api.EventEntryAdded {
				if p, ok := ev.Payload.(api.EntryAddedEvent); ok {
					if p.Entry.Kind == api.TimelineKindMessage && p.Entry.Message != nil &&
						p.Entry.Message.Role == api.RoleAssistant {
						gotPartialMsg = true
					}

					if p.Entry.Kind == api.TimelineKindInterrupted {
						gotInterruptedEvent = true
					}
				}
			}
		case <-time.After(50 * time.Millisecond):
		}
	}

	if !gotPartialMsg {
		t.Error("expected EventEntryAdded for partial assistant message on SSE")
	}

	if !gotInterruptedEvent {
		t.Error("expected EventEntryAdded for TimelineKindInterrupted on SSE")
	}

	// Verify timeline persistence
	tl, err := cli.Timeline(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}

	var foundAsstMessage bool
	var foundInterrupted bool

	for _, entry := range tl {
		if entry.Kind == api.TimelineKindMessage && entry.Message != nil && entry.Message.Role == api.RoleAssistant {
			foundAsstMessage = true

			if len(entry.Message.Content) != 2 {
				t.Errorf("expected 2 blocks in partial assistant message, got %d", len(entry.Message.Content))
			} else {
				if entry.Message.Content[0].Type != api.BlockReasoning ||
					entry.Message.Content[0].Text != "Analyzing request..." {
					t.Errorf("unexpected block 0: %+v", entry.Message.Content[0])
				}

				if entry.Message.Content[1].Type != api.BlockText ||
					entry.Message.Content[1].Text != "Partial response before cancel" {
					t.Errorf("unexpected block 1: %+v", entry.Message.Content[1])
				}
			}
		}

		if entry.Kind == api.TimelineKindInterrupted {
			foundInterrupted = true
		}
	}

	if !foundAsstMessage {
		t.Error("expected partial assistant message entry in timeline")
	}

	if !foundInterrupted {
		t.Error("expected TimelineKindInterrupted entry in timeline")
	}
}

func TestPermissionsModesAndFileChangesRevert(t *testing.T) {
	ctx := context.Background()

	var step int
	prov := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			step++
			if step == 1 {
				return func(yield func(message.AssistantChunk, error) bool) {
					yield(message.AssistantChunk{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.TextBlock{Text: "I will write hello.txt now."},
							&message.ToolCall{
								ID:   "tc-write-hello",
								Name: "write",
								Args: map[string]any{
									"path":    "hello.txt",
									"content": "updated content\n",
									"force":   true,
								},
							},
						},
						Done: true,
					}, nil)
				}, nil
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "Successfully wrote hello.txt!"},
					},
					Done: true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// Create an initial baseline file on disk so we can test diff and revert
	targetFile := filepath.Join(wsDir, "hello.txt")
	if err := os.WriteFile(targetFile, []byte("initial baseline\n"), 0o644); err != nil {
		t.Fatalf("WriteFile baseline: %v", err)
	}

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Permissions & Revert"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// 1. Test PermissionMode get and set via GetSession and UpdateSession
	sessInfo, err := cli.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}

	if sessInfo.Config.Mode != api.ModeDefault {
		t.Errorf("initial mode = %q, want %q", sessInfo.Config.Mode, api.ModeDefault)
	}

	updatedSess, err := cli.UpdateSession(ctx, sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Mode: api.ModeAsk},
	})
	if err != nil {
		t.Fatalf("UpdateSession(ModeAsk): %v", err)
	}

	if updatedSess.Config.Mode != api.ModeAsk {
		t.Errorf("Mode after Update = %q, want %q", updatedSess.Config.Mode, api.ModeAsk)
	}

	if _, err := cli.UpdateSession(ctx, sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Mode: api.ModeDefault},
	}); err != nil {
		t.Fatalf("UpdateSession(ModeDefault): %v", err)
	}

	// Subscribe to SSE to verify permission_requested event
	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()
	permEvents := make(chan api.Event, 16)
	permReady := make(chan struct{})

	go func() {
		for ev, err := range cli.EventsWithReady(
			subCtx, "", "", func(string) { close(permReady) },
			api.SessionStreamTopic(sess.ID),
		) {
			if err != nil {
				return
			}

			if ev.Type == api.EventPermissionRequested {
				permEvents <- ev
			}
		}
	}()

	select {
	case <-permReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for permission sub ready")
	}

	// 2. Send triggers write tool call -> pauses on permission gate
	if err := cli.Send(ctx, sess.ID, api.SendRequest{
		Content: "Please update hello.txt",
	}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case ev := <-permEvents:
		p, ok := ev.Payload.(api.PermissionRequestedEvent)
		if !ok || len(p.Permissions) != 1 || p.Permissions[0].ToolName != "write" {
			t.Errorf("unexpected permission_requested event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for permission_requested SSE event")
	}

	// Session status must be StatusWaitingPermission
	waitingSess, err := cli.GetSession(ctx, sess.ID)
	if err != nil {
		t.Fatalf("GetSession waiting: %v", err)
	}

	if waitingSess.Status != api.StatusWaitingPermission {
		t.Errorf("waitingSess.Status = %q, want %q", waitingSess.Status, api.StatusWaitingPermission)
	}

	perms := waitingSess.PendingPermissions
	if len(perms) != 1 || perms[0].ToolName != "write" {
		t.Fatalf("PendingPermissions = %+v, want 1 write permission", perms)
	}

	// 3. Approve permission via Send decision
	if err := cli.Send(ctx, sess.ID, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: perms[0].ID,
			Kind:      api.DecisionAllowOnce,
		},
	}); err != nil {
		t.Fatalf("Send decision: %v", err)
	}

	// Verify file on disk was updated and the turn has settled so journal
	// snapshots are committed before querying Changes.
	var (
		diskBytes []byte
		settled   api.SessionStatus
	)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b, readErr := os.ReadFile(targetFile)

		st, sessErr := cli.GetSession(ctx, sess.ID)
		if sessErr == nil {
			settled = st.Status
		}

		if readErr == nil && string(b) == "updated content\n" && sessErr == nil && st.Status == api.StatusIdle {
			diskBytes = b
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if string(diskBytes) != "updated content\n" || settled != api.StatusIdle {
		t.Fatalf(
			"after approval: disk content = %q, status = %q; want \"updated content\\n\" and %q",
			string(diskBytes),
			settled,
			api.StatusIdle,
		)
	}

	// 4. Inspect Changes and DiffChange
	changes, err := cli.Changes(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}

	if len(changes) != 1 || changes[0].Path != "hello.txt" || changes[0].Tool != "write" {
		t.Fatalf("Changes = %+v, want 1 write change on hello.txt", changes)
	}

	diffText, err := cli.DiffChange(ctx, sess.ID, "hello.txt", changes[0].ID)
	if err != nil {
		t.Fatalf("DiffChange: %v", err)
	}

	if !strings.Contains(diffText, "-initial baseline") || !strings.Contains(diffText, "+updated content") {
		t.Errorf("unexpected DiffChange output:\n%s", diffText)
	}

	// 5. Revert session back to baseline via client.Revert
	if err := cli.Revert(ctx, sess.ID, api.RevertRequest{
		Force: true,
	}); err != nil {
		t.Fatalf("Revert session: %v", err)
	}

	revertedBytes, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("ReadFile after Revert: %v", err)
	}

	if string(revertedBytes) != "initial baseline\n" {
		t.Errorf("content after Revert = %q, want \"initial baseline\\n\"", string(revertedBytes))
	}

	// 6. RecoverAt the first change entry (before=false -> "updated content\n")
	if err := cli.Revert(ctx, sess.ID, api.RevertRequest{
		Path:    "hello.txt",
		EntryID: changes[0].ID,
		Before:  false,
	}); err != nil {
		t.Fatalf("Revert RecoverAt: %v", err)
	}

	recoveredBytes, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("ReadFile after RecoverAt: %v", err)
	}

	if string(recoveredBytes) != "updated content\n" {
		t.Errorf("content after RecoverAt = %q, want \"updated content\\n\"", string(recoveredBytes))
	}

	// 7. Revert single file to baseline (Path="hello.txt", EntryID="")
	if err := cli.Revert(ctx, sess.ID, api.RevertRequest{
		Path:  "hello.txt",
		Force: true,
	}); err != nil {
		t.Fatalf("Revert file to baseline: %v", err)
	}

	finalBytes, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("ReadFile after file Revert: %v", err)
	}

	if string(finalBytes) != "initial baseline\n" {
		t.Errorf("content after file Revert = %q, want \"initial baseline\\n\"", string(finalBytes))
	}
}

func TestServerShutdownEndpoint(t *testing.T) {
	d := driver.New(t, testEnv)

	if _, err := d.Daemon().Health(t); err != nil {
		t.Fatalf("cli.Health: %v", err)
	}

	if err := d.Daemon().Shutdown(t); err != nil {
		t.Fatalf("cli.Shutdown: %v", err)
	}
}

func TestConversionsAndErrorPublishing(t *testing.T) {
	ctx := context.Background()

	// Test block conversions (ThinkingBlock, ToolCall, ToolCallChunk, session.FromAPIBlock)
	for _, block := range []api.Block{
		{Type: api.BlockReasoning, Text: "thought", Signature: "sig1"},
		{
			Type:     api.BlockToolCall,
			ToolCall: &api.ToolCall{ID: "tc1", Name: "view", Args: map[string]any{"path": "x.go"}},
		},
	} {
		converted, ok := session.FromAPIBlock(block)
		if !ok {
			t.Fatalf("session.FromAPIBlock: %+v", block)
		}

		roundTrip, ok := session.ToAPIBlock(converted)
		if !ok || !reflect.DeepEqual(roundTrip, block) {
			t.Fatalf("block round trip: %+v, want %+v", roundTrip, block)
		}
	}

	// Test SSE EventError when LLM turn fails in background
	prov := &driver.FakeLLM{
		Handler: func(_ context.Context, _ *llm.Request) (llm.StreamResponse, error) {
			return nil, errors.New("upstream llm failure")
		},
	}
	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Error Session"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	var apiErr *api.Error
	if err := cli.Send(
		ctx,
		sess.ID,
		api.SendRequest{Content: "valid text", Blocks: []api.Block{{Type: "image"}}},
	); !errors.As(err, &apiErr) ||
		apiErr.Kind != api.ErrKindInvalid {
		t.Fatalf("invalid block error = %v, want bad request", err)
	}

	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()

	errEvents := make(chan api.Event, 4)
	errReady := make(chan struct{})

	go func() {
		for ev, sErr := range cli.EventsWithReady(
			subCtx, "", "", func(string) { close(errReady) },
			api.SessionStreamTopic(sess.ID),
		) {
			if sErr != nil {
				return
			}

			if ev.Type == api.EventError {
				errEvents <- ev
				return
			}
		}
	}()

	select {
	case <-errReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for error sub ready")
	}

	if err := cli.Send(ctx, sess.ID, api.SendRequest{Content: "trigger error"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case ev := <-errEvents:
		p, ok := ev.Payload.(api.ErrorEvent)
		if !ok || !strings.Contains(p.Error, "upstream llm failure") {
			t.Errorf("EventError = %+v, want to contain 'upstream llm failure'", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EventError on SSE stream")
	}
}

func TestToolStructuredContentInEventsAndHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var step int
	provider := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			step++

			var content message.Content
			if step == 1 {
				content = message.Content{&message.ToolCall{
					ID: "view-call", Name: "view",
					Args: map[string]any{"path": "source.go", "offset": 2, "limit": 1},
				}}
			} else {
				content = message.Content{&message.TextBlock{Text: "Read complete."}}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:    uuid.NewString(),
					Model: req.Model, Content: content, Done: true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(provider))
	cli := d.Daemon().Client()

	wsDir := cli.CWD()
	if err := os.WriteFile(filepath.Join(wsDir, "source.go"), []byte("first\nsecond\nthird\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{
		Title: "Structured Tool Result",
	})
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	results := make(chan api.Message, 1)
	subErrors := make(chan error, 1)

	go func() {
		for event, err := range cli.EventsWithReady(
			ctx, "", "", func(string) { close(ready) },
			api.SessionStreamTopic(sess.ID),
		) {
			if err != nil {
				subErrors <- err
				return
			}

			if event.Type == api.EventError {
				if p, ok := event.Payload.(api.ErrorEvent); ok {
					subErrors <- errors.New(p.Error)
				} else {
					subErrors <- errors.New("event error")
				}

				return
			}

			if event.Type == api.EventEntryAdded {
				if p, ok := event.Payload.(api.EntryAddedEvent); ok && p.Entry.Message != nil &&
					p.Entry.Message.Role == api.RoleTool {
					results <- *p.Entry.Message
					return
				}
			}
		}
	}()

	select {
	case <-ready:
	case err := <-subErrors:
		t.Fatalf("subscribe: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := cli.Send(ctx, sess.ID, api.SendRequest{Content: "Read source.go."}); err != nil {
		t.Fatal(err)
	}

	var live api.Message
	select {
	case live = <-results:
	case err := <-subErrors:
		t.Fatalf("subscribe: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if live.IsError {
		t.Fatalf("view failed: %+v", live)
	}

	var liveOutput api.ViewOutput
	if err := json.Unmarshal(live.StructuredContent, &liveOutput); err != nil {
		t.Fatalf("decode live structured content: %v", err)
	}

	if liveOutput.Path == "" || liveOutput.StartLine != 2 || liveOutput.EndLine != 2 ||
		liveOutput.Content != "2\tsecond" {
		t.Fatalf("live output = %+v", liveOutput)
	}

	if len(live.Content) != 0 {
		t.Fatalf(
			"expected tool content text block to be omitted when structured content is returned: %+v",
			live.Content,
		)
	}

	timelineEntries, err := cli.Timeline(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range timelineEntries {
		if entry.Kind != api.TimelineKindMessage || entry.Message == nil || entry.Message.ID != live.ID {
			continue
		}

		var output api.ViewOutput
		if err := json.Unmarshal(entry.Message.StructuredContent, &output); err != nil {
			t.Fatalf("decode persisted structured content: %v", err)
		}

		if output != liveOutput {
			t.Fatalf("persisted output = %+v, want %+v", output, liveOutput)
		}

		return
	}
	t.Fatalf("tool result %q missing from timeline", live.ID)
}

func TestSendWithClientSuppliedID(t *testing.T) {
	ctx := context.Background()

	prov := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      "asst-chunk-1",
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "hello back"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Custom ID Test"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()

	events := make(chan api.Event, 16)
	subReady := make(chan struct{})

	go func() {
		for ev, err := range cli.EventsWithReady(
			subCtx, "", "", func(string) { close(subReady) },
			api.SessionStreamTopic(sess.ID),
		) {
			if err != nil {
				return
			}
			events <- ev

			if ev.Type == api.EventCompleted {
				return
			}
		}
	}()

	select {
	case <-subReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subscription ready")
	}

	customMsgID := uuid.NewString()

	err = cli.Send(ctx, sess.ID, api.SendRequest{
		ID:      customMsgID,
		Content: "Hello with custom ID",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	// Verify EventEntryAdded contains the exact client-supplied UUIDv7 ID
	var confirmedID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && confirmedID == "" {
		select {
		case ev := <-events:
			if ev.Type == api.EventEntryAdded {
				if p, ok := ev.Payload.(api.EntryAddedEvent); ok && p.Entry.Kind == api.TimelineKindMessage {
					if p.Entry.Message != nil && p.Entry.Message.Role == api.RoleUser {
						confirmedID = p.Entry.ID
						if p.Entry.Message.ID != customMsgID {
							t.Errorf("p.Entry.Message.ID = %q, want %q", p.Entry.Message.ID, customMsgID)
						}
					}
				}
			}
		case <-time.After(50 * time.Millisecond):
		}
	}

	if confirmedID != customMsgID {
		t.Fatalf("EventEntryAdded ID = %q, want %q", confirmedID, customMsgID)
	}

	// Verify persisted timeline also has the exact ID
	timeline, err := cli.Timeline(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Timeline: %v", err)
	}
	var foundUser bool

	for _, entry := range timeline {
		if entry.Kind == api.TimelineKindMessage && entry.Message != nil && entry.Message.Role == api.RoleUser {
			foundUser = true

			if entry.ID != customMsgID {
				t.Errorf("persisted timeline entry.ID = %q, want %q", entry.ID, customMsgID)
			}

			if entry.Message.ID != customMsgID {
				t.Errorf("persisted timeline entry.Message.ID = %q, want %q", entry.Message.ID, customMsgID)
			}
		}
	}

	if !foundUser {
		t.Fatal("expected user message entry in timeline")
	}
}

func TestSendWithInvalidID(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Validation Test"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	tests := map[string]struct {
		req  api.SendRequest
		kind api.ErrorKind
	}{
		"not-a-uuid": {
			req:  api.SendRequest{ID: "not-a-uuid", Content: "hello"},
			kind: api.ErrKindInvalid,
		},
		"uuid-v4": {
			req:  api.SendRequest{ID: "550e8400-e29b-41d4-a716-446655440000", Content: "hello"},
			kind: api.ErrKindInvalid,
		},
		"decision-and-id": {
			req: api.SendRequest{
				ID:       uuid.NewString(),
				Decision: &api.PermissionDecision{Kind: api.DecisionAllowOnce},
			},
			kind: api.ErrKindInvalid,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := cli.Send(ctx, sess.ID, tc.req)

			var apiErr *api.Error
			if !errors.As(err, &apiErr) || apiErr.Kind != tc.kind {
				t.Fatalf("Send error = %v, want HTTP kind %s", err, tc.kind)
			}
		})
	}
}

func TestCreateSessionWithCallerSuppliedID(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	id := uuid.NewString()

	created, err := cli.CreateSession(ctx, api.CreateSessionRequest{ID: id, Title: "Draft"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if created.ID != id || created.Title != "Draft" {
		t.Fatalf("created = %+v", created)
	}

	// Creating it again is idempotent, including when optional fields are omitted.
	for _, req := range []api.CreateSessionRequest{{ID: id, Title: "Draft"}, {ID: id}} {
		again, err := cli.CreateSession(ctx, req)
		if err != nil {
			t.Fatalf("repeat CreateSession(%+v): %v", req, err)
		}

		if again.ID != id || again.Title != "Draft" || !again.CreatedAt.Equal(created.CreatedAt) {
			t.Errorf("repeat = %+v, want the existing session", again)
		}
	}

	list, err := cli.ListSessions(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSessions = %d, %v; want 1", len(list), err)
	}
}

func TestCreateSessionIDErrors(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()

	id := uuid.NewString()
	if _, err := cli.CreateSession(ctx, api.CreateSessionRequest{ID: id, Title: "Original"}); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		req  api.CreateSessionRequest
		kind api.ErrorKind
	}{
		"conflicting title": {api.CreateSessionRequest{ID: id, Title: "Different"}, api.ErrKindConflict},
		"invalid id":        {api.CreateSessionRequest{ID: "not-a-uuid"}, api.ErrKindInvalid},
		"uuid v4":           {api.CreateSessionRequest{ID: "550e8400-e29b-41d4-a716-446655440000"}, api.ErrKindInvalid},
	} {
		_, err := cli.CreateSession(ctx, tc.req)

		var apiErr *api.Error
		if !errors.As(err, &apiErr) || apiErr.Kind != tc.kind {
			t.Errorf("%s: err = %v, want API error with kind %s", name, err, tc.kind)
		}
	}
}

func TestDeleteSessionCancelsTitleGenerationWithoutDeadlock(t *testing.T) {
	titleStarted := make(chan struct{})
	titleCanceled := make(chan struct{})
	var (
		titleOnce  sync.Once
		cancelOnce sync.Once
	)

	provider := &driver.FakeLLM{
		Handler: func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			for _, msg := range req.Messages {
				if msg.Role() != message.RoleSystem {
					continue
				}

				for _, b := range msg.GetContent() {
					if tb, ok := b.(*message.TextBlock); ok && strings.Contains(strings.ToLower(tb.Text), "title") {
						titleOnce.Do(func() { close(titleStarted) })
						<-ctx.Done()
						cancelOnce.Do(func() { close(titleCanceled) })

						return nil, ctx.Err()
					}
				}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "ok"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(provider)).Daemon().Client()

	s, err := d.CreateSession(t.Context(), api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if err := d.Send(t.Context(), s.ID, api.SendRequest{Content: "hello world"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-titleStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("title generation did not start")
	}

	reloadDone := make(chan error, 1)
	go func() {
		reloadDone <- d.ReloadWorkspace(t.Context())
	}()

	deleteDone := make(chan error, 1)
	go func() {
		deleteDone <- d.DeleteSession(t.Context(), s.ID)
	}()

	select {
	case <-titleCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("DeleteSession did not cancel in-flight title generation")
	}

	select {
	case err := <-deleteDone:
		if err != nil {
			t.Fatalf("DeleteSession: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("DeleteSession deadlocked")
	}

	select {
	case err := <-reloadDone:
		if err != nil {
			t.Fatalf("ReloadWorkspace: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReloadWorkspace deadlocked")
	}
}
