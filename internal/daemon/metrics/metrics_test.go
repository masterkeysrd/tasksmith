package metrics_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

func newStore(t *testing.T) *metrics.Store {
	t.Helper()
	ctx := context.Background()

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "daemon.db"))
	if err != nil {
		t.Fatal(err)
	}

	s, err := metrics.NewStore(ctx, db, log.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.Close()
		_ = db.Close()
	})

	return s
}

func TestScopedQueryPlans(t *testing.T) {
	s := newStore(t)
	for _, tc := range []struct {
		name  string
		query api.MetricsQuery
		want  []string
	}{
		{
			name: "turn usage",
			query: api.MetricsQuery{
				Kind:       "llm_call",
				Filter:     api.MetricsFilter{TurnIDs: []string{"a", "b"}},
				GroupBy:    []string{"attr.priced", "attr.billing", "status"},
				Aggregates: []api.MetricsAggregate{{Metric: "tokens.input", Func: "sum"}},
			},
			want: []string{"metrics_records_turn"},
		},
		{
			name:  "session with children",
			query: api.MetricsQuery{Filter: api.MetricsFilter{SessionID: "parent", IncludeChildren: true}},
			want:  []string{"MULTI-INDEX OR", "metrics_records_session", "metrics_records_parent"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query, args, err := metrics.BuildSQL(tc.query)
			if err != nil {
				t.Fatal(err)
			}

			rows, err := s.DB().QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()

			var plan []string
			for rows.Next() {
				var id, parent, unused int

				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}

				if strings.HasPrefix(detail, "SCAN r") {
					t.Fatal(detail)
				}
				plan = append(plan, detail)
			}

			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}

			for _, want := range tc.want {
				if !strings.Contains(strings.Join(plan, "\n"), want) {
					t.Fatalf("missing %s in plan %v", want, plan)
				}
			}
		})
	}
}

func scoped(session, parent string) context.Context {
	return scope.With(context.Background(), scope.Scope{
		SessionID: session, ParentSessionID: parent, WorkspaceRoot: "/ws", Agent: "build",
	})
}

func llmCall(model string, cost int64, priced bool, tier string) metrics.LLMCall {
	return metrics.LLMCall{
		Provider: "p", Model: model, Purpose: api.PurposeChat, Status: metrics.StatusOK,
		Tokens:   api.UsageTokens{Input: 100, Output: 10, CacheRead: 60, CacheWrite: 20},
		Cost:     metrics.Cost{Total: cost},
		CostTier: tier, Priced: priced, Duration: 250 * time.Millisecond,
	}
}

func TestQuotaCallsSplitFromUnpriced(t *testing.T) {
	s := newStore(t)
	ctx := scoped("s1", "")

	quotaCall := llmCall("pool-a", 0, false, "")
	quotaCall.Billing = metrics.BillingQuota
	_ = metrics.RecordLLMCall(ctx, s, llmCall("m1", 100, true, ""))
	_ = metrics.RecordLLMCall(ctx, s, llmCall("m2", 0, false, ""))
	_ = metrics.RecordLLMCall(ctx, s, quotaCall)

	live := metrics.NewLive(s, nil)

	u, err := live.SessionUsage(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}

	if u.Totals.Calls != 3 || u.Totals.QuotaCalls != 1 || u.Totals.UnpricedCalls != 1 {
		t.Fatalf("live totals = %+v, want 3 calls with 1 quota and 1 unpriced", u.Totals)
	}

	sum, err := s.Summary(context.Background(), "/ws", api.UsageRequest{
		Scope: api.UsageScopeWorkspace, GroupBy: api.UsageGroupByModel,
	})
	if err != nil {
		t.Fatal(err)
	}

	if sum.Totals.QuotaCalls != 1 || sum.Totals.UnpricedCalls != 1 {
		t.Fatalf("summary totals = %+v, want the same split from SQL aggregation", sum.Totals)
	}
}

