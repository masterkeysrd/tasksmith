package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func TestPermissionPromptRendering(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "req-1",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		Action:        api.ActionExec,
		Safety:        api.SafetyOutside,
		Target:        "git status",
		Summary:       "Execute git status",
		Diff:          "--- old\n+++ new\n@@ -1 +1 @@\n-old\n+new\n",
		GrantPatterns: []string{"bash(git status *)", "bash(git *)"},
	}

	b := headless.New(80, 24)
	app := kx.FC("TestPromptApp", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
		})
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	out := testutils.SurfaceText(b)

	// Check title and subtitle
	if !strings.Contains(out, "Permission required") {
		t.Errorf("expected 'Permission required' in output, got:\n%s", out)
	}

	if !strings.Contains(out, "bash · git status") {
		t.Errorf("expected 'bash · git status' subtitle in output, got:\n%s", out)
	}

	// Check unified diff
	if !strings.Contains(out, "old") || !strings.Contains(out, "new") {
		t.Errorf("expected Diff in output, got:\n%s", out)
	}

	// Check option rows
	if !strings.Contains(out, "Yes, allow once") {
		t.Errorf("expected 'Yes, allow once' in output, got:\n%s", out)
	}

	if !strings.Contains(out, "Always allow bash(git status *)") || !strings.Contains(out, "[session]") {
		t.Errorf("expected 'Always allow bash(git status *)' with [session] in output, got:\n%s", out)
	}

	if !strings.Contains(out, "Always allow bash(git *)") {
		t.Errorf("expected 'Always allow bash(git *)' in output, got:\n%s", out)
	}

	if !strings.Contains(out, "No, deny") {
		t.Errorf("expected 'No, deny' in output, got:\n%s", out)
	}

	// Check KeyboardHint
	if !strings.Contains(out, "Keyboard:") || !strings.Contains(out, "↑/↓ Navigate") ||
		!strings.Contains(out, "tab Scope") {
		t.Errorf("expected KeyboardHint in output, got:\n%s", out)
	}
}

func TestPermissionPromptTabScopeCycle(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "req-1",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		GrantPatterns: []string{"bash(go *)"},
	}

	b := headless.New(80, 24)
	app := kx.FC("TestPromptApp", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
		})
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	// Initial scope: session
	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "[session]") {
		t.Errorf("expected [session] initially, got:\n%s", out)
	}

	// Press Tab -> project
	inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyTab})
	inst.Frame()

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "[project]") {
		t.Errorf("expected [project] after first Tab, got:\n%s", out)
	}

	// Press Tab -> global
	inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyTab})
	inst.Frame()

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "[global]") {
		t.Errorf("expected [global] after second Tab, got:\n%s", out)
	}

	// Press Tab -> session
	inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyTab})
	inst.Frame()

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "[session]") {
		t.Errorf("expected [session] after third Tab, got:\n%s", out)
	}
}

func TestPermissionPromptKeyShortcuts(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "req-1",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		GrantPatterns: []string{"bash(go *)"},
	}

	// 1. Press 'y' -> DecisionAllowOnce
	var dec1 api.PermissionDecision
	b := headless.New(80, 24)
	app1 := kx.FC("App1", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec1 = dec
			},
		})
	})
	inst1, _ := trail.New(controller.Provider(st, app1()), trail.WithBackend(b))
	inst1.Frame()
	inst1.App().ProcessRawEvent(&backend.RawKeyEvent{Code: 'y', Text: "y"})

	if dec1.Kind != api.DecisionAllowOnce {
		t.Errorf("expected DecisionAllowOnce on 'y', got %v", dec1)
	}
	inst1.Unmount()

	// 2. Cycle to project scope, press 'a' -> DecisionAllowSession with scope project
	var dec2 api.PermissionDecision
	b2 := headless.New(80, 24)
	app2 := kx.FC("App2", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec2 = dec
			},
		})
	})
	inst2, _ := trail.New(controller.Provider(st, app2()), trail.WithBackend(b2))
	inst2.Frame()
	// Tab to project
	inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyTab})
	inst2.Frame()
	inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: 'a', Text: "a"})
	inst2.Frame()

	if dec2.Kind != "" {
		t.Fatal("shortcut granted a rule before inspection")
	}
	inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	if dec2.Kind != api.DecisionAllowSession || dec2.GrantPattern != "bash(go *)" || dec2.Scope != api.ScopeProject {
		t.Errorf("expected DecisionAllowSession with scope project on 'a', got %+v", dec2)
	}
	inst2.Unmount()

	// 3. Press 'n' -> DecisionReject
	var dec3 api.PermissionDecision
	b3 := headless.New(80, 24)
	app3 := kx.FC("App3", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec3 = dec
			},
		})
	})
	inst3, _ := trail.New(controller.Provider(st, app3()), trail.WithBackend(b3))
	inst3.Frame()
	inst3.App().ProcessRawEvent(&backend.RawKeyEvent{Code: 'n', Text: "n"})

	if dec3.Kind != api.DecisionReject {
		t.Errorf("expected DecisionReject on 'n', got %v", dec3)
	}
	inst3.Unmount()
}

