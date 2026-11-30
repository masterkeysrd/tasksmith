package components

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type statusLineStyles struct {
	row         style.Style
	full        style.Style
	end         style.Style
	column      style.Style
	separator   style.Style
	secondary   style.Style
	warning     style.Style
	failure     style.Style
	restricted  style.Style
	defaultMode style.Style
	modes       map[api.PermissionMode]style.Style
}

func newStatusLineStyles(s *theme.Scheme) *statusLineStyles {
	c := styles.NewCommon(s)
	row := c.Row.Display(style.DisplayFlex)
	wide := row.Width(style.Percent(100))
	pre := style.S().WhiteSpace(style.WhiteSpacePre)
	normal := pre.Bold(false)
	bold := pre.Bold(true)

	return &statusLineStyles{
		row:  row,
		full: wide.JustifyContent(style.JustifyBetween),
		end:  wide.JustifyContent(style.JustifyEnd),
		column: c.Column.
			Display(style.DisplayFlex).
			Width(style.Percent(100)),
		separator:   pre,
		secondary:   normal.Foreground(s.Color.Text.Secondary),
		warning:     normal.Foreground(s.Color.Text.Warning),
		failure:     normal.Foreground(s.Color.Text.Error),
		restricted:  bold.Foreground(s.Color.Text.Warning),
		defaultMode: bold.Foreground(s.Color.Mode.Default),
		modes: map[api.PermissionMode]style.Style{
			api.ModeAcceptEdits: bold.Foreground(s.Color.Mode.AcceptEdits),
			api.ModePlan:        bold.Foreground(s.Color.Mode.Plan),
			api.ModeAsk:         bold.Foreground(s.Color.Mode.Ask),
			api.ModeAuto:        bold.Foreground(s.Color.Mode.Auto),
		},
	}
}

func (s *statusLineStyles) mode(mode api.PermissionMode) style.Style {
	if tone, ok := s.modes[mode]; ok {
		return tone
	}

	return s.defaultMode
}

type statusField struct {
	full    string
	compact string
	tone    style.Style
}

type statusPart struct {
	id state.StatusLineSegmentID
	statusField
	text string
}

func statusContext(ctx api.ContextState, sheet *statusLineStyles) statusField {
	col := sheet.secondary

	if ctx.MaxTokens == 0 {
		return statusField{}
	}

	if ctx.TriggerTokens > 0 {
		switch {
		case ctx.UsedTokens >= ctx.TriggerTokens:
			col = sheet.failure
		case ctx.UsedTokens >= (ctx.TriggerTokens*3)/4:
			col = sheet.warning
		}
	}
	pct := fmt.Sprintf("%d%%", min(int(float64(ctx.UsedTokens)/float64(ctx.MaxTokens)*100), 100))

	return statusField{
		full:    fmt.Sprintf("Context %s/%s (%s)", format.Tokens(ctx.UsedTokens), format.Tokens(ctx.MaxTokens), pct),
		compact: pct,
		tone:    col,
	}
}

func statusCost(
	usage state.UsageTotals,
	quota state.QuotaSnapshot,
	billed bool,
	now time.Time,
	sheet *statusLineStyles,
) statusField {
	col := sheet.secondary

	if !billed {
		if usage.Calls == 0 {
			return statusField{}
		}
		cost := format.FormatCostNano(usage.CostNano, usage.UnpricedCalls > 0)

		return statusField{full: "Cost " + cost, compact: cost, tone: col}
	}

	if !quota.Known {
		return statusField{}
	}

	if quota.Unlimited {
		return statusField{full: "Quota ∞", compact: "∞", tone: col}
	}

	switch {
	case quota.RemainingPct <= 0:
		col = sheet.failure
	case quota.RemainingPct < 20:
		col = sheet.warning
	}
	pct := fmt.Sprintf("%d%%", quota.RemainingPct)

	full := "Quota " + pct
	if until := quota.ResetAt.Sub(now); until > 0 {
		full += " (↻ " + format.Duration(until, format.Compact()) + ")"
	}

	return statusField{full: full, compact: pct, tone: col}
}

