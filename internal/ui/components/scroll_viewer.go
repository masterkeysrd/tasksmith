package components

import (
	"strings"
	"unicode/utf8"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/key"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const defaultScrollPageStep = 8

// ScrollOptions configures [UseScroll].
type ScrollOptions struct {
	InitialPos int
	PageStep   int
	FollowTail bool
	PageOnly   bool
	ExtraDeps  []any
	OnChange   func(pos int)
}

// ScrollState exposes the element ref, current offset, and key handler returned by [UseScroll].
type ScrollState struct {
	Ref        kitex.Ref[dom.Element]
	Pos        int
	AutoScroll bool
	SetPos     func(pos int)
	Reset      func()
	HandleKey  func(input string, k event.KeyEvent) bool
}

// UseScroll manages vertical scroll state and layout-effect synchronization for a
// scrollable [kitex.Box].
func UseScroll(opts ScrollOptions) ScrollState {
	pageStep := opts.PageStep
	if pageStep <= 0 {
		pageStep = defaultScrollPageStep
	}
	initialPos := max(0, opts.InitialPos)

	pos, setPosState := kitex.UseState(initialPos)
	autoScroll, setAutoScroll := kitex.UseState(opts.FollowTail)
	boxRef := kitex.UseRef[dom.Element](nil)

	maxScroll := func() int {
		el := boxRef.Current
		if el == nil {
			return 0
		}

		_, bottom := el.OwnerDocument().DefaultView().GetMaxScroll(el)

		return bottom
	}

	setPos := func(next int) {
		next = max(0, min(next, maxScroll()))

		if next != pos() {
			setPosState(next)

			if opts.OnChange != nil {
				opts.OnChange(next)
			}
		}
	}

	kitex.UseLayoutEffectEveryRender(func() {
		if el := boxRef.Current; el != nil {
			next := pos()
			if autoScroll() {
				next = maxScroll()
			}
			setPos(next)
			el.ScrollTo(0, pos())
		}
	})

	reset := func() {
		setAutoScroll(opts.FollowTail)
		setPos(0)
	}

	handleKey := func(input string, k event.KeyEvent) bool {
		unmodified := k.Mod&^(key.ModShift|key.ModCapsLock) == 0

		if (unmodified && (input == "G" || k.MatchString("G"))) || k.MatchString("end") {
			if opts.FollowTail {
				setAutoScroll(true)
			}
			setPos(maxScroll())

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
				setAutoScroll(false)
				setPos(max(0, pos()-pageStep))

				return true
			case k.MatchString("pgdown", "ctrl+d", "ctrl+f"):
				setPos(pos() + pageStep)
				return true
			default:
				return false
			}
		}

		switch {
		case k.MatchString("up", "k", "ctrl+p"):
			setAutoScroll(false)
			setPos(max(0, pos()-1))

			return true
		case k.MatchString("down", "j", "ctrl+n"):
			setPos(pos() + 1)
			return true
		case k.MatchString("pgup", "b", "ctrl+u", "ctrl+b"):
			setAutoScroll(false)
			setPos(max(0, pos()-pageStep))

			return true
		case input == " " || k.MatchString("pgdown", "space", "f", "ctrl+d", "ctrl+f"):
			setPos(pos() + pageStep)
			return true
		default:
			return false
		}
	}

	return ScrollState{
		Ref:        boxRef,
		Pos:        pos(),
		AutoScroll: autoScroll(),
		SetPos:     setPos,
		Reset:      reset,
		HandleKey:  handleKey,
	}
}

// ScrollViewerAction binds one or more keys to a custom action in [ScrollViewer].
type ScrollViewerAction struct {
	Keys    []string
	Handler func()
}

// ScrollViewerProps defines the properties for the [ScrollViewer] component.
type ScrollViewerProps struct {
	Header             []kitex.Node
	HeaderMarginBottom int
	Meta               []kitex.Node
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

// ScrollViewer renders a full scrollable Markdown or custom-node inspector with
// an optional header (showing "  •  line +N" when scrolled), static metadata,
// custom key actions, and a bottom [KeyboardHint] bar.
func ScrollViewer(props ScrollViewerProps, children ...kitex.Node) kitex.Node {
	return scrollViewerFC.Props(props, children...)
}

var scrollViewerFC = kitex.FCC("ScrollViewer", func(props ScrollViewerProps, bodyChildren ...kitex.Node) kitex.Node {
	sheet := styles.Use(newScrollViewerStyles)
	winSize := kitex.UseViewportSize()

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

	maxHeight := props.MaxHeight
	if maxHeight <= 0 {
		if winSize.Height > 0 {
			maxHeight = max(10, min(28, winSize.Height-6))
		} else {
			maxHeight = 18
		}
	}

	var viewportContent kitex.Node

	switch {
	case len(bodyChildren) > 0:
		viewportContent = kitex.Box.Style(sheet.Body, bodyChildren...)
	case strings.TrimSpace(props.Markdown) != "":
		viewportContent = Markdown(MarkdownProps{Source: props.Markdown})
	case props.EmptyText != "":
		viewportContent = kitex.Span.Style(sheet.Empty, kitex.Text(props.EmptyText))
	}

	viewportStyle := sheet.Viewport.MaxHeight(style.Cells(maxHeight))
	if props.ViewportStyle != nil {
		viewportStyle = viewportStyle.Merge(*props.ViewportStyle)
	}

	outerStyle := sheet.Outer
	if props.OuterStyle != nil {
		outerStyle = outerStyle.Merge(*props.OuterStyle)
	}

	return kitex.Box.Style(
		outerStyle,
		kitex.If(len(props.Header) > 0, func() kitex.Node {
			header := sheet.Header
			if props.HeaderMarginBottom > 0 {
				header = header.Margin(0, 0, props.HeaderMarginBottom, 0)
			}

			return kitex.Box.Style(
				header,
				kitex.Fragment(props.Header...),
				kitex.If(!scroll.AutoScroll && scroll.Pos > 0, func() kitex.Node {
					return kitex.Span.Style(sheet.Position, kitex.Textf("  •  line +%d", scroll.Pos))
				}),
			)
		}),
		kitex.Fragment(props.Meta...),
		kitex.Box(kitex.BoxProps{Ref: scroll.Ref, Style: viewportStyle}, viewportContent),
		kitex.If(
			len(props.Bindings) > 0,
			func() kitex.Node { return KeyboardHint(KeyboardHintProps{Bindings: props.Bindings}) },
		),
	)
})

type scrollViewerStyles struct {
	Outer    style.Style
	Header   style.Style
	Position style.Style
	Body     style.Style
	Empty    style.Style
	Viewport style.Style
}

func newScrollViewerStyles(s *theme.Scheme) scrollViewerStyles {
	common := styles.NewCommon(s)

	return scrollViewerStyles{
		Outer:    common.Column.Width(style.Percent(100)),
		Header:   common.Row.Width(style.Percent(100)),
		Position: common.Muted.WhiteSpace(style.WhiteSpacePreWrap),
		Body:     common.Column,
		Empty:    common.Muted,
		Viewport: style.S().
			Width(style.Percent(100)).
			OverflowY(style.OverflowAuto).
			ScrollbarY(true),
	}
}
