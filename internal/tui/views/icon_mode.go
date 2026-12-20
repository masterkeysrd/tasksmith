package components

import (
	"strings"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

// ApplyIconMode resolves configured ("auto", "nerd", "unicode", or "ascii"),
// applies the resolved mode to the terminal icon registry, and syncs AppState
// (setting UsingIconFallback only when configured is "auto" and detection
// resolved to "unicode").
func ApplyIconMode(appStore *kites.Store[state.AppState], configured string) {
	mode := icon.Mode(strings.ToLower(strings.TrimSpace(configured)))
	if !api.IconMode(mode).Valid() {
		mode = icon.ModeAuto
	}

	resolved := mode
	if mode == icon.ModeAuto {
		resolved = icon.DetectMode()
	}

	icon.SetMode(resolved)

	usingFallback := mode == icon.ModeAuto && resolved == icon.ModeUnicode

	if appStore != nil {
		appStore.Update(func(s *state.AppState) {
			s.SetIconState(string(mode), string(resolved), usingFallback)
		})
	}
}
