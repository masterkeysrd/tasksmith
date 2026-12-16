package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

// TestTemperatureSupported verifies that title generation only forwards the
// configured temperature when the resolved model's profile advertises support for
// it, omitting it otherwise.
func TestSessionDirectShellEscape(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{}
	db, ws, gw, pub, mgr := setupTestEnv(t, provider)
	_ = db
	_ = ws
	_ = gw
	_ = pub

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Direct Shell Escape Test",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// 1. Send direct shell command "echo hello"
	err = sess.Send(ctx, api.SendRequest{
		Command: "echo hello",
	})
	if err != nil {
		t.Fatalf("sess.Send command: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// 2. Verify NO LLM turn was triggered
	provider.mu.Lock()
	turnCount := len(provider.turns)
	provider.mu.Unlock()

	if turnCount != 0 {
		t.Fatalf("expected 0 LLM turns after direct command, got %d", turnCount)
	}

	// 3. Verify timeline contains KindCommand entry (not a KindMessage)
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("sess.Timeline.List: %v", err)
	}

	if len(entries) != 1 {
		t.Fatalf("expected 1 timeline entry, got %d", len(entries))
	}

	if entries[0].Kind != api.TimelineKindCommand {
		t.Fatalf("expected timeline entry kind %q, got %q", api.TimelineKindCommand, entries[0].Kind)
	}

	if entries[0].Command == nil {
		t.Fatal("expected non-nil entries[0].Command")
	}

	if entries[0].Command.Command != "echo hello" {
		t.Fatalf("expected Command 'echo hello', got %q", entries[0].Command.Command)
	}

	if entries[0].Command.ExitCode != 0 {
		t.Fatalf("expected ExitCode 0, got %d", entries[0].Command.ExitCode)
	}

	if strings.TrimSpace(entries[0].Command.Output) != "hello" {
		t.Fatalf("expected Output 'hello', got %q", entries[0].Command.Output)
	}

	// sess.History only returns KindMessage entries; verify it returns none
	msgs, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("sess.History: %v", err)
	}

	if len(msgs) != 0 {
		t.Fatalf("expected 0 timeline messages in History, got %d", len(msgs))
	}

	// 4. Verify command was checkpointed in harness state and queue is drained
	vis := sess.VisibleQueue()
	if len(vis) != 0 {
		t.Fatalf("expected visible queue to be empty, got %d", len(vis))
	}
	h := sess.Harness

	state, err := h.LoadState(ctx)
	if err != nil {
		t.Fatalf("h.LoadState: %v", err)
	}

	if len(state.Messages) != 1 {
		t.Fatalf("expected 1 message in harness state, got %d", len(state.Messages))
	}

	if harness.SystemKindOf(state.Messages[0]) != harness.SystemKindCommand {
		t.Fatalf("expected message to be marked SystemKindCommand, got %q", harness.SystemKindOf(state.Messages[0]))
	}

	inboxText := state.Messages[0].GetContent().Text()
	if !strings.Contains(inboxText, `<bash_command command="echo hello" exit_code="0">`) {
		t.Fatalf("expected text to contain bash_command tag, got %s", inboxText)
	}

	// 5. Send a normal user prompt and verify harness receives both previous command and new user prompt
	err = sess.Send(ctx, api.SendRequest{
		Content: "What did I just run?",
	})
	if err != nil {
		t.Fatalf("sess.Send user prompt: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait user prompt: %v", err)
	}

	provider.mu.Lock()
	turns := provider.turns
	provider.mu.Unlock()

	if len(turns) != 1 {
		t.Fatalf("expected 1 LLM turn after user prompt, got %d", len(turns))
	}

	// The harness should have received messages including the bash command output and the new user prompt
	reqMsgs := turns[0].messages
	var foundBashMsg, foundPromptMsg bool

	for _, m := range reqMsgs {
		txt := m.GetContent().Text()
		if strings.Contains(txt, `<bash_command command="echo hello"`) {
			foundBashMsg = true
		}

		if strings.Contains(txt, "What did I just run?") {
			foundPromptMsg = true
		}
	}

	if !foundBashMsg {
		t.Fatalf("expected harness request to contain bash_command message, got: %+v", reqMsgs)
	}

	if !foundPromptMsg {
		t.Fatalf("expected harness request to contain prompt message, got: %+v", reqMsgs)
	}

	// 6. Verify queue is now empty
	if len(sess.VisibleQueue()) != 0 {
		t.Fatalf("expected queue to be empty, got %d remaining", len(sess.VisibleQueue()))
	}

	// 7. Verify timeline messages do NOT have duplicate <bash_command> message
	timelineMsgs, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("sess.History after turn: %v", err)
	}

	for _, m := range timelineMsgs {
		if strings.Contains(m.GetContent().Text(), "<bash_command") {
			t.Fatalf("unexpected <bash_command> in History: %s", m.GetContent().Text())
		}
	}
}

