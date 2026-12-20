package components

import (
	"fmt"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

// ScrollTranscript renders the header, finalized transcript items, and active
// stream inside a flex-expanding scrollable viewport for fullscreen mode.
var ScrollTranscript = kx.FC("ScrollTranscript", func(_ kx.NoProps) kx.Node {
	liveHeader := state.UseHeaderData()
	epoch := state.UseTranscript(func(s state.TranscriptState) int {
		return s.Epoch
	})
	frozen := state.UseTranscript(func(s state.TranscriptState) bool {
		return s.Frozen
	})
	items := state.UseTranscript(state.TranscriptState.SelectItems)
	slotActive := state.UseSlot(func(s state.SlotState) bool {
		return s.Active != nil
	})

	scroll := uicomponents.UseScroll(uicomponents.ScrollOptions{
		FollowTail: true,
		PageOnly:   true,
	})

	prevEpoch := kx.UseRef(epoch)
	kx.UseEffect(func() {
		if epoch != prevEpoch.Current {
			prevEpoch.Current = epoch
			scroll.Reset()
		}
	}, epoch)

	// Keep typing keys (including bare g/G) routed to the composer; only capture
	// paging/navigation chords when no modal slot owns the viewport.
	trail.UseInput(func(input string, k event.KeyEvent) {
		if k.MatchString("pgup", "pgdown", "pgdn", "ctrl+u", "ctrl+d", "ctrl+b", "ctrl+f", "home", "end") {
			scroll.HandleKey(input, k)
		}
	}, trail.InputOptions{IsActive: !slotActive})

	children := make([]kx.Node, 0, len(items)+2)
	if !frozen {
		children = append(children, Header.Props(HeaderProps{HeaderData: liveHeader, AnimateMascot: true}))
	}

	for i, item := range items {
		if n := RenderTranscriptItem(item, i); n != nil {
			children = append(children, n)
		}
	}

	children = append(children, ActiveStream())

	return ui.Box(ui.BoxProps{
		Key: fmt.Sprintf("scroll-transcript-%d", epoch),
		Ref: scroll.Ref,
		Style: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Flex(1, 1, style.Cells(0)).
			MinHeight(style.Cells(0)).
			Width(style.Pct(100)).
			OverflowY(style.OverflowAuto).
			ScrollbarY(true),
	}, children...)
})
