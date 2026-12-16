package components

import (
	"reflect"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func perPartRequest() api.PermissionRequest {
	return api.PermissionRequest{
		ID:         "req-parts",
		ToolCallID: "call-parts",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "go test ./... && git push origin main && wc -l out.txt",
		PerPart:    true,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go test ./...", Covered: true},
			{
				ID:            "p2",
				Command:       "git push origin main",
				GrantPatterns: []string{"bash(git push *)", "bash(git *)"},
			},
			{ID: "p3", Command: "wc -l out.txt"},
		},
		GrantPatterns: []string{"bash(git push *)", "bash(git *)"},
	}
}

func threeUncoveredRequest() api.PermissionRequest {
	return api.PermissionRequest{
		ID:         "req-3",
		ToolCallID: "call-3",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "go vet ./... && go test ./... && git push origin main && wc -l out.txt",
		PerPart:    true,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go vet ./...", Covered: true},
			{
				ID:            "p2",
				Command:       "go test ./...",
				GrantPatterns: []string{"bash(go test *)", "bash(go *)"},
			},
			{
				ID:            "p3",
				Command:       "git push origin main",
				GrantPatterns: []string{"bash(git push *)", "bash(git *)"},
			},
			{
				ID:            "p4",
				Command:       "wc -l out.txt",
				GrantPatterns: []string{"bash(wc *)"},
			},
		},
		GrantPatterns: []string{
			"bash(go test *)",
			"bash(go *)",
			"bash(git push *)",
			"bash(git *)",
			"bash(wc *)",
		},
	}
}

func mountPartsPrompt(
	t *testing.T,
	req api.PermissionRequest,
	got *[]api.PermissionDecision,
) *testutils.App {
	t.Helper()

	props := PermissionPromptProps{
		Request: req,
		OnDecision: func(_ api.PermissionRequest, dec api.PermissionDecision) {
			*got = append(*got, dec)
		},
	}

	return testutils.NewApp(t, controller.Provider(testStore(t), PermissionPrompt.Props(props)), 110, 30)
}

func letter(c rune) key.Key {
	return key.Key{Code: c, Text: string(c)}
}

