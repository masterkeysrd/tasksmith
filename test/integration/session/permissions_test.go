package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

func TestMultiPermissionInterruptAndAllOrNothingRespondPermission(t *testing.T) {
	ctx := context.Background()

	var step int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.TextBlock{Text: "I will write both files."},
							&message.ToolCall{
								ID:   "tc-write-1",
								Name: "write",
								Args: map[string]any{
									"path":    "file1.txt",
									"content": "content one\n",
								},
							},
							&message.ToolCall{
								ID:   "tc-write-2",
								Name: "write",
								Args: map[string]any{
									"path":    "file2.txt",
									"content": "content two\n",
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
						&message.TextBlock{Text: "Wrote file1.txt and skipped file2.txt as requested."},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, ws, _, pub, mgr := setupTestEnv(t, prov)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "All-Or-Nothing Permissions"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	pub.reset()

	// 1. Send triggers 2 write tool calls -> interrupts with 2 permissions
	err = sess.Send(ctx, api.SendRequest{Content: "Write file1.txt and file2.txt"})
	if err != nil {
		t.Fatalf("Send error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	if sess.Status != api.StatusWaitingPermission {
		t.Fatalf("expected StatusWaitingPermission, got %v", sess.Status)
	}

	// Verify PermissionRequestedEvent was published with 2 permissions
	events := pub.recorded()
	var permEvent *api.PermissionRequestedEvent

	for i := range events {
		if pe, ok := events[i].(api.PermissionRequestedEvent); ok {
			permEvent = &pe
		}
	}

	if permEvent == nil || len(permEvent.Permissions) != 2 {
		t.Fatalf("expected PermissionRequestedEvent with 2 permissions, got %+v", permEvent)
	}

	// Verify PendingPermissions returns 2 items
	liveSess, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	pending := liveSess.PendingPermissions
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending permissions, got %d", len(pending))
	}

	// Validation error checks on RespondPermission
	if err := sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: pending[0].ID,
			Kind:      "invalid_kind",
		},
	}); !errors.Is(err, session.ErrInvalidDecision) {
		t.Errorf("RespondPermission invalid kind error = %v, want %v", err, session.ErrInvalidDecision)
	}

	if err := sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: "non-existent-req-id",
			Kind:      api.DecisionAllowOnce,
		},
	}); !errors.Is(err, session.ErrPermissionNotFound) {
		t.Errorf("RespondPermission unknown request ID error = %v, want %v", err, session.ErrPermissionNotFound)
	}

	pub.reset()

	// 2. Respond to permission #1 ONLY -> must buffer decision and return WITHOUT calling the graph!
	err = sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: pending[0].ID,
			Kind:      api.DecisionAllowOnce,
		},
	})
	if err != nil {
		t.Fatalf("RespondPermission #1 error: %v", err)
	}

	if len(prov.recordedTurns()) != 1 {
		t.Fatalf(
			"expected graph NOT to be called until all permissions resolved, got %d LLM turns",
			len(prov.recordedTurns()),
		)
	}

	recs := pub.recorded()
	if len(recs) != 1 {
		t.Fatalf("expected 1 event, got %+v", recs)
	}

	decEv, ok := recs[0].(api.EntryAddedEvent)
	if !ok || decEv.Entry.Kind != api.TimelineKindPermission {
		t.Fatalf("expected 1 EntryAddedEvent (permission) published when recording decision, got %+v", recs)
	}
	pub.reset()

	if _, err := os.Stat(filepath.Join(ws.RootDir(), "file1.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected file1.txt NOT to be written before all permissions are resolved, stat err = %v", err)
	}

	// Verify PendingPermissions now returns ONLY permission #2!
	liveSess, err = mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	remaining := liveSess.PendingPermissions
	if len(remaining) != 1 || remaining[0].ID != pending[1].ID {
		t.Fatalf("PendingPermissions after #1 = %+v, want only [%s]", remaining, pending[1].ID)
	}

	// 3. Respond to permission #2 (rejecting it with feedback) -> triggers h.Resume!
	err = sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: pending[1].ID,
			Kind:      api.DecisionReject,
			Feedback:  "Do not create file2.txt",
		},
	})
	if err != nil {
		t.Fatalf("RespondPermission #2 error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History error: %v", err)
	}

	finalReply, ok := history[len(history)-1].(*message.Assistant)
	if !ok || finalReply == nil {
		t.Fatal("expected non-nil final assistant reply after resolving all permissions")
	}

	if got := msgText(finalReply); got != "Wrote file1.txt and skipped file2.txt as requested." {
		t.Errorf("finalReply = %q, want %q", got, "Wrote file1.txt and skipped file2.txt as requested.")
	}

	// Verify file1.txt was written and tracked in session's FileTracker journal!
	disk1, err := os.ReadFile(filepath.Join(ws.RootDir(), "file1.txt"))
	if err != nil {
		t.Fatalf("ReadFile file1.txt: %v", err)
	}

	if string(disk1) != "content one\n" {
		t.Errorf("file1.txt content = %q, want \"content one\\n\"", string(disk1))
	}

	if _, err := os.Stat(filepath.Join(ws.RootDir(), "file2.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected rejected file2.txt not to exist on disk, stat err = %v", err)
	}

	jr := sess.Journal

	entries, err := jr.ChangesForPath(ctx, "file1.txt")
	if err != nil {
		t.Fatalf("ChangesForPath(\"file1.txt\") error: %v", err)
	}

	if len(entries) != 1 || entries[0].Kind != api.KindCreated || entries[0].Tool != "write" {
		t.Errorf("unexpected journal entries for file1.txt: %+v", entries)
	}

	// Verify PendingPermissions is now empty and RespondPermission returns ErrPermissionNotFound
	liveSess, err = mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	afterPerms := liveSess.PendingPermissions
	if len(afterPerms) != 0 {
		t.Errorf("expected 0 pending permissions after completion, got %d", len(afterPerms))
	}

	if err := sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: pending[0].ID,
			Kind:      api.DecisionAllowOnce,
		},
	}); !errors.Is(err, session.ErrPermissionNotFound) {
		t.Errorf(
			"RespondPermission with no pending permissions error = %v, want %v",
			err,
			session.ErrPermissionNotFound,
		)
	}

	// Verify History contains [User, Assistant(ToolCalls), Tool1, Tool2, Assistant(Final)] in exact id ASC order
	if len(history) != 5 {
		t.Fatalf("expected 5 messages in History, got %d: %+v", len(history), history)
	}

	wantRoles := []message.Role{
		message.RoleUser,
		message.RoleAssistant,
		message.RoleTool,
		message.RoleTool,
		message.RoleAssistant,
	}
	for i, wantRole := range wantRoles {
		if history[i].Role() != wantRole {
			t.Errorf("history[%d].Role() = %q, want %q", i, history[i].Role(), wantRole)
		}

		if i > 0 && (history[i-1].GetID() >= history[i].GetID()) {
			t.Errorf("expected chronological UUIDv7 ordering history[%d].ID (%q) < history[%d].ID (%q)",
				i-1, history[i-1].GetID(), i, history[i].GetID())
		}
	}

	if !strings.Contains(msgText(history[3]), "Do not create file2.txt") {
		t.Errorf("history[3] rejected tool message = %q, want to contain rejection feedback", msgText(history[3]))
	}
}

