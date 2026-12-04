package command

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func (r *Registry) registerUsageCommand() {
	r.Register(Command{
		Name:        "usage",
		Usage:       "/usage [session|workspace|global|quotas]",
		Description: "Browse token usage, cost, cache and tool metrics",
		Handler:     r.handleUsage,
	})
}

type usageTab = queries.Scope

const (
	usageTabSession   = queries.ScopeSession
	usageTabWorkspace = queries.ScopeWorkspace
	usageTabGlobal    = queries.ScopeGlobal
	usageTabQuotas    = queries.ScopeQuotas
)

func (r *Registry) handleUsage(args []string) error {
	tab := usageTabSession

	if len(args) > 1 {
		return fmt.Errorf("usage: /usage [session|workspace|global|quotas]")
	}

	if len(args) == 1 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "session":
		case "workspace":
			tab = usageTabWorkspace
		case "global":
			tab = usageTabGlobal
		case "quotas":
			tab = usageTabQuotas
		default:
			return fmt.Errorf("unknown usage view %q (expected session, workspace, global or quotas)", args[0])
		}
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kitex.Node {
			return usageBrowser.Props(usageBrowserProps{slotID: slotID, tab: tab})
		},
	}))

	return nil
}

type usageBrowserProps struct {
	slotID string
	tab    usageTab
}

// usageViewRows is how many lines of a usage view are visible at once.
const usageViewRows = 22

// usageBrowser renders the /usage slot: Session, Workspace, Global, and Quotas
// tabs with group-by, range, and model-list hotkeys.
var usageBrowser = kitex.FC("UsageBrowser", func(props usageBrowserProps) kitex.Node {
	return reportPanel.Props(
		reportPanelProps{Title: "Usage", Active: props.tab, slotID: props.slotID, Tabs: []uicomponents.Tab{
			{Label: "Session", Content: func() kitex.Node { return sessionUsageTab() }},
			{Label: "Workspace", Content: func() kitex.Node { return summaryUsageTab.Props(usageTabWorkspace) }},
			{Label: "Global", Content: func() kitex.Node { return summaryUsageTab.Props(usageTabGlobal) }},
			{Label: "Quotas", Content: func() kitex.Node { return quotaUsageTab() }},
		}},
	)
})

var sessionUsageTab = kitex.FC("SessionUsageTab", func(_ kitex.NoProps) kitex.Node {
	st := controller.Use()
	_ = state.UseUsageTotals()

	lines := []usageLine{{Text: "No active session.", Style: lineDim}}
	if st.Session.Get().Session != nil {
		lines = sessionLines(st.Session.Get().Usage, time.Now())
	}
	offset, setOffset := kitex.UseState(0)
	_, refresh := kitex.UseState(0)

	return reportBody.Props(
		reportBodyProps{
			Lines:     lines,
			Offset:    offset(),
			SetOffset: setOffset,
			Refresh:   func() { refresh.Update(func(n int) int { return n + 1 }) },
		},
	)
})

var quotaUsageTab = kitex.FC("QuotaUsageTab", func(_ kitex.NoProps) kitex.Node {
	st := controller.Use()
	_ = state.UseQuota()
	winSize := kitex.UseViewportSize()
	showModels, setShowModels := kitex.UseState(false)
	offset, setOffset := kitex.UseState(0)

	viewWidth := wrapWidth
	if winSize.Width > 0 {
		viewWidth = max(48, winSize.Width-2)
	}
	period := usageRanges[2]
	usageQuery := queries.UseUsage(usageTabQuotas, usageGroupKeys[0].By, period.Key, period.since)
	failure := queryErrorMessage(usageQuery.Error)
	loading := usageQuery.IsLoading

	var lines []usageLine
	now := time.Now()

	switch {
	case loading:
		lines = []usageLine{{Text: "Loading quotas...", Style: lineDim}}
	case failure != "":
		lines = []usageLine{{Text: "Could not load quotas: " + failure, Style: lineWarn}}
	default:
		lines = quotaLines(
			usageQuery.Data.Quotas,
			st.Session.Get().Quota,
			st.Session.Get().ActiveModelID(),
			now,
			quotaOptions{Width: viewWidth, ShowModels: showModels()},
		)
	}
	var actions []uicomponents.KeyAction

	label := "Models"
	if showModels() {
		label = "Hide models"
	}
	actions = append(actions, uicomponents.KeyAction{
		Keys: []string{"m"}, Label: label,
		OnPress: func() {
			setShowModels(!showModels())
			setOffset(0)
		},
	})

	return reportBody.Props(
		reportBodyProps{
			Lines:     lines,
			Actions:   actions,
			Offset:    offset(),
			SetOffset: setOffset,
			Refresh:   usageQuery.Refetch,
		},
	)
})

