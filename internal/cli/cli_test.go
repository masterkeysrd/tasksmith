package cli

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	coretestutils "github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(coretestutils.RunWithXDG(m, "tasksmith-cli-test"))
}

func TestAppSwitchesBetweenShellAndOnboarding(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)
	app := testutils.NewApp(t, App.Props(AppProps{Controller: st}), 100, 40)

	st.StartOnboarding(t.TempDir(), api.WorkspaceStatus{IsTrusted: true}, true)
	app.WaitFor(func(out string) bool { return strings.Contains(out, "Choose a provider") })

	st.App.Update((*state.AppState).CloseOnboarding)
	app.WaitFor(func(out string) bool {
		return !strings.Contains(out, "TaskSmith setup") && strings.Contains(out, "/help")
	})
}

func TestAppRendersTipBarDirectlyAboveComposer(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	app := testutils.NewApp(t, App.Props(AppProps{Controller: st}), 80, 24)
	out := app.Text()

	lines := strings.Split(out, "\n")
	tipIdx := -1
	composerTopIdx := -1

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if tipIdx == -1 && strings.Contains(trimmed, "┃ Tip: ") {
			tipIdx = i
		}

		rule := strings.TrimLeft(trimmed, "└┕┖┗├┝┠┣┌┍┎┏")
		if tipIdx != -1 && composerTopIdx == -1 &&
			strings.HasPrefix(rule, "───") && strings.Trim(rule, "─") == "" {
			composerTopIdx = i
		}
	}

	if tipIdx == -1 || composerTopIdx != tipIdx+1 {
		t.Fatalf("expected left-bordered TipBar flush above Composer top rule (tip=%d, top=%d):\n%s",
			tipIdx, composerTopIdx, out)
	}
}

func TestSetupRestrictedModePreservesHasAgentsMD(t *testing.T) {
	st := controller.New()
	t.Cleanup(st.Close)

	app := testutils.NewApp(t, App.Props(AppProps{Controller: st}), 100, 40)

	st.StartOnboarding(t.TempDir(), api.WorkspaceStatus{
		IsTrusted:   false,
		HasAgentsMD: false,
	}, true)

	app.WaitFor(func(out string) bool {
		return strings.Contains(out, "Do you trust the files in this folder?")
	})

	// Move from "Trust this folder" -> "Trust all folders" -> "Restricted mode" and select.
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyEnter})

	waitFor(t, func() bool {
		return st.App.Get().Onboarding == nil
	}, "onboarding close after choosing Restricted mode")

	if st.Workspace.Get().HasAgentsMD {
		t.Fatal("expected WorkspaceState.HasAgentsMD to remain false after choosing Restricted mode")
	}
}

func TestSetupEscClosesOnboardingWithoutExitingApp(t *testing.T) {
	b := headless.New(100, 40)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ui, errCh, _ := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil
	}, "initial REPL render")

	ui.StartOnboarding("/tmp/ws", api.WorkspaceStatus{
		Path:        "/tmp/ws",
		IsTrusted:   true,
		Attribution: api.DefaultAttributionSettings(),
		GlobalProviders: []api.ProviderSummary{
			{Name: "anthropic", HasKey: true},
		},
	}, true)

	waitFor(t, func() bool {
		out := testutils.SurfaceText(b)

		return strings.Contains(out, "How should this workspace connect to models?") &&
			strings.Contains(out, "esc cancel")
	}, "/setup first step")

	// Advance to ModeStep, then mutate AppState (deep-cloning Attribution pointer)
	// to verify the wizard does not reset its store or lose history.
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "Default permission mode")
	}, "ModeStep render")

	ui.App.Update(kites.Bind((*state.AppState).SetHint, "daemon reconnected"))
	time.Sleep(30 * time.Millisecond)

	if out := testutils.SurfaceText(b); !strings.Contains(out, "Default permission mode") {
		t.Fatalf("AppState update reset onboarding wizard off ModeStep:\n%s", out)
	}

	// Esc steps back to ProviderSourceStep.
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEscape})

	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "How should this workspace connect to models?")
	}, "return to ProviderSourceStep")

	// Esc on the first step of /setup closes onboarding and returns to the REPL.
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEscape})

	waitFor(t, func() bool {
		out := testutils.SurfaceText(b)

		return ui.App.Get().Onboarding == nil &&
			!strings.Contains(out, "TaskSmith setup") &&
			strings.Contains(out, "daemon reconnected") &&
			strings.Contains(out, ">")
	}, "return to REPL after /setup Esc")

	select {
	case runErr := <-errCh:
		t.Fatalf("pressing Esc on /setup first step exited the CLI (err=%v)", runErr)
	default:
	}
}