func TestPermissionPartsPromptRendersSteppedSinglePartWithCompactCoveredBadge(t *testing.T) {
	var got []api.PermissionDecision

	out := mountPartsPrompt(t, perPartRequest(), &got).Text()

	for _, want := range []string{
		"Permission required",
		"1/2",
		"bash · go test ./... && git push origin main && wc -l out.txt",
		"✓ 1 already allowed",
		"Needs approval: git push origin main",
		"Yes, allow once",
		"Always allow bash(git push *)",
		"[session]",
		"Always allow bash(git *)",
		"Yes, allow all remaining once",
		"No, deny",
		"Keyboard:",
		"Y Allow all once",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	for _, unwanted := range []string{
		"covered by an existing rule",
		"[once]",
		"Part 2/2",
		"Always allow bash(wc *)",
	} {
		if strings.Contains(out, unwanted) {
			t.Errorf("unexpected %q in stepped card:\n%s", unwanted, out)
		}
	}

	if len(got) != 0 {
		t.Errorf("rendering must not decide anything, got %+v", got)
	}
}

func TestPermissionPartsPromptSingleUncoveredPartOmitsStepCounterAndAllowAll(t *testing.T) {
	req := api.PermissionRequest{
		ID:         "req-one",
		ToolCallID: "call-one",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "go vet ./... && go test ./... && git push origin main",
		PerPart:    true,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go vet ./...", Covered: true},
			{ID: "p2", Command: "go test ./...", Covered: true},
			{ID: "p3", Command: "git push origin main", GrantPatterns: []string{"bash(git push *)"}},
		},
		GrantPatterns: []string{"bash(git push *)"},
	}

	var got []api.PermissionDecision

	app := mountPartsPrompt(t, req, &got)
	out := app.Text()

	if strings.Contains(out, "(1 of") || strings.Contains(out, "Yes, allow all remaining once") {
		t.Fatalf("single uncovered part must not show step ratio or allow-all:\n%s", out)
	}

	for _, want := range []string{
		"Permission required",
		"✓ 2 already allowed",
		"Needs approval: git push origin main",
		"Always allow bash(git push *)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	app.Press(letter('y'))

	want := api.PermissionDecision{
		Kind:  api.DecisionAllowOnce,
		Parts: []api.PermissionPartDecision{{PartID: "p3", Kind: api.DecisionAllowOnce}},
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
}

func TestPermissionPartsPromptStepsForwardAndResetsScopeAndCursor(t *testing.T) {
	req := perPartRequest()
	req.Parts[2].GrantPatterns = []string{"bash(wc *)"}

	var got []api.PermissionDecision

	app := mountPartsPrompt(t, req, &got)

	// Step 1: cycle scope to global, inspect pattern with 'a', confirm with 'a'.
	app.Press(key.Key{Code: key.KeyTab})
	app.Press(key.Key{Code: key.KeyTab})
	app.Press(letter('a'))

	out := app.Text()
	if !strings.Contains(out, "Rule [global]: bash(git push *)") {
		t.Fatalf("expected full rule inspection line for step 1, got:\n%s", out)
	}

	if len(got) != 0 {
		t.Fatalf("first 'a' must inspect before confirming, got %+v", got)
	}

	// Second 'a' confirms step 1 and advances to step 2.
	out = app.Press(letter('a'))

	if len(got) != 0 {
		t.Fatalf("approving step 1 must not submit yet, got %+v", got)
	}

	for _, want := range []string{
		"2/2",
		"Needs approval: wc -l out.txt",
		"Always allow bash(wc *)",
		"[session]",
		"esc Back",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("step 2 missing %q in:\n%s", want, out)
		}
	}

	if strings.Contains(out, "Yes, allow all remaining once") || strings.Contains(out, "[global]") {
		t.Errorf("final step must hide allow-all and reset scope to session:\n%s", out)
	}

	// Step 2: Tab to project, Down to pattern, Enter submits all parts atomically.
	app.Press(key.Key{Code: key.KeyTab})
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyEnter})

	want := api.PermissionDecision{
		Kind: api.DecisionAllowOnce,
		Parts: []api.PermissionPartDecision{
			{PartID: "p2", Kind: api.DecisionAllowSession, GrantPattern: "bash(git push *)", Scope: api.ScopeGlobal},
			{PartID: "p3", Kind: api.DecisionAllowSession, GrantPattern: "bash(wc *)", Scope: api.ScopeProject},
		},
	}

	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
}

func TestPermissionPartsPromptBackWithEscAndBackspaceRevisesChoice(t *testing.T) {
	req := perPartRequest()
	req.Parts[2].GrantPatterns = []string{"bash(wc *)"}

	var got []api.PermissionDecision

	app := mountPartsPrompt(t, req, &got)

	// Esc on step 1 is a no-op.
	app.Press(key.Key{Code: key.KeyEscape})

	if out := app.Text(); !strings.Contains(out, "1/2") {
		t.Fatalf("esc on step 1 must stay on step 1, got:\n%s", out)
	}

	// Advance to step 2 with 'y', then press Esc to go back to step 1.
	app.Press(letter('y'))

	out := app.Press(key.Key{Code: key.KeyEscape})
	if !strings.Contains(out, "1/2") ||
		!strings.Contains(out, "Needs approval: git push origin main") {
		t.Fatalf("esc on step 2 must return to step 1, got:\n%s", out)
	}

	// Advance again, go back with Backspace, then revise step 1 to a session grant.
	app.Press(letter('y'))

	out = app.Press(key.Key{Code: key.KeyBackspace})
	if !strings.Contains(out, "1/2") {
		t.Fatalf("backspace on step 2 must return to step 1, got:\n%s", out)
	}

	// Choose second pattern on step 1, then allow step 2 once.
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyEnter})
	app.Press(letter('y'))

	want := api.PermissionDecision{
		Kind: api.DecisionAllowOnce,
		Parts: []api.PermissionPartDecision{
			{PartID: "p2", Kind: api.DecisionAllowSession, GrantPattern: "bash(git *)", Scope: api.ScopeSession},
			{PartID: "p3", Kind: api.DecisionAllowOnce},
		},
	}

	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
}

