package command

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

// lineStyle selects how a usage line or span is emphasized. The layout never
// depends on it: every line keeps plain text that reads the same without styling.
type lineStyle int

const (
	lineNormal lineStyle = iota
	lineHeading
	lineDim
	lineMuted
	lineTrack
	lineAccent
	lineWarn
	// lineDanger marks a critical reading (quota gauge red band).
	lineDanger
	// lineGood marks a healthy reading (quota gauge green band).
	lineGood
)

type usageSpan struct {
	Text  string
	Style lineStyle
	Bold  bool
}

type usageLine struct {
	Text  string
	Style lineStyle
	// LabelLen is the length of a leading "Label:" prefix rendered in the
	// label colour; zero means the line has no label.
	LabelLen int
	// Spans, when non-empty, renders the line as individually styled segments
	// while Text keeps the concatenated plain text.
	Spans []usageSpan
}

func styledLine(style lineStyle, spans ...usageSpan) usageLine {
	var b strings.Builder
	for _, sp := range spans {
		b.WriteString(sp.Text)
	}

	return usageLine{
		Text:  b.String(),
		Style: style,
		Spans: spans,
	}
}

// wrapWidth is the column at which long usage lines are wrapped.
const wrapWidth = 100

// Thresholds for usage insights. They are fixed; an insight only appears when
// its threshold is met, so a quiet session shows none.
const (
	insightLargeContextShare = 0.20
	insightCacheWriteShare   = 0.40
	insightCompactionShare   = 0.20
	insightMinToolCalls      = 4
	insightToolErrorRate     = 0.25
	insightDenials           = 3
	insightSlowToolShare     = 0.70
	insightSlowToolMin       = 5 * time.Second
	insightCacheMisses       = 3
	insightIdleRatio         = 10
	insightIdleMin           = time.Hour
	insightProviderErrorRate = 0.10
	insightProviderMinCalls  = 5
)

type insight struct {
	Headline string
	Hint     string
}

func tok(n int64) string { return format.Tokens(int(n)) }

func pct(part, whole int64) int {
	if whole <= 0 {
		return 0
	}

	return int(float64(part) / float64(whole) * 100)
}

func fraction(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}

	return float64(part) / float64(whole)
}

func costOf(g api.UsageGroup) string {
	return format.FormatCostNano(g.CostNano, g.UnpricedCalls > 0)
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}

	return fmt.Sprintf("%d %s", n, many)
}

// wrapLine breaks text at wrapWidth on spaces. Continuation lines are indented
// by indent spaces.
func wrapLine(text string, indent int, style lineStyle) []usageLine {
	return wrapLineWidth(text, indent, wrapWidth, style)
}

func wrapLineWidth(text string, indent, width int, style lineStyle) []usageLine {
	if width <= 0 {
		width = wrapWidth
	}

	if len([]rune(text)) <= width {
		return []usageLine{{Text: text, Style: style}}
	}
	lead := len(text) - len(strings.TrimLeft(text, " "))
	var out []usageLine
	pad := strings.Repeat(" ", indent)
	cur := strings.Repeat(" ", lead)

	empty := true
	for word := range strings.FieldsSeq(text) {
		if !empty && len([]rune(cur))+1+len([]rune(word)) > width {
			out = append(out, usageLine{Text: cur, Style: style})
			cur = pad + word

			continue
		}

		if empty {
			cur += word
			empty = false
		} else {
			cur += " " + word
		}
	}

	if !empty {
		out = append(out, usageLine{Text: cur, Style: style})
	}

	return out
}

func kv(label, value string) usageLine {
	return usageLine{Text: fmt.Sprintf("%-23s%s", label+":", value), LabelLen: len(label) + 1}
}

func tokenBreakdown(g api.UsageGroup) string {
	return fmt.Sprintf("%s uncached input, %s cache read, %s cache write, %s output",
		tok(g.Tokens.Uncached()), tok(g.Tokens.CacheRead), tok(g.Tokens.CacheWrite), tok(g.Tokens.Output))
}

func changesText(c api.UsageChanges) string {
	return fmt.Sprintf("%d lines added, %d lines removed", c.LinesAdded, c.LinesRemoved)
}

func toolLine(t api.ToolUsage, width int) string {
	parts := []string{plural(t.Calls, "call", "calls")}
	if t.Errors > 0 {
		parts = append(parts, plural(t.Errors, "error", "errors"))
	}

	if t.Denied > 0 {
		parts = append(parts, fmt.Sprintf("%d denied", t.Denied))
	}

	if t.Canceled > 0 {
		parts = append(parts, fmt.Sprintf("%d canceled", t.Canceled))
	}

	text := fmt.Sprintf("%*s:  %s", width, t.Tool, strings.Join(parts, ", "))
	if t.DurationMS > 0 {
		text += fmt.Sprintf(" · %s total", format.DurationMilis(t.DurationMS))
		if t.MaxDurationMS > 0 && t.Calls > 1 {
			text += fmt.Sprintf(" (slowest %s)", format.DurationMilis(t.MaxDurationMS))
		}
	}

	if t.LinesAdded > 0 || t.LinesRemoved > 0 {
		text += fmt.Sprintf(" · +%d/−%d lines", t.LinesAdded, t.LinesRemoved)
	}

	return "    " + text
}