func TestStartupOnboardingEscExitsApp(t *testing.T) {
	b := headless.New(100, 40)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ui, errCh, _ := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil
	}, "initial REPL render")

	ui.StartOnboarding("/tmp/ws", api.WorkspaceStatus{
		Path:      "/tmp/ws",
		IsTrusted: true,
		GlobalProviders: []api.ProviderSummary{
			{Name: "anthropic", HasKey: true},
		},
	}, false)

	waitFor(t, func() bool {
		out := testutils.SurfaceText(b)

		return strings.Contains(out, "How should this workspace connect to models?") &&
			strings.Contains(out, "esc exit")
	}, "startup onboarding first step")

	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEscape})

	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("expected nil error on startup onboarding Esc exit, got: %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for app to exit on startup onboarding Esc")
	}
}

func waitFor(t *testing.T, condition func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", msg)
}

func startRun(t *testing.T, opts Options) (*controller.Controller, <-chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	ui := controller.New()
	t.Cleanup(ui.Close)
	errCh := make(chan error, 1)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := runWithStore(ctx, opts, ui)
		errCh <- err
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	return ui, errCh, cancel
}

func TestBuiltinSkillAutocomplete(t *testing.T) {
	st := testStore(t)

	st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetSkills,
		[]api.Skill{
			{Name: "tasksmith-customizations", Namespace: "system", Description: "Built-in customization guidance"},
		},
	))
	b := headless.New(100, 24)

	inst, err := trail.New(App.Props(AppProps{Controller: st}), trail.WithBackend(b))
	if err != nil {
		t.Fatal(err)
	}
	defer inst.Unmount()
	inst.Frame()

	for _, r := range "/" {
		inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: r, Text: string(r)})
		inst.Frame()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		inst.Frame()

		if strings.Contains(testutils.SurfaceText(b), "/tasksmith-customizations") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("built-in skill missing from autocomplete:\n%s", testutils.SurfaceText(b))
}

func TestAppStoreIsolation(t *testing.T) {
	st := testStore(t)

	first := controller.New()
	second := controller.New()
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)

	initialVersion := st.App.Get().Version
	initialTranscript := st.Transcript.Get()
	initialSlot := st.Slot.Get().Active

	a := testutils.NewApp(t, App.Props(AppProps{Controller: first}), 100, 40)
	b := testutils.NewApp(t, App.Props(AppProps{Controller: second}), 100, 40)

	state.SetHeaderMeta(first.App, "first-only", t.TempDir())
	first.AppendHeader(first.CurrentHeaderData())
	first.AppendNotice("notice for first app")

	out := a.Text()
	if !strings.Contains(out, "first-only") || !strings.Contains(out, "notice for first app") {
		t.Fatalf("first app did not render its header and notice:\n%s", out)
	}

	a.Type("/help")
	a.Press(key.Key{Code: key.KeyEnter})

	out = a.Text()
	if first.Slot.Get().Active == nil || !strings.Contains(out, "Available commands:") {
		t.Fatalf("/help did not open in the first app:\n%s", out)
	}

	secondOut := b.Text()
	if second.Slot.Get().Active != nil ||
		strings.Contains(secondOut, "Available commands:") ||
		strings.Contains(secondOut, "notice for first app") ||
		strings.Contains(secondOut, "first-only") {
		t.Fatalf("first app state appeared in the second app:\n%s", secondOut)
	}

	if st.Slot.Get().Active != initialSlot {
		t.Fatal("/help changed the unmounted store’s slot")
	}

	a.Press(key.Key{Code: key.KeyEscape})

	if first.Slot.Get().Active != nil || second.Transcript.Get().Items != nil {
		t.Fatal("slot dismissal did not stay in the first app")
	}

	if st.App.Get().Version != initialVersion ||
		!reflect.DeepEqual(st.Transcript.Get(), initialTranscript) ||
		st.Slot.Get().Active != initialSlot {
		t.Fatal("first app interaction changed the unmounted store")
	}
}