func TestPermissionPartsPromptAllowAllRemainingOncePreservesPriorGrants(t *testing.T) {
	var got []api.PermissionDecision

	app := mountPartsPrompt(t, threeUncoveredRequest(), &got)

	// Step 1 of 3: grant p2 for session.
	app.Press(key.Key{Code: key.KeyDown})
	app.Press(key.Key{Code: key.KeyEnter})

	if out := app.Text(); !strings.Contains(out, "2/3") {
		t.Fatalf("expected step 2 of 3, got:\n%s", out)
	}

	// Step 2 of 3: press Shift+Y to allow all remaining (p3 and p4) once.
	app.Press(key.Key{Code: 'y', Text: "Y", Mod: key.ModShift})

	want := api.PermissionDecision{
		Kind: api.DecisionAllowOnce,
		Parts: []api.PermissionPartDecision{
			{PartID: "p2", Kind: api.DecisionAllowSession, GrantPattern: "bash(go test *)", Scope: api.ScopeSession},
			{PartID: "p3", Kind: api.DecisionAllowOnce},
			{PartID: "p4", Kind: api.DecisionAllowOnce},
		},
	}

	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
}

func TestPermissionPartsPromptDenyShortCircuitsAndPreservesCommandName(t *testing.T) {
	var got []api.PermissionDecision

	req := perPartRequest()
	app := mountPartsPrompt(t, req, &got)

	// Grant step 1 in memory, then deny step 2 immediately.
	app.Press(letter('a'))
	app.Press(letter('a'))
	app.Press(letter('n'))

	if len(got) != 1 || got[0].Kind != api.DecisionReject {
		t.Fatalf("decisions = %+v, want immediate rejection", got)
	}

	if len(got[0].Parts) != 2 || got[0].Parts[1].PartID != "p3" || got[0].Parts[1].Kind != api.DecisionReject {
		t.Fatalf("rejection parts = %+v, want p3 rejected", got[0].Parts)
	}

	// Verify daemon validation and ApplyDecision persist nothing and preserve denied command.
	sess := permissions.NewSession(api.ModeDefault, api.Permissions{}, nil)

	if err := permissions.ValidatePartDecision(&req, got[0]); err != nil {
		t.Fatalf("ValidatePartDecision = %v, want nil", err)
	}

	err := sess.ApplyDecision(&req, got[0])
	if err == nil || !strings.Contains(err.Error(), "wc -l out.txt") {
		t.Fatalf("ApplyDecision err = %v, want denied command name", err)
	}

	if allow := sess.Permissions().Allow; len(allow) != 0 {
		t.Fatalf("denied call persisted rules: %v", allow)
	}
}

func TestPermissionPartsPromptStepWithoutPatternsOffersNoStandingGrant(t *testing.T) {
	var got []api.PermissionDecision

	app := mountPartsPrompt(t, perPartRequest(), &got)

	// Step 1 once -> step 2 (p3 has no GrantPatterns).
	app.Press(letter('y'))

	out := app.Text()
	if strings.Contains(out, "Always allow") || strings.Contains(out, "tab Scope") {
		t.Fatalf("part without patterns must not show Always allow or tab Scope:\n%s", out)
	}

	// 'a' must do nothing when no patterns exist.
	app.Press(letter('a'))

	if len(got) != 0 {
		t.Fatalf("'a' without patterns must not submit, got %+v", got)
	}

	app.Press(key.Key{Code: key.KeyEnter})

	if len(got) != 1 || got[0].Parts[1].Kind != api.DecisionAllowOnce {
		t.Fatalf("expected allow_once on enter, got %+v", got)
	}
}

func TestPermissionPartsPromptFeedbackRejectsWithoutPartsAndEscPreservesStep(t *testing.T) {
	var got []api.PermissionDecision

	app := mountPartsPrompt(t, perPartRequest(), &got)

	// Advance to step 2, open feedback, cancel with Esc -> stays on step 2.
	app.Press(letter('y'))
	app.Press(letter('r'))

	if out := app.Text(); !strings.Contains(out, "Feedback:") {
		t.Fatalf("expected Feedback input, got:\n%s", out)
	}

	app.Press(key.Key{Code: key.KeyEscape})

	if out := app.Text(); strings.Contains(out, "Feedback:") || !strings.Contains(out, "2/2") {
		t.Fatalf("canceling feedback must stay on step 2, got:\n%s", out)
	}

	app.Press(letter('r'))
	app.Type("not on main")
	app.Press(key.Key{Code: key.KeyEnter})

	want := api.PermissionDecision{Kind: api.DecisionReject, Feedback: "not on main"}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
}

