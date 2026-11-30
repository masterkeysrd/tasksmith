package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/backend"
	"github.com/masterkeysrd/kite/backend/mock"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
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

	b := mock.New(80, 24)
	app := kitex.FC("TestPromptApp", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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

	b := mock.New(80, 24)
	app := kitex.FC("TestPromptApp", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyTab}})
	inst.Frame()

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "[project]") {
		t.Errorf("expected [project] after first Tab, got:\n%s", out)
	}

	// Press Tab -> global
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyTab}})
	inst.Frame()

	out = testutils.SurfaceText(b)
	if !strings.Contains(out, "[global]") {
		t.Errorf("expected [global] after second Tab, got:\n%s", out)
	}

	// Press Tab -> session
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyTab}})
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
	b := mock.New(80, 24)
	app1 := kitex.FC("App1", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec1 = dec
			},
		})
	})
	inst1, _ := trail.New(controller.Provider(st, app1()), trail.WithBackend(b))
	inst1.Frame()
	inst1.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: 'y', Text: "y"}})

	if dec1.Kind != api.DecisionAllowOnce {
		t.Errorf("expected DecisionAllowOnce on 'y', got %v", dec1)
	}
	inst1.Unmount()

	// 2. Cycle to project scope, press 'a' -> DecisionAllowSession with scope project
	var dec2 api.PermissionDecision
	b2 := mock.New(80, 24)
	app2 := kitex.FC("App2", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec2 = dec
			},
		})
	})
	inst2, _ := trail.New(controller.Provider(st, app2()), trail.WithBackend(b2))
	inst2.Frame()
	// Tab to project
	inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyTab}})
	inst2.Frame()
	inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: 'a', Text: "a"}})
	inst2.Frame()

	if dec2.Kind != "" {
		t.Fatal("shortcut granted a rule before inspection")
	}
	inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyEnter}})

	if dec2.Kind != api.DecisionAllowSession || dec2.GrantPattern != "bash(go *)" || dec2.Scope != api.ScopeProject {
		t.Errorf("expected DecisionAllowSession with scope project on 'a', got %+v", dec2)
	}
	inst2.Unmount()

	// 3. Press 'n' -> DecisionReject
	var dec3 api.PermissionDecision
	b3 := mock.New(80, 24)
	app3 := kitex.FC("App3", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec3 = dec
			},
		})
	})
	inst3, _ := trail.New(controller.Provider(st, app3()), trail.WithBackend(b3))
	inst3.Frame()
	inst3.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: 'n', Text: "n"}})

	if dec3.Kind != api.DecisionReject {
		t.Errorf("expected DecisionReject on 'n', got %v", dec3)
	}
	inst3.Unmount()
}

func TestPermissionPromptAcceptEditsKeys(t *testing.T) {
	st := testStore(t)

	req := api.PermissionRequest{ID: "write", ToolName: "write", Action: api.ActionWrite, Safety: api.SafetySafe}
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

			app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt(props)), 100, 24)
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
	b := mock.New(80, 24)
	app1 := kitex.FC("App1", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
			Request: req,
			OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
				dec1 = dec
			},
		})
	})
	inst1, _ := trail.New(controller.Provider(st, app1()), trail.WithBackend(b))
	inst1.Frame()

	// Down from row 0 to row 1 (pattern 1)
	inst1.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyDown}})
	inst1.Frame()
	// Down from row 1 to row 2 (pattern 2: bash(git *))
	inst1.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyDown}})
	inst1.Frame()
	// Press Enter
	inst1.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyEnter}})

	if dec1.Kind != api.DecisionAllowSession || dec1.GrantPattern != "bash(git *)" || dec1.Scope != api.ScopeSession {
		t.Errorf("expected pattern 2 selected via Enter, got %+v", dec1)
	}
	inst1.Unmount()

	// 2. Navigate down to Deny row and press Enter
	var dec2 api.PermissionDecision
	b2 := mock.New(80, 24)
	app2 := kitex.FC("App2", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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
		inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyDown}})
		inst2.Frame()
	}
	// Up 1 time and Down 1 time to test Up navigation
	inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyUp}})
	inst2.Frame()
	inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyDown}})
	inst2.Frame()
	inst2.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyEnter}})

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

	b := mock.New(80, 24)
	app := kitex.FC("App", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: 'r', Text: "r"}})
	inst.Frame()

	txt := testutils.SurfaceText(b)
	if !strings.Contains(txt, "Feedback:") {
		t.Errorf("expected Feedback: input on surface after 'r', got:\n%s", txt)
	}

	if !strings.Contains(txt, "enter Submit") || !strings.Contains(txt, "esc Cancel") {
		t.Errorf("expected feedback KeyboardHint on surface, got:\n%s", txt)
	}

	// Press Escape -> exits feedback mode
	inst.Engine().ProcessRawEvent(&backend.RawKeyEvent{Key: key.Key{Code: key.KeyEscape}})
	inst.Frame()

	txt = testutils.SurfaceText(b)
	if strings.Contains(txt, "Feedback:") {
		t.Errorf("expected Feedback: input to be dismissed after Escape, got:\n%s", txt)
	}

	if !strings.Contains(txt, "↑/↓ Navigate") {
		t.Errorf("expected standard KeyboardHint restored after Escape, got:\n%s", txt)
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

	b := mock.New(100, 24)
	app := kitex.FC("TestPromptApp", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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
	b2 := mock.New(100, 24)
	app2 := kitex.FC("TestPromptApp2", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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
	app := testutils.NewApp(t, controller.Provider(st, PermissionPrompt(PermissionPromptProps{
		Request: api.PermissionRequest{GrantPatterns: []string{pattern}},
	})), 170, 24)
	app.Press(key.Key{Code: key.KeyDown})

	out := app.Press(key.Key{Code: key.KeyTab})
	if !strings.Contains(out, "Rule [project]") || !strings.Contains(out, pattern) {
		t.Fatalf("missing exact grant details:\n%s", out)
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

	b := mock.New(120, 24)
	app := kitex.FC("TestPromptApp", func(_ kitex.NoProps) kitex.Node {
		return PermissionPrompt(PermissionPromptProps{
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

	// Subtitle should contain compacted target (with newlines replaced by space) and truncated at 80 runes with "…"
	expectedTargetSub := compactSingleLine(multiLineTarget, 80)
	if !strings.Contains(out, expectedTargetSub) {
		t.Errorf("expected compacted target %q in surface output, got:\n%s", expectedTargetSub, out)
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
