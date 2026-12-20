package components

import (
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func TestDefaultStatusLine(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "status", Context: api.ContextState{UsedTokens: 42800, MaxTokens: 200000}})
	st.SetMode(api.ModeAcceptEdits)
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "Claude Sonnet",
		Thinking: "high",
	}))
	st.Session.Update(kites.Bind((*state.SessionState).SetUsage, api.SessionUsage{
		SessionID: "status",
		Totals:    api.UsageGroup{Calls: 2, CostNano: 40_000_000, Tokens: api.UsageTokens{Input: 18400, Output: 1200}},
	}))
	st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetWarnings, state.WorkspaceWarnings{
		Warnings: []string{"one", "two", "two", "three"},
	}))

	out := testutils.Render(t, controller.Provider(st, StatusLine()), 100, 6)

	lines := testutils.TrimmedLines(out)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], state.DefaultHint) ||
		!strings.HasSuffix(lines[0], "[accept edits]  Claude Sonnet  high  󰀦 3 warnings") {
		t.Fatalf("bad top row:\n%s", out)
	}

	if !strings.HasPrefix(lines[1], "Context 42.8k/200.0k (21%)") ||
		!strings.HasSuffix(lines[1], "Cost $0.04 · Tokens ↑18.4k ↓1.2k") ||
		ansi.StringWidth(lines[1]) != 100 {
		t.Fatalf("bad bottom row:\n%s", out)
	}

	out = testutils.Render(t, controller.Provider(st, StatusLine()), 24, 6)

	lines = testutils.TrimmedLines(out)
	if len(lines) != 2 || !strings.Contains(lines[0], "[edits]") || !strings.HasSuffix(lines[0], "󰀦 3") {
		t.Fatalf("mode and warnings must survive at a narrow width:\n%s", out)
	}

	for _, line := range lines {
		if ansi.StringWidth(line) > 24 {
			t.Fatalf("wrapped or clipped statusline: %q", line)
		}
	}
}

func TestRestrictedStatusLine(t *testing.T) {
	st := testStore(t)

	st.Workspace.Update(func(w *state.WorkspaceState) { w.SetRestricted(true) })

	for _, width := range []int{80, 18} {
		out := testutils.Render(t, controller.Provider(st, StatusLine()), width, 6)

		row := testutils.TrimmedLines(out)[0]
		if !strings.Contains(row, "󰀦 restricted") || (width == 80 && !strings.Contains(row, "/setup")) {
			t.Fatal(out)
		}
	}
	st.Workspace.Update(func(w *state.WorkspaceState) { w.SetRestricted(false) })

	if out := testutils.Render(
		t,
		controller.Provider(st, StatusLine()),
		80,
		6,
	); strings.Contains(
		out,
		"restricted",
	) {
		t.Fatal(out)
	}
}

func TestStatusLineModelProvider(t *testing.T) {
	for _, tc := range []struct {
		name, provider, id, config, label, want string
		width                                   int
		compact                                 bool
	}{
		{"resolved", "antigravity", "other/neon", "", "Gemini 4 Neon", "Gemini 4 Neon (antigravity)", 100, false},
		{"id", "", "google-genai/neon", "", "Gemini 4 Neon", "Gemini 4 Neon (google-genai)", 100, false},
		{"configured", "", "neon", "codex/neon", "Neon", "Neon (codex)", 100, false},
		{"qualified", "", "codex/neon", "", "", "codex/neon", 100, false},
		{"no provider", "", "mock", "@default", "Mock", "Mock", 100, false},
		{"compact", "antigravity", "neon", "", "Gemini 4 Neon", "Gemini 4 Neon", 100, true},
		{"narrow", "antigravity", "neon", "", "Gemini 4 Neon", "Gemini 4 Neon", 35, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)

			st.SetSession(&api.Session{Config: api.SessionConfig{Model: tc.config, Mode: api.ModeAuto}})
			st.SetSessionModelInfo(&api.Model{ID: tc.id, Provider: tc.provider, Label: tc.label}, nil)
			sl := state.NewStatusLine()
			_, _ = state.ApplyStatusLine(sl,
				state.StatusLineConfig{
					Rows: [][]state.StatusLineSegmentID{
						{state.StatusLineMode, state.StatusLineModel, state.StatusLineEffort},
					},
					Compact: tc.compact,
				},
			)
			out := testutils.Render(
				t,
				controller.Provider(st, state.StatusLineCtx.Provider(sl, StatusLine())),
				tc.width,
				5,
			)

			lines := testutils.TrimmedLines(out)
			if len(lines) != 1 || strings.Join(strings.Fields(lines[0]), " ") != "[auto] "+tc.want+" default effort" {
				t.Fatalf("unexpected status line:\n%s", out)
			}
		})
	}
}

