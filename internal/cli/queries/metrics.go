package queries

import (
	"context"
	"time"

	"github.com/masterkeysrd/kite/wind"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
)

type Scope int

const (
	ScopeSession Scope = iota
	ScopeWorkspace
	ScopeGlobal
	ScopeQuotas
)

// statsSummaryMetrics are the summed measurements of one model group.
var statsSummaryMetrics = []string{
	api.TokensInput, api.TokensOutput, api.TokensCacheRead, api.TokensCacheWrite,
	api.LatencyDuration, api.LatencyTTFT, api.LatencyProcessing, api.LatencyGeneration,
	api.CostTotal,
}

// statsCountMetrics are measured per call, so their counts are the correct
// denominators for the averages /stats shows. Zero measurements are never
// recorded, so a metric recorded on only some calls would otherwise be
// averaged over every call and understate the result.
var statsCountMetrics = []string{
	api.LatencyDuration, api.LatencyTTFT, api.LatencyProcessing, api.LatencyGeneration,
	api.CostTotal,
}

// statsMaxMetrics are the worst-case latencies shown next to their averages.
var statsMaxMetrics = []string{api.LatencyDuration, api.LatencyTTFT}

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

// quotaClient fetches workspace quota snapshots for the Quotas tab.
type quotaClient interface {
	GetQuotaSnapshots(ctx context.Context) (*api.QuotaSnapshotResponse, error)
}

// fetchQuotaSnapshots reads the live multi-bucket quota snapshots across all
// quota-capable providers in the workspace.
func fetchQuotaSnapshots(ctx context.Context, c quotaClient) (*api.QuotaSnapshotResponse, error) {
	return c.GetQuotaSnapshots(ctx)
}

type StatsData struct{ Summary, Counts, Maxes api.MetricsResult }
type UsageData struct {
	Summary api.UsageSummary
	Quotas  *api.QuotaSnapshotResponse
}

type statsKey struct {
	scope             Scope
	period, sessionID string
}

type usageKey struct {
	scope  Scope
	group  api.UsageGroupBy
	period string
}

type quotaSnapshotsKey struct{}

// UseQuotaSnapshots queries the live multi-bucket quota snapshots across all
// quota-capable providers in the workspace.
func UseQuotaSnapshots(enabled bool) wind.Result[*api.QuotaSnapshotResponse] {
	c := controller.Use().Client()

	return useTimedClientQuery(
		c,
		quotaSnapshotsKey{},
		enabled,
		30*time.Second,
		func(ctx context.Context) (*api.QuotaSnapshotResponse, error) {
			requestCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			return fetchQuotaSnapshots(requestCtx, c)
		},
	)
}

// InvalidateQuotaSnapshots marks cached quota snapshot queries stale.
func InvalidateQuotaSnapshots(cache *wind.Client) {
	if cache != nil {
		cache.InvalidateQueries(quotaSnapshotsKey{})
	}
}

func UseStats(
	scope Scope,
	id, period string,
	since func(time.Time) time.Time,
	refetchInterval ...time.Duration,
) wind.Result[*StatsData] {
	c := controller.Use().Client()
	key := statsKey{
		scope:     scope,
		sessionID: id,
		period:    period,
	}

	enabled := scope != ScopeSession || id != ""

	opts := wind.Options{KeepPreviousData: true}

	if len(refetchInterval) > 0 && refetchInterval[0] > 0 {
		opts.RefetchInterval = refetchInterval[0]
	}

	return useClientQueryWithOptions(c, key, enabled, opts, func(ctx context.Context) (*StatsData, error) {
		now := time.Now()
		// Chat calls only: compaction re-reads a whole context and title
		// generation is a tiny call, so both would distort prompt speed.
		filter := api.MetricsFilter{Attrs: map[string]string{api.AttrPurpose: api.PurposeChat}}

		if scope == ScopeSession {
			filter.SessionID = id
			filter.IncludeChildren = true
		}
		base := api.MetricsQuery{
			Kind:   api.KindLLMCall,
			Filter: filter,
			Since:  since(now),
		}

		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		// The metrics query endpoint does not resolve a workspace from the
		// request's working directory the way /v1/usage does, and records
		// store the resolved workspace root rather than whatever directory
		// the CLI happened to start in. Ask the daemon for the root.
		if scope == ScopeWorkspace {
			ws, err := c.GetWorkspace(requestCtx)
			if err != nil {
				return nil, err
			}
			base.Filter.WorkspaceRoot = ws.RootDir
		}

		groupBy := []string{api.AttrPrefix + api.AttrModel}

		summary, err := queryStats(requestCtx, c, base, metricsAgg(statsSummaryMetrics, api.AggSum), groupBy)
		if err != nil {
			return nil, err
		}

		counts, err := queryStats(requestCtx, c, base, metricsAgg(statsCountMetrics, api.AggCount), groupBy)
		if err != nil {
			return nil, err
		}

		maxes, err := queryStats(requestCtx, c, base, metricsAgg(statsMaxMetrics, api.AggMax), groupBy)
		if err != nil {
			return nil, err
		}

		return &StatsData{
			Summary: summary,
			Counts:  counts,
			Maxes:   maxes,
		}, nil
	})
}

func UseUsage(
	scope Scope,
	group api.UsageGroupBy,
	period string,
	since func(time.Time) time.Time,
) wind.Result[UsageData] {
	c := controller.Use().Client()
	key := usageKey{
		scope:  scope,
		group:  group,
		period: period,
	}

	opts := wind.Options{KeepPreviousData: true}

	return useClientQueryWithOptions(c, key, scope != ScopeSession, opts, func(ctx context.Context) (UsageData, error) {
		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()

		if key.scope == ScopeQuotas {
			quotas, err := fetchQuotaSnapshots(requestCtx, c)

			return UsageData{Quotas: quotas}, err
		}

		scope := api.UsageScopeWorkspace
		if key.scope == ScopeGlobal {
			scope = api.UsageScopeGlobal
		}
		req := api.UsageRequest{
			Scope:   scope,
			GroupBy: key.group,
			Since:   since(time.Now()),
		}
		summary, err := c.Usage(requestCtx, req)

		return UsageData{Summary: summary}, err
	})
}
