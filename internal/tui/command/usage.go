package command

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/queries"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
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
		Data: func(slotID string) kx.Node {
			return UsageBrowser.Props(UsageBrowserProps{SlotID: slotID, Tab: tab})
		},
	}))

	return nil
}

type ReportPanelStyles struct {
	Body, Label style.Style
	Lines       []style.Style
}

func NewReportPanelStyles(s *theme.Scheme) ReportPanelStyles {
	common := styles.NewCommon(s)
	label := style.S().
		Foreground(s.Color.Icon.Primary).
		WhiteSpace(style.WhiteSpacePre)

	return ReportPanelStyles{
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

type UsageBrowserProps struct {
	SlotID string
	Tab    usageTab
}

type ReportPanelProps struct {
	Title  string
	Tabs   []uicomponents.Tab
	Active usageTab
	SlotID string
}

type ReportBodyProps struct {
	Meta      string
	Lines     []usageLine
	Offset    int
	SetOffset func(int)
	Actions   []uicomponents.KeyAction
	NextRange func()
	Refresh   func()
}

// UsageBrowser renders the /usage slot: Session, Workspace, Global, and Quotas
// tabs with group-by, range, and model-list hotkeys.
var UsageBrowser = kx.FC("UsageBrowser", func(props UsageBrowserProps) kx.Node {
	return ReportPanel.Props(
		ReportPanelProps{Title: "Usage", Active: props.Tab, SlotID: props.SlotID, Tabs: []uicomponents.Tab{
			{Label: "Session", Content: func() kx.Node { return SessionUsageTab() }},
			{Label: "Workspace", Content: func() kx.Node { return SummaryUsageTab.Props(usageTabWorkspace) }},
			{Label: "Global", Content: func() kx.Node { return SummaryUsageTab.Props(usageTabGlobal) }},
			{Label: "Quotas", Content: func() kx.Node { return QuotaUsageTab() }},
		}},
	)
})

var SessionUsageTab = kx.FC("SessionUsageTab", func(_ kx.NoProps) kx.Node {
	st := controller.Use()
	_ = state.UseUsageTotals()

	lines := []usageLine{{Text: "No active session.", Style: lineDim}}
	if st.Session.Get().Session != nil {
		lines = sessionLines(st.Session.Get().Usage, time.Now())
	}
	offset, setOffset := kx.UseState(0)
	_, refresh := kx.UseState(0)

	return ReportBody.Props(
		ReportBodyProps{
			Lines:     lines,
			Offset:    offset(),
			SetOffset: setOffset,
			Refresh:   func() { refresh.Update(func(n int) int { return n + 1 }) },
		},
	)
})

var SummaryUsageTab = kx.FC("SummaryUsageTab", func(scope usageTab) kx.Node {
	groupIdx, setGroup := kx.UseState(0)
	group := usageGroupKeys[groupIdx()].By
	rangeIdx, setRangeIdx := kx.UseState(2)
	offset, setOffset := kx.UseState(0)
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

	return ReportBody.Props(
		ReportBodyProps{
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

var QuotaUsageTab = kx.FC("QuotaUsageTab", func(_ kx.NoProps) kx.Node {
	st := controller.Use()
	_ = state.UseQuota()
	_ = icon.UseMode()
	winSize := ui.UseViewportSize()
	showModels, setShowModels := kx.UseState(false)
	offset, setOffset := kx.UseState(0)

	viewWidth := wrapWidth
	if winSize.Width > 0 {
		viewWidth = max(48, int(winSize.Width)-2)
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

	return ReportBody.Props(
		ReportBodyProps{
			Lines:     lines,
			Actions:   actions,
			Offset:    offset(),
			SetOffset: setOffset,
			Refresh:   usageQuery.Refetch,
		},
	)
})

var ReportPanel = kx.FC("ReportPanel", func(p ReportPanelProps) kx.Node {
	st := controller.Use()
	sheet := styles.Use(NewReportPanelStyles)

	return uicomponents.Tabs.Props(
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
					OnPress: func() { st.Slot.Update(kites.Bind((*state.SlotState).Remove, p.SlotID)) },
				},
			},
		},
	)
})

var ReportBody = kx.FC("ReportBody", func(p ReportBodyProps) kx.Node {
	st := styles.Use(NewReportPanelStyles)
	fullscreen := uicomponents.UseFullscreen()
	winSize := ui.UseViewportSize()
	viewRows := uicomponents.InspectorMaxHeight(int(winSize.Height), fullscreen, usageViewRows, usageViewRows)
	paginated := len(p.Lines) > viewRows

	visibleRows := viewRows
	if paginated {
		visibleRows = max(1, viewRows-1)
	}

	maxOffset := max(0, len(p.Lines)-visibleRows)
	pos := min(p.Offset, maxOffset)
	end := min(len(p.Lines), pos+visibleRows)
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
		{Keys: []string{"pgup", "b", "ctrl+u", "ctrl+b"}, OnPress: scroll(-visibleRows)},
		{
			Keys:    []string{"pgdown", "space", "f", "ctrl+d", "ctrl+f"},
			OnPress: scroll(visibleRows),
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

	bodyStyle := st.Body.MinHeight(style.Cells(viewRows))

	return ui.Box.Style(bodyStyle,
		kx.Map(p.Lines[pos:end], func(l usageLine, _ int) kx.Node { return renderUsageLine(st, l) }),
		kx.If(paginated, func() kx.Node {
			return renderUsageLine(st, usageLine{
				Text:  fmt.Sprintf("lines %d-%d of %d", pos+1, end, len(p.Lines)),
				Style: lineMuted,
			})
		}),
	)
})

type usageTab = queries.Scope

const (
	usageTabSession   = queries.ScopeSession
	usageTabWorkspace = queries.ScopeWorkspace
	usageTabGlobal    = queries.ScopeGlobal
	usageTabQuotas    = queries.ScopeQuotas
)

// usageViewRows is how many lines of a usage view are visible at once.
const usageViewRows = 22

func queryErrorMessage(err error) string {
	if err == nil {
		return ""
	}

	if errors.Is(err, queries.ErrClientUnavailable) {
		return "Client unavailable."
	}

	return err.Error()
}

func renderUsageLine(st ReportPanelStyles, l usageLine) kx.Node {
	span := func(text string, face style.Style) kx.Node {
		return ui.Span.Style(face.WhiteSpace(style.WhiteSpacePre), kx.Text(text))
	}

	if len(l.Spans) > 0 {
		return ui.Box(ui.BoxProps{}, kx.Map(l.Spans, func(sp usageSpan, _ int) kx.Node {
			return span(sp.Text, st.Lines[sp.Style].Bold(sp.Bold || sp.Style == lineHeading))
		}))
	}

	text := cmp.Or(l.Text, " ")
	if l.LabelLen > 0 && l.LabelLen <= len(text) {
		return ui.Box(
			ui.BoxProps{},
			span(text[:l.LabelLen], st.Label),
			span(text[l.LabelLen:], st.Lines[l.Style]),
		)
	}

	return ui.Box(ui.BoxProps{}, span(text, st.Lines[l.Style]))
}