func TestStatusLineHintAndCustomRows(t *testing.T) {
	st := testStore(t)
	sl := state.NewStatusLine()

	st.SetMode(api.ModePlan)
	st.Session.Update(kites.Bind((*state.SessionState).SetModelInfo, state.ModelInfo{
		Label:    "TestModel",
		Thinking: "high",
	}))
	st.App.Update(kites.Bind((*state.AppState).SetHint, "custom picker hint"))
	st.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{ID: "test", Kind: state.SlotKindPicker}))

	out := testutils.Render(t, controller.Provider(st, state.StatusLineCtx.Provider(sl, StatusLine())), 80, 5)
	if strings.Contains(out, "custom picker hint") ||
		!strings.HasSuffix(strings.TrimSpace(out), "[plan]  TestModel  high") {
		t.Fatalf("expected hint hidden while a slot is active:\n%s", out)
	}
	st.App.Update(kites.Bind((*state.AppState).SetCtrlCPending, true))

	out = testutils.Render(t, controller.Provider(st, state.StatusLineCtx.Provider(sl, StatusLine())), 80, 5)
	if !strings.Contains(out, state.CtrlCHint) {
		t.Fatalf("exit confirmation must override slot hint hiding:\n%s", out)
	}

	_, _ = state.ApplyStatusLine(sl,
		state.StatusLineConfig{
			Rows: [][]state.StatusLineSegmentID{nil, {state.StatusLineEffort, state.StatusLineMode}},
		},
	)
	out = testutils.Render(t, controller.Provider(st, state.StatusLineCtx.Provider(sl, StatusLine())), 80, 5)

	lines := testutils.TrimmedLines(out)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "high") || !strings.HasSuffix(lines[0], "[plan]") ||
		strings.Contains(out, "TestModel") {
		t.Fatalf("expected one visible custom row in configured order:\n%s", out)
	}
}

func TestStatusLineBadgeOpensWarnings(t *testing.T) {
	st := testStore(t)

	st.Transcript.Reset()

	const routine = "provider not configured"
	const security = "sandbox enforcement unavailable"
	const pickerTitle = "Warnings · 2 unresolved"
	st.Workspace.Update(kites.Bind((*state.WorkspaceState).SetWarnings, state.WorkspaceWarnings{
		Warnings: []string{routine, security},
		Sandbox:  []string{security},
	}))
	sl := state.NewStatusLine()
	_, _ = state.ApplyStatusLine(sl,
		state.StatusLineConfig{Rows: [][]state.StatusLineSegmentID{{state.StatusLineWarnings}}},
	)

	app := testutils.NewApp(
		t,
		controller.Provider(st, ui.Box.Style(
			style.S().FlexDirection(style.FlexColumn),
			state.StatusLineCtx.Provider(sl, StatusLine()),
			Transcript(),
			Slot(),
		)),
		100,
		24,
	)
	if text := app.Text(); !strings.Contains(text, "󰀦 2 warnings") || !strings.Contains(text, security) ||
		strings.Contains(text, routine) {
		t.Fatalf("expected both warnings counted but only the security warning in the transcript:\n%s", text)
	}
	app.App().ProcessRawEvent(&backend.RawMouseEvent{X: 2, Y: 0, Button: event.ButtonLeft, Action: mouse.ActionDown})
	app.App().ProcessRawEvent(&backend.RawMouseEvent{X: 2, Y: 0, Button: event.ButtonLeft, Action: mouse.ActionUp})
	app.WaitFor(func(text string) bool {
		_, picker, found := strings.Cut(text, pickerTitle)
		return found && strings.Contains(picker, routine) && strings.Contains(picker, security)
	})
}