var summaryUsageTab = kitex.FC("SummaryUsageTab", func(scope usageTab) kitex.Node {
	groupIdx, setGroup := kitex.UseState(0)
	group := usageGroupKeys[groupIdx()].By
	rangeIdx, setRangeIdx := kitex.UseState(2)
	offset, setOffset := kitex.UseState(0)
	period := usageRanges[rangeIdx()]
	usageQuery := queries.UseUsage(scope, group, period.Key, period.since)

	failure := queryErrorMessage(usageQuery.Error)
	loading := usageQuery.IsLoading

	var lines []usageLine

	switch {
	case loading:
		lines = []usageLine{{Text: "Loading usage...", Style: lineDim}}
	case failure != "":
		lines = []usageLine{{Text: "Could not load usage: " + failure, Style: lineWarn}}
	default:
		lines = summaryLines(usageQuery.Data.Summary, usageRanges[rangeIdx()].Label)
	}
	var actions []uicomponents.KeyAction

	meta := fmt.Sprintf("group: %s · range: %s", group, period.Key)
	if usageQuery.IsFetching && !loading {
		meta += " · refreshing…"
	}

	selectGroup := func(i int) {
		setGroup(i)
		setOffset(0)
	}

	actions = append(actions, uicomponents.KeyAction{
		Keys: []string{"g"}, Hint: "g/m/p/a/u/i/d", Label: "Group by",
		OnPress: func() { selectGroup((groupIdx() + 1) % len(usageGroupKeys)) },
	})
	for i, g := range usageGroupKeys {
		actions = append(actions, uicomponents.KeyAction{
			Keys: []string{g.Key}, OnPress: func() { selectGroup(i) },
		})
	}

	return reportBody.Props(
		reportBodyProps{
			Lines:     lines,
			Actions:   actions,
			Offset:    offset(),
			SetOffset: setOffset,
			Refresh:   usageQuery.Refetch,
			Meta:      meta,
			NextRange: func() { setRangeIdx((rangeIdx() + 1) % len(usageRanges)) },
		},
	)
})

func queryErrorMessage(err error) string {
	if err == nil {
		return ""
	}

	if errors.Is(err, queries.ErrClientUnavailable) {
		return "Client unavailable."
	}

	return err.Error()
}

type reportPanelProps struct {
	Title  string
	Tabs   []uicomponents.Tab
	Active usageTab
	slotID string
}

var reportPanel = kitex.FC("ReportPanel", func(p reportPanelProps) kitex.Node {
	st := controller.Use()
	sheet := styles.Use(newReportPanelStyles)

	return uicomponents.Tabs(
		uicomponents.TabsProps{
			Header:        renderUsageLine(sheet, usageLine{Text: p.Title, Style: lineHeading}),
			Tabs:          p.Tabs,
			DefaultActive: int(p.Active),
			Numbered:      true,
			ArrowKeys:     true,
			SwitchHint:    "←/→",
			SwitchLabel:   "Tab",
			FooterActions: []uicomponents.KeyAction{
				{
					Keys:    []string{"esc", "escape", "q"},
					Label:   "Close",
					OnPress: func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, p.slotID)) },
				},
			},
		},
	)
})

type reportBodyProps struct {
	Meta      string
	Lines     []usageLine
	Offset    int
	SetOffset func(int)
	Actions   []uicomponents.KeyAction
	NextRange func()
	Refresh   func()
}

