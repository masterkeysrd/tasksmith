package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const maxSubagentAlertTargetRunes = 80

type SubagentAlertStyles struct {
	Container style.Style
	Header    style.Style
	Warning   style.Style
	Title     style.Style
	Agent     style.Style
	Detail    style.Style
}

func NewSubagentAlertStyles(s *theme.Scheme) SubagentAlertStyles {
	c := styles.NewCommon(s)
	border := style.SingleBorder().
		Top(false).
		Bottom(false).
		Right(false).
		Left(true).
		Color(s.Color.Border.Warning)
	agent := style.S().
		Bold(true).
		WhiteSpace(style.WhiteSpacePre)

	return SubagentAlertStyles{
		Container: c.Column.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			PaddingLeft(1).
			MarginBottom(1).
			Border(border),
		Header: c.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			WhiteSpace(style.WhiteSpaceNoWrap),
		Warning: agent.Foreground(s.Color.Text.Warning),
		Title:   agent.Foreground(s.Color.Text.Primary),
		Agent:   agent,
		Detail:  c.Secondary,
	}
}

// SubagentAlert renders a non-blocking alert banner above the composer when a child subagent
// requires user authorization or an answer to a question.
var SubagentAlert = kx.FC("SubagentAlert", func(_ kx.NoProps) kx.Node {
	sheet := styles.Use(NewSubagentAlertStyles)
	scheme := theme.UseTheme()
	hasSlot := state.UseHasActiveSlot()
	waiting := state.UseWaitingSubagents()

	if hasSlot || len(waiting) == 0 {
		return nil
	}

	sub := waiting[0]

	title := strings.TrimSpace(strings.ReplaceAll(sub.Title, "\n", " "))
	if title == "" {
		title = sub.ID
	}

	agentName := sub.Config.Agent
	if agentName == "" {
		agentName = "subagent"
	}
	agent := sheet.Agent.Foreground(SubagentColor(scheme, agentName))

	var lines []kx.Node

	moreWaiting := ""
	if len(waiting) > 1 {
		moreWaiting = fmt.Sprintf(" (+%d more waiting)", len(waiting)-1)
	}

	if len(sub.PendingPermissions) > 0 {
		req := sub.PendingPermissions[0]
		// Line 1: ⚠ Subagent @<agent> (<title>) requires permission
		lines = append(lines, term.Box.Style(sheet.Header,
			term.Span.Style(
				sheet.Warning,
				kx.Text("⚠ Subagent ")),
			term.Span.Style(
				agent, kx.Text("@"+agentName)),
			term.Span.Style(
				sheet.Title,
				kx.Textf(" (%s) requires permission", title)),
		))

		// Line 2: <tool_name> · <target or summary>
		targetOrSummary := req.Target
		if targetOrSummary == "" {
			targetOrSummary = req.Summary
		}

		if targetOrSummary == "" {
			targetOrSummary = req.ID
		}

		targetOrSummary = compactSingleLine(targetOrSummary, maxSubagentAlertTargetRunes)

		toolLabel := req.ToolName
		if toolLabel == "" {
			toolLabel = "tool"
		}
		lines = append(lines, term.Box.Style(sheet.Header,
			term.Span.Style(
				sheet.Detail, kx.Text(toolLabel+" · "+targetOrSummary)),
		))

		// Line 3: ctrl+y allow once • ctrl+g manage subagent (+N more waiting)
		actionHint := "ctrl+y allow once • ctrl+g manage subagent" + moreWaiting
		lines = append(lines, term.Box.Style(sheet.Header,
			term.Span.Style(
				sheet.Detail, kx.Text(actionHint)),
		))
	} else if len(sub.PendingQuestions) > 0 ||
		sub.Status == api.StatusWaitingQuestion ||
		len(sub.PendingPlanReviews) > 0 ||
		sub.Status == api.StatusWaitingPlanReview {
		message := "is waiting for an answer"
		if len(sub.PendingPlanReviews) > 0 || sub.Status == api.StatusWaitingPlanReview {
			message = "needs a plan review"
		}
		// Line 1: ⚠ Subagent @<agent> (<title>) is waiting for an answer
		lines = append(lines, term.Box.Style(sheet.Header,
			term.Span.Style(
				sheet.Warning,
				kx.Text("⚠ Subagent ")),
			term.Span.Style(
				agent, kx.Text("@"+agentName)),
			term.Span.Style(
				sheet.Title,
				kx.Textf(" (%s) %s", title, message)),
		))

		// Line 2: ctrl+g manage subagent (+N more waiting)
		actionHint := "ctrl+g manage subagent" + moreWaiting
		lines = append(lines, term.Box.Style(sheet.Header,
			term.Span.Style(
				sheet.Detail, kx.Text(actionHint)),
		))
	}

	return term.Box.Style(
		sheet.Container, lines...)
})