func TestCancelPendingPermissionsOnNewUserSend(t *testing.T) {
	ctx := context.Background()

	var step int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.TextBlock{Text: "Preparing writes."},
							&message.ToolCall{
								ID:   "tc-cancel-1",
								Name: "write",
								Args: map[string]any{
									"path":    "cancel1.txt",
									"content": "nope 1\n",
								},
							},
							&message.ToolCall{
								ID:   "tc-cancel-2",
								Name: "write",
								Args: map[string]any{
									"path":    "cancel2.txt",
									"content": "nope 2\n",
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
						&message.TextBlock{Text: "Understood, canceled those writes and moving on."},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, ws, _, _, mgr := setupTestEnv(t, prov)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Cancel Pending Permissions"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	// 1. First Send pauses awaiting 2 permissions
	err = sess.Send(ctx, api.SendRequest{Content: "Write cancel1.txt and cancel2.txt"})
	if err != nil {
		t.Fatalf("Send 1 error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait 1 error: %v", err)
	}

	if sess.Status != api.StatusWaitingPermission {
		t.Fatalf("expected StatusWaitingPermission, got %v", sess.Status)
	}

	liveSess, err := mgr.Get(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}

	pending := liveSess.PendingPermissions
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending permissions, got %d", len(pending))
	}

	// Buffer a partial decision for permission #1
	if err := sess.Send(ctx, api.SendRequest{
		Decision: &api.PermissionDecision{
			RequestID: pending[0].ID,
			Kind:      api.DecisionAllowOnce,
		},
	}); err != nil {
		t.Fatalf("RespondPermission partial error: %v", err)
	}

	// 2. Call Send with a new user message while permissions are pending!
	err = sess.Send(ctx, api.SendRequest{Content: "Actually, cancel that and do something else"})
	if err != nil {
		t.Fatalf("Send 2 error: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait 2 error: %v", err)
	}

	// Verify neither file was written
	for _, name := range []string{"cancel1.txt", "cancel2.txt"} {
		if _, err := os.Stat(filepath.Join(ws.RootDir(), name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expected %s not to be written after cancellation, stat err = %v", name, err)
		}
	}

	// Verify History (ORDER BY id ASC) returns:
	// [User1, Assistant1(ToolCalls), Tool1(Canceled), Tool2(Canceled), User2, Assistant2]
	// in exact chronological order!
	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("History error: %v", err)
	}

	if len(history) != 6 {
		t.Fatalf("expected 6 messages in History, got %d: %+v", len(history), history)
	}

	reply2, ok := history[len(history)-1].(*message.Assistant)
	if !ok || reply2 == nil || msgText(reply2) != "Understood, canceled those writes and moving on." {
		t.Fatalf("unexpected reply2: %+v", reply2)
	}

	wantRoles := []message.Role{
		message.RoleUser,
		message.RoleAssistant,
		message.RoleTool,
		message.RoleTool,
		message.RoleUser,
		message.RoleAssistant,
	}
	for i, wantRole := range wantRoles {
		if history[i].Role() != wantRole {
			t.Errorf("history[%d].Role() = %q, want %q", i, history[i].Role(), wantRole)
		}

		if i > 0 && (history[i-1].GetID() >= history[i].GetID()) {
			t.Errorf("expected chronological UUIDv7 ordering history[%d].ID (%q) < history[%d].ID (%q)",
				i-1, history[i-1].GetID(), i, history[i].GetID())
		}
	}

	if msgText(history[0]) != "Write cancel1.txt and cancel2.txt" {
		t.Errorf("history[0] = %q", msgText(history[0]))
	}

	if !strings.Contains(strings.ToLower(msgText(history[2])), "cancel") {
		t.Errorf("history[2] = %q, want canceled tool result", msgText(history[2]))
	}

	if !strings.Contains(strings.ToLower(msgText(history[3])), "cancel") {
		t.Errorf("history[3] = %q, want canceled tool result", msgText(history[3]))
	}

	if msgText(history[4]) != "Actually, cancel that and do something else" {
		t.Errorf("history[4] = %q", msgText(history[4]))
	}

	if msgText(history[5]) != "Understood, canceled those writes and moving on." {
		t.Errorf("history[5] = %q", msgText(history[5]))
	}
}

func TestModePermissionApprovesWriteBatch(t *testing.T) {
	ctx := t.Context()
	sess, provider := newModePermissionTest(t, modePermissionWrite("first.txt"), modePermissionWrite("second.txt"))
	modePermissionSend(t, sess)

	pending := sess.Clone().PendingPermissions
	if sess.Status != api.StatusWaitingPermission || len(pending) != 2 {
		t.Fatalf("initial status = %s, pending = %+v; want two permission prompts", sess.Status, pending)
	}
	before := sess.PermManager.Permissions()
	modePermissionAssertAbsent(t, sess, "first.txt")
	modePermissionAssertAbsent(t, sess, "second.txt")

	modePermissionUpdate(t, sess, api.ModeAcceptEdits)
	modePermissionWait(t, sess)

	if sess.Status != api.StatusIdle || len(sess.PendingPermissions) != 0 || len(provider.recordedTurns()) != 2 {
		t.Fatalf(
			"after update: status = %s, pending = %+v, provider calls = %d; want completed turn",
			sess.Status,
			sess.PendingPermissions,
			len(provider.recordedTurns()),
		)
	}
	modePermissionAssertDecisions(t, ctx, sess, map[string]api.DecisionKind{
		pending[0].ID: api.DecisionAllowOnce,
		pending[1].ID: api.DecisionAllowOnce,
	})

	if after := sess.PermManager.Permissions(); !reflect.DeepEqual(before, after) {
		t.Errorf("allow-once changed stored permission rules: before %+v, after %+v", before, after)
	}
	modePermissionAssertWritten(t, sess, "first.txt")
	modePermissionAssertWritten(t, sess, "second.txt")
}

func TestModePermissionPreservesIneligibleWrite(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode api.PermissionMode
		deny bool
	}{
		{name: "plan", mode: api.ModePlan},
		{name: "explicit deny", mode: api.ModeAcceptEdits, deny: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sess, provider := newModePermissionTest(t, modePermissionWrite("pending.txt"))
			modePermissionSend(t, sess)

			pending := sess.Clone().PendingPermissions
			if len(pending) != 1 {
				t.Fatalf("initial pending permissions = %+v; want one write prompt", pending)
			}

			if tt.deny {
				if err := sess.PermManager.AddDeny("write(pending.txt)"); err != nil {
					t.Fatalf("AddDeny: %v", err)
				}
			}

			modePermissionUpdate(t, sess, tt.mode)
			modePermissionWait(t, sess)

			if sess.Status != api.StatusWaitingPermission || !reflect.DeepEqual(sess.PendingPermissions, pending) ||
				len(provider.recordedTurns()) != 1 {
				t.Fatalf(
					"after mode %s: status = %s, pending = %+v, provider calls = %d; want original prompt %+v",
					tt.mode,
					sess.Status,
					sess.PendingPermissions,
					len(provider.recordedTurns()),
					pending,
				)
			}
			modePermissionAssertDecisions(t, t.Context(), sess, nil)
			modePermissionAssertAbsent(t, sess, "pending.txt")
		})
	}
}

