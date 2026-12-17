package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type NoticeStyles struct {
	Normal style.Style
}

func NewNoticeStyles(s *theme.Scheme) NoticeStyles {
	common := styles.NewCommon(s)

	return NoticeStyles{
		Normal: common.Secondary.
			FlexDirection(style.FlexRow).
			MarginBottom(1),
	}
}

type NoticeProps = state.NoticeData

// Notice is a trail functional component rendering a dim informational notice line.
var Notice = kx.FC("Notice", func(props NoticeProps) kx.Node {
	sheet := styles.Use(NewNoticeStyles)

	if props.Severity == state.NoticeSeverityWarning {
		return uicomponents.Alert.Props(uicomponents.AlertProps{
			Tone:         uicomponents.ToneWarning,
			MarginBottom: 1,
			Message:      props.Text,
		})
	}

	return term.Box.Style(sheet.Normal,
		term.Span(term.SpanProps{}, kx.Text(props.Text)),
	)
})

type ErrorBannerProps = state.ErrorData

// ErrorBanner is a trail functional component rendering a styled error notification.
var ErrorBanner = kx.FC("ErrorBanner", func(props ErrorBannerProps) kx.Node {
	title := props.Title
	if title == "" {
		title = "error"
	}

	return uicomponents.Alert.Props(uicomponents.AlertProps{
		Tone:         uicomponents.ToneError,
		Icon:         "✖",
		Title:        title,
		Message:      props.Message,
		Inline:       true,
		MarginBottom: 1,
	})
})

type CommandOutputStyles struct {
	Root, Prompt, Output, Bold, Prefix style.Style
}

func NewCommandOutputStyles(s *theme.Scheme) CommandOutputStyles {
	common := styles.NewCommon(s)

	return CommandOutputStyles{
		Root:   common.Column.MarginBottom(1),
		Prompt: common.Primary.FlexDirection(style.FlexRow),
		Output: common.Secondary.FlexDirection(style.FlexRow),
		Bold:   style.S().Bold(true),
		Prefix: style.S().WhiteSpace(style.WhiteSpacePre),
	}
}

type CommandOutputProps = state.CommandData

// CommandOutput is a trail functional component rendering a slash command execution and output.
var CommandOutput = kx.FC("CommandOutput", func(props CommandOutputProps) kx.Node {
	sheet := styles.Use(NewCommandOutputStyles)

	return term.Box.Style(
		sheet.Root,
		term.Box.Style(sheet.Prompt,
			term.Span.Style(sheet.Bold, kx.Text("> ")),
			term.Span(term.SpanProps{}, kx.Text(props.Command)),
		),
		term.Box.Style(sheet.Output,
			term.Span.Style(sheet.Prefix, kx.Text("  ⎿  ")),
			term.Span(term.SpanProps{}, kx.Text(props.Output)),
		),
	)
})

type BashCommandStyles struct {
	Marker, Command, Exit, Row, Prefix, Output, Root style.Style
}

func NewBashCommandStyles(s *theme.Scheme) *BashCommandStyles {
	common := styles.NewCommon(s)
	wrapped := style.S().
		WhiteSpace(style.WhiteSpacePreWrap).
		OverflowWrap(style.OverflowWrapAnywhere)

	return &BashCommandStyles{
		Marker: style.S().
			Bold(true).
			Foreground(s.Color.Mode.Bash).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Flex(0, 0),
		Command: wrapped,
		Exit:    common.Error.WhiteSpace(style.WhiteSpacePre),
		Row: common.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)),
		Prefix: common.Secondary.
			WhiteSpace(style.WhiteSpacePre).
			Flex(0, 0),
		Output: wrapped.
			Merge(common.Secondary).
			Flex(1, 1).
			MinWidth(style.Cells(0)),
		Root: common.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MaxWidth(style.Pct(100)).
			MinWidth(style.Cells(0)).
			MarginBottom(1),
	}
}

type BashCommandProps = api.CommandRecord

