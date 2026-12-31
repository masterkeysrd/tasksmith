package components

import (
	"strings"
	"time"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type TasksBarStyles struct {
	Container style.Style
	Row       style.Style
	Dot       style.Style
	Time      style.Style
	Summary   style.Style
	Status    style.Style
	Agent     style.Style
	AgentName style.Style
	Label     style.Style
	Elapsed   style.Style
	Title     style.Style
	Activity  style.Style
}

func NewTasksBarStyles(s *theme.Scheme) TasksBarStyles {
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

	return TasksBarStyles{
		Container: c.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			Border(border),
		Row: c.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden).
			Hover(style.S().Background(styles.HoverBackground(s))),
		Dot:       dot,
		Time:      fixed.Foreground(s.Color.Text.Secondary),
		Summary:   summary,
		Status:    dot.Margin(0, 0, 0, 2),
		Agent:     agent,
		AgentName: agent.Bold(true),
		Label:     agent.Foreground(s.Color.Text.Primary),
		Elapsed:   agent.Foreground(s.Color.Text.Secondary),
		Title: summary.
			Flex(0, 1).
			WhiteSpace(style.WhiteSpacePre),
		Activity: summary.
			Margin(0, 0, 0, 2).
			Foreground(s.Color.Text.Secondary),
	}
}

// TasksActions holds optional click callbacks for [TasksBar] rows.
type TasksActions struct {
	OnOpenSubagents func()
	OnOpenTasks     func()
}

// TasksActionsCtx supplies click callbacks to [Tasks] without changing its zero-prop signature.
var TasksActionsCtx = kx.CreateContext(TasksActions{})

// Tasks renders an indicator list of active background tasks and running subagents.
var Tasks = kx.FC("Tasks", func(_ kx.NoProps) kx.Node {
	hasActiveSlot := state.UseHasActiveSlot()
	runningSubs := state.UseRunningSubagents()
	actions := kx.UseContext(TasksActionsCtx)

	runningTasks := state.UseRunningTasks()
	useNotifyTranscriptResize(hasActiveSlot, len(runningSubs), len(runningTasks))

	if hasActiveSlot || (len(runningSubs) == 0 && len(runningTasks) == 0) {
		return nil
	}

	return TasksBar.Props(TasksBarProps{
		Subagents:       runningSubs,
		Tasks:           runningTasks,
		OnOpenSubagents: actions.OnOpenSubagents,
		OnOpenTasks:     actions.OnOpenTasks,
	})
})

type TasksBarProps struct {
	Subagents       []api.Session
	Tasks           []api.Task
	OnOpenSubagents func()
	OnOpenTasks     func()
}

var TasksBar = kx.FC("TasksBar", func(props TasksBarProps) kx.Node {
	sheet := styles.Use(NewTasksBarStyles)
	scheme := theme.UseTheme()

	_, setTick := kx.UseState(0)

	tickInterval := time.Duration(0)
	if len(props.Subagents) > 0 {
		tickInterval = time.Second
	}

	kx.UseInterval(func() {
		setTick.Update(func(tick int) int { return tick + 1 })
	}, tickInterval)

	rows := make([]kx.Node, 0, len(props.Subagents)+len(props.Tasks))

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

		subagentRow := ui.Box(
			ui.BoxProps{
				Style: sheet.Row,
				OnClick: func(ev *event.MouseEvent) {
					if ev.Button == event.ButtonLeft && props.OnOpenSubagents != nil {
						props.OnOpenSubagents()
					}
				},
			},
			ui.Span.Style(
				sheet.Agent.Foreground(agentColor),
				kx.Text("● "),
			),
			ui.Span.Style(
				sheet.Label,
				kx.Text("Agent("),
			),
			ui.Span.Style(
				sheet.AgentName.Foreground(agentColor),
				kx.Text(sub.Config.Agent),
			),
			ui.Span.Style(
				sheet.Title,
				kx.Text(": "+title+")"),
			),
			SubagentModelBadge.Props(SubagentModelBadgeProps{Session: sub}),
			ui.Span.Style(
				sheet.Activity, kx.Text(activity)),
			ui.Span.Style(
				sheet.Elapsed,
				kx.Text(" · "+elapsed),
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

		rowChildren := []kx.Node{
			ui.Span.Style(sheet.Dot, kx.Text("● ")),
			ui.Span.Style(sheet.Time, kx.Text("["+timeStr+"] ")),
			ui.Span.Style(sheet.Summary, kx.Text(summaryText)),
			ui.Span.Style(sheet.Status, kx.Text(string(t.Status))),
		}

		rows = append(rows, ui.Box(
			ui.BoxProps{
				Style: sheet.Row,
				OnClick: func(ev *event.MouseEvent) {
					if ev.Button == event.ButtonLeft && props.OnOpenTasks != nil {
						props.OnOpenTasks()
					}
				},
			}, rowChildren...))
	}

	onMouseDown, onMouseMove, onMouseUp := useKeepComposerFocus(false)

	return ui.Box(
		ui.BoxProps{
			Style:       sheet.Container,
			OnMouseDown: onMouseDown,
			OnMouseMove: onMouseMove,
			OnMouseUp:   onMouseUp,
		}, rows...)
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