func statusWarningCount(count int, sheet *statusLineStyles) statusField {
	if count == 0 {
		return statusField{}
	}
	short := fmt.Sprintf("⚠ %d", count)

	label := " warnings"
	if count == 1 {
		label = " warning"
	}

	return statusField{full: short + label, compact: short, tone: sheet.warning}
}

func planStatusRow(
	width int,
	compact bool,
	row []state.StatusLineSegmentID,
	fields map[state.StatusLineSegmentID]statusField,
	rightSeparator string,
) ([]statusPart, int) {
	parts := make([]statusPart, 0, len(row))
	for _, id := range row {
		field := fields[id]
		if field.full == "" {
			continue
		}

		text := field.full
		if compact && field.compact != "" {
			text = field.compact
		}
		parts = append(parts, statusPart{id: id, statusField: field, text: text})
	}
	gap := 2

	total := func() int {
		cells, visible := 0, 0

		for _, part := range parts {
			if part.text != "" {
				cells += ansi.StringWidth(part.text)
				visible++
			}
		}

		if rightSeparator != "" && visible > 1 {
			if parts[0].id == row[0] && parts[0].text != "" {
				return cells + gap + (visible-2)*ansi.StringWidth(rightSeparator)
			}

			return cells + (visible-1)*ansi.StringWidth(rightSeparator)
		}

		return cells + max(visible-1, 0)*gap
	}
	if width > 0 && total() > width {
		gap = 1

		for _, id := range []state.StatusLineSegmentID{
			state.StatusLineModel, state.StatusLineWarnings, state.StatusLineContext,
			state.StatusLineCost, state.StatusLineTokens, state.StatusLineMode,
		} {
			for i := range parts {
				if total() <= width {
					break
				}

				if p := &parts[i]; p.id == id && p.compact != "" &&
					ansi.StringWidth(p.compact) < ansi.StringWidth(p.text) {
					p.text = p.compact
				}
			}
		}

		for _, id := range []state.StatusLineSegmentID{
			state.StatusLineEffort, state.StatusLineHint, state.StatusLineModel,
			state.StatusLineTokens, state.StatusLineCost, state.StatusLineContext,
		} {
			for i := range parts {
				if total() <= width {
					break
				}

				p := &parts[i]
				if p.id != id {
					continue
				}

				room := width - (total() - ansi.StringWidth(p.text))
				if (id == state.StatusLineHint || id == state.StatusLineModel) && room >= 8 {
					p.text = ansi.Truncate(p.text, room, "…")
				} else {
					p.text = ""
				}
			}
		}

		if total() > width {
			for i := range parts {
				p := &parts[i]
				if p.id == state.StatusLineMode {
					room := width - (total() - ansi.StringWidth(p.text))
					p.text = ansi.Truncate(p.text, min(width, max(room, 1)), "…")

					break
				}
			}

			if total() > width {
				for i := range parts {
					p := &parts[i]
					if p.id == state.StatusLineWarnings {
						room := width - (total() - ansi.StringWidth(p.text))
						if room < ansi.StringWidth(p.text) {
							p.text = ""
						}

						break
					}
				}
			}
		}
	}

	visible := parts[:0]
	for _, p := range parts {
		if p.text != "" {
			visible = append(visible, p)
		}
	}

	return visible, gap
}

func renderStatusRow(
	st *controller.Controller,
	sheet *statusLineStyles,
	width, index int,
	compact bool,
	row []state.StatusLineSegmentID,
	fields map[state.StatusLineSegmentID]statusField,
	canOpenWarnings bool,
) kitex.Node {
	rightSeparator := ""
	if index > 0 {
		rightSeparator = " · "
	}

	parts, gap := planStatusRow(width, compact, row, fields, rightSeparator)
	if len(parts) == 0 {
		return nil
	}

	rightFrom := 0
	if parts[0].id == row[0] {
		rightFrom = 1
	}

	rightGap := gap
	if rightSeparator != "" {
		rightGap = 0
	}

	children := make([]kitex.Node, 0, len(parts))
	for i, part := range parts {
		if i > rightFrom && rightSeparator != "" {
			children = append(children, kitex.Span.Style(
				sheet.separator, kitex.Text(rightSeparator)))
		}

		props := kitex.SpanProps{
			Style: part.tone,
		}
		if part.id == state.StatusLineWarnings && canOpenWarnings {
			props.OnClick = func(*event.MouseEvent) { OpenWarnings(st) }
		}
		children = append(children, kitex.Span(props, kitex.Text(part.text)))
	}

	fullWidth := sheet.full.Gap(gap)
	if rightFrom == 0 {
		return kitex.Box.Style(
			sheet.end.Gap(rightGap),
			children...)
	}

	if len(children) == 1 {
		return kitex.Box.Style(fullWidth, children[0])
	}
	right := kitex.Box.Style(sheet.row.Gap(rightGap), children[rightFrom:]...)

	return kitex.Box.Style(fullWidth, children[0], right)
}