func TestPermissionPromptAcceptEditsKeys(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "write",
		ToolName:      "write",
		Action:        api.ActionWrite,
		Safety:        api.SafetySafe,
		GrantPatterns: []string{"write(*)"},
	}
	e := key.Key{Code: 'e', Text: "e"}
	down := key.Key{Code: key.KeyDown}

	enter := key.Key{Code: key.KeyEnter}
	for _, tt := range []struct {
		name    string
		enabled bool
		keys    []key.Key
		want    int
	}{
		{"shortcut", true, []key.Key{e}, 1},
		{"navigate and confirm", true, []key.Key{down, down, enter}, 1},
		{"shared prompt without callback", false, []key.Key{e}, 0},
		{"feedback input", true, []key.Key{{Code: 'r', Text: "r"}, e, {Code: key.KeyEscape}}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var accepted, decisions int

			props := PermissionPromptProps{
				Request:    req,
				OnDecision: func(api.PermissionRequest, api.PermissionDecision) { decisions++ },
			}
			if tt.enabled {
				props.OnAcceptEdits = func(got api.PermissionRequest) {
					if got.ID != req.ID {
						t.Errorf("requested approval for %q, want %q", got.ID, req.ID)
					}
					accepted++
				}
			}

			app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(props)), 100, 24)
			if out := app.Text(); strings.Contains(out, "Yes, and switch to accept_edits") != tt.enabled {
				t.Errorf("want accept edits option present=%t, got:\n%s", tt.enabled, out)
			}

			for _, k := range tt.keys {
				app.Press(k)
			}

			if accepted != tt.want || decisions != 0 {
				t.Errorf(
					"accept edits called %d times (want %d), regular decision called %d times",
					accepted,
					tt.want,
					decisions,
				)
			}
		})
	}
}

func TestPermissionPromptNavigationAndEnter(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "req-1",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		GrantPatterns: []string{"bash(git status *)", "bash(git *)"},
	}

	// 1. Navigate down to second pattern row and press Enter
	var dec1 api.PermissionDecision
	b := headless.New(80, 24)
	app1 := kx.FC("App1", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec1 = dec
			},
		})
	})
	inst1, _ := trail.New(controller.Provider(st, app1()), trail.WithBackend(b))
	inst1.Frame()

	// Down from row 0 to row 1 (pattern 1)
	inst1.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyDown})
	inst1.Frame()
	// Down from row 1 to row 2 (pattern 2: bash(git *))
	inst1.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyDown})
	inst1.Frame()
	// Press Enter
	inst1.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	if dec1.Kind != api.DecisionAllowSession || dec1.GrantPattern != "bash(git *)" || dec1.Scope != api.ScopeSession {
		t.Errorf("expected pattern 2 selected via Enter, got %+v", dec1)
	}
	inst1.Unmount()

	// 2. Navigate down to Deny row and press Enter
	var dec2 api.PermissionDecision
	b2 := headless.New(80, 24)
	app2 := kx.FC("App2", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec2 = dec
			},
		})
	})
	inst2, _ := trail.New(controller.Provider(st, app2()), trail.WithBackend(b2))
	inst2.Frame()

	// Down 3 times to Deny row (row 3)
	for range 3 {
		inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyDown})
		inst2.Frame()
	}
	// Up 1 time and Down 1 time to test Up navigation
	inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyUp})
	inst2.Frame()
	inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyDown})
	inst2.Frame()
	inst2.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyEnter})

	if dec2.Kind != api.DecisionReject {
		t.Errorf("expected DecisionReject on Deny row Enter, got %+v", dec2)
	}
	inst2.Unmount()
}