// BashCommand renders a completed direct user shell command (!) from the timeline.
var BashCommand = kx.FC("BashCommand", func(record BashCommandProps) kx.Node {
	sheet := styles.Use(NewBashCommandStyles)
	shellFlavor := state.UseWorkspace(state.WorkspaceState.SelectShellFlavor)

	headerChildren := []kx.Node{
		term.Span.Style(sheet.Marker, kx.Text("! ")),
		uicomponents.ShellHighlight.Props(uicomponents.ShellHighlightProps{
			Command: record.Command,
			Flavor:  shellFlavor,
			Style:   sheet.Command,
		}),
	}
	if record.ExitCode != 0 {
		headerChildren = append(headerChildren, term.Span.Style(
			sheet.Exit,
			kx.Textf(" (exit %d)", record.ExitCode)))
	}

	row1 := term.Box.Style(sheet.Row, headerChildren...)

	outText := record.Output
	if strings.TrimSpace(outText) == "" {
		outText = "(no output)"
	}
	row2 := term.Box.Style(
		sheet.Row,
		term.Span.Style(sheet.Prefix, kx.Text("  ⎿  ")),
		term.Span.Style(sheet.Output, kx.Text(outText)),
	)

	return term.Box.Style(sheet.Root, row1, row2)
})

type TimelineEventProps = api.TimelineEntry

// TimelineEvent renders a timeline state change (mode, model, effort) as a notice.
var TimelineEvent = kx.FC("TimelineEvent", func(entry TimelineEventProps) kx.Node {
	var text string

	switch entry.Kind {
	case api.TimelineKindCommand:
		if entry.Command != nil {
			return BashCommand.Props(*entry.Command)
		}

		return nil
	case api.TimelineKindMode:
		if entry.Mode != nil && entry.Mode.To != "" {
			text = "Mode set to " + string(entry.Mode.To)
		}
	case api.TimelineKindModel:
		if entry.Model != nil && entry.Model.To != "" {
			text = "Model set to " + entry.Model.To
		}
	case api.TimelineKindEffort:
		if entry.Effort != nil && entry.Effort.To != "" {
			text = "Thinking effort set to " + entry.Effort.To
		}
	case api.TimelineKindThinking:
		if entry.Thinking != nil {
			value := entry.Thinking.To
			if value == nil {
				text = "Thinking reset to default"
			} else {
				switch value.Type {
				case "effort":
					text = "Thinking effort set to " + value.Effort
				case "budget", "budget_tokens":
					text = fmt.Sprintf("Thinking budget set to %d tokens", value.Budget)
				case "toggle":
					if value.Enabled {
						text = "Thinking enabled"
					} else {
						text = "Thinking disabled"
					}
				}
			}
		}
	case api.TimelineKindAgent:
		if entry.Agent != nil && entry.Agent.To != "" {
			text = "Agent set to " + entry.Agent.To
		}
	case api.TimelineKindPermission:
		if entry.Permission != nil && entry.Permission.Request.ToolName == "net" && entry.Permission.Review != nil {
			target := entry.Permission.Request.Target

			model := entry.Permission.Review.Model
			if model != "" {
				text = fmt.Sprintf("Host access auto-approved · %s (%s)", target, model)
			} else {
				text = fmt.Sprintf("Host access auto-approved · %s", target)
			}
		}
	case api.TimelineKindPlanReview:
		return nil
	case api.TimelineKindInterrupted:
		text = "Interrupted by user"
	case api.TimelineKindCompacted:
		if entry.Compacted != nil && entry.Compacted.BeforeTokens > 0 {
			text = fmt.Sprintf(
				"Context compacted (%s → %s)",
				format.Tokens(entry.Compacted.BeforeTokens),
				format.Tokens(entry.Compacted.AfterTokens),
			)
		} else {
			text = "Context compacted"
		}

		return Notice.Props(state.NoticeData{Text: text})
	case api.TimelineKindTurnCompleted:
		if entry.TurnCompleted == nil {
			return nil
		}

		return Notice.Props(state.NoticeData{Text: FormatTurnSummary(*entry.TurnCompleted, entry.ID, entry.CreatedAt)})
	case api.TimelineKindCacheBroken:
		if entry.CacheBroken != nil {
			text = fmt.Sprintf(
				"Prompt cache miss (%s → %s cached tokens)",
				format.Tokens(entry.CacheBroken.PrevCached),
				format.Tokens(entry.CacheBroken.CurrCached),
			)
		} else {
			text = "Prompt cache miss"
		}

		return Notice.Props(state.NoticeData{Text: text})
	case api.TimelineKindRule:
		if entry.Rule == nil {
			return nil
		}

		rec := entry.Rule
		switch rec.Trigger {
		case "glob":
			text = fmt.Sprintf("● Loaded Rule %s (matched %s)", rec.Rule, rec.Matched)
		case "tool":
			text = fmt.Sprintf("● Loaded Rule %s (tool: %s)", rec.Rule, rec.Matched)
		case "manual":
			text = fmt.Sprintf("● Loaded Rule %s (%s)", rec.Rule, rec.Matched)
		default:
			text = fmt.Sprintf("● Loaded Rule %s", rec.Rule)
		}

		return Notice.Props(state.NoticeData{Text: text})
	case api.TimelineKindForked:
		if entry.Forked == nil {
			return nil
		}

		rec := entry.Forked
		switch rec.Direction {
		case api.ForkDirectionInto:
			if rec.Title != "" {
				text = fmt.Sprintf("⑂ Forked into %q", rec.Title)
			} else {
				text = "⑂ Forked into a new session"
			}
		default:
			if rec.Title != "" {
				text = fmt.Sprintf("⑂ Forked from %q", rec.Title)
			} else {
				text = "⑂ Forked from another session"
			}
		}

		return Notice.Props(state.NoticeData{Text: text})
	case api.TimelineKindSubagentCompleted:
		if entry.SubagentCompleted != nil {
			return SubagentCompleted.Props(*entry.SubagentCompleted)
		}

		return nil
	case api.TimelineKindTaskCompleted:
		if entry.TaskCompleted != nil {
			return TaskCompleted.Props(*entry.TaskCompleted)
		}

		return nil
	default:
		text = "Timeline event: " + string(entry.Kind)
	}

	if text == "" {
		return nil
	}

	return Notice.Props(state.NoticeData{Text: text})
})