func TestStatusLineQuotaToneBands(t *testing.T) {
	th, err := theme.Find("dark")
	if err != nil {
		t.Fatalf("Find(dark): %v", err)
	}

	scheme, err := theme.ResolveFor(th, theme.ClientCLI)
	if err != nil {
		t.Fatalf("ResolveFor(dark, cli): %v", err)
	}
	sheet := NewStatusLineStyles(scheme)

	cases := []struct {
		remaining int
		want      color.Color
	}{
		{remaining: 100, want: scheme.Color.Text.Secondary},
		{remaining: 40, want: scheme.Color.Text.Secondary},
		{remaining: 39, want: scheme.Color.Text.Warning},
		{remaining: 20, want: scheme.Color.Text.Warning},
		{remaining: 19, want: scheme.Color.Text.Error},
		{remaining: 0, want: scheme.Color.Text.Error},
	}
	for _, tc := range cases {
		field := statusCost(
			state.UsageTotals{Calls: 1},
			state.QuotaSnapshot{Known: true, RemainingPct: tc.remaining},
			true,
			time.Now(),
			sheet,
		)
		if got := field.tone.ForegroundOpt().Value(); got != tc.want {
			t.Fatalf("remaining %d%% tone = %v, want %v", tc.remaining, got, tc.want)
		}
	}
}

func TestStatusLineQuota(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "quota"})
	st.SetSessionModelInfo(&api.Model{ID: "pool/gemini", Name: "Gemini", QuotaBilled: true}, nil)
	st.Session.Update(kites.Bind((*state.SessionState).SetUsage, api.SessionUsage{
		SessionID: "quota",
		Totals: api.UsageGroup{
			Calls:      4,
			CostNano:   100,
			QuotaCalls: 4,
			Tokens:     api.UsageTokens{Input: 2_000_000, Output: 4_900},
		},
	}))
	out := testutils.Render(t, controller.Provider(st, StatusLine()), 100, 5)

	lines := testutils.TrimmedLines(out)
	if len(lines) != 2 || strings.TrimSpace(lines[1]) != "Tokens ↑2.0M ↓4.9k" {
		t.Fatalf("expected only token usage before a quota reading:\n%s", out)
	}
	reset := time.Now().Add(3*time.Hour + 40*time.Minute)
	st.Session.Update(kites.Bind((*state.SessionState).SetQuota, api.ModelQuota{
		Model:   "pool/gemini",
		Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.94, ResetAt: &reset}},
	}))

	out = testutils.Render(t, controller.Provider(st, StatusLine()), 100, 5)
	if strings.Contains(out, "$") || !strings.Contains(out, "Quota 94% (↻ 3h") ||
		!strings.Contains(out, ") · Tokens ↑2.0M ↓4.9k") {
		t.Fatalf("expected quota and reset countdown, not dollars:\n%s", out)
	}
}