func TestOptionsValidate(t *testing.T) {
	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	tests := []struct {
		name    string
		opts    Options
		wantErr bool
	}{
		{
			name:    "nil client",
			opts:    Options{Client: nil, Workspace: "/tmp/ws"},
			wantErr: true,
		},
		{
			name:    "empty workspace",
			opts:    Options{Client: c, Workspace: ""},
			wantErr: true,
		},
		{
			name:    "whitespace workspace",
			opts:    Options{Client: c, Workspace: "   "},
			wantErr: true,
		},
		{
			name:    "valid options",
			opts:    Options{Client: c, Workspace: "/tmp/ws"},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.opts.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}

			if tt.wantErr && !errors.Is(err, ErrInvalidOptions) {
				t.Fatalf("expected error wrapping ErrInvalidOptions, got: %v", err)
			}
		})
	}

	// Verify Run also returns validation error
	if _, err := Run(context.Background(), Options{}); !errors.Is(err, ErrInvalidOptions) {
		t.Fatalf("Run() error = %v, want ErrInvalidOptions", err)
	}
}

func TestRunCtrlCDoublePressExits(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ui, errCh, _ := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil
	}, "initial frame render")

	if ui.App.Get().CtrlCPending {
		t.Fatal("expected CtrlCPending to be false initially")
	}

	// Send first Ctrl+C
	b.PostEvent(&backend.RawKeyEvent{
		Code: 'c', Mod: key.ModCtrl,
	})

	// Verify ui.GetApp().CtrlCPending becomes true and screen contains "Press Ctrl+C again to exit"
	waitFor(t, func() bool {
		return ui.App.Get().CtrlCPending &&
			strings.Contains(testutils.SurfaceText(b), "Press Ctrl+C again to exit")
	}, "CtrlCPending and screen update on first Ctrl+C")

	// Verify Run is still running
	select {
	case err := <-errCh:
		t.Fatalf("Run exited prematurely after single Ctrl+C: %v", err)
	default:
	}

	// Send second Ctrl+C
	b.PostEvent(&backend.RawKeyEvent{
		Code: 'c', Mod: key.ModCtrl,
	})

	// Verify Run exits cleanly with nil error
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("expected nil error on double Ctrl+C exit, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to exit after second Ctrl+C")
	}
}

func TestRunCtrlCDisarmedByOtherKey(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ui, errCh, _ := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil
	}, "initial frame render")

	// 1. Send first Ctrl+C
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.CtrlC,
	})

	waitFor(t, func() bool {
		return ui.App.Get().CtrlCPending
	}, "CtrlCPending to become true")

	// 2. Send 'a'
	b.PostEvent(&backend.RawKeyEvent{
		Code: 'a', Text: "a",
	})

	waitFor(t, func() bool {
		return !ui.App.Get().CtrlCPending &&
			!strings.Contains(testutils.SurfaceText(b), "Press Ctrl+C again to exit")
	}, "CtrlCPending to be disarmed by other key")

	// 3. Send third Ctrl+C (only re-arms)
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.CtrlC,
	})

	waitFor(t, func() bool {
		return ui.App.Get().CtrlCPending &&
			strings.Contains(testutils.SurfaceText(b), "Press Ctrl+C again to exit")
	}, "CtrlCPending to re-arm")

	// Verify Run is still running
	select {
	case err := <-errCh:
		t.Fatalf("Run exited prematurely after third Ctrl+C: %v", err)
	default:
	}

	// 4. Send fourth Ctrl+C (exits)
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.CtrlC,
	})

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("expected nil error on fourth Ctrl+C exit, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to exit after fourth Ctrl+C")
	}

	if active := ui.Session.Get().Session; active != nil {
		t.Errorf("expected nil ui.GetSession().Session on draft REPL exit, got %+v", active)
	}
}

func TestRunContextCanceled(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	_, errCh, cancel := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil
	}, "initial frame render")

	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("expected nil error on context cancel, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to exit after context cancel")
	}
}