func TestPermissionPromptFeedbackMode(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "req-1",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		GrantPatterns: []string{"bash(go *)"},
	}

	b := headless.New(80, 24)
	app := kx.FC("App", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
		})
	})
	inst, _ := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	inst.Frame()

	// Initially feedback mode is closed
	if strings.Contains(testutils.SurfaceText(b), "Feedback:") {
		t.Errorf("did not expect Feedback: input initially")
	}

	// Press 'r' -> opens feedback mode
	inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: 'r', Text: "r"})
	inst.Frame()

	txt := testutils.SurfaceText(b)
	if !strings.Contains(txt, "Feedback:") {
		t.Errorf("expected Feedback: input on surface after 'r', got:\n%s", txt)
	}

	if !strings.Contains(txt, "enter Submit") || !strings.Contains(txt, "esc Cancel") {
		t.Errorf("expected feedback KeyboardHint on surface, got:\n%s", txt)
	}

	// Press Escape -> exits feedback mode
	inst.App().ProcessRawEvent(&backend.RawKeyEvent{Code: key.KeyEscape})
	inst.Frame()

	txt = testutils.SurfaceText(b)
	if strings.Contains(txt, "Feedback:") {
		t.Errorf("expected Feedback: input to be dismissed after Escape, got:\n%s", txt)
	}

	if !strings.Contains(txt, "↑/↓ Navigate") {
		t.Errorf("expected standard KeyboardHint restored after Escape, got:\n%s", txt)
	}
}

func TestPermissionPromptUnsandboxedDescriptionAndWarningOrder(t *testing.T) {
	st := testStore(t)
	description := "Run the full Go verification gate"
	command := strings.Repeat("go test ./... && ", 8) + "golangci-lint run ./..."
	req := api.PermissionRequest{
		ID:            "req-unsandboxed",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		Action:        api.ActionExec,
		Target:        command,
		Summary:       "Run UNSANDBOXED on host: " + description,
		Unsandboxed:   true,
		GrantPatterns: []string{"bash_unsandboxed(go test *)"},
	}

	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: req,
	})), 120, 30)
	out := app.Text()

	titleIndex := strings.Index(out, "Permission required")
	descriptionIndex := strings.Index(out, description)
	commandIndex := strings.Index(out, "bash · go test ./...")

	warningIndex := strings.Index(out, "󰀦 UNSANDBOXED")
	if titleIndex < 0 || descriptionIndex < 0 || commandIndex < 0 || warningIndex < 0 {
		t.Fatalf("missing permission details:\n%s", out)
	}

	if titleIndex >= descriptionIndex || descriptionIndex >= commandIndex || commandIndex >= warningIndex {
		t.Fatalf("permission details are out of order:\n%s", out)
	}

	if titleEnd := titleIndex + len("Permission required"); strings.Count(out[titleEnd:descriptionIndex], "\n") < 2 {
		t.Fatalf("missing blank line after title:\n%s", out)
	}

	if !strings.Contains(out[commandIndex:warningIndex], "…") {
		t.Fatalf("long command is not ellipsized at the card width:\n%s", out)
	}

	if strings.Contains(out, "Run UNSANDBOXED on host:") {
		t.Fatalf("transport warning leaked into the description:\n%s", out)
	}

	allowIndex := strings.Index(out, "Yes, allow once")
	keyboardIndex := strings.Index(out, "Keyboard:")

	if allowIndex < 0 || keyboardIndex < 0 {
		t.Fatalf("missing actions or keyboard footer:\n%s", out)
	}

	if warningIndex >= allowIndex {
		t.Fatalf("unsandboxed warning should appear above the actions:\n%s", out)
	}

	if allowIndex >= keyboardIndex {
		t.Fatalf("keyboard hint should remain the bottom footer:\n%s", out)
	}
}