func TestStatusLineQuotaErrorAndRecovery(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "quota-err"})
	st.SetSessionModelInfo(&api.Model{ID: "antigravity/gemini", Name: "Gemini", QuotaBilled: true}, nil)

	st.Session.Update(func(s *state.SessionState) {
		s.SetQuotaError("antigravity/gemini", api.QuotaError{
			Kind:    api.QuotaErrorAuth,
			Message: `Provider "antigravity" requires sign-in.`,
			Action:  api.QuotaActionSignIn,
		})
	})

	out := testutils.Render(t, controller.Provider(st, StatusLine()), 100, 5)
	if !strings.Contains(out, "Quota auth !") {
		t.Fatalf("expected auth error indicator in status line:\n%s", out)
	}

	st.Session.Update(func(s *state.SessionState) {
		s.SetQuotaError("antigravity/gemini", api.QuotaError{
			Kind:    api.QuotaErrorNetwork,
			Message: "Quota request timed out.",
		})
	})

	out = testutils.Render(t, controller.Provider(st, StatusLine()), 100, 5)
	if !strings.Contains(out, "Quota err") {
		t.Fatalf("expected network error indicator in status line:\n%s", out)
	}

	sl := state.NewStatusLine()
	_, _ = state.ApplyStatusLine(sl, state.StatusLineConfig{Compact: true})

	compact := testutils.Render(t, controller.Provider(st, state.StatusLineCtx.Provider(sl, StatusLine())), 100, 5)
	if !strings.Contains(compact, "Quota !") {
		t.Fatalf("expected compact error badge on compact status line:\n%s", compact)
	}

	reset := time.Now().Add(2 * time.Hour)
	st.Session.Update(kites.Bind((*state.SessionState).SetQuota, api.ModelQuota{
		Model:   "antigravity/gemini",
		Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.88, ResetAt: &reset}},
	}))

	recovered := testutils.Render(t, controller.Provider(st, StatusLine()), 100, 5)
	if strings.Contains(recovered, "Quota err") ||
		strings.Contains(recovered, "Quota !") ||
		!strings.Contains(recovered, "Quota 88%") {
		t.Fatalf("expected valid reading to clear error badge:\n%s", recovered)
	}
}

func TestPlanStatusRowMeasuresTerminalCells(t *testing.T) {
	row := []state.StatusLineSegmentID{state.StatusLineHint, state.StatusLineMode, state.StatusLineWarnings}
	fields := map[state.StatusLineSegmentID]statusField{
		state.StatusLineHint:     {full: "開く開く開く開く"},
		state.StatusLineMode:     {full: "[plan]"},
		state.StatusLineWarnings: {full: "󰀦 1 warning", compact: "󰀦 1"},
	}

	parts, gap := planStatusRow(20, false, row, fields, "")
	if len(parts) != 3 || parts[0].text == fields[state.StatusLineHint].full || parts[2].text != "󰀦 1" {
		t.Fatalf("expected compact warning and truncated wide hint, got %+v", parts)
	}

	width := (len(parts) - 1) * gap
	for _, p := range parts {
		width += ansi.StringWidth(p.text)
	}

	if width > 20 {
		t.Fatalf("planned row uses %d cells", width)
	}
}

func TestStatusLineWarningIconModes(t *testing.T) {
	t.Cleanup(func() { icon.SetMode(icon.ModeNerd) })

	st := testStore(t)
	st.Workspace.Update(func(w *state.WorkspaceState) {
		w.SetRestricted(true)
		w.SetWarnings(state.WorkspaceWarnings{Warnings: []string{"warn"}})
	})

	cases := []struct {
		mode icon.Mode
		want string
	}{
		{icon.ModeNerd, icon.WarningGlyph.Nerd},
		{icon.ModeUnicode, "!"},
		{icon.ModeASCII, "!"},
	}

	for _, tc := range cases {
		icon.SetMode(tc.mode)

		out := testutils.Render(t, controller.Provider(st, StatusLine()), 100, 6)
		if strings.Contains(out, "⚠") {
			t.Fatalf("mode %q rendered warning emoji:\n%s", tc.mode, out)
		}

		if !strings.Contains(out, tc.want+" restricted (/setup)") || !strings.Contains(out, tc.want+" 1 warning") {
			t.Fatalf("mode %q missing expected warning glyph %q:\n%s", tc.mode, tc.want, out)
		}
	}
}
