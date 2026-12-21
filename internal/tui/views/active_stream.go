package components

import (
	"fmt"
	"strings"
	"time"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ActiveStreamStyles struct {
	styles.Common
	Root, Row, CommandRow, CommandMarker, Block style.Style
	PendingMarker, ActiveMarker, DoneMarker     style.Style
}

func NewActiveStreamStyles(s *theme.Scheme) *ActiveStreamStyles {
	common := styles.NewCommon(s)
	row := common.Row.
		Display(style.DisplayFlex).
		Width(style.Pct(100))
	column := common.Column.Display(style.DisplayFlex)
	marker := style.S().
		Flex(0, 0).
		WhiteSpace(style.WhiteSpacePre)

	return &ActiveStreamStyles{
		Common: common,
		Root: column.
			Width(style.Pct(100)).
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

var scrollFollowContext = kx.CreateContext[func()](nil)

// ActiveStream renders the in-flight conversation messages, animated spinner,
// and pinned task checklist for the current active LLM turn.
var ActiveStream = kx.FC("ActiveStream", func(_ kx.NoProps) kx.Node {
	sheet := styles.Use(NewActiveStreamStyles)
	followTail := kx.UseContext(scrollFollowContext)

	msgs := state.UseStream(state.StreamState.SelectMessages)
	streaming := state.UseStream(state.StreamState.IsActive)
	waitingPerm := state.UseStream(func(s state.StreamState) bool {
		return s.WaitingPermission || s.WaitingQuestion || s.WaitingPlanReview
	})
	status := state.UseStream(func(s state.StreamState) api.SessionStatus {
		return s.Status
	})
	delegated := state.UseStream(func(s state.StreamState) bool {
		return s.Delegated
	})
	pendingCmd := state.UseStream(func(s state.StreamState) string {
		return s.PendingCommand
	})
	todos := state.UseStream(state.StreamState.SelectTodos)
	turn := state.UseStream(func(s state.StreamState) turnStats {
		return turnStats{
			StartedAt:  s.TurnStartedAt,
			BaseInput:  s.BaseInput,
			BaseOutput: s.BaseOutput,
			CallInput:  s.CallInput,
			CallOutput: s.CallOutput,
		}
	})
	totals := state.UseUsageTotals()
	runningSubs := state.UseRunningDelegatedSubagents()

	streamingHint := ""
	if streaming && !waitingPerm {
		streamingHint = "streaming • esc to cancel"
		if delegated {
			streamingHint = "subagent running • esc to cancel"
		}
	}
	state.UseHint(streamingHint)

	kx.UseLayoutEffectEveryRender(func() {
		if followTail != nil {
			followTail()
		}
	})

	hasIncomplete := hasIncompleteTodos(todos)
	if !streaming && len(msgs) == 0 && pendingCmd == "" && !hasIncomplete {
		return nil
	}

	var children []kx.Node

	for _, msg := range msgs {
		children = append(children, Message.Props(MessageProps{
			Message: msg,
		}))
	}

	if pendingCmd != "" {
		children = append(children, ui.Box.Style(sheet.CommandRow,
			ui.Span.Style(sheet.CommandMarker, kx.Text("! ")),
			ui.Span.Style(sheet.Primary, kx.Text(pendingCmd)),
		))
	}

	activeText := activeTodoText(todos)

	spinnerActiveText := activeText
	if pendingCmd != "" {
		spinnerActiveText = ""
	}

	if streaming && !waitingPerm {
		var spinnerText string
		if delegated {
			spinnerText = delegatedSpinnerText(runningSubs, activeText)
		}
		spinnerBlock := []kx.Node{
			Spinner.Props(
				SpinnerProps{
					Text:       spinnerText,
					Status:     status,
					ActiveText: spinnerActiveText,
					StartedAt:  turn.StartedAt,
					Input:      turn.input(totals),
					Output:     turn.output(totals),
				},
			),
		}

		if hasIncomplete {
			for i, item := range todos {
				prefix := "    "
				if i == 0 {
					prefix = "  ⎿ "
				}
				spinnerBlock = append(spinnerBlock, ChecklistRow.Props(ChecklistRowProps{Item: item, Prefix: prefix}))
			}
		}
		children = append(children, ui.Box.Style(sheet.Block, spinnerBlock...))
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
		headerNode := ui.Box.Style(sheet.Row,
			ui.Span.Style(sheet.Secondary, kx.Text(headerText)))

		checklistBlock := []kx.Node{headerNode}

		for i, item := range todos {
			prefix := "    "
			if i == 0 {
				prefix = "  ⎿ "
			}
			checklistBlock = append(checklistBlock, ChecklistRow.Props(ChecklistRowProps{Item: item, Prefix: prefix}))
		}
		children = append(children, ui.Box.Style(sheet.Block, checklistBlock...))
	}

	return ui.Box.Style(sheet.Root, children...)
})

type ChecklistRowProps struct {
	Item   api.TodoItem
	Prefix string
}

var ChecklistRow = kx.FC("ChecklistRow", func(props ChecklistRowProps) kx.Node {
	sheet := styles.Use(NewActiveStreamStyles)
	mode := icon.UseMode()
	glyph := icon.TodoPendingGlyph
	markerStyle := sheet.PendingMarker
	contentStyle := sheet.Secondary

	switch props.Item.Status {
	case "in_progress":
		glyph = icon.TodoActiveGlyph
		markerStyle = sheet.ActiveMarker
		contentStyle = sheet.Title
	case "completed":
		glyph = icon.TodoDoneGlyph
		markerStyle = sheet.DoneMarker
		contentStyle = sheet.Muted
	}

	return ui.Box.Style(sheet.Row,
		ui.Span.Style(sheet.PendingMarker, kx.Text(props.Prefix)),
		ui.Span.Style(markerStyle, kx.Text(glyph.For(mode)+" ")),
		ui.Span.Style(contentStyle, kx.Text(props.Item.Content)),
	)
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

func (t turnStats) input(totals state.UsageTotals) int64 {
	return max(0, totals.InputTokens-t.BaseInput) + t.CallInput
}

func (t turnStats) output(totals state.UsageTotals) int64 {
	return max(0, totals.OutputTokens-t.BaseOutput) + t.CallOutput
}