func TestHelpersWriteNonZeroMeasurementsAndAlwaysDuration(t *testing.T) {
	s := newStore(t)

	ctx := scoped("s1", "")
	if err := metrics.RecordLLMCall(
		ctx,
		s,
		metrics.LLMCall{Provider: "p", Model: "m", Status: metrics.StatusError},
	); err != nil {
		t.Fatal(err)
	}

	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	entries, err := s.LoadEntries(ctx, "s1")
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}

	e := entries[0]
	if len(e.Measurements) != 1 || e.Measurements[0].Metric != api.LatencyDuration {
		t.Fatalf("measurements = %+v", e.Measurements)
	}

	if e.Attr(api.AttrPriced) != "false" || e.Attr(api.AttrCostTier) != "" || e.Agent != "build" ||
		e.WorkspaceRoot != "/ws" {
		t.Fatalf("unexpected entry %+v", e)
	}
}

func TestEvictReloadsUsageForReadAndWrite(t *testing.T) {
	store := newStore(t)
	live := metrics.NewLive(store, nil)
	ctx := scoped("s1", "")

	call := llmCall("m", 100, true, "")
	if err := metrics.RecordLLMCall(ctx, live, call); err != nil {
		t.Fatal(err)
	}

	for i := range 2 {
		live.Evict("s1")

		if err := metrics.RecordLLMCall(ctx, store, call); err != nil {
			t.Fatal(err)
		}

		if i == 1 {
			if err := metrics.RecordLLMCall(ctx, live, call); err != nil {
				t.Fatal(err)
			}
		}
		got, err := live.SessionUsage(ctx, "s1")

		want := int64(2 + 2*i)
		if err != nil || got.Totals.Calls != want || got.Totals.CostNano != 100*want {
			t.Fatalf("after eviction %d: totals = %+v, error = %v", i, got.Totals, err)
		}
	}
}

func TestLiveUsageAndPublish(t *testing.T) {
	s := newStore(t)
	var got []api.SessionUsage
	live := metrics.NewLive(s, func(_ string, u api.SessionUsage) { got = append(got, u) })
	ctx := scoped("s1", "")

	_ = metrics.RecordLLMCall(ctx, live, llmCall("m1", 1000, true, ""))
	_ = metrics.RecordLLMCall(ctx, live, llmCall("m2", 2000, false, "long"))
	_ = metrics.RecordToolCall(
		ctx,
		live,
		metrics.ToolCall{Tool: "bash", Status: metrics.StatusOK, Duration: time.Second},
	)
	_ = metrics.RecordToolCall(ctx, live, metrics.ToolCall{Tool: "bash", Status: metrics.StatusDenied})

	if len(got) != 4 {
		t.Fatalf("published %d updates", len(got))
	}

	u := got[3]
	if u.Totals.Calls != 2 || u.Totals.UnpricedCalls != 1 || u.Totals.CostNano != 3000 {
		t.Fatalf("totals = %+v", u.Totals)
	}

	if u.Totals.Tokens.Uncached() != 40 {
		t.Fatalf("uncached = %d", u.Totals.Tokens.Uncached())
	}

	if len(u.Tools) != 1 || u.Tools[0].Calls != 2 || u.Tools[0].Denied != 1 || u.Tools[0].Errors != 0 ||
		u.Tools[0].MaxDurationMS != 1000 {
		t.Fatalf("tools = %+v", u.Tools)
	}

	// A fresh Live over the same DB loads identical totals from storage.
	fresh := metrics.NewLive(s, nil)

	loaded, err := fresh.SessionUsage(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}

	if loaded.Totals != u.Totals {
		t.Fatalf("loaded %+v != live %+v", loaded.Totals, u.Totals)
	}
}

func TestParentRollup(t *testing.T) {
	s := newStore(t)
	live := metrics.NewLive(s, nil)
	_ = metrics.RecordLLMCall(scoped("child", "parent"), live, llmCall("m", 500, true, ""))

	u, err := live.SessionUsage(context.Background(), "parent")
	if err != nil {
		t.Fatal(err)
	}

	if u.Totals.CostNano != 500 {
		t.Fatalf("parent totals = %+v", u.Totals)
	}
}