func toolLines(tools []api.ToolUsage) []usageLine {
	if len(tools) == 0 {
		return nil
	}
	var calls, errs, denied, canceled, durMS int64
	width := 0

	for _, t := range tools {
		calls += t.Calls
		errs += t.Errors
		denied += t.Denied
		canceled += t.Canceled
		durMS += t.DurationMS
		width = max(width, len(t.Tool))
	}
	ok := calls - errs - denied - canceled
	summary := fmt.Sprintf(
		"%d total · %d ok · %s · %d denied · %d canceled",
		calls,
		ok,
		plural(errs, "error", "errors"),
		denied,
		canceled,
	)

	out := []usageLine{kv("Tool calls", summary)}
	if durMS > 0 {
		out = append(
			out,
			kv(
				"Tool time",
				fmt.Sprintf(
					"%s total · avg %s",
					format.DurationMilis(durMS),
					format.DurationMilis(durMS/max(calls, 1)),
				),
			),
		)
	}

	out = append(out, usageLine{Text: "Tools:", Style: lineHeading})
	for _, t := range tools {
		out = append(out, wrapLine(toolLine(t, width), 8, lineNormal)...)
	}

	return out
}

func toolInsights(tools []api.ToolUsage) []insight {
	var out []insight

	var totalMS int64
	for _, t := range tools {
		totalMS += t.DurationMS
	}

	for _, t := range tools {
		if t.Calls >= insightMinToolCalls && fraction(t.Errors, t.Calls) >= insightToolErrorRate {
			out = append(out, insight{
				Headline: fmt.Sprintf("%s failed %d%% of its %d calls", t.Tool, pct(t.Errors, t.Calls), t.Calls),
				Hint: "Check the arguments or commands the agent is passing, " +
					"or add guidance to the agent's instructions.",
			})
		}

		if t.Denied >= insightDenials {
			out = append(out, insight{
				Headline: fmt.Sprintf("%s was denied %d times", t.Tool, t.Denied),
				Hint:     "Add an allow rule with /permissions or change the permission mode if this is expected.",
			})
		}

		if time.Duration(totalMS)*time.Millisecond >= insightSlowToolMin &&
			fraction(t.DurationMS, totalMS) >= insightSlowToolShare {
			out = append(out, insight{
				Headline: fmt.Sprintf("%s accounts for %d%% of tool time", t.Tool, pct(t.DurationMS, totalMS)),
				Hint:     "Slow commands delay every turn; consider running them in the background.",
			})
		}
	}

	return out
}

func insightLines(items []insight) []usageLine {
	if len(items) == 0 {
		return nil
	}

	out := []usageLine{{}, {Text: "What's driving your usage?", Style: lineHeading},
		{Text: "Independent characteristics of this usage, not a breakdown.", Style: lineDim}}
	for _, it := range items {
		out = append(out, wrapLine("  "+it.Headline, 4, lineWarn)...)
		if it.Hint != "" {
			out = append(out, wrapLine("    "+it.Hint, 4, lineDim)...)
		}
	}

	return out
}

func sessionInsights(u api.SessionUsage) []insight {
	var out []insight

	t := u.Totals
	if t.CostNano > 0 {
		if f := fraction(t.LargeContextCostNano, t.CostNano); f >= insightLargeContextShare {
			out = append(out, insight{
				Headline: fmt.Sprintf(
					"%d%% of cost came from calls above %s context",
					int(f*100),
					tok(api.LargeContextTokens),
				),
				Hint: "Longer contexts cost more even when cached. " +
					"Use /compact mid-task and /clear when switching tasks.",
			})
		}

		if f := fraction(t.CostCacheWriteNano, t.CostNano); f >= insightCacheWriteShare {
			out = append(out, insight{
				Headline: fmt.Sprintf("%d%% of cost came from cache writes", int(f*100)),
				Hint: "The prompt cache is being rebuilt often. " +
					"Avoid changing early context such as instructions or tool sets mid-session.",
			})
		}

		for _, p := range u.Purposes {
			if p.Key == "compaction" {
				if f := fraction(p.CostNano, t.CostNano); f >= insightCompactionShare {
					out = append(out, insight{
						Headline: fmt.Sprintf("%d%% of cost came from compaction", int(f*100)),
						Hint: "Frequent compaction means the context fills quickly. " +
							"Start a fresh session between unrelated tasks.",
					})
				}
			}
		}
	}

	if u.Cache.Misses >= insightCacheMisses {
		out = append(out, insight{
			Headline: fmt.Sprintf("%d prompt cache misses", u.Cache.Misses),
			Hint: "Cache reads dropped between consecutive calls. " +
				"Long pauses between turns or edits to early context are common causes.",
		})
	}

	if !u.FirstAt.IsZero() {
		wall := u.LastAt.Sub(u.FirstAt)

		modelTime := time.Duration(t.DurationMS) * time.Millisecond
		if wall >= insightIdleMin && modelTime > 0 && wall >= insightIdleRatio*modelTime {
			out = append(out, insight{
				Headline: "this session was mostly idle",
				Hint: "Wall-clock time is far larger than model time, " +
					"so the prompt cache has probably gone cold; the next turn may re-cache a large prompt.",
			})
		}
	}

	if t.UnpricedCalls > 0 {
		out = append(out, insight{
			Headline: plural(t.UnpricedCalls, "call had", "calls had") + " no pricing",
			Hint:     "Add a cost entry for the model in the workspace manifest so costs are exact.",
		})
	}

	if t.QuotaCalls > 0 {
		out = append(out, insight{
			Headline: plural(t.QuotaCalls, "call was", "calls were") + " subscription-billed",
			Hint: "Those calls draw on the provider's quota window instead of per-token billing; " +
				"check /usage quotas for remaining capacity.",
		})
	}

	return append(out, toolInsights(u.Tools)...)
}