func TestPermissionPromptFullCommandViewer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	command := "git -C " + home + "/Projects/tasksmith status && " +
		strings.Repeat("go test ./... && ", 8) + "cat <<'EOF'\nfull command body\nEOF"
	req := api.PermissionRequest{
		ToolName: "bash",
		Target:   command,
		Summary:  "Run the verification script",
	}
	app := testutils.NewApp(t, controller.Provider(testStore(t), PermissionPrompt.Props(PermissionPromptProps{
		Request: req,
	})), 100, 30)

	compact := app.Text()
	if strings.Contains(compact, "press p to view full command") {
		t.Fatalf("unexpected redundant press-p line:\n%s", compact)
	}

	if !strings.Contains(compact, "p View command") {
		t.Fatalf("missing full-command keyboard hint:\n%s", compact)
	}

	if strings.Contains(compact, home) || !strings.Contains(compact, "~/Projects/tasksmith") {
		t.Fatalf("compact command did not shorten the home path:\n%s", compact)
	}

	if strings.Contains(compact, "full command body") {
		t.Fatalf("full command leaked into compact permission prompt:\n%s", compact)
	}

	viewed := app.Type("p")
	for _, want := range []string{"Command preview", "go test ./...", "full command body", "Back to permission"} {
		if !strings.Contains(viewed, want) {
			t.Fatalf("missing %q in full-command viewer:\n%s", want, viewed)
		}
	}

	if strings.Contains(viewed, "Yes, allow once") {
		t.Fatalf("approval actions should be replaced by the viewer:\n%s", viewed)
	}

	returned := app.Type("p")
	if !strings.Contains(returned, "Permission required") || strings.Contains(returned, "Command preview") {
		t.Fatalf("pressing p did not return to permission prompt:\n%s", returned)
	}
}

func TestPermissionPromptUnsandboxedBadge(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:            "req-unsandboxed",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		Action:        api.ActionExec,
		Target:        "git commit -m release",
		Unsandboxed:   true,
		GrantPatterns: []string{"bash_unsandboxed(git commit *)"},
	}

	b := headless.New(100, 24)
	app := kx.FC("TestPromptApp", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
		})
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	out := testutils.SurfaceText(b)
	if !strings.Contains(out, "UNSANDBOXED") {
		t.Errorf("expected UNSANDBOXED badge in output, got:\n%s", out)
	}

	// A sandboxed request must not show the badge.
	req.Unsandboxed = false
	b2 := headless.New(100, 24)
	app2 := kx.FC("TestPromptApp2", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
		})
	})

	inst2, err := trail.New(controller.Provider(st, app2()), trail.WithBackend(b2))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst2.Unmount()
	inst2.Frame()

	if out2 := testutils.SurfaceText(b2); strings.Contains(out2, "UNSANDBOXED") {
		t.Errorf("did not expect UNSANDBOXED badge for sandboxed request, got:\n%s", out2)
	}
}

func TestPermissionPromptShowsExactGrant(t *testing.T) {
	st := testStore(t)

	pattern := "read(" + strings.Repeat("long-directory/", 8) + "specific-file)"
	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: api.PermissionRequest{GrantPatterns: []string{pattern}},
	})), 170, 24)
	app.Press(key.Key{Code: key.KeyDown})

	out := app.Press(key.Key{Code: key.KeyTab})
	if !strings.Contains(out, "Rule [project]") || !strings.Contains(out, pattern) {
		t.Fatalf("missing exact grant details:\n%s", out)
	}
}

func TestPermissionPromptRepeatHint(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:              "req-1",
		ToolCallID:      "call-1",
		ToolName:        "bash",
		Target:          "go test ./...",
		GrantPatterns:   []string{"bash(go test *)", "bash(go *)"},
		RepeatInSession: 2,
		SuggestedScope:  api.ScopeSession,
	}

	var got api.PermissionDecision

	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: req,
		OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
			got = dec
		},
	})), 120, 24)

	out := app.Text()
	if !strings.Contains(out, "Already allowed 2 times this session") ||
		!strings.Contains(out, "[session] scope") {
		t.Fatalf("missing repeat hint:\n%s", out)
	}

	app.Press(key.Key{Code: key.KeyEnter})

	if got.Kind != api.DecisionAllowOnce || got.GrantPattern != "" || got.Scope != "" {
		t.Fatalf("hint must not change the default action, got %+v", got)
	}
}

