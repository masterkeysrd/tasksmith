package components

import (
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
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
	sheet := styles.Use(newTasksStyles)

	_, setTick := kitex.UseState(0)
	kitex.UseInterval(func() {
		if len(props.Subagents) > 0 {
			setTick.Update(func(tick int) int { return tick + 1 })
		}
	}, time.Second, len(props.Subagents))

	rows := make([]kitex.Node, 0, len(props.Subagents)+len(props.Tasks))

	for _, sub := range props.Subagents {
		agentColor := SubagentColor(sheet.scheme, sub.Config.Agent)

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

		subagentRow := kitex.Box.Style(
			sheet.row,
			kitex.Span.Style(
				sheet.agent.Foreground(agentColor),
				kitex.Text("● "),
			),
			kitex.Span.Style(
				sheet.label,
				kitex.Text("Agent("),
			),
			kitex.Span.Style(
				sheet.agentName.Foreground(agentColor),
				kitex.Text(sub.Config.Agent),
			),
			kitex.Span.Style(
				sheet.title,
				kitex.Text(": "+title+")"),
			),
			SubagentModelBadge(sheet.scheme, sub),
			kitex.Span.Style(
				sheet.activity, kitex.Text(activity)),
			kitex.Span.Style(
				sheet.elapsed,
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
			kitex.Span.Style(sheet.dot, kitex.Text("● ")),
			kitex.Span.Style(sheet.time, kitex.Text("["+timeStr+"] ")),
			kitex.Span.Style(sheet.summary, kitex.Text(summaryText)),
			kitex.Span.Style(sheet.status, kitex.Text(string(t.Status))),
		}

		rows = append(rows, kitex.Box.Style(
			sheet.row, rowChildren...))
	}

	return kitex.Box.Style(
		sheet.container, rows...)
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
	hasActiveSlot := state.UseHasActiveSlot()
	runningSubs := state.UseRunningSubagents()

	runningTasks := state.UseRunningTasks()
	if hasActiveSlot || (len(runningSubs) == 0 && len(runningTasks) == 0) {
		return nil
	}

	return tasksBar(tasksBarProps{Subagents: runningSubs, Tasks: runningTasks})
})

type tasksStyles struct {
	scheme    *theme.Scheme
	container style.Style
	row       style.Style
	dot       style.Style
	time      style.Style
	summary   style.Style
	status    style.Style
	agent     style.Style
	agentName style.Style
	label     style.Style
	elapsed   style.Style
	title     style.Style
	activity  style.Style
}

func newTasksStyles(s *theme.Scheme) tasksStyles {
	c := styles.NewCommon(s)
	fixed := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpaceNoWrap)
	agent := fixed.WhiteSpace(style.WhiteSpacePre)
	summary := c.Primary.
		Flex(1, 1).
		MinWidth(style.Cells(0)).
		WhiteSpace(style.WhiteSpaceNoWrap).
		Overflow(style.OverflowHidden).
		TextOverflow(style.TextOverflowEllipsis)
	dot := fixed.Foreground(s.Color.Icon.Primary)
	border := style.SingleBorder().
		Top(false).
		Bottom(true).
		Left(false).
		Right(false).
		Color(s.Color.Border.Default)

	return tasksStyles{
		scheme: s,
		container: c.Column.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			Border(border),
		row: c.Row.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		dot:       dot,
		time:      fixed.Foreground(s.Color.Text.Secondary),
		summary:   summary,
		status:    dot.Margin(0, 0, 0, 2),
		agent:     agent,
		agentName: agent.Bold(true),
		label:     agent.Foreground(s.Color.Text.Primary),
		elapsed:   agent.Foreground(s.Color.Text.Secondary),
		title: summary.
			Flex(0, 1).
			WhiteSpace(style.WhiteSpacePre),
		activity: summary.
			Margin(0, 0, 0, 2).
			Foreground(s.Color.Text.Secondary),
	}
}
