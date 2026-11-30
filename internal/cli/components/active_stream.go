package components

import (
	"fmt"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// ActiveStream renders the in-flight conversation messages, animated spinner,
// and pinned task checklist for the current active LLM turn.
var ActiveStream = kitex.FC("ActiveStream", func(_ kitex.NoProps) kitex.Node {
	sheet := styles.Use(newActiveStreamStyles)

	msgsPtr := store.UseStream(func(s store.StreamState) *[]store.Message {
		return s.Messages
	})
	streaming := store.UseStream(func(s store.StreamState) bool {
		return s.Streaming
	})
	waitingPerm := store.UseStream(func(s store.StreamState) bool {
		return s.WaitingPermission || s.WaitingQuestion || s.WaitingPlanReview
	})
	status := store.UseStream(func(s store.StreamState) api.SessionStatus {
		return s.Status
	})
	delegated := store.UseStream(func(s store.StreamState) bool {
		return s.Delegated
	})
	pendingCmd := store.UseStream(func(s store.StreamState) string {
		return s.PendingCommand
	})
	todosPtr := store.UseStream(func(s store.StreamState) *[]api.TodoItem {
		return s.Todos
	})
	turn := store.UseStream(func(s store.StreamState) turnStats {
		return turnStats{
			StartedAt:  s.TurnStartedAt,
			BaseInput:  s.BaseInput,
			BaseOutput: s.BaseOutput,
			CallInput:  s.CallInput,
			CallOutput: s.CallOutput,
		}
	})
	totals := store.UseUsageTotals()
	runningSubs := store.UseRunningDelegatedSubagents()

	streamingHint := ""
	if streaming && !waitingPerm {
		streamingHint = "streaming • esc to cancel"
		if delegated {
			streamingHint = "subagent running • esc to cancel"
		}
	}
	store.UseHint(streamingHint)

	var msgs []store.Message
	if msgsPtr != nil {
		msgs = *msgsPtr
	}

	var todos []api.TodoItem
	if todosPtr != nil {
		todos = *todosPtr
	}

	hasIncomplete := hasIncompleteTodos(todos)
	if !streaming && len(msgs) == 0 && pendingCmd == "" && !hasIncomplete {
		return nil
	}

	var children []kitex.Node

	for _, msg := range msgs {
		children = append(children, Message(MessageProps{Message: msg}))
	}

	if pendingCmd != "" {
		children = append(children, kitex.Box.Style(sheet.CommandRow,
			kitex.Span.Style(sheet.CommandMarker, kitex.Text("! ")),
			kitex.Span.Style(sheet.Primary, kitex.Text(pendingCmd)),
		))
	}

	activeText := activeTodoText(todos)

	if streaming && !waitingPerm {
		var spinnerText string
		if delegated {
			spinnerText = delegatedSpinnerText(runningSubs, activeText)
		}
		spinnerBlock := []kitex.Node{
			Spinner(
				SpinnerProps{
					Text:       spinnerText,
					Status:     status,
					ActiveText: activeText,
					StartedAt:  turn.StartedAt,
					Input:      turn.input(totals),
					Output:     turn.output(totals),
				},
			),
		}

		if hasIncomplete {
			for i, item := range todos {
				prefix := "     "
				if i == 0 {
					prefix = "  ⎿  "
				}
				spinnerBlock = append(spinnerBlock, renderChecklistRow(item, prefix, sheet))
			}
		}
		children = append(children, kitex.Box.Style(sheet.Block, spinnerBlock...))
	} else if hasIncomplete {
		var done, inProgress, pending int

		for _, item := range todos {
			switch item.Status {
			case "completed":
				done++
			case "in_progress":
				inProgress++
			case "pending":
				pending++
			}
		}
		headerText := fmt.Sprintf(
			"%d todos (%d done, %d in progress, %d pending)",
			len(todos),
			done,
			inProgress,
			pending,
		)
		headerNode := kitex.Box.Style(sheet.Row,
			kitex.Span.Style(sheet.Secondary, kitex.Text(headerText)))

		checklistBlock := []kitex.Node{headerNode}

		for i, item := range todos {
			prefix := "     "
			if i == 0 {
				prefix = "  ⎿  "
			}
			checklistBlock = append(checklistBlock, renderChecklistRow(item, prefix, sheet))
		}
		children = append(children, kitex.Box.Style(sheet.Block, checklistBlock...))
	}

	return kitex.Box.Style(sheet.Root, children...)
})

// delegatedSpinnerText labels the spinner while the session waits on its
// subagents instead of running a turn of its own, so the elapsed spinner is not
// mistaken for the main agent thinking. It names the persona and what that child
// is doing, preferring the daemon's live activity line, then the parent's active
// todo, then the child's bare status.
func delegatedSpinnerText(subagents []api.Session, activeText string) string {
	if len(subagents) == 0 {
		return "Waiting on subagent..."
	}
	sub := subagents[0]

	agent := strings.TrimSpace(sub.Config.Agent)
	if agent == "" {
		agent = "subagent"
	}

	activity := strings.TrimSpace(strings.ReplaceAll(sub.Activity, "\n", " "))
	if activity == "" {
		activity = strings.TrimSpace(activeText)
	}

	if activity == "" {
		activity = subagentActivityText(sub)
	}

	if runes := []rune(activity); len(runes) > 48 {
		activity = string(runes[:48]) + "..."
	}

	count := "subagent"
	if len(subagents) > 1 {
		count = fmt.Sprintf("%d subagents", len(subagents))
	}

	if activity != "" {
		return fmt.Sprintf("Waiting on %s (%s: %s)", count, agent, activity)
	}

	if len(subagents) > 1 {
		return fmt.Sprintf("Waiting on %s", count)
	}

	return fmt.Sprintf("Waiting on %s (%s)", count, agent)
}

func hasIncompleteTodos(todos []api.TodoItem) bool {
	if len(todos) == 0 {
		return false
	}

	for _, it := range todos {
		if it.Status != "completed" {
			return true
		}
	}

	return false
}

func activeTodoText(todos []api.TodoItem) string {
	for _, it := range todos {
		if it.Status == "in_progress" {
			return it.ActiveText
		}
	}

	return ""
}

func renderChecklistRow(item api.TodoItem, prefix string, sheet *activeStreamStyles) kitex.Node {
	marker := "◻ "
	markerStyle := sheet.PendingMarker
	contentStyle := sheet.Secondary

	switch item.Status {
	case "in_progress":
		marker = "◼ "
		markerStyle = sheet.ActiveMarker
		contentStyle = sheet.Title
	case "completed":
		marker = "✔ "
		markerStyle = sheet.DoneMarker
		contentStyle = sheet.Muted
	}

	return kitex.Box.Style(sheet.Row,
		kitex.Span.Style(sheet.PendingMarker, kitex.Text(prefix)),
		kitex.Span.Style(markerStyle, kitex.Text(marker)),
		kitex.Span.Style(contentStyle, kitex.Text(item.Content)),
	)
}

// turnStats are the spinner statistics of the current turn. The tokens used so
// far are the session's token growth since the turn started plus the running
// totals of the LLM call in flight.
type turnStats struct {
	StartedAt  time.Time
	BaseInput  int64
	BaseOutput int64
	CallInput  int64
	CallOutput int64
}

func (t turnStats) input(totals store.UsageTotals) int64 {
	return max(0, totals.InputTokens-t.BaseInput) + t.CallInput
}

func (t turnStats) output(totals store.UsageTotals) int64 {
	return max(0, totals.OutputTokens-t.BaseOutput) + t.CallOutput
}

type activeStreamStyles struct {
	styles.Common
	Root, Row, CommandRow, CommandMarker, Block style.Style
	PendingMarker, ActiveMarker, DoneMarker     style.Style
}

func newActiveStreamStyles(s *theme.Scheme) *activeStreamStyles {
	common := styles.NewCommon(s)
	row := common.Row.
		Display(style.DisplayFlex).
		Width(style.Percent(100))
	column := common.Column.Display(style.DisplayFlex)
	marker := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpacePre)

	return &activeStreamStyles{
		Common: common,
		Root: column.
			Width(style.Percent(100)).
			MinWidth(style.Cells(0)),
		Row:        row,
		CommandRow: row.MarginBottom(1),
		CommandMarker: style.S().
			Bold(true).
			Foreground(s.Color.Mode.Bash).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Block:         column.MarginBottom(1),
		PendingMarker: marker.Merge(common.Secondary),
		ActiveMarker: marker.
			Merge(common.Accent).
			Bold(true),
		DoneMarker: marker.Merge(common.Success),
	}
}
