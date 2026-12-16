package components

import (
	"time"

	"github.com/charmbracelet/x/ansi"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/cli/tips"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const (
	tipLabel                = "Tip: "
	tipChromeWidthCells     = 2 // 1-cell left border + 1-cell left padding
	defaultIdleTickInterval = 30 * time.Second
	defaultTurnTickInterval = time.Second
	minTipContentWidthCells = 8
)

// TipBarStyles holds themed styles for TipBar.
type TipBarStyles struct {
	Label style.Style
	Text  style.Style
}

// NewTipBarStyles constructs TipBarStyles from the active theme scheme.
func NewTipBarStyles(s *theme.Scheme) TipBarStyles {
	common := styles.NewCommon(s)

	return TipBarStyles{
		Label: common.Secondary.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Text: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
	}
}

// TipBarProps configures optional clock, selector, and polling interval
// overrides for TipBar. Zero values use production defaults.
type TipBarProps struct {
	Now      func() time.Time
	Selector *tips.Selector
	Interval time.Duration
}

type tipStreamSnapshot struct {
	Streaming     bool
	Status        api.SessionStatus
	WaitingPrompt bool
	TurnStartedAt time.Time
}

type draftTipKey struct {
	gen   uint64
	epoch int
}

type cachedDraftTip struct {
	valid bool
	key   draftTipKey
	tip   tips.Tip
}

type cachedTurnTip struct {
	valid     bool
	startedAt time.Time
	tip       tips.Tip
}

// TipBar renders a single muted tip line above the composer for idle-session
// prompt-cache nudges, draft empty states, and long-running streaming turns.
var TipBar = kx.FC("TipBar", func(props TipBarProps) kx.Node {
	sheet := styles.Use(NewTipBarStyles)
	width := int(term.UseViewportSize().Width)
	tipsEnabled := state.UseTipsEnabled()
	hasSlot := state.UseHasActiveSlot()
	frozen := state.UseTranscript(func(s state.TranscriptState) bool {
		return s.Frozen
	})
	epoch := state.UseTranscript(func(s state.TranscriptState) int {
		return s.Epoch
	})
	stream := state.UseStream(func(s state.StreamState) tipStreamSnapshot {
		return tipStreamSnapshot{
			Streaming:     s.Streaming,
			Status:        s.Status,
			WaitingPrompt: s.WaitingPermission || s.WaitingQuestion || s.WaitingPlanReview,
			TurnStartedAt: s.TurnStartedAt,
		}
	})
	hasSession := state.UseSession(func(s state.SessionState) bool {
		return s.Session != nil
	})
	lastActivityAt := state.UseSession(state.SessionState.SelectLastActivityAt)
	draftGen := state.UseSession(state.SessionState.SelectDraftGen)
	hasAgentsMD := state.UseWorkspace(state.WorkspaceState.SelectHasAgentsMD)
	warningCount := len(state.UseWarnings())
	usingIconFallback := state.UseUsingIconFallback()

	selector := kx.UseMemo(func() *tips.Selector {
		if props.Selector != nil {
			return props.Selector
		}

		return tips.NewSelector()
	}, props.Selector)

	draftCache := kx.UseRef(cachedDraftTip{})
	turnCache := kx.UseRef(cachedTurnTip{})

	nowFn := props.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	hidden := !tipsEnabled || hasSlot || stream.WaitingPrompt
	isIdleStatus := stream.Status == "" || stream.Status == api.StatusIdle
	hasHistory := hasSession && frozen && !lastActivityAt.IsZero()
	isIdleWithHistory := !hidden && hasHistory && !stream.Streaming && isIdleStatus
	isDraft := !hidden && !frozen && !stream.Streaming
	isActiveStreaming := !hidden && stream.Streaming && !stream.TurnStartedAt.IsZero()

	now := nowFn()

	var idleElapsed time.Duration
	if isIdleWithHistory {
		idleElapsed = max(0, now.Sub(lastActivityAt))
	}

	var streamElapsed time.Duration
	if isActiveStreaming {
		streamElapsed = max(0, now.Sub(stream.TurnStartedAt))
	}

	needStreamTick := isActiveStreaming && streamElapsed < tips.StreamingTipDelay
	needIdleTick := isIdleWithHistory && idleElapsed < tips.IdleClearThreshold

	tickInterval := resolveTipTickInterval(needStreamTick, needIdleTick, props.Interval)

	_, setTick := kx.UseState(0)
	kx.UseInterval(func() {
		setTick.Update(func(n int) int { return n + 1 })
	}, tickInterval)

	tipCtx := tips.Context{
		HasAgentsMD:       hasAgentsMD,
		WarningCount:      warningCount,
		HasHistory:        hasSession && frozen,
		UsingIconFallback: usingIconFallback,
	}

	if isDraft {
		key := draftTipKey{gen: draftGen, epoch: epoch}
		if !draftCache.Current.valid ||
			draftCache.Current.key != key ||
			!draftCache.Current.tip.Matches(tipCtx) {
			if next, ok := selector.Next(tipCtx); ok {
				draftCache.Current = cachedDraftTip{
					valid: true,
					key:   key,
					tip:   next,
				}
			} else {
				draftCache.Current = cachedDraftTip{}
			}
		}
	}

	if isActiveStreaming {
		if !turnCache.Current.valid ||
			!turnCache.Current.startedAt.Equal(stream.TurnStartedAt) ||
			!turnCache.Current.tip.Matches(tipCtx) {
			if next, ok := selector.Next(tipCtx); ok {
				turnCache.Current = cachedTurnTip{
					valid:     true,
					startedAt: stream.TurnStartedAt,
					tip:       next,
				}
			} else {
				turnCache.Current = cachedTurnTip{}
			}
		}
	} else if !stream.Streaming {
		turnCache.Current = cachedTurnTip{}
	}

	var tipText string

	switch {
	case hidden:
		return nil
	case isIdleWithHistory:
		tipText = tips.IdleTip(idleElapsed)
	case isDraft:
		if draftCache.Current.valid {
			tipText = draftCache.Current.tip.Text
		}
	case isActiveStreaming && streamElapsed >= tips.StreamingTipDelay:
		if turnCache.Current.valid {
			tipText = turnCache.Current.tip.Text
		}
	}

	if tipText == "" {
		return nil
	}

	tipText = fitTipLine(tipText, width)
	if tipText == "" {
		return nil
	}

	return uicomponents.Alert.Props(
		uicomponents.AlertProps{
			Tone:   uicomponents.ToneAccent,
			Inline: true,
		},
		term.Span.Style(sheet.Label, kx.Text(tipLabel)),
		term.Span.Style(sheet.Text, kx.Text(tipText)),
	)
})

func resolveTipTickInterval(needStreamTick, needIdleTick bool, override time.Duration) time.Duration {
	if !needStreamTick && !needIdleTick {
		return 0
	}

	if override > 0 {
		return override
	}

	if needStreamTick {
		return defaultTurnTickInterval
	}

	return defaultIdleTickInterval
}

func fitTipLine(text string, viewportWidth int) string {
	if viewportWidth <= 0 {
		return text
	}

	avail := viewportWidth - tipChromeWidthCells - len(tipLabel)
	if avail < minTipContentWidthCells {
		return ""
	}

	if ansi.StringWidth(text) <= avail {
		return text
	}

	truncated, _ := strutils.TruncateLine(text, max(1, avail-1), "…")

	return truncated
}