func TestRunWithCWD(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	if c.CWD() != "" {
		t.Fatalf("expected client CWD to be empty, got: %q", c.CWD())
	}

	opts := Options{
		Client:    c,
		Workspace: "/tmp/custom-ws",
		Backend:   b,
	}

	_, errCh, cancel := startRun(t, opts)

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil
	}, "initial frame render")

	cancel()

	if err := <-errCh; err != nil {
		t.Fatalf("Run after cancellation: %v", err)
	}
}

func TestRunStartupHeader(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	opts := Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Version:   "0.2.0",
		Model:     "test-model",
		Backend:   b,
	}

	startRun(t, opts)

	// The startup banner is initially rendered live on the surface (not in static scrollback)
	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "TaskSmith v0.2.0") &&
			strings.Contains(testutils.SurfaceText(b), "default with default effort") &&
			strings.Contains(testutils.SurfaceText(b), "/tmp/ws")
	}, "live startup banner on screen surface")

	if b.InsertedAboveCount() != 0 {
		t.Fatalf("expected 0 scrollback buffers while transcript is clean, got %d", b.InsertedAboveCount())
	}

	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), state.DefaultHint)
	}, "default hint on status line")
}

func TestRunStartupNoticesRenderAsWarnings(t *testing.T) {
	b := headless.New(200, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	opts := Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Version:   "0.2.0",
		Backend:   b,
		StartupNotices: []string{
			"Daemon version v0.0.1 differs from TaskSmith v0.0.3.\n" +
				"Restart the daemon when it is safe to update it: run `tasksmith daemon stop` or press r " +
				"in /daemon.",
		},
	}

	startRun(t, opts)

	waitFor(t, func() bool {
		frame := testutils.SurfaceText(b)

		return strings.Contains(frame, "Daemon version v0.0.1 differs from TaskSmith v0.0.3.") &&
			strings.Contains(frame, "Restart the daemon when it is safe to update it:") &&
			strings.Contains(frame, "tasksmith daemon stop")
	}, "startup skew warning notice on screen")
}

func TestRunShiftTabCyclesPermissionMode(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	opts := Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Version:   "0.1.0",
		Model:     "test-model",
		Backend:   b,
	}

	ui, _, _ := startRun(t, opts)

	waitFor(t, func() bool {
		frame := testutils.SurfaceText(b)
		return strings.Contains(frame, ">") && strings.Contains(frame, "[default]")
	}, "initial composer render with default mode")

	if ui.Session.Get().Config.Mode != api.ModeDefault {
		t.Fatalf("expected ModeDefault initially, got %q", ui.Session.Get().Config.Mode)
	}

	// Press Shift+Tab -> cycles to accept_edits
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.KeyTab, Mod: key.ModShift,
	})

	waitFor(t, func() bool {
		return ui.Session.Get().Config.Mode == api.ModeAcceptEdits &&
			strings.Contains(testutils.SurfaceText(b), "[accept edits]")
	}, "status line to show accept edits mode")

	// Press Shift+Tab again -> cycles to plan
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.KeyTab, Mod: key.ModShift,
	})

	waitFor(t, func() bool {
		return ui.Session.Get().Config.Mode == api.ModePlan &&
			strings.Contains(testutils.SurfaceText(b), "[plan]")
	}, "status line to show plan mode")
}