type reportPanelStyles struct {
	Body, Label style.Style
	Lines       []style.Style
}

func newReportPanelStyles(s *theme.Scheme) reportPanelStyles {
	common := styles.NewCommon(s)
	label := style.S().
		Foreground(s.Color.Icon.Primary).
		WhiteSpace(style.WhiteSpacePre)

	return reportPanelStyles{
		Body:  common.Column.MarginBottom(1),
		Label: label,
		Lines: []style.Style{
			lineNormal:  common.Primary,
			lineHeading: label.Bold(true),
			lineDim:     common.Secondary,
			lineMuted:   common.Muted,
			lineTrack:   style.S().Foreground(s.Color.Text.Disabled),
			lineAccent:  common.Accent,
			lineWarn:    common.Warning,
			lineDanger:  common.Error,
			lineGood:    common.Success,
		},
	}
}

var reportBody = kitex.FC("ReportBody", func(p reportBodyProps) kitex.Node {
	st := styles.Use(newReportPanelStyles)
	maxOffset := max(0, len(p.Lines)-usageViewRows)
	pos := min(p.Offset, maxOffset)
	end := min(len(p.Lines), pos+usageViewRows)
	scroll := func(delta int) func() {
		return func() {
			if p.SetOffset != nil {
				p.SetOffset(min(maxOffset, max(0, pos+delta)))
			}
		}
	}

	actions := []uicomponents.KeyAction{
		{Keys: []string{"up", "k", "ctrl+p"}, Hint: "↑/↓", Label: "Scroll", OnPress: scroll(-1)},
		{Keys: []string{"down", "j", "ctrl+n"}, OnPress: scroll(1)},
		{Keys: []string{"pgup", "b", "ctrl+u", "ctrl+b"}, OnPress: scroll(-usageViewRows)},
		{
			Keys:    []string{"pgdown", "space", "f", "ctrl+d", "ctrl+f"},
			OnPress: scroll(usageViewRows),
		},
	}

	actions = append(actions, p.Actions...)
	if p.NextRange != nil {
		actions = append(
			actions,
			uicomponents.KeyAction{
				Keys:    []string{"t"},
				Label:   "Range",
				OnPress: func() { p.NextRange(); p.SetOffset(0) },
			},
		)
	}
	actions = append(actions, uicomponents.KeyAction{Keys: []string{"r"}, Label: "Refresh", OnPress: p.Refresh})
	uicomponents.UseTabChrome(uicomponents.TabChrome{Actions: actions, Meta: p.Meta})

	return kitex.Box.Style(st.Body,
		kitex.Map(p.Lines[pos:end], func(l usageLine, _ int) kitex.Node { return renderUsageLine(st, l) }),
		kitex.If(maxOffset > 0, func() kitex.Node {
			return renderUsageLine(st, usageLine{
				Text:  fmt.Sprintf("lines %d-%d of %d", pos+1, end, len(p.Lines)),
				Style: lineMuted,
			})
		}),
	)
})

func renderUsageLine(st reportPanelStyles, l usageLine) kitex.Node {
	span := func(text string, face style.Style) kitex.Node {
		return kitex.Span.Style(face.WhiteSpace(style.WhiteSpacePre), kitex.Text(text))
	}

	if len(l.Spans) > 0 {
		return kitex.Box(kitex.BoxProps{}, kitex.Map(l.Spans, func(sp usageSpan, _ int) kitex.Node {
			return span(sp.Text, st.Lines[sp.Style].Bold(sp.Bold || sp.Style == lineHeading))
		}))
	}

	text := cmp.Or(l.Text, " ")
	if l.LabelLen > 0 && l.LabelLen <= len(text) {
		return kitex.Box(
			kitex.BoxProps{},
			span(text[:l.LabelLen], st.Label),
			span(text[l.LabelLen:], st.Lines[l.Style]),
		)
	}

	return kitex.Box(kitex.BoxProps{}, span(text, st.Lines[l.Style]))
}
