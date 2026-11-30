package components

import (
	"cmp"
	"fmt"
	"image/color"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type categoryItem struct {
	*contextMeterCell
	label string
	count int
}

// ContextUsage is a trail functional component rendering a visual token usage grid
// and category breakdown table for /context.
func ContextUsage(props store.ContextUsageData) kitex.Node {
	return contextUsageFC.Props(props)
}

var contextUsageFC = kitex.FC("ContextUsage", func(props store.ContextUsageData) kitex.Node {
	sheet := styles.Use(newContextUsageStyles)
	ctx := props.Context

	staticTokens := ctx.Breakdown.SystemPrompt + ctx.Breakdown.ContextFiles +
		ctx.Breakdown.SystemTools + ctx.Breakdown.CustomTools +
		ctx.Breakdown.MCPTools + ctx.Breakdown.Skills + ctx.Breakdown.Rules + ctx.Breakdown.Subagents
	convTokens := ctx.Breakdown.Summary + ctx.Breakdown.UserMessages +
		ctx.Breakdown.AgentResponses + ctx.Breakdown.ToolCalls
	reserveTokens := ctx.ReserveTokens
	freeTokens := ctx.FreeTokens

	const totalCells = 200
	const gridCols = 20
	const gridRows = 10

	var staticCells, convCells, reserveCells, freeCells int
	if ctx.MaxTokens > 0 {
		staticCells = int(float64(staticTokens)/float64(ctx.MaxTokens)*float64(totalCells) + 0.5)
		convCells = int(float64(convTokens)/float64(ctx.MaxTokens)*float64(totalCells) + 0.5)
		reserveCells = int(float64(reserveTokens)/float64(ctx.MaxTokens)*float64(totalCells) + 0.5)

		if staticTokens > 0 && staticCells == 0 {
			staticCells = 1
		}

		if convTokens > 0 && convCells == 0 {
			convCells = 1
		}

		if reserveTokens > 0 && reserveCells == 0 {
			reserveCells = 1
		}

		if staticCells > totalCells {
			staticCells = totalCells
		}

		if staticCells+convCells > totalCells {
			convCells = totalCells - staticCells
		}

		if staticCells+convCells+reserveCells > totalCells {
			reserveCells = totalCells - staticCells - convCells
		}
		freeCells = max(totalCells-staticCells-convCells-reserveCells, 0)
	}

	cells := make([]*contextMeterCell, totalCells)
	for i := range totalCells {
		if i < staticCells {
			cells[i] = &sheet.Static
		} else if i < staticCells+convCells {
			cells[i] = &sheet.Conversation
		} else if i < staticCells+convCells+freeCells {
			cells[i] = &sheet.Free
		} else {
			cells[i] = &sheet.Reserve
		}
	}

	gridRowNodes := make([]kitex.Node, gridRows)
	for r := range gridRows {
		start := r * gridCols
		end := start + gridCols

		var spans []kitex.Node
		var currentRun strings.Builder
		current := cells[start]

		for i := start; i < end; i++ {
			c := cells[i]
			if c.col != current.col {
				spans = append(spans, kitex.Span.Style(
					current.style,
					kitex.Text(currentRun.String())))
				currentRun.Reset()
				current = c
			}

			if i > start {
				currentRun.WriteString(" ")
			}
			currentRun.WriteString(c.glyph)
		}

		if currentRun.Len() > 0 {
			spans = append(spans, kitex.Span.Style(
				current.style, kitex.Text(currentRun.String())))
		}

		gridRowNodes[r] = kitex.Box.Style(sheet.Row, spans...)
	}

	gridBox := kitex.Box.Style(sheet.Grid, gridRowNodes...)

	// Right side: model name and token breakdown
	modelName := cmp.Or(strings.TrimSpace(props.ModelName), "default")

	totalPct := 0.0
	if ctx.MaxTokens > 0 {
		totalPct = float64(ctx.UsedTokens) / float64(ctx.MaxTokens) * 100.0
	}
	modelHeader := fmt.Sprintf(
		"%s · %s/%s (%.1f%%)",
		modelName,
		format.Tokens(ctx.UsedTokens),
		format.Tokens(ctx.MaxTokens),
		totalPct,
	)

	categoryHeader := "Token usage by category"
	if ctx.InputTokens == 0 {
		categoryHeader = "Estimated usage by category (awaiting generation)"
	}

	items := []categoryItem{
		{
			&sheet.Static,
			"System prompt",
			ctx.Breakdown.SystemPrompt,
		},
		{
			&sheet.Static,
			"Context files",
			ctx.Breakdown.ContextFiles,
		},
		{
			&sheet.Static,
			"System tools",
			ctx.Breakdown.SystemTools,
		},
		{
			&sheet.Static,
			"Custom tools",
			ctx.Breakdown.CustomTools,
		},
		{
			&sheet.Static,
			"MCP tools",
			ctx.Breakdown.MCPTools,
		},
		{
			&sheet.Static,
			"Skills",
			ctx.Breakdown.Skills,
		},
		{
			&sheet.Static,
			"Rules",
			ctx.Breakdown.Rules,
		},
		{
			&sheet.Static,
			"Subagents",
			ctx.Breakdown.Subagents,
		},
		{
			&sheet.Conversation,
			"Compacted summary",
			ctx.Breakdown.Summary,
		},
		{
			&sheet.Conversation,
			"User messages",
			ctx.Breakdown.UserMessages,
		},
		{
			&sheet.Conversation,
			"Agent responses",
			ctx.Breakdown.AgentResponses,
		},
		{
			&sheet.Conversation,
			"Tool calls",
			ctx.Breakdown.ToolCalls,
		},
		{
			&sheet.Free,
			"Free space",
			freeTokens,
		},
		{
			&sheet.Reserve,
			"Autocompact buffer",
			reserveTokens,
		},
	}

	infoNodes := make([]kitex.Node, 0, len(items)+2)
	infoNodes = append(infoNodes,
		kitex.Box.Style(sheet.Row,
			kitex.Span.Style(sheet.Title, kitex.Text(modelHeader)),
		),
		kitex.Box.Style(
			sheet.CategoryRow,
			kitex.Span.Style(sheet.Title, kitex.Text(categoryHeader)),
		),
	)

	for _, item := range items {
		if item.count <= 0 {
			continue
		}

		pct := 0.0
		if ctx.MaxTokens > 0 {
			pct = float64(item.count) / float64(ctx.MaxTokens) * 100.0
		}
		rowText := fmt.Sprintf("%s: %s tokens (%.1f%%)", item.label, format.Tokens(item.count), pct)
		infoNodes = append(infoNodes, kitex.Box.Style(
			sheet.Row,
			kitex.Span.Style(item.style, kitex.Text(item.glyph+" ")),
			kitex.Span.Style(sheet.Secondary, kitex.Text(rowText)),
		))
	}

	infoBox := kitex.Box.Style(sheet.Column, infoNodes...)

	return kitex.Box.Style(
		sheet.Root,
		kitex.Box.Style(sheet.Prompt,
			kitex.Span.Style(sheet.Bold, kitex.Text("> ")),
			kitex.Span(kitex.SpanProps{}, kitex.Text("/context")),
		),
		kitex.Box.Style(sheet.Output,
			kitex.Span.Style(sheet.Prefix, kitex.Text("  ⎿  ")),
			kitex.Span.Style(sheet.Bold, kitex.Text("Context Usage")),
		),
		kitex.Box.Style(sheet.Body, gridBox, infoBox),
	)
})

type contextMeterCell struct {
	glyph string
	col   color.Color
	style style.Style
}

type contextUsageStyles struct {
	commandOutputStyles
	Row, Column, CategoryRow, Body, Title, Secondary, Grid style.Style
	Static, Conversation, Free, Reserve                    contextMeterCell
}

func newContextUsageStyles(s *theme.Scheme) *contextUsageStyles {
	common := styles.NewCommon(s)
	row := common.Row.Display(style.DisplayFlex)
	column := common.Column.Display(style.DisplayFlex)
	cell := func(glyph string, col color.Color) contextMeterCell {
		return contextMeterCell{
			glyph: glyph,
			col:   col,
			style: style.S().
				Foreground(col).
				WhiteSpace(style.WhiteSpacePre),
		}
	}

	return &contextUsageStyles{
		commandOutputStyles: newCommandOutputStyles(s),
		Row:                 row,
		Column:              column,
		CategoryRow:         row.MarginTop(1),
		Body:                row.MarginLeft(5),
		Title:               common.Title,
		Secondary:           common.Secondary,
		Grid:                column.MarginRight(3),
		Static:              cell("⛁", s.Color.Agent.Thinking),
		Conversation:        cell("◉", s.Color.Agent.Generating),
		Free:                cell("⛶", s.Color.Text.Secondary),
		Reserve:             cell("⛝", s.Color.Text.Warning),
	}
}