func TestRunSubmitPromptAndActiveStream(t *testing.T) {
	b := headless.New(80, 24)
	c, st := startTestUnixDaemon(t)

	opts := Options{
		Client:    c,
		Workspace: "/workspace/project",
		Version:   "0.1.0",
		Model:     "claude-sonnet-4-6",
		Backend:   b,
	}

	ui, _, _ := startRun(t, opts)

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil && strings.Contains(testutils.SurfaceText(b), ">")
	}, "initial composer render")

	// Type "Hello Tasksmith" into Composer
	for _, ch := range "Hello Tasksmith" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}

	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "Hello Tasksmith")
	}, "typed text in composer")

	// Press Enter
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.KeyEnter,
	})

	// Composer should clear, pending user message should appear in ActiveStream,
	// hint should become "streaming • esc to cancel", and message sent to daemon
	waitFor(t, func() bool {
		st.mu.Lock()
		sentCount := len(st.sent)
		st.mu.Unlock()
		txt := testutils.SurfaceText(b)

		return sentCount > 0 &&
			strings.Contains(txt, "Hello Tasksmith") &&
			(strings.Contains(txt, "Thinking...") || strings.Contains(txt, "streaming • esc to cancel"))
	}, "active stream prompt submission and hint")

	// Verify client-supplied message ID was generated (UUIDv7)
	st.mu.Lock()
	if len(st.sent) == 0 {
		st.mu.Unlock()
		t.Fatal("expected message to be sent")
	}
	sentReq := st.sent[0]
	st.mu.Unlock()

	if sentReq.ID == "" {
		t.Fatal("expected client-generated UUIDv7 ID on SendRequest, got empty")
	}

	if sentReq.Content != "Hello Tasksmith" {
		t.Fatalf("expected SendRequest content 'Hello Tasksmith', got %q", sentReq.Content)
	}

	// Press Escape to cancel
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.KeyEscape,
	})

	waitFor(t, func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()

		return len(st.cancels) > 0
	}, "cancel request delivered to daemon")

	waitFor(t, func() bool {
		txt := testutils.SurfaceText(b)

		return !ui.FlushStreamSnapshot().Streaming &&
			!strings.Contains(txt, "Thinking...") &&
			!strings.Contains(txt, "streaming • esc to cancel") &&
			strings.Contains(txt, state.DefaultHint)
	}, "UI state reset on cancel")
}

func TestRunSlashCommandModeAndExit(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ui, errCh, _ := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil && strings.Contains(testutils.SurfaceText(b), ">")
	}, "initial composer render")

	// Type "/mode auto"
	for _, ch := range "/mode auto" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	waitFor(t, func() bool {
		return ui.Session.Get().Config.Mode == api.ModeAuto
	}, "mode to switch to auto")

	// Type "/exit"
	for _, ch := range "/exit" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("expected nil error on /exit, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Run to exit after /exit")
	}
}

func TestAppSlashCommandHelpAndEscapeRestoresComposerFocus(t *testing.T) {
	b := headless.New(80, 24)

	c, err := client.New("/tmp/mock.sock")
	if err != nil {
		t.Fatalf("failed to create client: %v", err)
	}

	ui, _, _ := startRun(t, Options{
		Client:    c,
		Workspace: "/tmp/ws",
		Backend:   b,
	})

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil && strings.Contains(testutils.SurfaceText(b), ">")
	}, "initial composer render")

	ui.Workspace.Update(
		kites.Bind(
			(*state.WorkspaceState).SetCommands,
			[]api.Command{{Name: "help", Description: "workspace override"}},
		),
	)
	t.Cleanup(func() { ui.Workspace.Update(kites.Bind((*state.WorkspaceState).SetCommands, nil)) })

	// 1. Type "/help" and press Enter
	for _, ch := range "/help" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	waitFor(t, func() bool {
		txt := testutils.SurfaceText(b)

		return ui.Slot.Get().Active != nil &&
			strings.Contains(txt, "Available commands:") &&
			strings.Contains(txt, "Filter:")
	}, "help picker to open in slot")

	// 2. Press Esc while /help picker is open
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEscape})

	waitFor(t, func() bool {
		txt := testutils.AllText(b)

		return ui.Slot.Get().Active == nil &&
			strings.Contains(txt, "Exited /help command") &&
			strings.Contains(testutils.SurfaceText(b), ">")
	}, "help picker to close and exit notice to appear")

	// 3. Immediately type "/mode" and press Enter
	for _, ch := range "/mode" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	waitFor(t, func() bool {
		txt := testutils.SurfaceText(b)

		return ui.Slot.Get().Active != nil &&
			strings.Contains(txt, "Select permission mode:")
	}, "mode picker to open in slot")

	// 4. Press Esc on /mode picker
	b.PostEvent(&backend.RawKeyEvent{Code: key.KeyEscape})

	waitFor(t, func() bool {
		txt := testutils.AllText(b)

		return ui.Slot.Get().Active == nil &&
			strings.Contains(txt, "Exited /mode command") &&
			strings.Contains(testutils.SurfaceText(b), ">")
	}, "mode picker to close and exit notice to appear")

	// 5. Verify Composer can be typed into again
	for _, ch := range "echo test" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "echo test")
	}, "typed text in composer after mode picker closed")

	// 5. Verify Composer can be typed into again
	for _, ch := range "echo test" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	waitFor(t, func() bool {
		return strings.Contains(testutils.SurfaceText(b), "echo test")
	}, "typed text in composer after mode picker closed")
}

