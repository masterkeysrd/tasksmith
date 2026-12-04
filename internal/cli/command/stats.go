package command

import (
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

func (r *Registry) registerStatsCommand() {
	r.Register(Command{
		Name:        "stats",
		Usage:       "/stats [session|workspace|global]",
		Description: "Browse prompt processing and token generation speed per model",
		Handler:     r.handleStats,
	})
}

func (r *Registry) handleStats(args []string) error {
	tab := usageTabSession

	if len(args) > 1 {
		return fmt.Errorf("stats: /stats [session|workspace|global]")
	}

	if len(args) == 1 {
		switch strings.ToLower(strings.TrimSpace(args[0])) {
		case "session":
		case "workspace":
			tab = usageTabWorkspace
		case "global":
			tab = usageTabGlobal
		default:
			return fmt.Errorf("unknown stats view %q (expected session, workspace or global)", args[0])
		}
	}
	r.ctrl.Slot.Update(kites.Bind((*state.SlotState).Enqueue, state.SlotItem{
		Kind: state.SlotKindPicker,
		Data: func(slotID string) kitex.Node {
			return statsBrowser.Props(statsBrowserProps{slotID: slotID, tab: tab})
		},
	}))

	return nil
}

type statsBrowserProps struct {
	slotID string
	tab    usageTab
}

// statsAutoRefresh is how often a live Session view re-reads its own metrics.
const statsAutoRefresh = 15 * time.Second

// statsBrowser renders the /stats slot: throughput headline numbers and a
// per-model speed table over a selectable scope and range.
var statsBrowser = kitex.FC("StatsBrowser", func(props statsBrowserProps) kitex.Node {
	tabs := []uicomponents.Tab{
		{Label: "Session", Content: sessionStatsTab},
		{Label: "Workspace", Content: func() kitex.Node { return statsScopeTab.Props(usageTabWorkspace) }},
		{Label: "Global", Content: func() kitex.Node { return statsScopeTab.Props(usageTabGlobal) }},
	}

	return reportPanel.Props(reportPanelProps{Title: "Stats", Tabs: tabs, Active: props.tab, slotID: props.slotID})
})

var sessionStatsTab = kitex.FC("SessionStatsTab", func(_ kitex.NoProps) kitex.Node {
	// Subscribing to the live totals re-renders the Session tab on every
	// usage_updated event, so a running session updates without waiting for
	// the refresh interval.
	_ = state.UseUsageTotals()

	session := state.UseSession(func(s state.SessionState) *api.Session { return s.Session })

	id := ""
	if session != nil {
		id = session.ID
	}

	return reportBody.Props(useStatsBody(usageTabSession, id, statsAutoRefresh))
})

var statsScopeTab = kitex.FC("StatsScopeTab", func(scope usageTab) kitex.Node {
	return reportBody.Props(useStatsBody(scope, ""))
})

func useStatsBody(scope usageTab, id string, interval ...time.Duration) reportBodyProps {
	rangeIdx, setRangeIdx := kitex.UseState(0)
	offset, setOffset := kitex.UseState(0)

	period := statsRanges[rangeIdx()]
	statsQuery := queries.UseStats(scope, id, period.Key, period.since, interval...)

	var lines []usageLine

	switch {
	case scope == usageTabSession && id == "":
		lines = []usageLine{{Text: "No active session.", Style: lineDim}}
	case statsQuery.IsLoading:
		lines = []usageLine{{Text: "Loading stats...", Style: lineDim}}
	case statsQuery.IsError:
		lines = []usageLine{{Text: "Could not load stats: " + queryErrorMessage(statsQuery.Error), Style: lineWarn}}
	case statsQuery.Data == nil:
		lines = []usageLine{{Text: statsRanges[rangeIdx()].Label + ": no chat calls recorded.", Style: lineDim}}
	default:
		d := statsQuery.Data
		lines = statsLines(buildStats(d.Summary, d.Counts, d.Maxes), period.Label)
	}

	meta := "range: " + period.Key
	if statsQuery.IsFetching && !statsQuery.IsLoading {
		meta += " · refreshing…"
	}

	return reportBodyProps{
		Meta:      meta,
		Lines:     lines,
		Offset:    offset(),
		SetOffset: setOffset,
		NextRange: func() { setRangeIdx((rangeIdx() + 1) % len(statsRanges)) },
		Refresh:   statsQuery.Refetch,
	}
}
