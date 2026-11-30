package components

import (
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type tasksBarProps struct {
	Subagents []api.Session
	Tasks     []api.Task
}

func tasksBar(props tasksBarProps) kitex.Node {
	return tasksBarFC.Props(props)
}

var tasksBarFC = kitex.FC("TasksBar", func(props tasksBarProps) kitex.Node {
	scheme := theme.UseTheme()

	tick, setTick := kitex.UseState(0)
	kitex.UseInterval(func() {
		if len(props.Subagents) > 0 {
			setTick(tick() + 1)
		}
	}, time.Second, len(props.Subagents))

	dotStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpaceNoWrap).Foreground(scheme.Color.Icon.Primary)
	timeStyle := style.S().Flex(0, 0).WhiteSpace(style.WhiteSpaceNoWrap).Foreground(scheme.Color.Text.Secondary)
	summaryStyle := style.S().
		Flex(1, 1).
		MinWidth(style.Cells(0)).
		WhiteSpace(style.WhiteSpaceNoWrap).
		Overflow(style.OverflowHidden).
		TextOverflow(style.TextOverflowEllipsis).
		Foreground(scheme.Color.Text.Primary)
	statusStyle := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpaceNoWrap).
		Margin(0, 0, 0, 2).
		Foreground(scheme.Color.Icon.Primary)

	border := style.SingleBorder().Top(false).Bottom(true).Left(false).Right(false).Color(scheme.Color.Border.Default)

	rows := make([]kitex.Node, 0, len(props.Subagents)+len(props.Tasks))

	for _, sub := range props.Subagents {
		agentColor := SubagentColor(scheme, sub.Config.Agent)

		title := strings.TrimSpace(strings.ReplaceAll(sub.Title, "\n", " "))
		if title == "" {
			title = sub.ID
		}

		activity := subagentActivityText(sub)
		if runes := []rune(activity); len(runes) > 60 {
			activity = string(runes[:60]) + "..."
		}

		elapsed := "--"
		if !sub.CreatedAt.IsZero() {
			elapsed = format.Duration(time.Since(sub.CreatedAt).Truncate(time.Second))
		}

		subagentRow := kitex.Box(
			kitex.BoxProps{
				Style: style.S().
					Display(style.DisplayFlex).
					FlexDirection(style.FlexRow).
					Width(style.Percent(100)).
					MinWidth(style.Cells(0)).
					Overflow(style.OverflowHidden),
			},
			kitex.Span(
				kitex.SpanProps{Style: style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(agentColor)},
				kitex.Text("● "),
			),
			kitex.Span(
				kitex.SpanProps{
					Style: style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Primary),
				},
				kitex.Text("Agent("),
			),
			kitex.Span(
				kitex.SpanProps{
					Style: style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Bold(true).Foreground(agentColor),
				},
				kitex.Text(sub.Config.Agent),
			),
			kitex.Span(
				kitex.SpanProps{Style: summaryStyle.Flex(0, 1).WhiteSpace(style.WhiteSpacePre)},
				kitex.Text(": "+title+")"),
			),
			SubagentModelBadge(scheme, sub),
			kitex.Span.Style(
				style.S().
					Flex(1, 1).
					MinWidth(style.Cells(0)).
					Margin(0, 0, 0, 2).
					WhiteSpace(style.WhiteSpaceNoWrap).
					Overflow(style.OverflowHidden).
					TextOverflow(style.TextOverflowEllipsis).
					Foreground(scheme.Color.Text.Secondary), kitex.Text(activity)),
			kitex.Span(
				kitex.SpanProps{
					Style: style.S().Flex(0, 0).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary),
				},
				kitex.Text(" · "+elapsed),
			),
		)
		rows = append(rows, subagentRow)
	}

	for _, t := range props.Tasks {
		timeStr := "--:--:--"
		if !t.StartedAt.IsZero() {
			timeStr = t.StartedAt.Local().Format("15:04:05")
		}

		title := strings.TrimSpace(strings.ReplaceAll(t.Title, "\n", " "))
		cmd := strings.TrimSpace(strings.ReplaceAll(t.Command, "\n", " "))

		var summaryText string
		if title != "" && cmd != "" && title != cmd {
			summaryText = title + " · " + cmd
		} else if title != "" {
			summaryText = title
		} else if cmd != "" {
			summaryText = cmd
		} else {
			summaryText = t.ID
		}

		rowChildren := []kitex.Node{
			kitex.Span.Style(dotStyle, kitex.Text("● ")),
			kitex.Span.Style(timeStyle, kitex.Text("["+timeStr+"] ")),
			kitex.Span.Style(summaryStyle, kitex.Text(summaryText)),
			kitex.Span.Style(statusStyle, kitex.Text(string(t.Status))),
		}

		rows = append(rows, kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexRow).
				Width(style.Percent(100)).
				MinWidth(style.Cells(0)).
				Overflow(style.OverflowHidden), rowChildren...))
	}

	return kitex.Box.Style(
		style.S().
			Border(border).
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)), rows...)
})

// subagentActivityText describes what a running subagent is doing. The daemon
// reports a live activity line while one is available; otherwise the status
// alone is shown.
func subagentActivityText(sub api.Session) string {
	activity := strings.TrimSpace(strings.ReplaceAll(sub.Activity, "\n", " "))
	if activity != "" {
		return activity
	}

	switch sub.Status {
	case api.StatusWaitingPermission:
		return "Waiting for permission"
	case api.StatusWaitingQuestion:
		return "Waiting for answer"
	case api.StatusWaitingPlanReview:
		return "Waiting for plan review"
	case api.StatusThinking:
		return "Thinking..."
	case api.StatusGenerating:
		return "Generating"
	case api.StatusExecuting:
		return "Executing"
	case api.StatusCompacting:
		return "Compacting"
	case "":
		return ""
	default:
		return string(sub.Status)
	}
}

// Tasks renders an indicator list of active background tasks and running subagents.
var Tasks = kitex.FC("Tasks", func(_ kitex.NoProps) kitex.Node {
	hasActiveSlot := store.UseHasActiveSlot()
	runningSubs := store.UseRunningSubagents()

	runningTasks := store.UseRunningTasks()
	if hasActiveSlot || (len(runningSubs) == 0 && len(runningTasks) == 0) {
		return nil
	}

	return tasksBar(tasksBarProps{Subagents: runningSubs, Tasks: runningTasks})
})