func TestRunResumeSessionHeaderIsItem0(t *testing.T) {
	b := headless.New(80, 24)
	c, st := startTestUnixDaemon(t)

	sess, err := c.CreateSession(t.Context(), api.CreateSessionRequest{
		Config: api.SessionConfig{
			Model: "test-model-42",
		},
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	st.mu.Lock()
	st.history[sess.ID] = []api.Message{
		{
			ID:   "msg-1",
			Role: api.RoleUser,
			Content: []api.Block{
				{Type: api.BlockText, Text: "Initial question"},
			},
		},
		{
			ID:   "msg-2",
			Role: api.RoleAssistant,
			Content: []api.Block{
				{Type: api.BlockText, Text: "Initial answer"},
			},
		},
	}
	st.mu.Unlock()

	opts := Options{
		Client:    c,
		Workspace: "/workspace/project",
		Version:   "0.1.0",
		SessionID: sess.ID,
		Backend:   b,
	}

	ui, _, _ := startRun(t, opts)

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil && strings.Contains(testutils.SurfaceText(b), ">")
	}, "initial composer render")

	waitFor(t, func() bool {
		items := ui.Transcript.Get().Items
		return len(items) >= 3
	}, "transcript to load header and timeline entries")

	items := ui.Transcript.Get().Items
	if items[0].Kind != state.TranscriptKindHeader {
		t.Fatalf("expected items[0] to be header, got %s", items[0].Kind)
	}

	if items[1].Kind != state.TranscriptKindMessage {
		t.Fatalf("expected items[1] to be message, got %s", items[1].Kind)
	}

	if items[2].Kind != state.TranscriptKindMessage {
		t.Fatalf("expected items[2] to be message, got %s", items[2].Kind)
	}

	if active := ui.Session.Get().Session; active == nil || active.ID != sess.ID {
		t.Errorf("expected ui.GetSession().Session.ID = %q, got %+v", sess.ID, active)
	}
}

func TestRunClearReprintHeader(t *testing.T) {
	b := headless.New(80, 24)
	c, _ := startTestUnixDaemon(t)

	opts := Options{
		Client:    c,
		Workspace: "/workspace/clear-repl",
		Version:   "0.1.0",
		Backend:   b,
	}

	ui, _, _ := startRun(t, opts)

	waitFor(t, func() bool {
		return b.LastFrame().Surface != nil && strings.Contains(testutils.SurfaceText(b), ">")
	}, "initial composer render")

	// Wait for initial header to be printed into InsertedAbove
	waitFor(t, func() bool {
		return strings.Contains(testutils.AllText(b), "TaskSmith v0.1.0")
	}, "initial header in InsertedAbove")

	// Append a notice to make transcript dirty
	ui.AppendNotice("old notice that must be cleared")

	waitFor(t, func() bool {
		return strings.Contains(testutils.AllText(b), "old notice that must be cleared")
	}, "dirty notice in InsertedAbove")

	// Type /clear in draft mode: clears draft items from surface without calling Clear()
	for _, ch := range "/clear" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.KeyEnter,
	})

	waitFor(t, func() bool {
		return !strings.Contains(testutils.SurfaceText(b), "old notice that must be cleared") &&
			strings.Contains(testutils.SurfaceText(b), "TaskSmith v0.1.0")
	}, "draft notice cleared from surface")

	// Now test frozen mode: freeze transcript, append notice, and /clear should wipe backend
	ui.FreezeTranscript()
	ui.AppendNotice("frozen notice to be cleared")

	waitFor(t, func() bool {
		return strings.Contains(testutils.AllText(b), "frozen notice to be cleared")
	}, "frozen notice in scrollback")

	for _, ch := range "/clear" {
		b.PostEvent(&backend.RawKeyEvent{
			Code: ch, Text: string(ch),
		})
	}
	b.PostEvent(&backend.RawKeyEvent{
		Code: key.KeyEnter,
	})

	// Wait for /clear to execute in frozen mode, clearing backend and reprinting Header
	waitFor(t, func() bool {
		return testutils.ClearCount(b) >= 1 && strings.Contains(testutils.AllText(b), "TaskSmith v0.1.0")
	}, "Clear() called and header reprinted")

	txt := testutils.AllText(b)
	if !strings.Contains(txt, "TaskSmith v0.1.0") {
		t.Fatalf("expected header to be reprinted after /clear, got:\n%s", txt)
	}

	if strings.Contains(txt, "frozen notice to be cleared") {
		t.Fatalf("expected frozen notice to be cleared from scrollback, got:\n%s", txt)
	}
}