func cacheLines(u api.SessionUsage, now time.Time) []usageLine {
	c := u.Cache
	if c.Requests == 0 {
		return nil
	}

	text := fmt.Sprintf("%s · %d%% of input tokens from cache · %s",
		plural(c.Requests, "request", "requests"), int(c.HitRate()*100), plural(c.Misses, "miss", "misses"))
	if c.Misses > 0 && !c.LastMissAt.IsZero() {
		text += fmt.Sprintf(
			" (last %s ago; %s since the previous call",
			format.Duration(now.Sub(c.LastMissAt)),
			format.DurationMilis(c.LastMissGapMS),
		)
		if c.LastMissRecachedTokens > 0 {
			text += fmt.Sprintf("; %s tokens re-cached", tok(c.LastMissRecachedTokens))
		}
		text += ")"
	}

	if c.Rebuilds > 0 {
		text += fmt.Sprintf(" · %s after compaction", plural(c.Rebuilds, "expected rebuild", "expected rebuilds"))
	}

	if !u.LastAt.IsZero() {
		text += fmt.Sprintf(" · last used %s ago", format.Duration(now.Sub(u.LastAt)))
	}
	t := u.Totals
	out := wrapLine("Prompt cache:          "+text, 23, lineNormal)
	out[0].LabelLen = len("Prompt cache:")

	return append(out, kv("Cache cost", fmt.Sprintf(
		"read %s · write %s",
		format.FormatCostNano(
			t.CostCacheReadNano,
			t.UnpricedCalls > 0,
		),
		format.FormatCostNano(t.CostCacheWriteNano, t.UnpricedCalls > 0),
	)))
}

func groupLabel(g api.UsageGroup) string {
	if g.Key == "" || g.Key == "/" {
		return "(unknown)"
	}

	return g.Key
}

// modelLines renders one indented line per group, with labels right-aligned.
func modelLines(groups []api.UsageGroup) []usageLine {
	width := 0
	for _, g := range groups {
		width = max(width, len(groupLabel(g)))
	}
	var out []usageLine

	for _, g := range groups {
		line := fmt.Sprintf("    %*s:  %s (%s)", width, groupLabel(g), tokenBreakdown(g), costOf(g))
		out = append(out, wrapLine(line, width+8, lineNormal)...)
	}

	return out
}

// sessionLines renders the Session tab.
func sessionLines(u api.SessionUsage, now time.Time) []usageLine {
	t := u.Totals
	if t.Calls == 0 && len(u.Tools) == 0 && u.Changes.Files == 0 && (u.Review == nil || u.Review.Reviews == 0) {
		return []usageLine{{Text: "No usage recorded for this session yet.", Style: lineDim}}
	}

	out := []usageLine{
		kv("Total cost", costOf(t)),
		kv("Total duration (API)", format.DurationMilis(t.DurationMS)),
	}
	if !u.FirstAt.IsZero() {
		out = append(out, kv("Total duration (wall)", format.Duration(u.LastAt.Sub(u.FirstAt))))
	}

	out = append(out, kv("Total code changes", changesText(u.Changes)))
	if len(u.Models) > 0 {
		out = append(out, usageLine{Text: "Usage by model:", Style: lineHeading})
		out = append(out, modelLines(u.Models)...)
	}
	out = append(out, cacheLines(u, now)...)
	out = append(out, billingNotes(t, false)...)
	out = append(out, toolLines(u.Tools)...)
	out = append(out, reviewLines(u)...)

	return append(out, insightLines(sessionInsights(u))...)
}

func reviewLines(u api.SessionUsage) []usageLine {
	if u.Review == nil || u.Review.Reviews == 0 {
		return nil
	}
	r := u.Review

	summary := fmt.Sprintf(
		"%s · %d approved · %d deferred",
		plural(r.Reviews, "review", "reviews"),
		r.Approved,
		r.Deferred,
	)
	if r.DurationMS > 0 {
		summary += fmt.Sprintf(
			" · %s total (avg %s)",
			format.DurationMilis(r.DurationMS),
			format.DurationMilis(r.DurationMS/max(r.Reviews, 1)),
		)
	}
	out := []usageLine{kv("Permission reviews", summary)}

	for _, p := range u.Purposes {
		if p.Key == "permission_review" && p.Calls > 0 {
			out = append(out, kv("Review inference", fmt.Sprintf("%s · %s tokens · %s",
				plural(p.Calls, "call", "calls"), tok(p.Tokens.Total()), costOf(p))))

			break
		}
	}

	if len(r.Outcomes) > 0 {
		keys := make([]string, 0, len(r.Outcomes))
		for k, v := range r.Outcomes {
			if v > 0 {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)

		if len(keys) > 0 {
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s %d", k, r.Outcomes[k]))
			}
			out = append(out, wrapLine("    Outcomes:  "+strings.Join(parts, ", "), 15, lineDim)...)
		}
	}

	return out
}

