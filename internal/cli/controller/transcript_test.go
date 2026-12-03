package controller_test

import (
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func TestSkippedPresetAliasNotices(t *testing.T) {
	st := testStore(t)

	st.AppendSkippedPresetAliasNotices([]api.SkippedPresetAlias{
		{Alias: "@smart", ModelID: "new/reasoning", Owner: "existing/large"},
		{Alias: "@fast", ModelID: "new/small", Owner: "existing/small", WorkspaceOverride: true},
	})

	want := []string{
		"Skipped preset alias @smart for new/reasoning; it already points to existing/large. To move it, " +
			"use the F2 alias editor in /model or /providers.",
		"Skipped preset alias @fast for new/small; WORKSPACE.md already points it to existing/small. " +
			"Edit spec.modelAliases in WORKSPACE.md to change it.",
	}
	var got []string

	for _, item := range st.Transcript.Get().Items {
		notice, ok := item.Data.(uistate.NoticeData)
		if item.Kind != uistate.TranscriptKindNotice || !ok || notice.Severity != uistate.NoticeSeverityWarning {
			t.Fatalf("unexpected transcript item: %+v", item)
		}

		got = append(got, notice.Text)
	}

	if !slices.Equal(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}
}