func TestStatusLineCommandDoesNotCorruptLayoutOrSegments(t *testing.T) {
	st := testStore(t)

	coretestutils.SetupXDG(t, "tasksmith")
	theme.SetClient(theme.ClientCLI)

	st.SetSession(&api.Session{
		ID:      "sess-1",
		Context: api.ContextState{UsedTokens: 99400, MaxTokens: 262100},
	})
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "Qwen3.8 Flash Next oQ4e-mtp",
		Thinking: "medium",
	}))
	st.SetMode(api.ModeAuto)
	st.Session.Update(kites.Bind((*state.SessionState).SetUsage, api.SessionUsage{
		SessionID: "sess-1",
		Totals: api.UsageGroup{
			Calls:         10,
			UnpricedCalls: 10,
			Tokens: api.UsageTokens{
				Input:  42_700_000,
				Output: 329_200,
			},
		},
	}))

	app := testutils.NewApp(t, App.Props(AppProps{Controller: st, StatusLine: state.NewStatusLine()}), 100, 30)

	checkRows := func(text string, hintVisible bool) {
		t.Helper()

		lines := testutils.TrimmedLines(strings.TrimSpace(text))
		if len(lines) < 2 {
			t.Fatalf("expected two status rows, got:\n%s", text)
		}

		top, bottom := lines[len(lines)-2], lines[len(lines)-1]
		if strings.Contains(top, state.DefaultHint) != hintVisible ||
			!strings.Contains(top, "[auto]  Qwen3.8 Flash Next oQ4e-mtp  medium") {
			t.Fatalf("unexpected status header: %q\n%s", top, text)
		}

		if !strings.HasPrefix(bottom, "Context 99.4k/262.1k (37%)") ||
			!strings.HasSuffix(bottom, "Cost ≥ $0.00 · Tokens ↑42.7M ↓329.2k") {
			t.Fatalf("unexpected status metrics: %q\n%s", bottom, text)
		}
	}
	checkRows(app.Text(), true)

	// Type /statusline and press Enter. Wait until the /statusline query itself
	// has settled (no /stats sibling from earlier /stat prefix results), then
	// submit, retrying Enter once if an async frame transition still swallowed it.
	editorOpen := func(text string) bool {
		return strings.Contains(text, "Status line configuration")
	}

	for _, ch := range "/statusline" {
		app.Press(key.Key{Code: ch, Text: string(ch)})
	}
	app.WaitFor(func(text string) bool {
		return strings.Contains(text, "Configure the REPL status line segments") &&
			!strings.Contains(text, "/stats")
	})
	app.Press(key.Key{Code: key.KeyEnter})

	if !strings.Contains(app.WaitUntil(editorOpen, 500*time.Millisecond), "Status line configuration") {
		app.Press(key.Key{Code: key.KeyEnter})
	}

	after := app.WaitUntil(editorOpen, testutils.DefaultWaitTimeout)
	if !strings.Contains(after, "Status line configuration") {
		t.Fatalf("expected /statusline editor to open, got:\n%s", after)
	}
	checkRows(after, false)

	// Press Esc to exit the editor
	app.Press(key.Key{Code: key.KeyEscape})

	afterEsc := app.Text()
	if strings.Contains(afterEsc, "Status line configuration") {
		t.Fatalf("expected /statusline editor to close on Esc, got:\n%s", afterEsc)
	}
	checkRows(afterEsc, true)
}