func TestPermissionPromptWithoutRepeatHint(t *testing.T) {
	st := testStore(t)

	for name, req := range map[string]api.PermissionRequest{
		"no repeat": {
			ToolName:      "bash",
			GrantPatterns: []string{"bash(go test *)"},
		},
		"no suggested scope": {
			ToolName:        "bash",
			GrantPatterns:   []string{"bash(go test *)"},
			RepeatInSession: 1,
		},
		"no pattern to choose": {
			ToolName:        "bash",
			RepeatInSession: 1,
			SuggestedScope:  api.ScopeSession,
		},
	} {
		t.Run(name, func(t *testing.T) {
			app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
				Request: req,
			})), 120, 24)

			if out := app.Text(); strings.Contains(out, "Already allowed") {
				t.Fatalf("unexpected repeat hint:\n%s", out)
			}
		})
	}
}

func TestPermissionPromptWithoutPatternsOffersNoStandingGrant(t *testing.T) {
	st := testStore(t)

	var got []api.PermissionDecision

	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: api.PermissionRequest{ToolName: "bash", Target: "FOO=1"},
		OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
			got = append(got, dec)
		},
	})), 120, 24)

	out := app.Text()
	if strings.Contains(out, "Always allow") || strings.Contains(out, "(*)") {
		t.Fatalf("a request without grant patterns must not offer a standing grant:\n%s", out)
	}

	app.Press(key.Key{Code: 'a', Text: "a"})

	if len(got) != 0 {
		t.Fatalf("'a' granted without a pattern: %+v", got)
	}
}

func TestCompactSingleLine(t *testing.T) {
	cases := []struct {
		input    string
		maxRunes int
		want     string
	}{
		{"hello\nworld", 0, "hello world"},
		{"  lots   of   \t  whitespace\n\n\r  ", 0, "lots of whitespace"},
		{"abcdefghij", 5, "abcd…"},
		{"abcdefghij", 10, "abcdefghij"},
		{"abcdefghij", 15, "abcdefghij"},
	}
	for _, tc := range cases {
		got := compactSingleLine(tc.input, tc.maxRunes)
		if got != tc.want {
			t.Errorf("compactSingleLine(%q, %d) = %q, want %q", tc.input, tc.maxRunes, got, tc.want)
		}
	}
}

func TestPermissionPromptMultilineTargetAndLongPattern(t *testing.T) {
	st := testStore(t)

	longPattern := "bash(git commit --amend -m \"very very long commit message that exceeds sixty " +
		"characters easily\" *)"
	multiLineTarget := "git commit --amend -m \"feat(daemon): add fsutils\n\nDetailed multiline body\n" +
		"with additional instructions\nand notes\""

	req := api.PermissionRequest{
		ID:            "req-multiline",
		ToolCallID:    "call-1",
		ToolName:      "bash",
		Action:        api.ActionWrite,
		Target:        multiLineTarget,
		GrantPatterns: []string{longPattern},
	}

	b := headless.New(120, 24)
	app := kx.FC("TestPromptApp", func(_ kx.NoProps) kx.Node {
		return PermissionPrompt.Props(PermissionPromptProps{
			Request: req,
		})
	})

	inst, err := trail.New(controller.Provider(st, app()), trail.WithBackend(b))
	if err != nil {
		t.Fatalf("trail.New: %v", err)
	}
	defer inst.Unmount()
	inst.Frame()

	out := testutils.SurfaceText(b)

	// Subtitle should contain a single-line target and let layout truncate it at the card edge.
	commandStart := strings.Index(out, "bash · git commit --amend")
	if commandStart < 0 {
		t.Fatalf("expected compacted target in surface output, got:\n%s", out)
	}

	commandLine := out[commandStart:]
	if lineEnd := strings.Index(commandLine, "\n"); lineEnd >= 0 {
		commandLine = commandLine[:lineEnd]
	}

	if !strings.Contains(commandLine, "…") {
		t.Errorf("expected layout ellipsis at the card edge, got:\n%s", commandLine)
	}

	if strings.Contains(out, "Detailed multiline body\n") {
		t.Errorf("expected no raw newlines in subtitle output, got:\n%s", out)
	}

	// Long pattern should be compacted to 60 runes with "…" in the option row label
	expectedPatternLabel := "Always allow " + compactSingleLine(longPattern, 60)
	if !strings.Contains(out, expectedPatternLabel) {
		t.Errorf("expected compacted pattern label %q in surface output, got:\n%s", expectedPatternLabel, out)
	}
}

