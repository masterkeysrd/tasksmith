package tui_test

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli"
	"github.com/masterkeysrd/tasksmith/internal/cmd"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func waitForMockCondition(ctx context.Context, cond func() bool) bool {
	if cond() {
		return true
	}

	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
			if cond() {
				return true
			}
		}
	}
}

func composerText(surface string) string {
	lines := strings.Split(surface, "\n")
	bottom := -1

	for i, line := range slices.Backward(lines) {
		trimmed := strings.TrimSpace(line)

		rule := strings.TrimLeft(trimmed, "└┕┖┗├┝┠┣┌┍┎┏")
		if strings.HasPrefix(rule, "───") && strings.Trim(rule, "─") == "" {
			if bottom == -1 {
				bottom = i
				continue
			}

			return strings.Join(lines[i+1:bottom], "\n")
		}
	}

	return ""
}

func feedMockREPLInput(t *testing.T, ctx context.Context, b *headless.Backend, lines ...string) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	t.Cleanup(func() { cancel(); <-done })

	go func() {
		defer close(done)
		// Wait until the REPL renders its initial frame so UseEffect has
		// attached composer focus and key listeners before events arrive.
		if !waitForMockCondition(ctx, func() bool {
			return b.LastFrame().Surface != nil && strings.Contains(composerText(testutils.SurfaceText(b)), ">")
		}) {
			return
		}

		for _, line := range lines {
			for _, r := range line {
				b.PostEvent(&backend.RawKeyEvent{
					Code: r, Text: string(r),
				})
			}

			if !waitForMockCondition(ctx, func() bool {
				_, _, restore, _ := b.Counts()
				return restore > 0 || strings.Contains(composerText(testutils.SurfaceText(b)), line)
			}) {
				return
			}

			// Retry Enter if the async slash-command completion query was
			// still in flight and swallowed the key press.
			for {
				b.PostEvent(&backend.RawKeyEvent{
					Code: key.KeyEnter,
				})
				attemptCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
				submitted := waitForMockCondition(attemptCtx, func() bool {
					_, _, restore, _ := b.Counts()
					return restore > 0 || !strings.Contains(composerText(testutils.SurfaceText(b)), line)
				})
				cancel()

				if submitted {
					break
				}

				if ctx.Err() != nil {
					return
				}
			}
		}
	}()
}

