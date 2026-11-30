package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// Notice is a trail functional component rendering a dim informational notice line.
func Notice(props store.NoticeData) kitex.Node {
	return noticeFC.Props(props)
}

var noticeFC = kitex.FC("Notice", func(props store.NoticeData) kitex.Node {
	scheme := theme.UseTheme()

	s := style.S().FlexDirection(style.FlexRow).MarginBottom(1).Foreground(scheme.Color.Text.Secondary)
	if props.Severity == store.NoticeSeverityWarning {
		s = s.PaddingLeft(1).
			BorderLeft(true, style.SingleBorder(), scheme.Color.Border.Warning).
			Foreground(scheme.Color.Text.Warning)
	}

	return kitex.Box.Style(s,
		kitex.Span(kitex.SpanProps{}, kitex.Text(props.Text)),
	)
})

// ErrorBanner is a trail functional component rendering a styled error notification.
func ErrorBanner(props store.ErrorData) kitex.Node {
	return errorBannerFC.Props(props)
}

var errorBannerFC = kitex.FC("ErrorBanner", func(props store.ErrorData) kitex.Node {
	scheme := theme.UseTheme()

	title := props.Title
	if title == "" {
		title = "error"
	}
	badgeStyle := style.S().Bold(true).Foreground(scheme.Color.Text.Error)
	msgStyle := style.S().Foreground(scheme.Color.Text.Error)

	return kitex.Box.Style(
		style.S().FlexDirection(style.FlexRow).MarginBottom(1),
		kitex.Span.Style(badgeStyle, kitex.Text(title+": ")),
		kitex.Span.Style(msgStyle, kitex.Text(props.Message)),
	)
})

// CommandOutput is a trail functional component rendering a slash command execution and output.
func CommandOutput(props store.CommandData) kitex.Node {
	return commandOutputFC.Props(props)
}

var commandOutputFC = kitex.FC("CommandOutput", func(props store.CommandData) kitex.Node {
	scheme := theme.UseTheme()
	promptStyle := style.S().FlexDirection(style.FlexRow).Foreground(scheme.Color.Text.Primary)
	outStyle := style.S().FlexDirection(style.FlexRow).Foreground(scheme.Color.Text.Secondary)

	return kitex.Box.Style(
		style.S().FlexDirection(style.FlexColumn).MarginBottom(1),
		kitex.Box.Style(promptStyle,
			kitex.Span.Style(style.S().Bold(true), kitex.Text("> ")),
			kitex.Span(kitex.SpanProps{}, kitex.Text(props.Command)),
		),
		kitex.Box.Style(outStyle,
			kitex.Span.Style(style.S().WhiteSpace(style.WhiteSpacePre), kitex.Text("  ⎿  ")),
			kitex.Span(kitex.SpanProps{}, kitex.Text(props.Output)),
		),
	)
})

// BashCommand renders a completed direct user shell command (!) from the timeline.
func BashCommand(record api.CommandRecord) kitex.Node {
	return bashCommandFC.Props(record)
}

var bashCommandFC = kitex.FC("BashCommand", func(record api.CommandRecord) kitex.Node {
	scheme := theme.UseTheme()

	bashColor := scheme.Color.Mode.Bash
	primaryColor := scheme.Color.Text.Primary
	secondaryColor := scheme.Color.Text.Secondary
	errorColor := scheme.Color.Text.Error

	headerChildren := []kitex.Node{
		kitex.Span.Style(
			style.S().Bold(true).Foreground(bashColor).WhiteSpace(style.WhiteSpaceNoWrap).Flex(0, 0), kitex.Text("! ")),
		kitex.Span.Style(
			style.S().WhiteSpace(style.WhiteSpacePreWrap).OverflowWrap(style.OverflowWrapAnywhere),
			components.HighlightShellSpans(record.Command, scheme, primaryColor)...),
	}
	if record.ExitCode != 0 {
		headerChildren = append(headerChildren, kitex.Span.Style(
			style.S().Foreground(errorColor).WhiteSpace(style.WhiteSpacePre),
			kitex.Textf(" (exit %d)", record.ExitCode)))
	}

	row1 := kitex.Box.Style(
		style.S().Display(style.DisplayFlex).FlexDirection(style.FlexRow).Width(style.Percent(100)), headerChildren...)

	outText := record.Output
	if strings.TrimSpace(outText) == "" {
		outText = "(no output)"
	}
	row2 := kitex.Box.Style(
		style.S().Display(style.DisplayFlex).FlexDirection(style.FlexRow).Width(style.Percent(100)),
		kitex.Span.Style(
			style.S().Foreground(secondaryColor).WhiteSpace(style.WhiteSpacePre).Flex(0, 0), kitex.Text("  ⎿  ")),
		kitex.Span.Style(
			style.S().
				Foreground(secondaryColor).
				WhiteSpace(style.WhiteSpacePreWrap).
				OverflowWrap(style.OverflowWrapAnywhere).
				Flex(1, 1).
				MinWidth(style.Cells(0)), kitex.Text(outText)),
	)

	return kitex.Box.Style(
		style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)).
			MaxWidth(style.Percent(100)).
			MinWidth(style.Cells(0)).
			MarginBottom(1), row1, row2)
})

// TimelineEvent renders a timeline state change (mode, model, effort) as a notice.
func TimelineEvent(entry api.TimelineEntry) kitex.Node {
	return timelineEventFC.Props(entry)
}

var timelineEventFC = kitex.FC("TimelineEvent", func(entry api.TimelineEntry) kitex.Node {
	var text string

	switch entry.Kind {
	case api.TimelineKindCommand:
		if entry.Command != nil {
			return BashCommand(*entry.Command)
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

		return Notice(store.NoticeData{Text: text})
	case api.TimelineKindTurnCompleted:
		if entry.TurnCompleted == nil {
			return nil
		}

		return Notice(store.NoticeData{Text: FormatTurnSummary(*entry.TurnCompleted, entry.ID, entry.CreatedAt)})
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

		return Notice(store.NoticeData{Text: text})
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

		return Notice(store.NoticeData{Text: text})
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

		return Notice(store.NoticeData{Text: text})
	default:
		text = "Timeline event: " + string(entry.Kind)
	}

	if text == "" {
		return nil
	}

	return Notice(store.NoticeData{Text: text})
})
