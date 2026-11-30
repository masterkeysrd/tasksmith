package controller

import (
	"testing"

	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func transcriptWarnings(t *testing.T, st *Controller) []string {
	t.Helper()
	var warnings []string

	state := st.Transcript.Get()
	if state.Items == nil {
		return nil
	}

	for _, item := range state.Items {
		if item.Kind != uistate.TranscriptKindNotice {
			continue
		}

		notice, ok := item.Data.(uistate.NoticeData)
		if !ok || notice.Severity != uistate.NoticeSeverityWarning {
			continue
		}
		warnings = append(warnings, notice.Text)
	}

	return warnings
}

func testStore(t testing.TB) *Controller {
	t.Helper()
	st := New()
	t.Cleanup(st.Close)

	return st
}
