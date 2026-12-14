package command_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/command"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
)

func lastNoticeText(t *testing.T, st *controller.Controller) string {
	t.Helper()

	items := st.Transcript.Get().Items
	for _, item := range slices.Backward(items) {
		if item.Kind == state.TranscriptKindNotice {
			if data, ok := item.Data.(state.NoticeData); ok {
				return data.Text
			}
		}
	}

	t.Fatal("expected at least one notice in transcript")

	return ""
}

func TestTipsCommand(t *testing.T) {
	testutils.SetupXDG(t, "tips-command")

	// Pre-populate attribution to confirm /tips never drops it.
	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	st := controller.New()
	t.Cleanup(st.Close)

	reg := command.NewRegistry(st)

	// 1. No args reports enabled status.
	if err := reg.Execute("/tips"); err != nil {
		t.Fatalf("/tips: %v", err)
	}

	if got := lastNoticeText(t, st); !strings.Contains(got, "Tips are enabled") || !strings.Contains(got, "/tips off") {
		t.Fatalf("unexpected status notice: %q", got)
	}

	// 2. /tips off updates reactive state and persists cli.tips=false.
	if err := reg.Execute("/tips off"); err != nil {
		t.Fatalf("/tips off: %v", err)
	}

	if st.App.Get().TipsEnabled {
		t.Fatal("expected AppState.TipsEnabled to be false after /tips off")
	}

	if state.LoadTipsEnabled() {
		t.Fatal("expected persisted cli.tips to be false")
	}

	// 3. /tips with no args now reports disabled status.
	if err := reg.Execute("/tips"); err != nil {
		t.Fatalf("/tips (disabled): %v", err)
	}

	if got := lastNoticeText(t, st); !strings.Contains(got, "Tips are disabled") || !strings.Contains(got, "/tips on") {
		t.Fatalf("unexpected disabled status notice: %q", got)
	}

	// 4. /tips on re-enables and persists while preserving attribution.
	if err := reg.Execute("/tips on"); err != nil {
		t.Fatalf("/tips on: %v", err)
	}

	if !st.App.Get().TipsEnabled || !state.LoadTipsEnabled() {
		t.Fatal("expected tips enabled after /tips on")
	}

	wsCfg, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings: %v", err)
	}

	if wsCfg.Attribution == nil || !wsCfg.Attribution.IsEnabled() {
		t.Fatalf("expected attribution preserved after /tips commands, got %+v", wsCfg.Attribution)
	}

	// 5. Invalid arguments return errors without mutating state.
	for _, bad := range []string{"/tips maybe", "/tips on extra"} {
		if err := reg.Execute(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}

	if !st.App.Get().TipsEnabled {
		t.Fatal("invalid /tips invocation mutated TipsEnabled")
	}

	// 6. Autocomplete provides on/off candidates for /tips.
	var found bool

	for _, src := range reg.Sources() {
		if src.Trigger != "/tips " {
			continue
		}

		found = true

		cands, err := src.Complete(context.Background(), autocomplete.Request{})
		if err != nil {
			t.Fatalf("complete /tips: %v", err)
		}

		values := make([]string, 0, len(cands))
		for _, c := range cands {
			values = append(values, c.Value)
		}

		if !slices.Equal(values, []string{"on", "off"}) {
			t.Fatalf("/tips completions = %v, want [on off]", values)
		}
	}

	if !found {
		t.Fatal("expected autocomplete source for /tips")
	}
}
