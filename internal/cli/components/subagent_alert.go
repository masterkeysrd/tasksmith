package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// SubagentAlert renders a non-blocking alert banner above the composer when a child subagent
// requires user authorization or an answer to a question.
var SubagentAlert = kitex.FC("SubagentAlert", func(_ kitex.NoProps) kitex.Node {
	sheet := styles.Use(newSubagentAlertStyles)
	hasSlot := store.UseHasActiveSlot()
	waiting := store.UseWaitingSubagents()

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
	agent := sheet.agent.Foreground(SubagentColor(sheet.scheme, agentName))

	var lines []kitex.Node

	moreWaiting := ""
	if len(waiting) > 1 {
		moreWaiting = fmt.Sprintf(" (+%d more waiting)", len(waiting)-1)
	}

	if len(sub.PendingPermissions) > 0 {
		req := sub.PendingPermissions[0]
		// Line 1: ⚠ Subagent @<agent> (<title>) requires permission
		lines = append(lines, kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				sheet.warning,
				kitex.Text("⚠ Subagent ")),
			kitex.Span.Style(
				agent, kitex.Text("@"+agentName)),
			kitex.Span.Style(
				sheet.title,
				kitex.Textf(" (%s) requires permission", title)),
		))

		// Line 2: <tool_name> · <target or summary>
		targetOrSummary := req.Target
		if targetOrSummary == "" {
			targetOrSummary = req.Summary
		}

		if targetOrSummary == "" {
			targetOrSummary = req.ID
		}

		toolLabel := req.ToolName
		if toolLabel == "" {
			toolLabel = "tool"
		}
		lines = append(lines, kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				sheet.detail, kitex.Text(toolLabel+" · "+targetOrSummary)),
		))

		// Line 3: ctrl+y allow once • ctrl+g manage subagent (+N more waiting)
		actionHint := "ctrl+y allow once • ctrl+g manage subagent" + moreWaiting
		lines = append(lines, kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				sheet.detail, kitex.Text(actionHint)),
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
		lines = append(lines, kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				sheet.warning,
				kitex.Text("⚠ Subagent ")),
			kitex.Span.Style(
				agent, kitex.Text("@"+agentName)),
			kitex.Span.Style(
				sheet.title,
				kitex.Textf(" (%s) %s", title, message)),
		))

		// Line 2: ctrl+g manage subagent (+N more waiting)
		actionHint := "ctrl+g manage subagent" + moreWaiting
		lines = append(lines, kitex.Box.Style(sheet.header,
			kitex.Span.Style(
				sheet.detail, kitex.Text(actionHint)),
		))
	}

	return kitex.Box.Style(
		sheet.container, lines...)
})

type subagentAlertStyles struct {
	scheme    *theme.Scheme
	container style.Style
	header    style.Style
	warning   style.Style
	title     style.Style
	agent     style.Style
	detail    style.Style
}

func newSubagentAlertStyles(s *theme.Scheme) subagentAlertStyles {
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

	return subagentAlertStyles{
		scheme: s,
		container: c.Column.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			PaddingLeft(1).
			MarginBottom(1).
			Border(border),
		header: c.Row.
			Display(style.DisplayFlex).
			Width(style.Percent(100)).
			WhiteSpace(style.WhiteSpaceNoWrap),
		warning: agent.Foreground(s.Color.Text.Warning),
		title:   agent.Foreground(s.Color.Text.Primary),
		agent:   agent,
		detail:  c.Secondary,
	}
}