func trendText(cur, prev api.UsageGroup) string {
	if prev.CostNano <= 0 {
		return ""
	}
	delta := float64(cur.CostNano-prev.CostNano) / float64(prev.CostNano) * 100

	sign := "+"
	if delta < 0 {
		sign = "−"
		delta = -delta
	}

	return fmt.Sprintf("%s%.0f%% vs the previous period (%s → %s)", sign, delta,
		format.FormatCostNano(prev.CostNano, false), format.FormatCostNano(cur.CostNano, false))
}

func groupTitle(by api.UsageGroupBy) string {
	if by == api.UsageGroupByDay {
		return "Usage by day"
	}

	return "Usage by " + string(by)
}

// shareLines renders groups with a share-of-cost column (or of tokens when no
// group has a known cost) as aligned text.
func shareLines(title string, groups []api.UsageGroup, totals api.UsageGroup, mark bool) []usageLine {
	if len(groups) == 0 {
		return nil
	}
	byCost := totals.CostNano > 0

	width := 0
	for _, g := range groups {
		width = max(width, len(groupLabel(g)))
	}
	out := []usageLine{{Text: title + ":"}}
	var top int64 = -1
	topIdx := -1

	if mark {
		for i, g := range groups {
			if g.CostNano > top {
				top, topIdx = g.CostNano, i
			}
		}
	}

	for i, g := range groups {
		share := pct(g.CostNano, totals.CostNano)
		if !byCost {
			share = pct(g.Tokens.Total(), totals.Tokens.Total())
		}

		star := " "
		if i == topIdx && top > 0 {
			star = "*"
		}
		out = append(out, usageLine{Text: fmt.Sprintf("  %s%*s  %5d calls  %8s tokens  %9s  %3d%%",
			star, width, groupLabel(g), g.Calls, tok(g.Tokens.Total()), costOf(g), share)})
	}

	return out
}

func summaryInsights(s api.UsageSummary) []insight {
	var out []insight

	if s.Previous != nil && s.Previous.CostNano > 0 && s.Totals.CostNano > 0 {
		delta := fraction(s.Totals.CostNano-s.Previous.CostNano, s.Previous.CostNano)
		if delta >= 0.5 {
			out = append(out, insight{
				Headline: fmt.Sprintf("spend is up %d%% compared with the previous period", int(delta*100)),
				Hint:     "Check the by-day and top-session views to find what changed.",
			})
		}
	}

	if s.GroupBy == api.UsageGroupByModel {
		var names []string

		for _, g := range s.Groups {
			if g.UnpricedCalls > 0 {
				names = append(names, groupLabel(g))
			}
		}

		if len(names) > 0 {
			out = append(out, insight{
				Headline: "models without pricing: " + strings.Join(names, ", "),
				Hint:     "Add a cost entry for them in the workspace manifest so costs are exact.",
			})
		}
	}

	if s.GroupBy == api.UsageGroupByProvider {
		for _, g := range s.Groups {
			if g.Calls >= insightProviderMinCalls && fraction(g.Errors, g.Calls) >= insightProviderErrorRate {
				out = append(out, insight{
					Headline: fmt.Sprintf(
						"%s failed or was canceled on %d%% of %d calls",
						groupLabel(g),
						pct(g.Errors, g.Calls),
						g.Calls,
					),
					Hint: "Check the provider's status and your credentials or rate limits.",
				})
			}
		}
	}

	if s.GroupBy == api.UsageGroupByPurpose {
		for _, g := range s.Groups {
			if g.Key == "compaction" && fraction(g.CostNano, s.Totals.CostNano) >= insightCompactionShare {
				out = append(out, insight{
					Headline: fmt.Sprintf("%d%% of cost came from compaction", pct(g.CostNano, s.Totals.CostNano)),
					Hint: "Frequent compaction means contexts fill quickly. " +
						"Start fresh sessions between unrelated tasks.",
				})
			}
		}
	}

	return append(out, toolInsights(s.Tools)...)
}

