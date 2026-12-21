package components

import (
	"strings"
	"unicode/utf8"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/core/key"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ScrollViewerStyles struct {
	Outer    style.Style
	Header   style.Style
	Position style.Style
	Body     style.Style
	Empty    style.Style
	Viewport style.Style
}

func NewScrollViewerStyles(s *theme.Scheme) ScrollViewerStyles {
	common := styles.NewCommon(s)

	return ScrollViewerStyles{
		Outer:    common.Column.Width(style.Pct(100)),
		Header:   common.Row.Width(style.Pct(100)),
		Position: common.Muted.WhiteSpace(style.WhiteSpacePreWrap),
		Body:     common.Column,
		Empty:    common.Muted,
		Viewport: style.S().
			Width(style.Pct(100)).
			OverflowY(style.OverflowAuto).
			Scrollbar(StyledScrollbar(s)),
	}
}

// StyledScrollbar returns a theme-matched vertical scrollbar configuration.
func StyledScrollbar(s *theme.Scheme) style.Scrollbar {
	return style.Scrollbar{
		Y:                style.Some(true),
		TrackColor:       style.Some(s.Color.Border.Subtle),
		ThumbColor:       style.Some(s.Color.Border.Default),
		ThumbHoverColor:  style.Some(s.Color.Text.Secondary),
		ThumbActiveColor: style.Some(s.Color.Icon.Primary),
	}
}

const defaultScrollPageStep = 8

// ScrollViewerAction binds one or more keys to a custom action in [ScrollViewer].
type ScrollViewerAction struct {
	Keys    []string
	Handler func()
}

// ScrollViewerProps defines the properties for the [ScrollViewer] component.
type ScrollViewerProps struct {
	Header             []kx.Node
	HeaderMarginBottom int
	Meta               []kx.Node
	Markdown           string
	EmptyText          string
	InitialScroll      int
	OnScroll           func(pos int)
	MaxHeight          int
	OuterStyle         *style.Style
	ViewportStyle      *style.Style
	Disabled           bool
	FollowTail         bool
	ExtraDeps          []any
	OnClose            func()
	Actions            []ScrollViewerAction
	Bindings           []KeyBinding
}

// ScrollViewer renders a full scrollable Markdown or custom-node inspector with
// an optional header (showing "  •  line +N" when scrolled), static metadata,
// custom key actions, and a bottom [KeyboardHint] bar.
var ScrollViewer = kx.FCC("ScrollViewer", func(props ScrollViewerProps, bodyChildren ...kx.Node) kx.Node {
	sheet := styles.Use(NewScrollViewerStyles)
	winSize := ui.UseViewportSize()

	scroll := UseScroll(ScrollOptions{
		InitialPos: props.InitialScroll,
		FollowTail: props.FollowTail,
		ExtraDeps:  props.ExtraDeps,
		OnChange:   props.OnScroll,
	})

	trail.UseInput(func(input string, k event.KeyEvent) {
		if props.Disabled {
			return
		}

		for _, act := range props.Actions {
			if matchScrollViewerKeys(input, k, act.Keys) {
				if act.Handler != nil {
					act.Handler()
				}

				return
			}
		}

		if k.MatchString("esc", "escape") {
			if props.OnClose != nil {
				props.OnClose()
			}

			return
		}
		scroll.HandleKey(input, k)
	}, trail.InputOptions{IsActive: !props.Disabled})

	fullscreen := UseFullscreen()
	maxHeight := props.MaxHeight

	if maxHeight <= 0 {
		winHeight := int(winSize.Height)
		maxHeight = InspectorMaxHeight(winHeight, fullscreen, 18, 28)

		if !fullscreen && winHeight > 0 && maxHeight < 10 {
			maxHeight = 10
		}
	}

	var viewportContent kx.Node

	switch {
	case len(bodyChildren) > 0:
		viewportContent = ui.Box.Style(sheet.Body, bodyChildren...)
	case strings.TrimSpace(props.Markdown) != "":
		viewportContent = Markdown.Props(MarkdownProps{
			Source: props.Markdown,
		})
	case props.EmptyText != "":
		viewportContent = ui.Span.Style(sheet.Empty, kx.Text(props.EmptyText))
	}

	viewportStyle := sheet.Viewport.MaxHeight(style.Cells(maxHeight))
	if props.ViewportStyle != nil {
		viewportStyle = viewportStyle.Merge(*props.ViewportStyle)
	}

	outerStyle := sheet.Outer
	if props.OuterStyle != nil {
		outerStyle = outerStyle.Merge(*props.OuterStyle)
	}

	return ui.Box.Style(
		outerStyle,
		kx.If(len(props.Header) > 0, func() kx.Node {
			header := sheet.Header
			if props.HeaderMarginBottom > 0 {
				header = header.Margin(0, 0, props.HeaderMarginBottom, 0)
			}

			return ui.Box.Style(
				header,
				kx.Fragment(props.Header...),
				kx.If(!scroll.AutoScroll && scroll.Pos > 0, func() kx.Node {
					return ui.Span.Style(sheet.Position, kx.Textf("  •  line +%d", scroll.Pos))
				}),
			)
		}),
		kx.Fragment(props.Meta...),
		ui.Box(ui.BoxProps{
			Ref:      scroll.Ref,
			Style:    viewportStyle,
			OnScroll: scroll.OnScroll,
		}, viewportContent),
		kx.If(len(props.Bindings) > 0, func() kx.Node {
			return KeyboardHint.Props(KeyboardHintProps{
				Bindings: props.Bindings,
			})
		}),
	)
})