const (
	maxCompletedTitleRunes = 100
	maxCompletedErrorRunes = 160
)

type SubagentCompletedProps = api.SubagentCompletedRecord

// SubagentCompleted renders a concise completion entry when a child subagent finishes.
var SubagentCompleted = kx.FC("SubagentCompleted", func(rec SubagentCompletedProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)

	dotChar, dotStyle, statusLabel := completionStatusStyle(sheet, rec.Status)

	agentName := strings.TrimSpace(rec.Agent)
	if agentName == "" {
		agentName = "subagent"
	}

	title := format.CompactSingleLine(rec.Title, maxCompletedTitleRunes)
	if title == "" {
		title = strings.TrimSpace(rec.SessionID)
	}

	var durStr string
	if rec.DurationMs > 0 {
		durStr = format.DurationMilis(rec.DurationMs)
	}

	headerNodes := []kx.Node{
		term.Span.Style(dotStyle, kx.Text(dotChar+" ")),
		term.Span.Style(sheet.agentStyle(agentName), kx.Text("@"+agentName)),
	}

	if badge := subagentModelBadge(sheet, rec.ModelLabel, rec.Model); badge != nil {
		headerNodes = append(headerNodes, badge)
	}

	if title != "" {
		headerNodes = append(headerNodes, term.Span.Style(sheet.TargetDetail, kx.Text(" "+title)))
	}

	headerNodes = append(headerNodes, completionSuffixNodes(sheet, statusLabel, 0, durStr)...)

	var sublines []*ToolSublineData

	if rec.Status == api.SubagentStatusFailed {
		if errText := format.CompactSingleLine(rec.Error, maxCompletedErrorRunes); errText != "" {
			sublines = append(sublines, &ToolSublineData{
				Nodes: []kx.Node{
					term.Span.Style(sheet.ErrorDetail, kx.Text("✗ "+errText)),
				},
			})
		}
	}

	return renderCompletedTimelineEntry(sheet, headerNodes, sublines)
})

type TaskCompletedProps = api.TaskCompletedRecord