func TestPermissionPartsPromptAcceptEditsShortcut(t *testing.T) {
	var (
		got      []api.PermissionDecision
		accepted int
	)

	props := PermissionPromptProps{
		Request:       perPartRequest(),
		OnDecision:    func(_ api.PermissionRequest, dec api.PermissionDecision) { got = append(got, dec) },
		OnAcceptEdits: func(api.PermissionRequest) { accepted++ },
	}

	app := testutils.NewApp(t, controller.Provider(testStore(t), PermissionPrompt.Props(props)), 110, 30)
	app.Press(letter('e'))

	if accepted != 1 || len(got) != 0 {
		t.Fatalf("accepted = %d, decisions = %+v, want one accept and no decision", accepted, got)
	}
}

func TestPermissionPartsPromptRepeatHintPointsAtSessionScope(t *testing.T) {
	req := perPartRequest()
	req.RepeatInSession = 2
	req.SuggestedScope = api.ScopeSession

	var got []api.PermissionDecision

	out := mountPartsPrompt(t, req, &got).Text()
	if !strings.Contains(out, "Already allowed 2 times this session") || !strings.Contains(out, "[session] scope") {
		t.Fatalf("missing repeat hint in:\n%s", out)
	}
}

func TestPermissionPartsPromptFullCommandViewer(t *testing.T) {
	req := perPartRequest()
	req.Target += "\n# full command detail"
	req.Parts[1].Command = "git push origin main"

	var got []api.PermissionDecision
	app := mountPartsPrompt(t, req, &got)

	compact := app.Text()
	if strings.Contains(compact, "press p to view full command") {
		t.Fatalf("unexpected redundant press-p line:\n%s", compact)
	}

	if !strings.Contains(compact, "p View command") {
		t.Fatalf("missing per-part command keyboard hint:\n%s", compact)
	}

	viewed := app.Type("p")
	if !strings.Contains(viewed, "Command preview") || !strings.Contains(viewed, "# full command detail") {
		t.Fatalf("missing full per-part command:\n%s", viewed)
	}

	returned := app.Type("p")
	if !strings.Contains(returned, "1/2") {
		t.Fatalf("viewer did not preserve the current part:\n%s", returned)
	}
}

func TestPermissionPartsPromptTruncatesLongCommands(t *testing.T) {
	req := perPartRequest()
	req.Parts[1].Command = "git push origin " + strings.Repeat("feature/", 40)

	var got []api.PermissionDecision

	out := mountPartsPrompt(t, req, &got).Text()
	if strings.Contains(out, strings.Repeat("feature/", 40)) || !strings.Contains(out, "git push origin feature/") {
		t.Fatalf("long commands must be compacted, got:\n%s", out)
	}
}

func TestPermissionPartsPromptUnsandboxedWarningAboveActions(t *testing.T) {
	req := perPartRequest()
	req.Unsandboxed = true

	var got []api.PermissionDecision

	out := mountPartsPrompt(t, req, &got).Text()
	commandIdx := strings.Index(out, "Needs approval:")
	warningIdx := strings.Index(out, "󰀦 UNSANDBOXED")
	allowIdx := strings.Index(out, "Yes, allow once")
	keyboardIdx := strings.Index(out, "Keyboard:")

	if commandIdx < 0 || warningIdx < 0 || allowIdx < 0 || keyboardIdx < 0 {
		t.Fatalf("missing expected per-part unsandboxed sections:\n%s", out)
	}

	if commandIdx >= warningIdx || warningIdx >= allowIdx || allowIdx >= keyboardIdx {
		t.Fatalf("per-part unsandboxed warning must sit between command and actions above Keyboard:\n%s", out)
	}
}