func TestSessionEnqueueCommandWhileRunning(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{}
	db, ws, gw, pub, mgr := setupTestEnv(t, provider)
	_ = db
	_ = ws
	_ = gw
	_ = pub

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Enqueue Command Test",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// 1. Send first command that sleeps briefly
	firstCmd := "sleep 0.1 && echo first"
	if runtime.GOOS == "windows" {
		firstCmd = "Start-Sleep -Milliseconds 150; echo first"
	}

	if err := sess.Send(ctx, api.SendRequest{Command: firstCmd}); err != nil {
		t.Fatalf("sess.Send first command: %v", err)
	}

	// Wait until command begins executing (and has been popped from the queue)
	testutil.Eventually(t, time.Second, "first command running", func() error {
		sess.Lock()
		running := sess.Running
		sess.Unlock()

		if running && len(sess.VisibleQueue()) == 0 {
			return nil
		}

		return errors.New("first command not dequeued")
	})

	// 2. While running, enqueue second and third commands
	if err := sess.Send(ctx, api.SendRequest{Command: "echo second"}); err != nil {
		t.Fatalf("sess.Send second command: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Command: "echo third"}); err != nil {
		t.Fatalf("sess.Send third command: %v", err)
	}

	// Verify visible queue has 2 commands
	pending := sess.VisibleQueue()
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending commands in visible queue, got %d", len(pending))
	}

	// 3. Wait for all to complete
	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// Verify session is now idle and no pending commands remain
	sess.Lock()
	running := sess.Running
	status := sess.Status
	sess.Unlock()

	pending = sess.VisibleQueue()
	if running || status != api.StatusIdle || len(pending) != 0 {
		t.Fatalf(
			"expected idle not running with 0 pending commands, got running=%v status=%s pending=%d",
			running,
			status,
			len(pending),
		)
	}

	// 4. Verify timeline has all 3 commands executed in FIFO order
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("sess.Timeline.List: %v", err)
	}

	if len(entries) != 3 {
		t.Fatalf("expected 3 timeline entries, got %d", len(entries))
	}

	for i, expectedCmd := range []string{firstCmd, "echo second", "echo third"} {
		if entries[i].Kind != api.TimelineKindCommand {
			t.Fatalf("entry %d: expected KindCommand, got %q", i, entries[i].Kind)
		}

		if entries[i].Command == nil || entries[i].Command.Command != expectedCmd {
			t.Fatalf("entry %d: expected command %q, got %+v", i, expectedCmd, entries[i].Command)
		}

		if entries[i].Command.ExitCode != 0 {
			t.Fatalf("entry %d: expected exit code 0, got %d", i, entries[i].Command.ExitCode)
		}
	}

	// Verify all 3 commands were also checkpointed in harness state
	h := sess.Harness

	state, err := h.LoadState(ctx)
	if err != nil {
		t.Fatalf("h.LoadState: %v", err)
	}

	if len(state.Messages) != 3 {
		t.Fatalf("expected 3 harness messages, got %d", len(state.Messages))
	}
}

func TestSessionEnqueueCommandDuringTurn(t *testing.T) {
	ctx := context.Background()
	turnStarted := make(chan struct{})
	allowTurnToFinish := make(chan struct{})

	provider := &fakeProvider{
		handler: func(ctx context.Context, req *llm.Request) ([]string, string, error) {
			select {
			case <-turnStarted:
			default:
				close(turnStarted)
			}

			select {
			case <-allowTurnToFinish:
				return []string{"Turn response"}, "", nil
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
		},
	}
	db, ws, gw, pub, mgr := setupTestEnv(t, provider)
	_ = db
	_ = ws
	_ = gw
	_ = pub

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Enqueue Command During Turn",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// 1. Start a turn
	if err := sess.Send(ctx, api.SendRequest{Content: "Hello"}); err != nil {
		t.Fatalf("sess.Send message: %v", err)
	}

	// Wait until turn starts
	select {
	case <-turnStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn to start")
	}

	// 2. While turn is running, send a direct command
	if err := sess.Send(ctx, api.SendRequest{Command: "echo while_turn"}); err != nil {
		t.Fatalf("sess.Send command during turn: %v", err)
	}

	pending := sess.VisibleQueue()
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending command, got %d", len(pending))
	}

	// 3. Allow turn to finish
	close(allowTurnToFinish)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- sess.Wait(ctx)
	}()

	select {
	case err := <-waitDone:
		if err != nil {
			t.Fatalf("sess.Wait: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn to finish")
	}

	// 4. Verify the pending command was drained and executed
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("sess.Timeline.List: %v", err)
	}

	var foundCmd bool

	for _, e := range entries {
		if e.Kind == api.TimelineKindCommand && e.Command != nil && e.Command.Command == "echo while_turn" {
			foundCmd = true

			if e.Command.ExitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", e.Command.ExitCode)
			}

			if strings.TrimSpace(e.Command.Output) != "while_turn" {
				t.Fatalf("expected output 'while_turn', got %q", e.Command.Output)
			}
		}
	}

	if !foundCmd {
		t.Fatalf("expected KindCommand 'echo while_turn' in timeline, got entries: %+v", entries)
	}
}