// TaskCompleted renders a concise completion entry when a background task ends,
// mirroring BashToolWidget with the title on the header row and shell command on a subline.
var TaskCompleted = kx.FC("TaskCompleted", func(rec TaskCompletedProps) kx.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(NewMessageToolStyles)

	dotChar, dotStyle, statusLabel := completionStatusStyle(sheet, string(rec.Status))

	title := format.CompactSingleLine(rec.Title, maxCompletedTitleRunes)
	cmd := format.CompactSingleLine(rec.Command, maxBashCommandRunes)

	target := title
	showCmdSubline := cmd != "" && cmd != title

	if target == "" {
		target = cmd
		showCmdSubline = false
	}

	if target == "" {
		target = strings.TrimSpace(rec.TaskID)
	}

	var durStr string
	if rec.DurationMs > 0 {
		durStr = format.DurationMilis(rec.DurationMs)
	}

	verbText := "Task"
	if target != "" {
		verbText = "Task "
	}

	headerNodes := []kx.Node{
		term.Span.Style(dotStyle, kx.Text(dotChar+" ")),
		term.Span.Style(sheet.Verb, kx.Text(verbText)),
	}

	if target != "" {
		headerNodes = append(headerNodes, term.Span.Style(sheet.TargetDetail, kx.Text(target)))
	}

	exitCode := 0
	if rec.Status == api.TaskStatusFailed && rec.ExitCode != 0 {
		exitCode = rec.ExitCode
	}

	headerNodes = append(headerNodes, completionSuffixNodes(sheet, statusLabel, exitCode, durStr)...)

	var sublines []*ToolSublineData
	if showCmdSubline {
		sublines = append(sublines, &ToolSublineData{
			Nodes: []kx.Node{
				term.Span.Style(sheet.Secondary, icon.FontAwesomeTerminal(), kx.Text(" ")),
				term.Span.Style(
					sheet.Command,
					uicomponents.HighlightShellSpans(cmd, scheme, scheme.Color.Text.Secondary)...,
				),
			},
		})
	}

	if rec.Status == api.TaskStatusFailed {
		if errText := format.CompactSingleLine(rec.Error, maxCompletedErrorRunes); errText != "" {
			sublines = append(sublines, &ToolSublineData{
				Nodes: []kx.Node{
					term.Span.Style(sheet.ErrorDetail, kx.Text("✗ "+errText)),
				},
			})
		}
	}

	return renderCompletedTimelineEntry(sheet, headerNodes, sublines)
})

func completionStatusStyle(sheet *MessageToolStyles, status string) (string, style.Style, string) {
	switch status {
	case api.SubagentStatusFailed:
		return "●", sheet.Error, api.SubagentStatusFailed
	case api.SubagentStatusCanceled:
		return "○", sheet.Secondary, api.SubagentStatusCanceled
	default:
		return "●", sheet.Success, api.SubagentStatusCompleted
	}
}

func completionSuffixNodes(sheet *MessageToolStyles, statusLabel string, exitCode int, durStr string) []kx.Node {
	if statusLabel == api.SubagentStatusFailed {
		nodes := []kx.Node{
			term.Span.Style(sheet.Secondary, kx.Text(" (")),
			term.Span.Style(sheet.Error, kx.Text(statusLabel)),
		}

		if exitCode != 0 {
			nodes = append(
				nodes,
				term.Span.Style(sheet.Secondary, kx.Text(", ")),
				term.Span.Style(sheet.Error, kx.Textf("exit %d", exitCode)),
			)
		}

		if durStr != "" {
			nodes = append(nodes, term.Span.Style(sheet.Secondary, kx.Text(", "+durStr)))
		}

		nodes = append(nodes, term.Span.Style(sheet.Secondary, kx.Text(")")))

		return nodes
	}

	suffix := " (" + statusLabel
	if durStr != "" {
		suffix += ", " + durStr
	}

	suffix += ")"

	return []kx.Node{term.Span.Style(sheet.Secondary, kx.Text(suffix))}
}

func renderCompletedTimelineEntry(
	sheet *MessageToolStyles,
	headerNodes []kx.Node,
	sublines []*ToolSublineData,
) kx.Node {
	rows := make([]kx.Node, 0, len(sublines)+1)
	rows = append(rows, term.Box.Style(sheet.ClippedRow, headerNodes...))

	for i, sub := range sublines {
		prefix := toolSublineMidPrefix
		if i == len(sublines)-1 {
			prefix = toolSublineLastPrefix
		}

		rows = append(rows, ToolSubline.Props(ToolSublineProps{
			Subline: sub,
			Prefix:  prefix,
		}))
	}

	return term.Box.Style(sheet.Column.MarginBottom(1), rows...)
}
