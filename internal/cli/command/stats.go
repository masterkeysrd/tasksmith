package command

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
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

// statsFetch is the load state of one /stats tab. The three results are the
// sum, per-metric count and max queries, which cannot share one query because
// a row reports one value per metric name.
type statsFetch struct {
	key     string
	loading bool
	err     string
	data    *statsData
}

// statsAutoRefresh is how often a live Session view re-reads its own metrics.
const statsAutoRefresh = 15 * time.Second

// statsBrowser renders the /stats slot: throughput headline numbers and a
// per-model speed table over a selectable scope and range.
var statsBrowser = kitex.FC("StatsBrowser", func(props statsBrowserProps) kitex.Node {
	st := store.Use()
	tab, setTab := kitex.UseState(props.tab)
	rangeIdx, setRangeIdx := kitex.UseState(0)
	tick, setTick := kitex.UseState(0)
	offset, setOffset := kitex.UseState(0)
	fetch, setFetch := kitex.UseState(statsFetch{})

	// Subscribing to the live totals re-renders the Session tab on every
	// usage_updated event, so a running session updates without waiting for
	// the refresh interval.
	_ = store.UseUsageTotals()

	active := tab()
	rng := statsRanges[rangeIdx()]
	c := st.Client()
	currentKey := fmt.Sprintf("%d/%d/%d", active, rangeIdx(), tick())
	kitex.UseEffect(func() {
		setFetch(statsFetch{key: currentKey, loading: true})
	}, st, currentKey)
	kitex.UseAsyncEffect(func(ctx context.Context) {
		if c == nil {
			return
		}
		now := time.Now()
		// Chat calls only: compaction re-reads a whole context and title
		// generation is a tiny call, so both would distort prompt speed.
		filter := api.MetricsFilter{Attrs: map[string]string{api.AttrPurpose: api.PurposeChat}}

		if active == usageTabSession {
			session := st.GetSession()
			if session.Session == nil {
				// Rendered as "No active session." before the fetch state is read.
				setFetch(statsFetch{key: currentKey})
				return
			}
			filter.SessionID = session.Session.ID
			filter.IncludeChildren = true
		}
		base := api.MetricsQuery{
			Kind:   api.KindLLMCall,
			Filter: filter,
			Since:  rng.since(now),
		}
		publish := func(result statsFetch) {
			if ctx.Err() == nil {
				setFetch(result)
			}
		}

		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		// The metrics query endpoint does not resolve a workspace from the
		// request's working directory the way /v1/usage does, and records
		// store the resolved workspace root rather than whatever directory
		// the CLI happened to start in. Ask the daemon for the root.
		if active == usageTabWorkspace {
			ws, err := c.GetWorkspace(requestCtx)
			if err != nil {
				publish(statsFetch{key: currentKey, err: err.Error()})
				return
			}
			base.Filter.WorkspaceRoot = ws.RootDir
		}

		groupBy := []string{api.AttrPrefix + api.AttrModel}

		summary, err := queryStats(requestCtx, c, base, metricsAgg(statsSummaryMetrics, api.AggSum), groupBy)
		if err != nil {
			publish(statsFetch{key: currentKey, err: err.Error()})
			return
		}

		counts, err := queryStats(requestCtx, c, base, metricsAgg(statsCountMetrics, api.AggCount), groupBy)
		if err != nil {
			publish(statsFetch{key: currentKey, err: err.Error()})
			return
		}

		maxes, err := queryStats(requestCtx, c, base, metricsAgg(statsMaxMetrics, api.AggMax), groupBy)
		if err != nil {
			publish(statsFetch{key: currentKey, err: err.Error()})
			return
		}
		data := buildStats(summary, counts, maxes)
		publish(statsFetch{key: currentKey, data: &data})
	}, st, currentKey)

	// Only the Session tab refreshes on a timer: it reads the calls happening
	// right now, while the wider scopes scan history and gain nothing from a
	// background query every interval.
	kitex.UseInterval(func() {
		if tab() == usageTabSession {
			setTick.Update(func(n int) int { return n + 1 })
		}
	}, statsAutoRefresh, tab)

	var lines []usageLine

	switch {
	case tab() == usageTabSession && st.GetSession().Session == nil:
		lines = []usageLine{{Text: "No active session.", Style: lineDim}}
	case c == nil:
		lines = []usageLine{{Text: "Could not load stats: Client unavailable.", Style: lineWarn}}
	case fetch().key != currentKey || fetch().loading:
		lines = []usageLine{{Text: "Loading stats...", Style: lineDim}}
	case fetch().err != "":
		lines = []usageLine{{Text: "Could not load stats: " + fetch().err, Style: lineWarn}}
	case fetch().data == nil:
		lines = []usageLine{{Text: statsRanges[rangeIdx()].Label + ": no chat calls recorded.", Style: lineDim}}
	default:
		lines = statsLines(*fetch().data, statsRanges[rangeIdx()].Label)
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
		Refresh:   func() { setTick.Update(func(n int) int { return n + 1 }) },
		Close:     func() { st.RemoveSlot(props.slotID) },
	})
})

// queryStats runs one aggregate pass over the metrics store.
func queryStats(
	ctx context.Context,
	c statsQuerier,
	base api.MetricsQuery,
	aggs []api.MetricsAggregate,
	groupBy []string,
) (api.MetricsResult, error) {
	q := base
	q.Aggregates = aggs
	q.GroupBy = groupBy

	return c.QueryMetrics(ctx, q)
}

// statsQuerier is the part of the daemon client /stats needs.
type statsQuerier interface {
	QueryMetrics(ctx context.Context, q api.MetricsQuery) (api.MetricsResult, error)
}

// metricsAgg builds one aggregate function over a list of metrics.
func metricsAgg(ms []string, fn api.AggFunc) []api.MetricsAggregate {
	out := make([]api.MetricsAggregate, len(ms))
	for i, m := range ms {
		out[i] = api.MetricsAggregate{Metric: m, Func: fn}
	}

	return out
}