// ScrollOptions configures [UseScroll].
type ScrollOptions struct {
	InitialPos int
	PageStep   int
	FollowTail bool
	PageOnly   bool
	// RefOnly keeps scroll position and auto-scroll state in refs instead of
	// scheduling component re-renders on scroll changes. Use this when the
	// caller does not render Pos or AutoScroll (e.g. a full transcript viewport).
	RefOnly bool
	// OnFollowChange is called whenever tail-following pauses or resumes.
	OnFollowChange func(following bool)
	// OnLinesBelowChange is called when the count of lines below the viewport
	// changes while detached from the bottom.
	OnLinesBelowChange func(linesBelow int)
	ExtraDeps          []any
	OnChange           func(pos int)
}

// ScrollState exposes the element ref, current offset, and key/scroll handlers returned by [UseScroll].
type ScrollState struct {
	Ref          kx.Ref[dom.Element]
	Pos          int
	AutoScroll   bool
	SetPos       func(pos int)
	Reset        func()
	Follow       func()
	JumpToBottom func()
	LinesBelow   func() int
	HandleKey    func(input string, k event.KeyEvent) bool
	OnScroll     func(*event.ScrollEvent)
}

// UseScroll manages vertical scroll state and layout-effect synchronization for a
// scrollable [ui.Box].
func UseScroll(opts ScrollOptions) ScrollState {
	pageStep := opts.PageStep
	if pageStep <= 0 {
		pageStep = defaultScrollPageStep
	}
	initialPos := max(0, opts.InitialPos)

	_, setPosState := kx.UseState(initialPos)
	_, setAutoScrollState := kx.UseState(opts.FollowTail)
	posRef := kx.UseRef(initialPos)
	autoScrollRef := kx.UseRef(opts.FollowTail)
	lastLinesBelowRef := kx.UseRef(0)
	boxRef := kx.UseRef[dom.Element](nil)

	maxScroll := func() int {
		el := boxRef.Current
		if el == nil {
			return 0
		}

		return max(0, int(el.ScrollHeight()-el.ClientHeight()))
	}

	linesBelow := func() int {
		return max(0, maxScroll()-posRef.Current)
	}

	notifyLinesBelow := func() {
		if opts.OnLinesBelowChange == nil {
			return
		}

		next := 0
		if !autoScrollRef.Current {
			next = linesBelow()
		}

		if next == lastLinesBelowRef.Current {
			return
		}
		lastLinesBelowRef.Current = next
		opts.OnLinesBelowChange(next)
	}

	setAutoScroll := func(next bool) {
		if next == autoScrollRef.Current {
			return
		}
		autoScrollRef.Current = next

		if !opts.RefOnly {
			setAutoScrollState(next)
		}

		if opts.OnFollowChange != nil {
			opts.OnFollowChange(next)
		}

		notifyLinesBelow()
	}

	setPos := func(next int) {
		next = max(0, min(next, maxScroll()))

		if next != posRef.Current {
			posRef.Current = next

			if !opts.RefOnly {
				setPosState(next)
			}

			if opts.OnChange != nil {
				opts.OnChange(next)
			}
		}

		if opts.RefOnly {
			if el := boxRef.Current; el != nil {
				if _, rawY := el.Scroll(); int(rawY) != next {
					el.ScrollTo(0, float32(next))
				}
			}
		}
	}

	kx.UseLayoutEffectEveryRender(func() {
		if el := boxRef.Current; el != nil {
			next := posRef.Current
			if autoScrollRef.Current {
				next = maxScroll()
			}
			setPos(next)

			if _, rawY := el.Scroll(); int(rawY) != next {
				el.ScrollTo(0, float32(next))
			}
		}
	})

	onScroll := func(_ *event.ScrollEvent) {
		el := boxRef.Current
		if el == nil {
			return
		}

		_, rawY := el.Scroll()
		limit := maxScroll()
		next := max(0, min(int(rawY), limit))

		if opts.FollowTail {
			setAutoScroll(next >= limit)
		} else if next < limit {
			setAutoScroll(false)
		}

		setPos(next)
		notifyLinesBelow()
	}

	reset := func() {
		setAutoScroll(opts.FollowTail)
		posRef.Current = 0
		lastLinesBelowRef.Current = 0

		if !opts.RefOnly {
			setPosState(0)
		}
	}

	follow := func() {
		el := boxRef.Current
		if el == nil {
			return
		}

		if !autoScrollRef.Current {
			notifyLinesBelow()
			return
		}

		limit := maxScroll()
		posRef.Current = limit

		if _, rawY := el.Scroll(); int(rawY) != limit {
			el.ScrollTo(0, float32(limit))
		}
	}

	jumpToBottom := func() {
		if opts.FollowTail {
			setAutoScroll(true)
		}
		setPos(maxScroll())
	}

	scrollBy := func(delta int) {
		limit := maxScroll()
		next := max(0, min(posRef.Current+delta, limit))

		if opts.FollowTail {
			setAutoScroll(next >= limit)
		} else if next < limit {
			setAutoScroll(false)
		}

		setPos(next)
		notifyLinesBelow()
	}

	handleKey := func(input string, k event.KeyEvent) bool {
		unmodified := k.Mod&^(key.ModShift|key.ModCapsLock) == 0

		if (unmodified && (input == "G" || k.MatchString("G"))) || k.MatchString("end") {
			jumpToBottom()
			return true
		}

		if (unmodified && (input == "g" || k.MatchString("g"))) || k.MatchString("home") {
			setAutoScroll(false)
			setPos(0)

			return true
		}

		if opts.PageOnly {
			switch {
			case k.MatchString("pgup", "ctrl+u", "ctrl+b"):
				scrollBy(-pageStep)
				return true
			case k.MatchString("pgdown", "ctrl+d", "ctrl+f"):
				scrollBy(pageStep)
				return true
			default:
				return false
			}
		}

		switch {
		case k.MatchString("up", "k", "ctrl+p"):
			scrollBy(-1)
			return true
		case k.MatchString("down", "j", "ctrl+n"):
			scrollBy(1)
			return true
		case k.MatchString("pgup", "b", "ctrl+u", "ctrl+b"):
			scrollBy(-pageStep)
			return true
		case input == " " || k.MatchString("pgdown", "space", "f", "ctrl+d", "ctrl+f"):
			scrollBy(pageStep)
			return true
		default:
			return false
		}
	}

	return ScrollState{
		Ref:          boxRef,
		Pos:          posRef.Current,
		AutoScroll:   autoScrollRef.Current,
		SetPos:       setPos,
		Reset:        reset,
		Follow:       follow,
		JumpToBottom: jumpToBottom,
		LinesBelow:   linesBelow,
		HandleKey:    handleKey,
		OnScroll:     onScroll,
	}
}

func matchScrollViewerKeys(input string, k event.KeyEvent, keys []string) bool {
	for _, keyName := range keys {
		if utf8.RuneCountInString(keyName) == 1 {
			if k.Mod&^(key.ModShift|key.ModCapsLock) != 0 {
				continue
			}

			if input == keyName || k.MatchString(keyName) {
				return true
			}

			continue
		}

		if k.MatchString(keyName) {
			return true
		}
	}

	return false
}
