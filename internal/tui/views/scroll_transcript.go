package components

import (
	"fmt"

	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/kites"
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
			PaddingBottom(1).
			Scrollbar(uicomponents.StyledScrollbar(s)),
		JumpBar: common.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			JustifyContent(style.JustifyCenter).
			Hover(style.S().Background(styles.HoverBackground(s))),
		JumpText: common.Accent.Bold(true),
	}
}

// TranscriptInteractiveCtx enables click-to-expand on live transcript items
// (such as fullscreen [ScrollTranscript]), leaving inline scrollback items static.
var TranscriptInteractiveCtx = kx.CreateContext(false)

// TranscriptFollowCtx shares [ScrollTranscript]'s tail-follow callback with
// sibling chrome (tip bar, queue, tasks, alerts) so height changes below the
// viewport keep pinned tail output visible instead of clipping the last row.
var TranscriptFollowCtx = kx.CreateContext[kx.Ref[func()]](nil)

func useNotifyTranscriptResize(deps ...any) {
	followRef := kx.UseContext(TranscriptFollowCtx)
	kx.UseLayoutEffect(func() {
		if followRef != nil && followRef.Current != nil {
			followRef.Current()
		}
	}, deps...)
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
	linesBelowStore, _ := kx.UseStateFunc(func() *kites.Store[int] {
		return kites.Create(0)
	})

	scroll := uicomponents.UseScroll(uicomponents.ScrollOptions{
		FollowTail:     true,
		PageOnly:       true,
		RefOnly:        true,
		OnFollowChange: setFollowing,
		OnLinesBelowChange: func(n int) {
			linesBelowStore().Set(func(int) int { return n })
		},
	})

	prevEpoch := kx.UseRef(epoch)
	kx.UseEffect(func() {
		if epoch != prevEpoch.Current {
			prevEpoch.Current = epoch
			scroll.Reset()
		}
	}, epoch)

	followRef := kx.UseContext(TranscriptFollowCtx)
	kx.UseLayoutEffectCleanup(func() func() {
		if followRef == nil {
			return nil
		}

		followRef.Current = scroll.Follow

		return func() {
			followRef.Current = nil
		}
	}, followRef)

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

	onMouseDown, onMouseMove, onMouseUp := useKeepComposerFocus(slotActive)

	return ui.Box(
		ui.BoxProps{
			Style:       sheet.Outer,
			OnMouseDown: onMouseDown,
			OnMouseMove: onMouseMove,
			OnMouseUp:   onMouseUp,
		},
		TranscriptInteractiveCtx.Provider(true, ui.Box(ui.BoxProps{
			Key:      fmt.Sprintf("scroll-transcript-%d", epoch),
			Ref:      scroll.Ref,
			OnScroll: scroll.OnScroll,
			Style:    sheet.Viewport,
		}, children...)),
		kx.If(!following(), func() kx.Node {
			return NewOutputIndicator.Props(NewOutputIndicatorProps{
				LinesBelowStore: linesBelowStore(),
				OnJump:          scroll.JumpToBottom,
			})
		}),
	)
})

type NewOutputIndicatorProps struct {
	LinesBelowStore *kites.Store[int]
	OnJump          func()
}

var NewOutputIndicator = kx.FC("NewOutputIndicator", func(props NewOutputIndicatorProps) kx.Node {
	sheet := styles.Use(NewScrollTranscriptStyles)
	streaming := state.UseStream(state.StreamState.IsActive)
	linesBelow := kites.Use(props.LinesBelowStore, func(n int) int { return n })

	if !streaming {
		return nil
	}

	label := "↓ New output · End to jump"

	switch linesBelow {
	case 0:
	case 1:
		label = "↓ New output · 1 line below · End to jump"
	default:
		label = fmt.Sprintf("↓ New output · %d lines below · End to jump", linesBelow)
	}

	return ui.Box(ui.BoxProps{
		Style: sheet.JumpBar,
		OnClick: func(*event.MouseEvent) {
			if props.OnJump != nil {
				props.OnJump()
			}
		},
	}, ui.Span.Style(sheet.JumpText, kx.Text(label)))
})
