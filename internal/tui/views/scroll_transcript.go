package components

import (
	"fmt"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ScrollTranscriptStyles struct {
	Outer    style.Style
	Viewport style.Style
	JumpBar  style.Style
	JumpText style.Style
}

func NewScrollTranscriptStyles(s *theme.Scheme) ScrollTranscriptStyles {
	common := styles.NewCommon(s)
	col := common.Column.
		Display(style.DisplayFlex).
		Flex(1, 1, style.Cells(0)).
		MinHeight(style.Cells(0)).
		Width(style.Pct(100))

	return ScrollTranscriptStyles{
		Outer: col,
		Viewport: col.
			OverflowY(style.OverflowAuto).
			ScrollbarY(true),
		JumpBar: common.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			JustifyContent(style.JustifyCenter),
		JumpText: common.Accent.Bold(true),
	}
}

// ScrollTranscript renders the header, finalized transcript items, and active
// stream inside a flex-expanding scrollable viewport for fullscreen mode.
var ScrollTranscript = kx.FC("ScrollTranscript", func(_ kx.NoProps) kx.Node {
	sheet := styles.Use(NewScrollTranscriptStyles)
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
	following, setFollowing := kx.UseState(true)

	scroll := uicomponents.UseScroll(uicomponents.ScrollOptions{
		FollowTail:     true,
		PageOnly:       true,
		RefOnly:        true,
		OnFollowChange: setFollowing,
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

	children = append(children, scrollFollowContext.Provider(scroll.Follow, ActiveStream()))

	return ui.Box.Style(
		sheet.Outer,
		ui.Box(ui.BoxProps{
			Key:      fmt.Sprintf("scroll-transcript-%d", epoch),
			Ref:      scroll.Ref,
			OnScroll: scroll.OnScroll,
			Style:    sheet.Viewport,
		}, children...),
		kx.If(!following(), func() kx.Node {
			return NewOutputIndicator.Props(NewOutputIndicatorProps{
				OnJump: scroll.JumpToBottom,
			})
		}),
	)
})

type NewOutputIndicatorProps struct {
	OnJump func()
}

var NewOutputIndicator = kx.FC("NewOutputIndicator", func(props NewOutputIndicatorProps) kx.Node {
	sheet := styles.Use(NewScrollTranscriptStyles)
	streaming := state.UseStream(state.StreamState.IsActive)

	if !streaming {
		return nil
	}

	return ui.Box(ui.BoxProps{
		Style: sheet.JumpBar,
		OnClick: func(*event.MouseEvent) {
			if props.OnJump != nil {
				props.OnJump()
			}
		},
	}, ui.Span.Style(sheet.JumpText, kx.Text("↓ New output · End to jump")))
})