func TestFullscreenPlacesSlotAboveComposer(t *testing.T) {
	enqueueMarker := func(st *controller.Controller) {
		st.Slot.Update(func(s *state.SlotState) {
			s.Enqueue(state.SlotItem{
				Kind: state.SlotKindQuestion,
				Data: api.QuestionRequest{
					Title: "SLOT_MARKER",
					Questions: []api.Question{{
						Type:        "text",
						Question:    "Pick",
						Description: "Test",
					}},
				},
			})
		})
	}

	t.Run("fullscreen renders slot above composer", func(t *testing.T) {
		st := testStore(t)
		enqueueMarker(st)

		app := testutils.NewApp(t, App.Props(AppProps{Controller: st, Fullscreen: true}), 100, 30)
		out := app.Text()

		slotIdx := strings.Index(out, "SLOT_MARKER")

		statusIdx := strings.Index(out, "[default]")
		if slotIdx < 0 || statusIdx < 0 || slotIdx >= statusIdx {
			t.Fatalf("expected SLOT_MARKER above status line in fullscreen:\n%s", out)
		}
	})

	t.Run("inline renders slot below transcript above status", func(t *testing.T) {
		st := testStore(t)
		enqueueMarker(st)

		app := testutils.NewApp(t, App.Props(AppProps{Controller: st}), 100, 30)
		out := app.Text()

		slotIdx := strings.Index(out, "SLOT_MARKER")

		statusIdx := strings.Index(out, "[default]")
		if slotIdx < 0 || statusIdx < 0 || slotIdx >= statusIdx {
			t.Fatalf("expected SLOT_MARKER above status line in inline:\n%s", out)
		}
	})
}

type mouseModeBackend struct {
	*headless.Backend
	modes []backend.MouseSupport
}

func (b *mouseModeBackend) SetMouseMode(mode backend.MouseSupport) {
	b.modes = append(b.modes, mode)
}

func TestFullscreenEnablesMouseTracking(t *testing.T) {
	st := testStore(t)
	sl := state.NewStatusLine()
	b := &mouseModeBackend{Backend: headless.New(80, 24)}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := runFullscreen(ctx, Options{Backend: b}, st, sl); err != nil {
		t.Fatalf("runFullscreen: %v", err)
	}

	if len(b.modes) == 0 || b.modes[len(b.modes)-1] != backend.MouseSupportTrack {
		t.Fatalf("expected MouseSupportTrack to be configured, got %v", b.modes)
	}
}

func TestAppCtrlCCopiesSelectionWithoutExiting(t *testing.T) {
	st := testStore(t)
	st.AppendNotice("Selectable notice text")

	clip := clipboard.NewMemory(clipboard.AllFormats)
	b := headless.New(80, 24)
	app := term.New(b, term.WithClipboard(clip))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	exited := false
	root.Render(App.Props(AppProps{
		Controller: st,
		Fullscreen: true,
		OnExit:     func() { exited = true },
	}))
	env.Flush()

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		return strings.Contains(env.DumpText(), "Selectable notice text")
	}) {
		t.Fatalf("notice not rendered:\n%s", env.DumpText())
	}

	// Populate a non-collapsed document selection directly and press Ctrl+C.
	doc := app.Document()
	if err := doc.Selection().SelectAllChildren(doc.Body()); err != nil {
		t.Fatalf("SelectAllChildren: %v", err)
	}

	env.SendKey(key.Key{Code: 'c', Mod: key.ModCtrl})
	env.Flush()

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		return strings.Contains(env.DumpText(), "to clipboard")
	}) {
		t.Fatalf("expected copy notice after Ctrl+C with selection:\n%s", env.DumpText())
	}

	if exited {
		t.Fatal("expected Ctrl+C with active selection not to exit")
	}

	if st.App.Get().IsCtrlCPending() {
		t.Fatal("expected Ctrl+C with active selection not to arm CtrlCPending")
	}

	// Clearing selection restores normal Ctrl+C exit confirmation behavior.
	doc.Selection().Empty()
	env.SendKey(key.Key{Code: 'c', Mod: key.ModCtrl})
	env.Flush()

	if !st.App.Get().IsCtrlCPending() {
		t.Fatal("expected Ctrl+C without selection to arm CtrlCPending")
	}
}

func testStore(t testing.TB) *controller.Controller {
	t.Helper()
	st := controller.New()
	t.Cleanup(st.Close)

	return st
}
