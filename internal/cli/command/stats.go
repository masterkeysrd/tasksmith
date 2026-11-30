package command

import (
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/queries"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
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
	r.store.EnqueueSlot(store.SlotItem{
		Kind: store.SlotKindPicker,
		Data: func(slotID string) kitex.Node {
			return statsBrowser.Props(statsBrowserProps{slotID: slotID, tab: tab})
		},
	})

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
	st := store.Use()
	tab, setTab := kitex.UseState(props.tab)
	rangeIdx, setRangeIdx := kitex.UseState(0)
	offset, setOffset := kitex.UseState(0)

	// Subscribing to the live totals re-renders the Session tab on every
	// usage_updated event, so a running session updates without waiting for
	// the refresh interval.
	_ = store.UseUsageTotals()

	session := store.UseSession(func(s store.SessionState) *api.Session { return s.Session })

	id := ""
	if tab() == usageTabSession && session != nil {
		id = session.ID
	}

	period := statsRanges[rangeIdx()]
	statsQuery := queries.UseStats(tab(), id, period.Key, period.since)

	// Only the Session tab refreshes on a timer: it reads the calls happening
	// right now, while the wider scopes scan history and gain nothing from a
	// background query every interval.
	kitex.UseInterval(func() {
		if tab() == usageTabSession {
			statsQuery.Refetch()
		}
	}, statsAutoRefresh, tab(), id, period.Key)

	var lines []usageLine

	switch {
	case tab() == usageTabSession && session == nil:
		lines = []usageLine{{Text: "No active session.", Style: lineDim}}
	case statsQuery.IsLoading || statsQuery.IsFetching:
		lines = []usageLine{{Text: "Loading stats...", Style: lineDim}}
	case statsQuery.IsError:
		lines = []usageLine{{Text: "Could not load stats: " + queryErrorMessage(statsQuery.Error), Style: lineWarn}}
	case statsQuery.Data == nil:
		lines = []usageLine{{Text: statsRanges[rangeIdx()].Label + ": no chat calls recorded.", Style: lineDim}}
	default:
		d := statsQuery.Data
		lines = statsLines(buildStats(d.Summary, d.Counts, d.Maxes), period.Label)
	}

	return reportPanel.Props(reportPanelProps{
		Title:     "Stats",
		Tabs:      statsTabs,
		Active:    tab(),
		Meta:      "range: " + statsRanges[rangeIdx()].Key,
		Lines:     lines,
		Offset:    offset(),
		SetOffset: setOffset,
		SetTab:    setTab,
		ShowRange: true,
		NextRange: func() { setRangeIdx((rangeIdx() + 1) % len(statsRanges)) },
		Refresh:   statsQuery.Refetch,
		Close:     func() { st.RemoveSlot(props.slotID) },
	})
})