func TestModePermissionChildUnsafePromptSurvivesCycle(t *testing.T) {
	ctx := t.Context()
	parent, provider := newModePermissionTest(t, modePermissionWrite("child.txt"), &message.ToolCall{
		ID:   "unsafe-shell",
		Name: "bash",
		Args: map[string]any{"command": "printf 'unterminated"},
	})

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{Agent: "general", Title: "Child", Prompt: "Start"})
	if err != nil {
		t.Fatalf("InvokeSubagent: %v", err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatal("child not registered")
	}
	modePermissionWait(t, child)

	pending := child.Clone().PendingPermissions
	if child.Status != api.StatusWaitingPermission || len(pending) != 2 {
		t.Fatalf("initial child status = %s, pending = %+v; want write and bash prompts", child.Status, pending)
	}

	write, unsafe := pending[0], pending[1]
	if write.ToolName == "bash" {
		write, unsafe = unsafe, write
	}

	if write.ToolName != "write" || write.Safety == api.SafetyUnsafe || unsafe.ToolName != "bash" ||
		unsafe.Safety != api.SafetyUnsafe {
		t.Fatalf("want eligible write and unsafe bash prompts; got %+v", pending)
	}

	for _, mode := range []api.PermissionMode{
		api.ModeAcceptEdits,
		api.ModePlan,
		api.ModeAsk,
		api.ModeAuto,
		api.ModeDefault,
	} {
		modePermissionUpdate(t, parent, mode)
		modePermissionWait(t, child)

		if child.PermManager.Mode() != mode {
			t.Fatalf("child permission mode = %s, want %s", child.PermManager.Mode(), mode)
		}

		if child.Status != api.StatusWaitingPermission ||
			!reflect.DeepEqual(child.PendingPermissions, []api.PermissionRequest{unsafe}) ||
			len(provider.recordedTurns()) != 1 {
			t.Fatalf(
				"after mode %s: child status = %s, pending = %+v, provider calls = %d; want only "+
					"original unsafe bash prompt",
				mode,
				child.Status,
				child.PendingPermissions,
				len(provider.recordedTurns()),
			)
		}
		modePermissionAssertDecisions(t, ctx, child, map[string]api.DecisionKind{write.ID: api.DecisionAllowOnce})
		modePermissionAssertAbsent(t, child, "child.txt")
	}

	if err := child.Send(
		ctx,
		api.SendRequest{Decision: &api.PermissionDecision{RequestID: unsafe.ID, Kind: api.DecisionReject}},
	); err != nil {
		t.Fatalf("reject unsafe prompt: %v", err)
	}
	modePermissionWait(t, child)
	modePermissionWait(t, parent)

	if child.Status != api.StatusIdle || len(child.PendingPermissions) != 0 {
		t.Fatalf("after explicit rejection: child status = %s, pending = %+v", child.Status, child.PendingPermissions)
	}
	modePermissionAssertWritten(t, child, "child.txt")
}

