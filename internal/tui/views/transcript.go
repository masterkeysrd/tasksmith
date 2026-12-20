package components

import (
	"fmt"
	"time"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

// Transcript is the host component that prints the header and finalized items.
// In draft mode (!Frozen), Header and draft command outputs remain live children.
// When Frozen, the snapshot Header and items are frozen into trail.Static and flushed into scrollback.
var Transcript = kx.FC("Transcript", func(_ kx.NoProps) kx.Node {
	app := trail.UseApp()
	liveHeader := state.UseHeaderData()
	epoch := state.UseTranscript(func(s state.TranscriptState) int {
		return s.Epoch
	})
	frozen := state.UseTranscript(func(s state.TranscriptState) bool {
		return s.Frozen
	})
	items := state.UseTranscript(state.TranscriptState.SelectItems)

	width := int(ui.UseViewportSize().Width)
	hasScrollback := frozen && len(items) > 0
	lastWidth := kx.UseRef(0)
	latest := kx.UseRef(transcriptResizeSnapshot{})
	latest.Current = transcriptResizeSnapshot{
		width:         width,
		epoch:         epoch,
		hasScrollback: hasScrollback,
	}
	mounted := kx.UseRef(true)
	kx.UseEffectCleanup(func() func() {
		mounted.Current = true
		return func() { mounted.Current = false }
	})

	redrawGen, setRedrawGen := kx.UseState(0)
	generation := transcriptGeneration{epoch, redrawGen()}
	cleared, setCleared := kx.UseState(generation)

	kx.UseLayoutEffect(func() {
		if generation == cleared() {
			return
		}
		lastWidth.Current = width

		if app != nil {
			app.Clear()
			app.App().Post(func() { setCleared(generation) })
		} else {
			setCleared(generation)
		}
	}, generation)

	kx.UseEffectCleanup(func() func() {
		if !hasScrollback || lastWidth.Current == 0 {
			lastWidth.Current = width
			return nil
		}

		if width <= 0 || width == lastWidth.Current || app == nil {
			return nil
		}
		eng := app.App()
		targetWidth := width
		targetEpoch := epoch
		cancelled := false
		stopTimer := afterTranscriptResize(transcriptResizeDebounce, func() {
			eng.Post(func() {
				if cancelled || !mounted.Current {
					return
				}

				cur := latest.Current
				if !cur.hasScrollback || cur.width != targetWidth || cur.epoch != targetEpoch ||
					lastWidth.Current == targetWidth {
					return
				}
				setRedrawGen(redrawGen() + 1)
			})
		})

		return func() {
			cancelled = true
			stopTimer()
		}
	}, width, hasScrollback, epoch)

	var children []kx.Node

	if generation == cleared() {
		if !frozen {
			children = make([]kx.Node, 0, len(items)+1)
			children = append(children, Header.Props(HeaderProps{HeaderData: liveHeader, AnimateMascot: true}))

			for i, item := range items {
				if n := RenderTranscriptItem(item, i); n != nil {
					children = append(children, n)
				}
			}
		} else {
			if len(items) > 0 {
				children = []kx.Node{trail.Static(items, RenderTranscriptItem)}
			}
		}
	}

	return ui.Box(ui.BoxProps{
		Key: fmt.Sprintf("transcript-%d-%d", cleared().epoch, cleared().redraw),
		Style: style.S().
			FlexDirection(style.FlexColumn).
			Width(style.Pct(100)),
	}, children...)
})

// RenderTranscriptItem renders one finalized transcript item for either inline
// scrollback or fullscreen scrolling layouts.
func RenderTranscriptItem(item state.TranscriptItem, _ int) kx.Node {
	switch item.Kind {
	case state.TranscriptKindHeader:
		if d, ok := item.Data.(state.HeaderData); ok {
			return Header.Props(HeaderProps{HeaderData: d})
		}
	case state.TranscriptKindMessage:
		if m, ok := item.Data.(state.Message); ok {
			return Message.Props(MessageProps{Message: m})
		}
	case state.TranscriptKindTimeline:
		if e, ok := item.Data.(api.TimelineEntry); ok {
			return TimelineEvent.Props(e)
		}
	case state.TranscriptKindNotice:
		if d, ok := item.Data.(state.NoticeData); ok {
			return Notice.Props(d)
		}
	case state.TranscriptKindError:
		if d, ok := item.Data.(state.ErrorData); ok {
			return ErrorBanner.Props(d)
		}
	case state.TranscriptKindCommand:
		if d, ok := item.Data.(state.CommandData); ok {
			return CommandOutput.Props(d)
		}
	case state.TranscriptKindContextUsage:
		if d, ok := item.Data.(state.ContextUsageData); ok {
			return ContextUsage.Props(d)
		}
	case state.TranscriptKindTrimmed:
		if d, ok := item.Data.(state.TrimmedData); ok {
			return Notice.Props(state.NoticeData{Text: trimmedTranscriptNotice(d.Count)})
		}
	default:
		return nil
	}

	return nil
}

func trimmedTranscriptNotice(count int) string {
	noun := "items"
	if count == 1 {
		noun = "item"
	}

	return fmt.Sprintf(
		"%d earlier transcript %s not shown to limit memory use (showing the latest %d)",
		count,
		noun,
		state.MaxRetainedTranscriptItems,
	)
}

var transcriptResizeDebounce = 150 * time.Millisecond

var afterTranscriptResize = func(d time.Duration, fn func()) func() {
	t := time.AfterFunc(d, fn)
	return func() { t.Stop() }
}

type transcriptGeneration struct {
	epoch, redraw int
}

type transcriptResizeSnapshot struct {
	width         int
	epoch         int
	hasScrollback bool
}