func TestPermissionPromptFourPlusPartsCompactFallbackAndToggle(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{
		ID:         "req-4plus",
		ToolCallID: "call-4plus",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "go vet ./... && go test ./... && grep FAIL out | tee copy | wc -l",
		PerPart:    false,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go vet ./...", Covered: true},
			{ID: "p2", Command: "go test ./..."},
			{ID: "p3", Command: "grep FAIL out"},
			{ID: "p4", Command: "tee copy"},
			{ID: "p5", Command: "wc -l"},
		},
	}

	var got []api.PermissionDecision

	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: req,
		OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
			got = append(got, dec)
		},
	})), 110, 30)

	out := app.Text()

	for _, want := range []string{
		"Permission required",
		"4 commands need approval · 1 already allowed",
		"Yes, allow once",
		"No, deny",
		"v Commands",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in collapsed 4+ fallback:\n%s", want, out)
		}
	}

	for _, collapsed := range []string{
		"✓ go vet ./...",
		"• go test ./...",
		"Always allow",
	} {
		if strings.Contains(out, collapsed) {
			t.Errorf("unexpected %q while collapsed:\n%s", collapsed, out)
		}
	}

	// Pressing 'v' expands the full command breakdown.
	expanded := app.Press(key.Key{Code: 'v', Text: "v"})
	for _, want := range []string{
		"✓ go vet ./...  allowed",
		"• go test ./...",
		"• wc -l",
	} {
		if !strings.Contains(expanded, want) {
			t.Errorf("missing %q in expanded breakdown:\n%s", want, expanded)
		}
	}

	if strings.Contains(expanded, "covered by an existing rule") || strings.Contains(expanded, "needs approval") {
		t.Errorf("unexpected verbose breakdown labels:\n%s", expanded)
	}

	// Pressing 'v' again collapses it back.
	recollapsed := app.Press(key.Key{Code: 'v', Text: "v"})
	if strings.Contains(recollapsed, "✓ go vet ./...") {
		t.Fatalf("expected breakdown to collapse again:\n%s", recollapsed)
	}

	app.Press(key.Key{Code: 'y', Text: "y"})

	if len(got) != 1 || got[0].Kind != api.DecisionAllowOnce || len(got[0].Parts) != 0 {
		t.Fatalf("decisions = %+v, want one whole-command allow once", got)
	}
}

func TestPermissionPromptRendersReviewReasonOnSingleAndPartsCards(t *testing.T) {
	st := testStore(t)

	single := api.PermissionRequest{
		ID:           "req-reason",
		ToolCallID:   "call-reason",
		ToolName:     "bash",
		Action:       api.ActionExec,
		Safety:       api.SafetyOutside,
		Target:       "curl https://example.org",
		Summary:      "Fetch external resource",
		ReviewReason: "auto-review: below confidence threshold",
	}

	singleApp := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: single,
	})), 100, 24)

	if out := singleApp.Text(); !strings.Contains(out, "auto-review: below confidence threshold") {
		t.Fatalf("expected ReviewReason on single PermissionPrompt, got:\n%s", out)
	}

	parts := api.PermissionRequest{
		ID:           "req-parts-reason",
		ToolCallID:   "call-parts-reason",
		ToolName:     "bash",
		Action:       api.ActionExec,
		Target:       "go test ./... && git push origin main",
		PerPart:      true,
		ReviewReason: "auto-review: timed out",
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go test ./...", Covered: true},
			{
				ID:            "p2",
				Command:       "git push origin main",
				GrantPatterns: []string{"bash(git push *)"},
			},
		},
		GrantPatterns: []string{"bash(git push *)"},
	}

	partsApp := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: parts,
	})), 110, 30)

	if out := partsApp.Text(); !strings.Contains(out, "auto-review: timed out") {
		t.Fatalf("expected ReviewReason on PermissionPartsPrompt, got:\n%s", out)
	}
}