func TestPermissionModeGetAndSet(t *testing.T) {
	ctx := context.Background()
	_, _, _, _, mgr := setupTestEnv(t, nil)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Permission Modes"})
	if err != nil {
		t.Fatalf("Create error: %v", err)
	}

	if sess.Config.Mode != api.ModeDefault {
		t.Errorf("initial PermissionMode = %q, want %q", sess.Config.Mode, api.ModeDefault)
	}

	for _, nextMode := range []api.PermissionMode{
		api.ModeAcceptEdits,
		api.ModePlan,
		api.ModeAsk,
		api.ModeAuto,
		api.ModeDefault,
	} {
		updated, err := mgr.Update(ctx, sess.ID, api.UpdateSessionRequest{Config: api.SessionConfig{Mode: nextMode}})
		if err != nil {
			t.Fatalf("Update(%q) error: %v", nextMode, err)
		}

		if updated.Config.Mode != nextMode {
			t.Errorf("PermissionMode = %q, want %q", updated.Config.Mode, nextMode)
		}

		got, err := mgr.Get(ctx, sess.ID)
		if err != nil {
			t.Fatalf("Get after Update(%q) error: %v", nextMode, err)
		}

		if got.Config.Mode != nextMode {
			t.Errorf("Get PermissionMode = %q, want %q", got.Config.Mode, nextMode)
		}
	}

	if _, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Mode: "invalid_mode"}},
	); !errors.Is(
		err,
		session.ErrInvalidConfig,
	) {
		t.Errorf("Update invalid mode error = %v, want %v", err, session.ErrInvalidConfig)
	}
}
