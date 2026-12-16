package tips_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/cli/tips"
)

func TestIdleTipThresholds(t *testing.T) {
	cases := []struct {
		name string
		idle time.Duration
		want string
	}{
		{name: "zero", idle: 0, want: ""},
		{name: "under 3m", idle: 2*time.Minute + 59*time.Second, want: ""},
		{name: "exactly 3m", idle: 3 * time.Minute, want: tips.IdleCompactText},
		{name: "between 3m and 1h", idle: 45 * time.Minute, want: tips.IdleCompactText},
		{name: "just under 1h", idle: 59*time.Minute + 59*time.Second, want: tips.IdleCompactText},
		{name: "exactly 1h supersedes compact", idle: time.Hour, want: tips.IdleClearText},
		{name: "over 1h", idle: 3 * time.Hour, want: tips.IdleClearText},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tips.IdleTip(tc.idle)
			if got != tc.want {
				t.Fatalf("IdleTip(%v) = %q, want %q", tc.idle, got, tc.want)
			}
		})
	}
}

func TestContextFiltering(t *testing.T) {
	sel := tips.NewSelector()

	hasID := func(list []tips.Tip, id string) bool {
		return slices.ContainsFunc(list, func(tip tips.Tip) bool {
			return tip.ID == id
		})
	}

	draftNoAgents := sel.Eligible(tips.Context{
		HasAgentsMD:  false,
		WarningCount: 0,
		HasHistory:   false,
	})
	if !hasID(draftNoAgents, "init") {
		t.Fatal("expected /init tip when HasAgentsMD is false")
	}

	if hasID(draftNoAgents, "warnings") {
		t.Fatal("expected /warnings tip hidden when WarningCount is 0")
	}

	if hasID(draftNoAgents, "changes-revert") {
		t.Fatal("expected /changes & /revert tip hidden when HasHistory is false")
	}

	activeWithAll := sel.Eligible(tips.Context{
		HasAgentsMD:  true,
		WarningCount: 2,
		HasHistory:   true,
	})
	if hasID(activeWithAll, "init") {
		t.Fatal("expected /init tip excluded when HasAgentsMD is true")
	}

	if !hasID(activeWithAll, "warnings") {
		t.Fatal("expected /warnings tip included when WarningCount > 0")
	}

	if !hasID(activeWithAll, "changes-revert") {
		t.Fatal("expected /changes & /revert tip included when HasHistory is true")
	}

	if hasID(activeWithAll, "icons-nerd-font") {
		t.Fatal("expected icons-nerd-font tip hidden when UsingIconFallback is false")
	}

	withFallback := sel.Eligible(tips.Context{
		HasAgentsMD:       true,
		UsingIconFallback: true,
	})
	if !hasID(withFallback, "icons-nerd-font") {
		t.Fatal("expected icons-nerd-font tip included when UsingIconFallback is true")
	}
}

func TestSelectorAvoidsConsecutiveRepeats(t *testing.T) {
	catalog := []tips.Tip{
		{ID: "first", Text: "First tip"},
		{ID: "second", Text: "Second tip"},
		{ID: "third", Text: "Third tip"},
	}

	// Constant rand returning 0 would always pick index 0 without non-repeat logic.
	sel := tips.NewSelector(
		tips.WithCatalog(catalog),
		tips.WithRand(func(int) int { return 0 }),
	)

	var prev string

	for i := range 6 {
		tip, ok := sel.Next(tips.Context{})
		if !ok {
			t.Fatalf("iteration %d: expected tip", i)
		}

		if tip.ID == prev {
			t.Fatalf("iteration %d: repeated tip %q consecutively", i, tip.ID)
		}

		prev = tip.ID
	}

	// Single-item catalog still succeeds without error.
	single := tips.NewSelector(tips.WithCatalog(catalog[:1]))
	for range 3 {
		tip, ok := single.Next(tips.Context{})
		if !ok || tip.ID != "first" {
			t.Fatalf("single catalog returned (%+v, %v), want first", tip, ok)
		}
	}

	// Empty catalog returns ok=false.
	empty := tips.NewSelector(tips.WithCatalog(nil))
	if _, ok := empty.Next(tips.Context{}); ok {
		t.Fatal("expected empty catalog to return ok=false")
	}
}

func TestCatalogCoverage(t *testing.T) {
	catalog := tips.Catalog()
	if len(catalog) == 0 {
		t.Fatal("expected non-empty tip catalog")
	}

	seenIDs := make(map[string]bool, len(catalog))

	var combined strings.Builder

	for _, tip := range catalog {
		if tip.ID == "" || strings.TrimSpace(tip.Text) == "" {
			t.Fatalf("invalid catalog entry: %+v", tip)
		}

		if seenIDs[tip.ID] {
			t.Fatalf("duplicate catalog tip ID %q", tip.ID)
		}

		seenIDs[tip.ID] = true
		combined.WriteString(tip.Text)
		combined.WriteByte('\n')
	}

	allText := combined.String()
	required := []string{
		"/review",
		"/grill-me",
		"/plan",
		"/init",
		"/compact",
		"/clear",
		"/changes",
		"/revert",
		"/sessions",
		"/fork",
		"/model",
		"/usage",
		"/stats",
		"/setup",
		"/statusline",
		"/theme",
		"/warnings",
		"/tips off",
		".agents/",
		"WORKSPACE.md",
		"AGENTS.md",
		"/tools",
		"/mcp",
		"/permissions",
		"/sandbox",
		"/providers",
		"F2",
		"Shift+Tab",
		"@file",
		"Ctrl+V",
		"!<cmd>",
		"tasksmith exec",
		"/subagents",
	}

	for _, needle := range required {
		if !strings.Contains(allText, needle) {
			t.Errorf("tip catalog missing coverage for %q", needle)
		}
	}
}
