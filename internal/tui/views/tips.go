package components

import (
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
	"github.com/masterkeysrd/tasksmith/internal/ui/tips"
)

const (
	tipLabel                = "Tip: "
	tipChromeWidthCells     = 2 // 1-cell left border + 1-cell left padding
	copyNoticeGapCells      = 1
	copyNoticeDuration      = 2500 * time.Millisecond
	defaultIdleTickInterval = 30 * time.Second
	defaultTurnTickInterval = time.Second
	minTipContentWidthCells = 8
)

// TipBarStyles holds themed styles for TipBar.
type TipBarStyles struct {
	Row           style.Style
	NoticeOnlyRow style.Style
	TipFill       style.Style
	Label         style.Style
	Text          style.Style
	CopyNotice    style.Style
}

// NewTipBarStyles constructs TipBarStyles from the active theme scheme.
func NewTipBarStyles(s *theme.Scheme) TipBarStyles {
	common := styles.NewCommon(s)

	return TipBarStyles{
		Row: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			Width(style.Pct(100)).
			AlignItems(style.AlignStart),
		NoticeOnlyRow: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			Width(style.Pct(100)).
			JustifyContent(style.JustifyEnd),
		TipFill: style.S().
			Display(style.DisplayFlex).
			Flex(1).
			MinWidth(style.Cells(0)),
		Label: common.Secondary.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Text: common.Muted.
			WhiteSpace(style.WhiteSpacePre),
		CopyNotice: common.Accent.
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0).
			PaddingLeft(copyNoticeGapCells),
	}
}

// TipBarProps configures optional clock, selector, and polling interval
// overrides for TipBar. Zero values use production defaults.
type TipBarProps struct {
	Now                func() time.Time
	Selector           *tips.Selector
	Interval           time.Duration
	CopyNoticeDuration time.Duration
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
	appStore := state.AppCtx.Store()
	width := int(ui.UseViewportSize().Width)
	tipsEnabled := state.UseTipsEnabled()
	copyNotice := state.UseCopyNotice()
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

	noticeDelay := copyNoticeTimeout(copyNotice.Text, props.CopyNoticeDuration)
	kx.UseTimeout(func() {
		if copyNotice.Text != "" {
			appStore.Update(kites.Bind((*state.AppState).ClearCopyNotice, copyNotice.Seq))
		}
	}, noticeDelay, appStore, copyNotice.Seq, copyNotice.Text)

	suppressAll := hasSlot || stream.WaitingPrompt
	showTips := tipsEnabled && !suppressAll
	isIdleStatus := stream.Status == "" || stream.Status == api.StatusIdle
	hasHistory := hasSession && frozen && !lastActivityAt.IsZero()
	isIdleWithHistory := showTips && hasHistory && !stream.Streaming && isIdleStatus
	isDraft := showTips && !frozen && !stream.Streaming
	isActiveStreaming := showTips && stream.Streaming && !stream.TurnStartedAt.IsZero()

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
	case suppressAll:
	case !tipsEnabled:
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

	noticeText := ""
	if !suppressAll {
		noticeText = fitCopyNotice(copyNotice.Text, width)
	}

	tipMaxWidth := width
	if width > 0 && noticeText != "" {
		tipMaxWidth = width - ansi.StringWidth(noticeText) - copyNoticeGapCells
	}

	if tipText != "" {
		if width > 0 && tipMaxWidth <= 0 {
			tipText = ""
		} else {
			tipText = fitTipLine(tipText, tipMaxWidth)
		}
	}

	useNotifyTranscriptResize(tipText != "" || noticeText != "")

	if suppressAll || (tipText == "" && noticeText == "") {
		return nil
	}

	if tipText == "" {
		return ui.Box.Style(
			sheet.NoticeOnlyRow,
			ui.Span.Style(sheet.CopyNotice, kx.Text(noticeText)),
		)
	}

	tipNode := uicomponents.Alert.Props(
		uicomponents.AlertProps{
			Tone:   uicomponents.ToneAccent,
			Inline: true,
		},
		ui.Span.Style(sheet.Label, kx.Text(tipLabel)),
		ui.Span.Style(sheet.Text, kx.Text(tipText)),
	)

	if noticeText == "" {
		return tipNode
	}

	return ui.Box.Style(
		sheet.Row,
		ui.Box.Style(sheet.TipFill, tipNode),
		ui.Span.Style(sheet.CopyNotice, kx.Text(noticeText)),
	)
})

// FormatCopyNotice formats the transient right-aligned clipboard copy confirmation.
func FormatCopyNotice(text string) string {
	n := utf8.RuneCountInString(text)
	if n == 1 {
		return "copied 1 char to clipboard"
	}

	return fmt.Sprintf("copied %d chars to clipboard", n)
}

func copyNoticeTimeout(text string, override time.Duration) time.Duration {
	if text == "" {
		return 0
	}

	if override > 0 {
		return override
	}

	return copyNoticeDuration
}

func fitCopyNotice(text string, viewportWidth int) string {
	if text == "" || viewportWidth <= 0 {
		return text
	}

	if ansi.StringWidth(text) <= viewportWidth {
		return text
	}

	truncated, _ := strutils.TruncateLine(text, max(1, viewportWidth-1), "…")

	return truncated
}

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
