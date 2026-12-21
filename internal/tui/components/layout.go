package components

import kx "github.com/masterkeysrd/kite/kitex"

const (
	fullscreenPickerMaxVisibleCap = 16
	fullscreenInspectorMinMargin  = 8
	inlineInspectorMinMargin      = 6
)

// FullscreenCtx reports whether the enclosing shell is running in fullscreen
// alt-screen mode, where slot views may use more vertical viewport space while
// keeping transcript context visible above.
var FullscreenCtx = kx.CreateContext(false)

// UseFullscreen reports whether the current component renders inside fullscreen mode.
func UseFullscreen() bool {
	return kx.UseContext(FullscreenCtx)
}

// PickerMaxVisible returns the maximum visible rows for a picker list before
// scrolling. Inline mode and unknown viewports keep [DefaultPickerMaxVisible];
// fullscreen mode scales with viewport height up to 16 rows.
func PickerMaxVisible(viewportHeight int, fullscreen bool) int {
	if !fullscreen || viewportHeight <= 0 {
		return DefaultPickerMaxVisible
	}

	return min(fullscreenPickerMaxVisibleCap, max(DefaultPickerMaxVisible, (viewportHeight-10)/2))
}

// InspectorMaxHeight returns the maximum viewport height in cells for a
// scrollable inspector, log, diff, or subagent detail view. Inline mode keeps
// inlineMax (falling back to inlineFallback when viewportHeight is unknown);
// fullscreen mode scales to 70% of viewport height while reserving margin for
// surrounding chrome and transcript context.
func InspectorMaxHeight(viewportHeight int, fullscreen bool, inlineFallback, inlineMax int) int {
	if viewportHeight <= 0 {
		return inlineFallback
	}

	if !fullscreen {
		return max(1, min(inlineMax, viewportHeight-inlineInspectorMinMargin))
	}

	return max(1, min(viewportHeight-fullscreenInspectorMinMargin, viewportHeight*7/10))
}
