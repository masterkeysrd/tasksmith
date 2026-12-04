package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

func TestFormatTokens(t *testing.T) {
	tests := []struct {
		input int
		want  string
	}{
		{0, "0"},
		{840, "840"},
		{6000, "6.0k"},
		{109500, "109.5k"},
		{400000, "400.0k"},
		{1000000, "1.0M"},
		{2500000, "2.5M"},
		{-500, "-500"},
	}
	for _, tc := range tests {
		got := format.Tokens(tc.input)
		if got != tc.want {
			t.Errorf("FormatTokens(%d) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestTimelineEventCompactedAndCacheBroken(t *testing.T) {
	st := testStore(t)

	// 1. Compacted with token counts
	compEntry := api.TimelineEntry{
		ID:   "tl-c-1",
		Kind: api.TimelineKindCompacted,
		Compacted: &api.CompactedRecord{
			BeforeTokens: 148200,
			AfterTokens:  3400,
		},
	}

	text := testutils.Render(t, controller.Provider(st, TimelineEvent.Props(compEntry)), 80, 24)
	if !strings.Contains(text, "Context compacted (148.2k → 3.4k)") {
		t.Fatalf("expected compacted notice text with tokens, got:\n%s", text)
	}

	// 2. Compacted without token counts
	compEntryNoTokens := api.TimelineEntry{
		ID:   "tl-c-2",
		Kind: api.TimelineKindCompacted,
	}

	text = testutils.Render(t, controller.Provider(st, TimelineEvent.Props(compEntryNoTokens)), 80, 24)
	if !strings.Contains(text, "Context compacted") {
		t.Fatalf("expected compacted notice text, got:\n%s", text)
	}

	// 3. Cache broken with token counts
	cbEntry := api.TimelineEntry{
		ID:   "tl-cb-1",
		Kind: api.TimelineKindCacheBroken,
		CacheBroken: &api.CacheBrokenRecord{
			PrevCached: 94200,
			CurrCached: 0,
		},
	}

	text = testutils.Render(t, controller.Provider(st, TimelineEvent.Props(cbEntry)), 80, 24)
	if !strings.Contains(text, "Prompt cache miss (94.2k → 0 cached tokens)") {
		t.Fatalf("expected cache broken notice text with tokens, got:\n%s", text)
	}

	// 4. Cache broken without token counts
	cbEntryNoTokens := api.TimelineEntry{
		ID:   "tl-cb-2",
		Kind: api.TimelineKindCacheBroken,
	}

	text = testutils.Render(t, controller.Provider(st, TimelineEvent.Props(cbEntryNoTokens)), 80, 24)
	if !strings.Contains(text, "Prompt cache miss") {
		t.Fatalf("expected cache broken notice text, got:\n%s", text)
	}
}

func TestSpinnerCompacting(t *testing.T) {
	st := testStore(t)

	// The assertion is on the rendered status label, not the animation frame,
	// which has no scheduler in a headless environment.
	spinner := Spinner.Props(SpinnerProps{Status: api.StatusCompacting})

	text := testutils.Render(t, controller.Provider(st, spinner), 80, 24)
	if !strings.Contains(text, "Compacting...") {
		t.Fatalf("expected Compacting... in spinner, got:\n%s", text)
	}
}

func TestContextUsageRender(t *testing.T) {
	st := testStore(t)

	data := state.ContextUsageData{
		ModelName: "GPT-5.4 (high) · openai/gpt-5.4",
		Context: api.ContextState{
			UsedTokens:    109500,
			MaxTokens:     400000,
			ReserveTokens: 44000,
			TriggerTokens: 356000,
			FreeTokens:    246500,
			InputTokens:   100000,
			Breakdown: api.ContextBreakdown{
				SystemPrompt:   6000,
				ContextFiles:   1200,
				SystemTools:    4800,
				Skills:         686,
				Subagents:      420,
				UserMessages:   840,
				AgentResponses: 17500,
				ToolCalls:      78000,
			},
		},
	}

	text := testutils.Render(t, controller.Provider(st, ContextUsage.Props(data)), 120, 30)

	// Ensure no adjacent glyphs are jammed together without whitespace.
	for _, bad := range []string{"⛁◉", "◉⛶", "⛶⛝", "⛁⛶", "◉⛝"} {
		if strings.Contains(text, bad) {
			t.Errorf("found unspaced adjacent glyphs %q in render:\n%s", bad, text)
		}
	}

	for _, want := range []string{
		"/context",
		"Context Usage",
		"GPT-5.4 (high) · openai/gpt-5.4 · 109.5k/400.0k (27.4%)",
		"Token usage by category",
		"System prompt: 6.0k tokens",
		"Context files: 1.2k tokens",
		"System tools: 4.8k tokens",
		"Skills: 686 tokens",
		"Subagents: 420 tokens",
		"User messages: 840 tokens",
		"Agent responses: 17.5k tokens",
		"Tool calls: 78.0k tokens",
		"Free space: 246.5k tokens",
		"Autocompact buffer: 44.0k tokens",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("ContextUsage render missing %q, got:\n%s", want, text)
		}
	}
}

func TestContextUsageEstimatedHeader(t *testing.T) {
	st := testStore(t)

	data := state.ContextUsageData{
		ModelName: "DefaultModel",
		Context: api.ContextState{
			MaxTokens:   128000,
			InputTokens: 0, // Awaiting generation
			Breakdown: api.ContextBreakdown{
				SystemPrompt: 5000,
			},
		},
	}

	text := testutils.Render(t, controller.Provider(st, ContextUsage.Props(data)), 120, 30)
	if !strings.Contains(text, "Estimated usage by category (awaiting generation)") {
		t.Fatalf("expected estimated header, got:\n%s", text)
	}
}