var DefaultStatusLine = kitex.FC("DefaultStatusLine", func(_ kitex.NoProps) kitex.Node {
	st := controller.Use()
	sheet := styles.Use(newStatusLineStyles)
	width := kitex.UseViewportSize().Width
	cfg := state.UseStatusLine()
	ctrlCPending := state.UseApp(state.AppState.IsCtrlCPending)
	hint := state.UseApp(func(s state.AppState) string { return s.Hint })
	hasSlot := state.UseHasActiveSlot()
	mode := state.UseMode()
	ctx := state.UseContext()
	usage := state.UseUsageTotals()
	quota := state.UseQuota()
	billed := state.UseSession(func(s state.SessionState) bool { return s.ModelQuotaBilled })
	quotaNow := useQuotaClock()
	ready := state.UseSession(func(s state.SessionState) bool { return s.Ready })
	model := state.UseSession(state.SessionState.ModelLabels)
	effort := state.UseSession(func(s state.SessionState) string { return s.Thinking })
	warningCount := len(state.UseWarnings())

	switch {
	case ctrlCPending:
		hint = state.CtrlCHint
	case hasSlot:
		hint = ""
	}
	secondary := sheet.secondary
	fields := map[state.StatusLineSegmentID]statusField{
		state.StatusLineHint:     {full: hint, tone: secondary},
		state.StatusLineCost:     statusCost(usage, quota, billed, quotaNow, sheet),
		state.StatusLineWarnings: statusWarningCount(warningCount, sheet),
	}

	if mode != "" {
		text := "[" + strings.ReplaceAll(string(mode), "_", " ") + "]"

		short := text
		if mode == api.ModeAcceptEdits {
			short = "[edits]"
		}
		fields[state.StatusLineMode] = statusField{
			full:    text,
			compact: short,
			tone:    sheet.mode(mode),
		}
	}

	if ready {
		fields[state.StatusLineContext] = statusContext(ctx, sheet)
		fields[state.StatusLineModel] = statusField{full: model.Full, compact: model.Compact, tone: secondary}

		effort = strings.Join(strings.Fields(effort), " ")
		if effort == "" || effort == state.ThinkingProviderDefault {
			effort = "default effort"
		}
		fields[state.StatusLineEffort] = statusField{full: effort, tone: secondary}
	}

	if usage.Calls > 0 {
		text := fmt.Sprintf("↑%s ↓%s", format.Tokens(int(usage.InputTokens)), format.Tokens(int(usage.OutputTokens)))
		fields[state.StatusLineTokens] = statusField{full: "Tokens " + text, compact: text, tone: secondary}
	}

	rows := make([]kitex.Node, 0, len(cfg.Rows))

	restricted := state.UseWorkspace(func(s state.WorkspaceState) bool { return s.IsRestricted })
	for i, row := range cfg.Rows {
		if i == 0 && restricted {
			const badge state.StatusLineSegmentID = "restricted"

			label := "⚠ restricted (/setup)"
			if width > 0 && width < 32 {
				label = ansi.Truncate("⚠ restricted", width, "")
			}

			fields[badge] = statusField{full: label, tone: sheet.restricted}
			if width > 0 && width <= ansi.StringWidth(label)+2 {
				row = nil
			}
			row = append([]state.StatusLineSegmentID{badge}, row...)
		}

		if node := renderStatusRow(st, sheet, width, i, cfg.Compact, row, fields, !hasSlot); node != nil {
			rows = append(rows, node)
		}
	}

	if len(rows) == 0 {
		return nil
	}

	return kitex.Box.Style(
		sheet.column,
		rows...)
})