func TestREPLPromptAndSlashCommands(t *testing.T) {
	ws := testutil.NewWorkspace(t).WithManifest("# Test Workspace\n")
	d := driver.New(t, testEnv, driver.WithWorkspace(ws))
	c := d.Daemon().Client()

	wsDir := d.Env().Workspace().Dir()
	if _, err := workspace.EnsureMetadata(wsDir, version.Get()); err != nil {
		t.Fatal(err)
	}

	// 1. Verify starting REPL and running slash commands without sending a prompt creates 0 sessions
	ctx1, cancel1 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel1()
	b1 := headless.New(80, 24)
	feedMockREPLInput(t, ctx1, b1,
		"/mode plan",
		"/new claude-opus-4-6",
		"/exit",
	)

	res, err := d.TUI().Run(ctx1, cli.Options{Backend: b1})
	if err != nil {
		t.Fatalf("repl no-prompt run failed: %v", err)
	}

	if err := ctx1.Err(); err != nil {
		t.Fatalf("REPL did not exit on /exit: %v", err)
	}

	if sess := res.Session; sess != nil {
		t.Errorf("expected nil result session after exiting draft REPL, got %+v", sess)
	}

	initialSessions, err := c.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}

	if len(initialSessions) != 0 {
		t.Fatalf("expected 0 sessions before first user prompt, got %d", len(initialSessions))
	}

	// 2. Create a session via client, then resume and mutate it via repl.Options
	sess, err := c.CreateSession(context.Background(), api.CreateSessionRequest{
		Title: "Initial Session",
		Config: api.SessionConfig{
			Model: "claude-sonnet-4-6",
		},
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ctx2, cancel2 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel2()
	b2 := headless.New(80, 24)
	feedMockREPLInput(t, ctx2, b2, "/exit")

	res, err = d.TUI().Run(ctx2, cli.Options{
		SessionID: sess.ID,
		Title:     "Resumed Mutated Session",
		Model:     "claude-haiku-4-5",
		Backend:   b2,
	})
	if err != nil {
		t.Fatalf("repl resume failed: %v", err)
	}

	if err := ctx2.Err(); err != nil {
		t.Fatalf("REPL did not exit on /exit: %v", err)
	}

	if b2.InsertedAboveCount() == 0 {
		t.Errorf("resumed session missing header banner in scrollback")
	}

	// Verify model and title were mutated on resume
	resumedSess, err := c.GetSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("GetSession sess.ID: %v", err)
	}

	if resumedSess.Config.Model != "claude-haiku-4-5" {
		t.Errorf("resumed session model = %q, want 'claude-haiku-4-5'", resumedSess.Config.Model)
	}

	if resumedSess.Title != "Resumed Mutated Session" {
		t.Errorf("resumed session title = %q, want 'Resumed Mutated Session'", resumedSess.Title)
	}

	if active := res.Session; active == nil || active.ID != sess.ID {
		t.Errorf("expected result session ID = %q, got %+v", sess.ID, active)
	}

	// 3. Verify runREPL prints resume command summary on exit of active session and prints nothing on draft exit
	args := []string{"--workspace", wsDir, "--socket", d.Daemon().SocketPath()}

	ctx3, cancel3 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel3()
	var bufActive bytes.Buffer
	b3 := headless.New(80, 24)
	feedMockREPLInput(t, ctx3, b3, "/exit")

	cmdActive := cmd.NewRootCmdWithBackend(b3)
	cmdActive.SetOut(&bufActive)
	cmdActive.SetArgs(append(args, "--session", sess.ID))

	if err := cmdActive.ExecuteContext(ctx3); err != nil {
		t.Fatalf("runREPL active session: %v", err)
	}

	if err := ctx3.Err(); err != nil {
		t.Fatalf("REPL did not exit on /exit: %v", err)
	}

	exitOut := bufActive.String()
	if !strings.Contains(exitOut, fmt.Sprintf("tasksmith --session %s", sess.ID)) {
		t.Errorf("expected exit summary to contain resume command, got:\n%s", exitOut)
	}

	for _, row := range []string{"Changes", "Cost", "Tokens", "Resume"} {
		if !strings.Contains(exitOut, row) {
			t.Errorf("expected exit summary to contain %q row, got:\n%s", row, exitOut)
		}
	}

	ctx4, cancel4 := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel4()
	var bufDraft bytes.Buffer
	b4 := headless.New(80, 24)
	feedMockREPLInput(t, ctx4, b4, "/exit")

	cmdDraft := cmd.NewRootCmdWithBackend(b4)
	cmdDraft.SetOut(&bufDraft)
	cmdDraft.SetArgs(args)

	if err := cmdDraft.ExecuteContext(ctx4); err != nil {
		t.Fatalf("runREPL draft session: %v", err)
	}

	if err := ctx4.Err(); err != nil {
		t.Fatalf("REPL did not exit on /exit: %v", err)
	}

	if strings.Contains(bufDraft.String(), "tasksmith --session") {
		t.Errorf("expected no resume message on draft session exit, got:\n%s", bufDraft.String())
	}
}

func TestREPLDirectCommandNotShownInQueueWhileRunning(t *testing.T) {
	d := driver.New(t, testEnv, driver.WithGatewayPool(&driver.FakeLLM{}))
	c := d.Daemon().Client()

	wsDir := d.Env().Workspace().Dir()
	if _, err := workspace.EnsureMetadata(wsDir, version.Get()); err != nil {
		t.Fatal(err)
	}

	sess, err := c.CreateSession(context.Background(), api.CreateSessionRequest{
		Title: "Direct Command Queue Test",
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	b := headless.New(100, 24)

	var seenExecuting bool
	var seenQueuedWhileExecuting string

	go func() {
		if !waitForMockCondition(ctx, func() bool {
			return b.LastFrame().Surface != nil && strings.Contains(composerText(testutils.SurfaceText(b)), ">")
		}) {
			return
		}

		// Enter bash mode with '!' and type a command that runs for 500ms.
		for _, r := range "!sleep 0.5" {
			b.PostEvent(&backend.RawKeyEvent{Code: r, Text: string(r)})
		}

		if !waitForMockCondition(ctx, func() bool {
			return strings.Contains(composerText(testutils.SurfaceText(b)), "sleep 0.5")
		}) {
			return
		}

		b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

		// Watch frames while the command executes.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			txt := testutils.SurfaceText(b)
			if strings.Contains(txt, "Executing") {
				seenExecuting = true

				if strings.Contains(txt, "edit queued") {
					seenQueuedWhileExecuting = txt
				}
			} else if seenExecuting {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		for _, r := range "/exit" {
			b.PostEvent(&backend.RawKeyEvent{Code: r, Text: string(r)})
		}
		time.Sleep(50 * time.Millisecond)
		b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})
	}()

	if _, err := d.TUI().Run(ctx, cli.Options{
		SessionID: sess.ID,
		Backend:   b,
	}); err != nil {
		t.Fatalf("repl run failed: %v", err)
	}

	if !seenExecuting {
		t.Fatal("expected to observe command executing")
	}

	if seenQueuedWhileExecuting != "" {
		t.Fatalf("command remained in queue while executing:\n%s", seenQueuedWhileExecuting)
	}
}