func TestSessionSendCompactDirect(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Compacted summary of work"}, "reply-1", nil
		},
	}
	db, ws, gw, pub, mgr := setupTestEnv(t, provider)
	_ = db
	_ = ws
	_ = gw
	_ = pub

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Direct Compaction Test",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Invalid input: Compact combined with Message
	err = sess.Send(ctx, api.SendRequest{
		Content: "hello",
		Compact: &api.CompactRequest{Focus: "focus"},
	})
	if err == nil {
		t.Fatal("expected error combining compact with message, got nil")
	}

	// 1. Initial turn with user message
	err = sess.Send(ctx, api.SendRequest{
		Content: "First prompt",
	})
	if err != nil {
		t.Fatalf("sess.Send message: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// 2. Direct compact while idle
	err = sess.Send(ctx, api.SendRequest{
		Compact: &api.CompactRequest{Focus: "preserve test instructions"},
	})
	if err != nil {
		t.Fatalf("sess.Send compact: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// 3. Verify timeline contains compacted entry
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("sess.Timeline.List: %v", err)
	}
	var hasCompacted bool

	for _, e := range entries {
		if e.Kind == api.TimelineKindCompacted {
			hasCompacted = true

			if e.Compacted == nil || e.Compacted.Focus != "preserve test instructions" {
				t.Errorf("unexpected compacted entry: %+v", e.Compacted)
			}
		}
	}

	if !hasCompacted {
		t.Errorf("expected KindCompacted entry in timeline")
	}

	// 4. Compaction rejected if session is currently running
	sess.Lock()
	sess.Running = true
	sess.Unlock()
	err = sess.Send(ctx, api.SendRequest{
		Compact: &api.CompactRequest{Focus: "should fail"},
	})
	sess.Lock()
	sess.Running = false
	sess.Unlock()

	if !errors.Is(err, session.ErrSessionRunning) {
		t.Fatalf("expected ErrSessionRunning when session is running, got %v", err)
	}
}

// TestSessionCommandDeduplicatesLoadedTools verifies that when the same command
// activates the same deferred tool on the same thread twice, the second
// ToolReferenceBlock is stripped from the message and the tool is not re-recorded
// in the LoadedTools channel.
func TestSessionCommandDeduplicatesLoadedTools(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Agent: view is policy-allowed but not in spec.tools, so it loads as a
	// deferred tool. load_skill is eager. The agent enables dedup-cmd.
	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: dedup-agent
spec:
  commands:
    - dedup-cmd
  tools:
    - load_skill
  policies:
    tools:
      include:
        - view
        - load_skill
---
Dedup agent.`
	if err := os.WriteFile(filepath.Join(agentsDir, "dedup-agent.agent.md"), []byte(agentContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Command: activates the deferred view tool. It declares no context mode and
	// no agent override, so it runs on the session's own thread.
	cmdContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: dedup-cmd
spec:
  tools:
    - view
---
Run the dedup command.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "dedup-cmd.command.md"),
		[]byte(cmdContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Dedup Loaded Tools",
		Config: api.SessionConfig{Agent: "dedup-agent"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// The first invocation activates the deferred view tool.
	if err := sess.Send(ctx, api.SendRequest{Content: "/dedup-cmd"}); err != nil {
		t.Fatalf("first Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("first Wait: %v", err)
	}

	state, err := sess.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("LoadState after first send: %v", err)
	}

	if !slices.Contains(state.LoadedTools, "view") {
		t.Errorf("expected view recorded in LoadedTools after first send, got %v", state.LoadedTools)
	}

	if got := countToolRefBlocks(state.Messages, "view"); got != 1 {
		t.Errorf("expected 1 view ToolReferenceBlock after first send, got %d", got)
	}

	// The second invocation must not re-activate view: the duplicate reference is
	// stripped and view is not re-recorded.
	if err := sess.Send(ctx, api.SendRequest{Content: "/dedup-cmd"}); err != nil {
		t.Fatalf("second Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("second Wait: %v", err)
	}

	state, err = sess.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("LoadState after second send: %v", err)
	}
	loadedCount := 0

	for _, name := range state.LoadedTools {
		if name == "view" {
			loadedCount++
		}
	}

	if got := loadedCount; got != 1 {
		t.Errorf("expected view recorded exactly once in LoadedTools, got %d (%v)", got, state.LoadedTools)
	}

	if got := countToolRefBlocks(state.Messages, "view"); got != 1 {
		t.Errorf("expected the duplicate view ToolReferenceBlock to be stripped, got %d total", got)
	}
}