func TestChildModelAndCacheHistory(t *testing.T) {
	s := newStore(t)
	live := metrics.NewLive(s, nil)
	parent, child := scoped("parent", ""), scoped("child", "parent")
	main := llmCall("main", 100, true, "")
	fast := llmCall("fast", 0, false, "")
	fast.Billing = metrics.BillingQuota
	fast.Tokens.CacheRead = 5
	title := llmCall("title", 10, true, "")

	title.Purpose = api.PurposeTitle
	for _, r := range []struct {
		ctx  context.Context
		call metrics.LLMCall
	}{{parent, main}, {child, fast}, {child, title}, {parent, main}} {
		if err := metrics.RecordLLMCall(r.ctx, live, r.call); err != nil {
			t.Fatal(err)
		}
	}

	for _, source := range []*metrics.Live{live, metrics.NewLive(s, nil)} {
		u, err := source.SessionUsage(parent, "parent")
		if err != nil {
			t.Fatal(err)
		}

		if u.Cache.Requests != 3 || u.Cache.Misses != 0 || len(u.Models) != 3 || u.Totals.Calls != 4 {
			t.Fatalf("rollup: %+v", u)
		}
	}
}

func TestQueryGroupingAndFilters(t *testing.T) {
	s := newStore(t)
	_ = metrics.RecordLLMCall(scoped("s1", ""), s, llmCall("m1", 100, true, ""))
	_ = metrics.RecordLLMCall(scoped("s1", ""), s, llmCall("m1", 300, true, ""))
	_ = metrics.RecordLLMCall(scoped("s2", ""), s, llmCall("m2", 50, true, ""))

	ctx := context.Background()
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	res, err := s.Query(ctx, api.MetricsQuery{
		Kind:       api.KindLLMCall,
		Aggregates: []api.MetricsAggregate{{Metric: api.CostTotal, Func: api.AggSum}},
		GroupBy:    []string{"attr.model"},
		Bucket:     api.BucketDay,
		Filter:     api.MetricsFilter{WorkspaceRoot: "/ws", Attrs: map[string]string{"provider": "p"}},
		Since:      time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(res.Rows) != 2 {
		t.Fatalf("rows = %+v", res.Rows)
	}

	first := res.Rows[0]
	if first.Group["attr.model"] != "m1" || first.Count != 2 || first.Values[api.CostTotal] != 400 ||
		first.Bucket.IsZero() {
		t.Fatalf("first row = %+v", first)
	}

	maxRes, err := s.Query(ctx, api.MetricsQuery{
		Kind:       api.KindLLMCall,
		Aggregates: []api.MetricsAggregate{{Metric: api.CostTotal, Func: api.AggMax}},
		GroupBy:    []string{"attr.model"},
		Filter:     api.MetricsFilter{WorkspaceRoot: "/ws", Attrs: map[string]string{"provider": "p"}},
		Since:      time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(maxRes.Rows) != 2 || maxRes.Rows[0].Values[api.CostTotal] != 300 {
		t.Fatalf("max rows = %+v", maxRes.Rows)
	}

	countRes, err := s.Query(ctx, api.MetricsQuery{
		Kind:       api.KindLLMCall,
		Aggregates: []api.MetricsAggregate{{Metric: api.LatencyTTFT, Func: api.AggCount}},
		Filter:     api.MetricsFilter{WorkspaceRoot: "/ws"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The three calls above recorded a duration but no time to first token, so
	// the per-metric count is zero while the record count is three.
	if len(countRes.Rows) != 1 || countRes.Rows[0].Count != 3 || countRes.Rows[0].Values[api.LatencyTTFT] != 0 {
		t.Fatalf("count rows = %+v", countRes.Rows)
	}

	durRes, err := s.Query(ctx, api.MetricsQuery{
		Kind:       api.KindLLMCall,
		Aggregates: []api.MetricsAggregate{{Metric: api.LatencyDuration, Func: api.AggCount}},
		Filter:     api.MetricsFilter{WorkspaceRoot: "/ws"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(durRes.Rows) != 1 || durRes.Rows[0].Values[api.LatencyDuration] != 3 {
		t.Fatalf("duration count rows = %+v", durRes.Rows)
	}

	one, err := s.Query(ctx, api.MetricsQuery{
		Aggregates: []api.MetricsAggregate{{Metric: api.CostTotal, Func: api.AggSum}},
		Filter:     api.MetricsFilter{SessionID: "s2", IncludeChildren: true},
	})
	if err != nil || len(one.Rows) != 1 || one.Rows[0].Values[api.CostTotal] != 50 {
		t.Fatalf("session filter: %+v err=%v", one, err)
	}
}

func TestQueryRejectsUnsafeIdentifiers(t *testing.T) {
	for _, q := range []api.MetricsQuery{
		{GroupBy: []string{"attr.model'); DROP TABLE metrics_records;--"}},
		{GroupBy: []string{"not_a_column"}},
		{Filter: api.MetricsFilter{Attrs: map[string]string{"a'b": "x"}}},
		{Aggregates: []api.MetricsAggregate{{Metric: "x'; --"}}},
		{Aggregates: []api.MetricsAggregate{
			{Metric: "cost.total", Func: "sum"},
			{Metric: "cost.total", Func: "max"},
		}},
		{Bucket: "year"},
	} {
		if _, _, err := metrics.BuildSQL(q); err == nil {
			t.Fatalf("expected error for %+v", q)
		}
	}
}

func TestSummaryAndFlushOnClose(t *testing.T) {
	s := newStore(t)
	ws := scoped("s1", "")
	_ = metrics.RecordLLMCall(ws, s, llmCall("m1", 100, true, ""))
	_ = metrics.RecordLLMCall(ws, s, llmCall("m1", 200, false, "long"))
	_ = metrics.RecordToolCall(ws, s, metrics.ToolCall{Tool: "read", Status: metrics.StatusError})

	sum, err := s.Summary(context.Background(), "/ws", api.UsageRequest{
		Scope: api.UsageScopeWorkspace, GroupBy: api.UsageGroupByModel,
	})
	if err != nil {
		t.Fatal(err)
	}

	if sum.Totals.Calls != 2 || sum.Totals.UnpricedCalls != 1 || sum.Totals.CostNano != 300 {
		t.Fatalf("totals = %+v", sum.Totals)
	}

	if len(sum.Groups) != 1 || sum.Groups[0].Key != "m1" {
		t.Fatalf("groups = %+v", sum.Groups)
	}

	if len(sum.Tools) != 1 || sum.Tools[0].Errors != 1 || sum.Tools[0].Calls != 1 {
		t.Fatalf("tools = %+v", sum.Tools)
	}

	other, err := s.Summary(context.Background(), "/other", api.UsageRequest{
		Scope: api.UsageScopeWorkspace, GroupBy: api.UsageGroupByTier,
	})
	if err != nil || other.Totals.Calls != 0 {
		t.Fatalf("other workspace: %+v err=%v", other, err)
	}

	_ = metrics.RecordToolCall(ws, s, metrics.ToolCall{Tool: "late", Status: metrics.StatusOK})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	if err := s.Record(ws, metrics.Record{Kind: api.KindToolCall}); err != metrics.ErrClosed {
		t.Fatalf("Record after close = %v", err)
	}
}

func chatCall(read, write int64) metrics.LLMCall {
	return metrics.LLMCall{
		Provider: "p", Model: "m", Purpose: api.PurposeChat, Status: metrics.StatusOK, Priced: true,
		Tokens: api.UsageTokens{Input: 1000, CacheRead: read, CacheWrite: write},
	}
}

func TestCacheMissAnalysis(t *testing.T) {
	s := newStore(t)
	live := metrics.NewLive(s, nil)
	ctx := scoped("s1", "")
	_ = metrics.RecordLLMCall(ctx, live, chatCall(0, 500))   // first call: no previous
	_ = metrics.RecordLLMCall(ctx, live, chatCall(500, 100)) // warm
	_ = metrics.RecordLLMCall(ctx, live, chatCall(0, 600))   // miss
	_ = metrics.RecordLLMCall(ctx, live, chatCall(600, 0))   // warm again
	_ = metrics.RecordLLMCall(
		ctx,
		live,
		metrics.LLMCall{Provider: "p", Model: "m", Purpose: api.PurposeCompaction, Status: metrics.StatusOK},
	)
	_ = metrics.RecordLLMCall(ctx, live, chatCall(0, 200)) // drop after compaction: rebuild, not a miss

	u, err := live.SessionUsage(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}

	c := u.Cache
	if c.Requests != 5 || c.Misses != 1 || c.Rebuilds != 1 || c.LastMissRecachedTokens != 600 || c.LastMissAt.IsZero() {
		t.Fatalf("cache = %+v", c)
	}

	if got := c.HitRate(); got != 1100.0/5000.0 {
		t.Fatalf("hit rate = %v", got)
	}

	if u.FirstAt.IsZero() || u.LastAt.Before(u.FirstAt) {
		t.Fatalf("bounds = %v..%v", u.FirstAt, u.LastAt)
	}
}

func TestFileChangesExcludeReverts(t *testing.T) {
	s := newStore(t)
	live := metrics.NewLive(s, nil)
	ctx := scoped("s1", "")
	_ = metrics.RecordFileChange(ctx, live, api.FileChange{Tool: "edit", Path: "a.go", Additions: 10, Deletions: 2})
	_ = metrics.RecordFileChange(ctx, live, api.FileChange{Tool: "write", Path: "b.go", Additions: 5})
	_ = metrics.RecordFileChange(ctx, live, api.FileChange{Tool: "revert", Path: "a.go", Additions: 2, Deletions: 10})

	u, err := live.SessionUsage(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}

	if u.Changes != (api.UsageChanges{LinesAdded: 15, LinesRemoved: 2, Files: 2}) {
		t.Fatalf("changes = %+v", u.Changes)
	}

	sum, err := s.Summary(context.Background(), "/ws", api.UsageRequest{
		Scope: api.UsageScopeWorkspace, GroupBy: api.UsageGroupByDay,
	})
	if err != nil {
		t.Fatal(err)
	}

	if sum.Changes != u.Changes {
		t.Fatalf("summary changes = %+v", sum.Changes)
	}
	var edit api.ToolUsage

	for _, tool := range sum.Tools {
		if tool.Tool == "edit" {
			edit = tool
		}
	}

	if edit.LinesAdded != 10 || edit.LinesRemoved != 2 {
		t.Fatalf("edit tool = %+v", edit)
	}
}

func TestSummaryGlobalSessionsPreviousAndErrors(t *testing.T) {
	s := newStore(t)
	other := scope.With(context.Background(), scope.Scope{SessionID: "s9", WorkspaceRoot: "/other"})
	_ = metrics.RecordLLMCall(scoped("s1", ""), s, llmCall("m", 700, true, ""))
	_ = metrics.RecordLLMCall(
		scoped("s1", ""),
		s,
		metrics.LLMCall{Provider: "p", Model: "m", Status: metrics.StatusError},
	)
	_ = metrics.RecordLLMCall(other, s, llmCall("m", 100, true, ""))

	sum, err := s.Summary(context.Background(), "", api.UsageRequest{
		Scope: api.UsageScopeGlobal, GroupBy: api.UsageGroupByProvider, Since: time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	if sum.Sessions != 2 || len(sum.TopSessions) != 2 || sum.TopSessions[0].SessionID != "s1" {
		t.Fatalf("sessions = %+v", sum.TopSessions)
	}

	if len(sum.Workspaces) != 2 || sum.Totals.Errors != 1 {
		t.Fatalf("workspaces=%+v totals=%+v", sum.Workspaces, sum.Totals)
	}

	if sum.Previous == nil || sum.Previous.Calls != 0 {
		t.Fatalf("previous = %+v", sum.Previous)
	}
}

func TestTurnUsageSumsTurns(t *testing.T) {
	s := newStore(t)
	turn := func(id string) context.Context {
		return scope.With(scoped("s1", ""), scope.Scope{TurnID: id})
	}
	_ = metrics.RecordLLMCall(turn("t1"), s, llmCall("m", 100, true, ""))
	_ = metrics.RecordLLMCall(turn("t1"), s, llmCall("m", 200, false, ""))
	_ = metrics.RecordLLMCall(turn("t2"), s, llmCall("m", 400, true, ""))
	_ = metrics.RecordLLMCall(turn("t3"), s, llmCall("m", 800, true, ""))

	got, err := s.TurnUsage(context.Background(), "t1", "t2")
	if err != nil {
		t.Fatal(err)
	}

	if got.Calls != 3 || got.CostNano != 700 || got.UnpricedCalls != 1 || got.Tokens.Input != 300 ||
		got.Tokens.Output != 30 {
		t.Fatalf("usage = %+v", got)
	}

	none, err := s.TurnUsage(context.Background(), "missing")
	if err != nil || none.Calls != 0 {
		t.Fatalf("missing turn: %+v err=%v", none, err)
	}
}

func TestPermissionReviewUsageSummary(t *testing.T) {
	s := newStore(t)
	live := metrics.NewLive(s, nil)
	ctx := scoped("s1", "")

	if err := metrics.RecordPermissionReview(ctx, live, metrics.PermissionReview{
		Outcome: metrics.ReviewOutcomeApproved, RequestClass: "unsafe", Model: "p/dec",
		Decision: "system", RubricDigest: "abc123", Duration: 400 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}

	if err := metrics.RecordPermissionReview(ctx, live, metrics.PermissionReview{
		Outcome: metrics.ReviewOutcomeBelowThreshold, RequestClass: "net", Duration: 300 * time.Millisecond,
	}); err != nil {
		t.Fatal(err)
	}

	u, err := live.SessionUsage(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}

	if u.Review == nil {
		t.Fatal("usage missing review summary")
	}

	if u.Review.Reviews != 2 || u.Review.Approved != 1 || u.Review.Deferred != 1 {
		t.Fatalf("review summary = %+v", u.Review)
	}

	if u.Review.Outcomes["approved"] != 1 || u.Review.Outcomes["below_threshold"] != 1 {
		t.Fatalf("outcomes = %+v", u.Review.Outcomes)
	}

	if u.Review.DurationMS != 700 {
		t.Fatalf("duration = %d, want 700", u.Review.DurationMS)
	}

	// A fresh Live reloads the same summary from the journal.
	fresh := metrics.NewLive(s, nil)

	loaded, err := fresh.SessionUsage(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}

	if loaded.Review == nil || !reflect.DeepEqual(*loaded.Review, *u.Review) {
		t.Fatalf("loaded review %+v != live %+v", loaded.Review, u.Review)
	}
}

func TestPermissionReviewSnapshotConcurrentMarshal(t *testing.T) {
	s := newStore(t)
	var marshalWG sync.WaitGroup
	live := metrics.NewLive(s, func(sessionID string, usage api.SessionUsage) {
		ev := api.Event{
			Type:    api.EventUsageUpdated,
			Payload: api.UsageUpdatedEvent{SessionID: sessionID, Usage: usage},
		}
		marshalWG.Go(func() {
			if _, err := json.Marshal(ev); err != nil {
				t.Errorf("marshal usage event: %v", err)
			}
		})
	})

	outcomes := []string{
		metrics.ReviewOutcomeApproved,
		metrics.ReviewOutcomeDeferred,
		metrics.ReviewOutcomeBelowThreshold,
		metrics.ReviewOutcomeTimeout,
	}

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			ctx := scoped("child-"+string(rune('a'+id)), "parent-1")
			for i := range 40 {
				if err := metrics.RecordPermissionReview(ctx, live, metrics.PermissionReview{
					Outcome:      outcomes[(id+i)%len(outcomes)],
					RequestClass: "unsafe",
					Duration:     time.Millisecond,
				}); err != nil {
					t.Errorf("record review: %v", err)
				}
			}
		}(g)
	}

	wg.Wait()
	marshalWG.Wait()

	u, err := live.SessionUsage(context.Background(), "parent-1")
	if err != nil {
		t.Fatal(err)
	}

	if u.Review == nil || u.Review.Reviews != 160 {
		t.Fatalf("parent review summary = %+v, want 160 reviews", u.Review)
	}
}

func TestAttrPathsAreBoundInQueryOrder(t *testing.T) {
	query, args, err := metrics.BuildSQL(api.MetricsQuery{
		GroupBy:    []string{"attr.model"},
		Aggregates: []api.MetricsAggregate{{Metric: "cost"}},
		Filter:     api.MetricsFilter{Attrs: map[string]string{"provider": "local"}},
	})

	want := []any{"$.model", "cost", "$.provider", "local"}
	if err != nil || strings.Contains(query, "$.") || !reflect.DeepEqual(args, want) {
		t.Fatalf("query=%s args=%v err=%v", query, args, err)
	}
}

func TestFlushReportsTransactionFailure(t *testing.T) {
	s := newStore(t)

	if _, err := s.DB().ExecContext(t.Context(), "DROP TABLE metrics_measurements"); err != nil {
		t.Fatal(err)
	}

	if err := s.Write(metrics.Entry{ID: "lost"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Flush(t.Context()); err == nil {
		t.Fatal("flush acknowledged a failed transaction")
	}

	if err := s.Flush(t.Context()); err != nil {
		t.Fatalf("empty flush after error: %v", err)
	}
}

func TestFlushPreservesErrorAcrossCanceledAndConcurrentFlushers(t *testing.T) {
	t.Run("canceled flusher does not swallow error", func(t *testing.T) {
		s := newStore(t)

		if _, err := s.DB().ExecContext(t.Context(), "DROP TABLE metrics_measurements"); err != nil {
			t.Fatal(err)
		}

		if err := s.Write(metrics.Entry{ID: "lost-canceled"}); err != nil {
			t.Fatal(err)
		}

		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()

		if err := s.Flush(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled flush = %v, want context.Canceled", err)
		}

		if err := s.Flush(t.Context()); err == nil {
			t.Fatal("live flush missed error after canceled flusher")
		}
	})

	t.Run("concurrent flushers behind failing write both see error", func(t *testing.T) {
		s := newStore(t)

		// Hold a SQLite write lock so the background writer blocks mid-insert
		// while we queue a failing entry followed by two concurrent flushers.
		tx, err := s.DB().BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}

		if _, err := tx.ExecContext(t.Context(), "DROP TABLE metrics_measurements"); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}

		// Queue a blocker entry first so s.run() starts inserting it and blocks
		// on tx's write lock before we enqueue lost-shared + both flushers.
		if err := s.Write(metrics.Entry{
			ID: "blocker",
			Record: metrics.Record{
				Measurements: []metrics.Measurement{{Metric: "m", Value: 1}},
			},
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)

		if err := s.Write(metrics.Entry{
			ID: "lost-shared",
			Record: metrics.Record{
				Measurements: []metrics.Measurement{{Metric: "m", Value: 1}},
			},
		}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}

		errCh1 := make(chan error, 1)
		errCh2 := make(chan error, 1)

		go func() { errCh1 <- s.Flush(t.Context()) }()
		go func() { errCh2 <- s.Flush(t.Context()) }()

		// Give both goroutines a moment to enqueue their flush requests before releasing SQLite.
		time.Sleep(25 * time.Millisecond)

		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		err1 := <-errCh1

		err2 := <-errCh2
		if err1 == nil || err2 == nil {
			t.Fatalf("concurrent flushers got err1=%v err2=%v, want both non-nil", err1, err2)
		}
	})
}
