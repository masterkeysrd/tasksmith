package components_test

import (
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestBadge(t *testing.T) {
	for _, tc := range []struct {
		props components.BadgeProps
		want  string
	}{
		{components.BadgeProps{Icon: "●", Label: "Ready", Tone: components.ToneSuccess}, "● Ready"},
		{components.BadgeProps{Icon: "○"}, "○"},
		{components.BadgeProps{Label: "Offline"}, "Offline"},
		{components.BadgeProps{}, ""},
	} {
		if got := testutils.Render(t, components.Badge.Props(tc.props), 24, 3); got != tc.want {
			t.Errorf("rendered %q, want %q", got, tc.want)
		}
	}
}