// summaryLines renders the Workspace and Global tabs. rangeLabel describes the
// period (e.g. "Last 30 days").
func summaryLines(s api.UsageSummary, rangeLabel string) []usageLine {
	t := s.Totals
	if t.Calls == 0 && len(s.Tools) == 0 && s.Changes.Files == 0 {
		return []usageLine{{Text: rangeLabel + ": no usage recorded.", Style: lineDim}}
	}

	head := rangeLabel
	if !s.Since.IsZero() && s.Since.Year() > 1970 {
		head += " (since " + s.Since.Local().Format("2006-01-02") + ")"
	}
	out := []usageLine{{Text: head, Style: lineHeading}}

	out = append(out, kv("Total cost", costOf(t)))
	if trend := trendText(t, derefGroup(s.Previous)); trend != "" {
		out = append(out, kv("Trend", trend))
	}

	sessions := fmt.Sprintf("%d · %s", s.Sessions, plural(t.Calls, "LLM call", "LLM calls"))
	if s.Sessions > 0 && t.CostNano > 0 {
		sessions += " · avg " + format.FormatCostNano(t.CostNano/s.Sessions, t.UnpricedCalls > 0) + " per session"
	}
	out = append(out, kv("Sessions", sessions))
	out = append(out, kv("Total duration (API)", format.DurationMilis(t.DurationMS)))

	changes := changesText(s.Changes)
	if lines := s.Changes.LinesAdded + s.Changes.LinesRemoved; lines > 0 && t.CostNano > 0 {
		changes += fmt.Sprintf(
			" · %s per 100 changed lines",
			format.FormatCostNano(t.CostNano*100/lines, t.UnpricedCalls > 0),
		)
	}
	out = append(out, kv("Total code changes", changes))
	out = append(out, kv("Tokens", tokenBreakdown(t)))
	out = append(out, kv("Prompt cache", fmt.Sprintf(
		"%d%% of input tokens from cache · read %s · write %s",
		pct(t.Tokens.CacheRead, t.Tokens.Input),
		format.FormatCostNano(
			t.CostCacheReadNano,
			t.UnpricedCalls > 0,
		),
		format.FormatCostNano(t.CostCacheWriteNano, t.UnpricedCalls > 0),
	)))

	out = append(out, usageLine{})

	out = append(out, shareLines(groupTitle(s.GroupBy), s.Groups, t, s.GroupBy == api.UsageGroupByDay)...)
	if len(s.Workspaces) > 0 {
		out = append(out, usageLine{})
		out = append(out, shareLines("Usage by workspace", s.Workspaces, t, false)...)
	}

	if len(s.TopSessions) > 0 {
		out = append(out, usageLine{}, usageLine{Text: "Top sessions by cost:", Style: lineHeading})

		for _, ts := range s.TopSessions {
			label := ts.Title
			if label == "" {
				label = shortID(ts.SessionID)
			}

			line := fmt.Sprintf("  %9s  %4d calls  %s", format.FormatCostNano(ts.CostNano, false), ts.Calls, label)
			if ts.Workspace != "" && s.Scope == api.UsageScopeGlobal {
				line += "  (" + ts.Workspace + ")"
			}
			out = append(out, wrapLine(line, 29, lineNormal)...)
		}
	}

	if tl := toolLines(s.Tools); len(tl) > 0 {
		out = append(out, usageLine{})
		out = append(out, tl...)
	}
	out = append(out, billingNotes(t, true)...)

	return append(out, insightLines(summaryInsights(s))...)
}

// billingNotes renders the dim footnotes explaining how calls were billed:
// a lower-bound warning when some calls had no pricing, and a factual note
// when some calls drew on a subscription quota window instead of tokens.
func billingNotes(t api.UsageGroup, blank bool) []usageLine {
	var out []usageLine

	note := func(text string) {
		if blank {
			out = append(out, usageLine{})
		}
		out = append(out, usageLine{Text: text, Style: lineDim})
	}
	if t.UnpricedCalls > 0 {
		note(fmt.Sprintf("≥ %d of %d calls had no pricing data, so costs are a lower bound.", t.UnpricedCalls, t.Calls))
	}

	if t.QuotaCalls > 0 {
		note(fmt.Sprintf("%d of %d calls were subscription-billed and cost no tokens.", t.QuotaCalls, t.Calls))
	}

	return out
}

// Quota layout defaults.
const (
	quotaBarWidth        = 20
	quotaCompactBarWidth = 14
	quotaMaxLabelWidth   = 24
	quotaPreviewModels   = 3
)

// Quota gauge bands: a window under a fifth full is critical, under half is
// running low, and half or more reads as healthy.
const (
	quotaDangerPct = 20
	quotaWarnPct   = 50
)

// quotaOptions controls responsive formatting for the Quotas tab.
type quotaOptions struct {
	Width      int
	ShowModels bool
}

// quotaGaugeStyle colors a quota row by how much of its window remains:
// red under 20%, yellow under 50%, green from 50% up.
func quotaGaugeStyle(pct int) lineStyle {
	switch {
	case pct < quotaDangerPct:
		return lineDanger
	case pct < quotaWarnPct:
		return lineWarn
	default:
		return lineGood
	}
}