func TestPermissionPromptCommandPreviewAndPartsHighlight(t *testing.T) {
	st := testStore(t)
	scheme := theme.Get()

	assertTokenColor := func(t *testing.T, b *headless.Backend, rowMarker, token string, wantFg any) {
		t.Helper()

		frame := b.LastFrame().Surface
		if frame == nil {
			t.Fatal("expected rendered surface")
		}

		for y := 0; y < frame.Height; y++ {
			var row strings.Builder

			xByRune := make([]int, 0, frame.Width)
			for x := 0; x < frame.Width; x++ {
				ch := frame.CellAt(x, y).Content
				if ch == "" {
					ch = " "
				}

				row.WriteString(ch)

				for range []rune(ch) {
					xByRune = append(xByRune, x)
				}
			}

			line := row.String()
			if rowMarker != "" && !strings.Contains(line, rowMarker) {
				continue
			}

			if before, _, ok := strings.Cut(line, token); ok {
				x := xByRune[len([]rune(before))]
				if got := frame.CellAt(x, y).Fg; got != wantFg {
					t.Errorf(
						"row %q token %q (cell %q at x=%d) fg = %v, want %v",
						rowMarker,
						token,
						frame.CellAt(x, y).Content,
						x,
						got,
						wantFg,
					)
				}

				return
			}
		}

		t.Errorf("row %q token %q not found in surface:\n%s", rowMarker, token, testutils.SurfaceText(b))
	}

	req := api.PermissionRequest{
		ID:       "req-hl",
		ToolName: "bash",
		Action:   api.ActionExec,
		Target:   `git status && echo "hello"`,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: `git status`, Covered: true},
			{ID: "p2", Command: `echo "hello"`},
		},
	}

	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: req,
	})), 100, 24)

	// Expanded commands list (v) highlights both covered and uncovered bash commands.
	app.Press(key.Key{Code: 'v', Text: "v"})
	assertTokenColor(t, app.Backend, "✓ git", "git", scheme.Color.Syntax.Function)
	assertTokenColor(t, app.Backend, "• echo", `"hello"`, scheme.Color.Syntax.String)

	// Full command preview (p) highlights the shell command too.
	app.Type("p")
	assertTokenColor(t, app.Backend, "git status", "git", scheme.Color.Syntax.Function)
	assertTokenColor(t, app.Backend, "git status", `"hello"`, scheme.Color.Syntax.String)
}

func TestPermissionPromptBorderColorMatchesRisk(t *testing.T) {
	st := testStore(t)
	scheme := theme.Get()

	normalApp := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: api.PermissionRequest{
			ID:       "req-normal",
			ToolName: "bash",
			Action:   api.ActionExec,
			Target:   "go test ./...",
		},
	})), 100, 24)

	if got := normalApp.Backend.LastFrame().Surface.CellAt(0, 0).Fg; got != scheme.Color.Agent.Permission {
		t.Fatalf("normal permission border = %v, want %v", got, scheme.Color.Agent.Permission)
	}

	unsandboxedApp := testutils.NewApp(t, controller.Provider(st, PermissionPrompt.Props(PermissionPromptProps{
		Request: api.PermissionRequest{
			ID:          "req-unsandboxed",
			ToolName:    "bash",
			Action:      api.ActionExec,
			Target:      "git push",
			Unsandboxed: true,
		},
	})), 100, 24)

	if got := unsandboxedApp.Backend.LastFrame().Surface.CellAt(0, 0).Fg; got != scheme.Color.Border.Error {
		t.Fatalf("unsandboxed permission border = %v, want %v", got, scheme.Color.Border.Error)
	}

	if !strings.Contains(unsandboxedApp.Text(), "┃") || !strings.Contains(unsandboxedApp.Text(), "UNSANDBOXED") {
		t.Fatalf("expected thick error Alert callout for unsandboxed prompt:\n%s", unsandboxedApp.Text())
	}
}