// quotaLines renders the Quotas tab from multi-bucket provider snapshots:
// models referencing the same bucket IDs are grouped into shared pools with
// aligned two-tone gauges, optional unit usage, and reset countdowns. A live
// reading from quota_updated events overrides the matching buckets for its
// provider pool, and the pool containing the active session's model is sorted
// first and highlighted.
func quotaLines(
	snap *api.QuotaSnapshotResponse,
	live *api.ModelQuota,
	activeModelID string,
	now time.Time,
	opts quotaOptions,
) []usageLine {
	merged := overlayQuotaSnapshot(snap, live)
	if merged == nil || len(merged.Providers) == 0 {
		return []usageLine{{Text: "No quota-billed models in this workspace.", Style: lineDim}}
	}

	width := opts.Width
	if width <= 0 {
		width = wrapWidth
	}

	barWidth := quotaBarWidth
	if width < 76 {
		barWidth = quotaCompactBarWidth
	}

	providers := slices.Clone(merged.Providers)
	slices.SortStableFunc(providers, func(a, b api.ProviderQuotaSnapshot) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}

		return strings.Compare(a.Account, b.Account)
	})

	labelWidth := 0

	for _, p := range providers {
		for _, b := range p.Buckets {
			labelWidth = max(labelWidth, len([]rune(b.ID)))
		}
	}
	labelWidth = min(labelWidth, quotaMaxLabelWidth)

	type bucketGroup struct {
		bucketIDs []string
		models    []string
		hasActive bool
	}

	var out []usageLine
	renderedProviders := 0

	for _, p := range providers {
		if len(p.Buckets) == 0 && p.Error == nil {
			continue
		}

		if renderedProviders > 0 {
			out = append(out, usageLine{})
		}
		renderedProviders++

		providerName := cmp.Or(strings.TrimSpace(p.Provider), "provider")

		headSpans := []usageSpan{{Text: providerName, Style: lineHeading}}
		if p.Account != "" {
			headSpans = append(headSpans,
				usageSpan{Text: " · ", Style: lineMuted},
				usageSpan{Text: p.Account, Style: lineDim},
			)
		}
		out = append(out, styledLine(lineHeading, headSpans...))

		if p.Error != nil {
			msgStyle := lineWarn
			if p.Error.Kind == api.QuotaErrorAuth {
				msgStyle = lineDanger
			}

			msg := cmp.Or(strings.TrimSpace(p.Error.Message), "Failed to fetch quota.")
			warnIcon := icon.WarningGlyph.For(icon.ResolvedMode())
			out = append(out, wrapLineWidth("  "+warnIcon+" "+msg, 4, width, msgStyle)...)

			if hint := components.FormatQuotaErrorHint(*p.Error, p.Provider); hint != "" {
				out = append(out, wrapLineWidth("    "+hint, 4, width, lineDim)...)
			}

			if len(p.Buckets) == 0 {
				continue
			}
		}

		if len(p.Models) == 0 {
			ids := make([]string, 0, len(p.Buckets))
			for id := range p.Buckets {
				ids = append(ids, id)
			}
			slices.Sort(ids)

			for _, id := range ids {
				out = append(out, renderQuotaBucketLine(p.Buckets[id], labelWidth, barWidth, now))
			}

			continue
		}

		groupMap := make(map[string]*bucketGroup)

		for modelID, bucketIDs := range p.Models {
			key := strings.Join(bucketIDs, "\x00")

			grp, ok := groupMap[key]
			if !ok {
				grp = &bucketGroup{bucketIDs: slices.Clone(bucketIDs)}
				groupMap[key] = grp
			}

			grp.models = append(grp.models, modelID)
			if activeModelID != "" && modelID == activeModelID {
				grp.hasActive = true
			}
		}

		groups := make([]*bucketGroup, 0, len(groupMap))
		for _, grp := range groupMap {
			slices.Sort(grp.models)

			if grp.hasActive {
				moveActiveModelFirst(grp.models, activeModelID)
			}
			groups = append(groups, grp)
		}
		slices.SortStableFunc(groups, func(a, b *bucketGroup) int {
			if a.hasActive != b.hasActive {
				if a.hasActive {
					return -1
				}

				return 1
			}

			return strings.Compare(a.models[0], b.models[0])
		})

		for _, grp := range groups {
			out = append(out, usageLine{})

			displayNames := make([]string, len(grp.models))
			for i, modelID := range grp.models {
				displayNames[i] = shortQuotaModelName(p.Provider, modelID)
			}

			if len(displayNames) == 1 {
				if grp.hasActive {
					out = append(out, styledLine(lineAccent,
						usageSpan{Text: "  ● ", Style: lineAccent},
						usageSpan{Text: displayNames[0], Style: lineNormal, Bold: true},
						usageSpan{Text: " · current", Style: lineAccent},
					))
				} else {
					out = append(out, styledLine(lineNormal,
						usageSpan{Text: "  ", Style: lineNormal},
						usageSpan{Text: displayNames[0], Style: lineNormal, Bold: true},
					))
				}
			} else {
				var headerSpans []usageSpan
				if grp.hasActive {
					headerSpans = []usageSpan{
						{Text: "  ● ", Style: lineAccent},
						{Text: "Current pool", Style: lineAccent, Bold: true},
						{Text: fmt.Sprintf(" (%d models)", len(displayNames)), Style: lineMuted},
					}
				} else {
					headerSpans = []usageSpan{
						{Text: "  ", Style: lineNormal},
						{Text: "Shared pool", Style: lineNormal, Bold: true},
						{Text: fmt.Sprintf(" (%d models)", len(displayNames)), Style: lineMuted},
					}
				}

				if !opts.ShowModels {
					prefixLen := 0
					for _, sp := range headerSpans {
						prefixLen += len([]rune(sp.Text))
					}

					if preview := summarizePoolModels(displayNames, width-prefixLen-3); preview != "" {
						headerSpans = append(headerSpans,
							usageSpan{Text: " · ", Style: lineMuted},
							usageSpan{Text: preview, Style: lineDim},
						)
					}
					out = append(out, styledLine(lineNormal, headerSpans...))
				} else {
					out = append(out, styledLine(lineNormal, headerSpans...))

					expanded := make([]string, len(displayNames))
					for i, name := range displayNames {
						if grp.hasActive && grp.models[i] == activeModelID {
							expanded[i] = name + " (current)"
						} else {
							expanded[i] = name
						}
					}
					out = append(out, wrapLineWidth("    "+strings.Join(expanded, ", "), 4, width, lineDim)...)
				}
			}

			for _, bid := range grp.bucketIDs {
				b, ok := p.Buckets[bid]
				if !ok {
					continue
				}
				out = append(out, renderQuotaBucketLine(b, labelWidth, barWidth, now))
			}
		}
	}

	if renderedProviders == 0 {
		return []usageLine{{Text: "No quota-billed models in this workspace.", Style: lineDim}}
	}

	return out
}

func moveActiveModelFirst(models []string, activeModelID string) {
	idx := slices.Index(models, activeModelID)
	if idx <= 0 {
		return
	}
	active := models[idx]
	copy(models[1:idx+1], models[:idx])
	models[0] = active
}

func shortQuotaModelName(provider, modelID string) string {
	if provider != "" {
		if short, ok := strings.CutPrefix(modelID, provider+"/"); ok && short != "" {
			return short
		}
	}

	return modelID
}

// summarizePoolModels fits up to quotaPreviewModels model names into avail
// columns, appending ", +N more" when models are omitted so the line never
// overflows the viewport.
func summarizePoolModels(models []string, avail int) string {
	if len(models) == 0 || avail < 6 {
		return ""
	}
	limit := min(len(models), quotaPreviewModels)
	var chosen []string
	used := 0

	for i := range limit {
		name := models[i]
		remaining := len(models) - (i + 1)

		sep := 0
		if len(chosen) > 0 {
			sep = 2
		}

		tail := ""
		if remaining > 0 {
			tail = fmt.Sprintf(", +%d more", remaining)
		}

		needed := used + sep + len([]rune(name)) + len([]rune(tail))
		if needed <= avail {
			chosen = append(chosen, name)
			used += sep + len([]rune(name))

			continue
		}

		if len(chosen) == 0 {
			if remaining > 0 {
				budget := avail - len([]rune(tail))
				if budget >= 4 {
					return format.CompactSingleLine(name, budget) + tail
				}

				return fmt.Sprintf("+%d models", len(models))
			}

			return format.CompactSingleLine(name, avail)
		}

		break
	}

	out := strings.Join(chosen, ", ")
	if hidden := len(models) - len(chosen); hidden > 0 {
		out += fmt.Sprintf(", +%d more", hidden)
	}

	return out
}

func renderQuotaBucketLine(b api.QuotaBucket, labelWidth, barWidth int, now time.Time) usageLine {
	spans := []usageSpan{{Text: "    ", Style: lineNormal}}

	if labelWidth > 0 {
		label := format.CompactSingleLine(b.ID, labelWidth)
		pad := max(0, labelWidth-len([]rune(label)))
		spans = append(spans, usageSpan{
			Text:  label + strings.Repeat(" ", pad) + "  ",
			Style: lineNormal,
		})
	}

	var details []string

	if b.Unlimited {
		spans = append(spans,
			usageSpan{Text: strings.Repeat("█", barWidth), Style: lineGood},
			usageSpan{Text: "    ∞", Style: lineGood, Bold: true},
		)

		details = append(details, "unlimited")
		if reset := quotaResetText(b.ResetAt, now); reset != "" {
			details = append(details, reset)
		}
		spans = append(spans, usageSpan{
			Text:  "  " + strings.Join(details, " · "),
			Style: lineDim,
		})

		return styledLine(lineGood, spans...)
	}

	pct := min(max(int(b.RemainingFraction*100), 0), 100)
	filled := pct * barWidth / 100

	gs := quotaGaugeStyle(pct)
	if filled > 0 {
		spans = append(spans, usageSpan{Text: strings.Repeat("█", filled), Style: gs})
	}

	if filled < barWidth {
		spans = append(spans, usageSpan{Text: strings.Repeat("░", barWidth-filled), Style: lineTrack})
	}
	spans = append(spans, usageSpan{
		Text:  fmt.Sprintf(" %3d%%", pct),
		Style: gs,
		Bold:  true,
	})

	if b.Limit > 0 && b.Unit != "" && b.Unit != api.QuotaUnitPercent {
		details = append(details, fmt.Sprintf("%g/%g %s", b.Used, b.Limit, b.Unit))
	}

	if reset := quotaResetText(b.ResetAt, now); reset != "" {
		details = append(details, reset)
	}

	if len(details) > 0 {
		spans = append(spans, usageSpan{
			Text:  "  " + strings.Join(details, " · "),
			Style: lineDim,
		})
	}

	return styledLine(gs, spans...)
}

// overlayQuotaSnapshot returns a copy of snap with a live quota_updated reading
// applied to the matching provider's buckets. Because shared buckets are keyed
// by ID in ProviderQuotaSnapshot.Buckets, updating each bucket refreshes every
// model bound to that bucket.
func overlayQuotaSnapshot(snap *api.QuotaSnapshotResponse, live *api.ModelQuota) *api.QuotaSnapshotResponse {
	if snap == nil {
		return nil
	}

	out := &api.QuotaSnapshotResponse{
		Providers: make([]api.ProviderQuotaSnapshot, len(snap.Providers)),
	}
	for i, p := range snap.Providers {
		copied := api.ProviderQuotaSnapshot{
			Provider:    p.Provider,
			Account:     p.Account,
			CollectedAt: p.CollectedAt,
			Buckets:     make(map[string]api.QuotaBucket, len(p.Buckets)),
			Models:      make(map[string][]string, len(p.Models)),
			Error:       p.Error,
		}
		maps.Copy(copied.Buckets, p.Buckets)

		for m, ids := range p.Models {
			copied.Models[m] = slices.Clone(ids)
		}
		out.Providers[i] = copied
	}

	if live == nil || len(live.Buckets) == 0 {
		return out
	}

	liveProvider := strings.TrimSpace(live.Provider)
	if liveProvider == "" {
		if prov, _, ok := strings.Cut(live.Model, "/"); ok {
			liveProvider = prov
		}
	}

	for i := range out.Providers {
		p := &out.Providers[i]
		if liveProvider != "" && p.Provider != liveProvider {
			continue
		}

		if live.Account != "" && p.Account != "" && p.Account != live.Account {
			continue
		}

		p.Error = nil

		ids := make([]string, 0, len(live.Buckets))
		for _, b := range live.Buckets {
			if b.ID == "" {
				continue
			}
			p.Buckets[b.ID] = b
			ids = append(ids, b.ID)
		}

		if live.Model != "" && len(ids) > 0 && len(p.Models[live.Model]) == 0 {
			p.Models[live.Model] = ids
		}
	}

	return out
}

// quotaResetText describes when a bucket refills; empty when the provider did
// not report a reset time.
func quotaResetText(resetAt *time.Time, now time.Time) string {
	if resetAt == nil || resetAt.IsZero() {
		return ""
	}
	reset := resetAt.Local()
	localNow := now.Local()

	until := reset.Sub(localNow)
	if until <= 0 {
		return "resets now"
	}

	var at string

	switch {
	case until >= 7*24*time.Hour:
		at = reset.Format("Jan 2 15:04")
	case reset.Year() != localNow.Year() || reset.YearDay() != localNow.YearDay():
		at = reset.Format("Mon 15:04")
	default:
		at = reset.Format("15:04")
	}

	return fmt.Sprintf("resets in %s (%s)", format.Duration(until, format.Compact()), at)
}

func derefGroup(g *api.UsageGroup) api.UsageGroup {
	if g == nil {
		return api.UsageGroup{}
	}

	return *g
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}

	return id
}

// usageRange is a selectable period for workspace and global views.
type usageRange struct {
	Key   string
	Label string
	Span  time.Duration // zero means all time
	// Since overrides the window start. It is set for ranges that cannot be
	// expressed as a fixed span, such as Today, whose start is local midnight.
	Since func(now time.Time) time.Time
}

func (r usageRange) since(now time.Time) time.Time {
	if r.Since != nil {
		return r.Since(now)
	}

	if r.Span == 0 {
		return time.Unix(0, 0).UTC()
	}

	return now.Add(-r.Span)
}

var usageRanges = []usageRange{
	{Key: "24h", Label: "Last 24 hours", Span: 24 * time.Hour},
	{Key: "7d", Label: "Last 7 days", Span: 7 * 24 * time.Hour},
	{Key: "30d", Label: "Last 30 days", Span: 30 * 24 * time.Hour},
	{Key: "all", Label: "All time"},
}

// statsRanges are the periods /stats offers. It opens on Today instead of
// reusing usageRanges, whose default is Last 30 days; changing that default
// for /usage would be an unrequested behaviour change.
var statsRanges = []usageRange{
	{Key: "today", Label: "Today", Since: func(now time.Time) time.Time {
		y, m, d := now.Local().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, now.Local().Location())
	}},
	{Key: "7d", Label: "Last 7 days", Span: 7 * 24 * time.Hour},
	{Key: "30d", Label: "Last 30 days", Span: 30 * 24 * time.Hour},
	{Key: "all", Label: "All time"},
}

// usageGroupKeys maps the group-by hotkeys to dimensions, in display order.
var usageGroupKeys = []struct {
	Key string
	By  api.UsageGroupBy
}{
	{"m", api.UsageGroupByModel},
	{"p", api.UsageGroupByProvider},
	{"a", api.UsageGroupByAgent},
	{"u", api.UsageGroupByPurpose},
	{"i", api.UsageGroupByTier},
	{"d", api.UsageGroupByDay},
}
