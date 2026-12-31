package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const maxSubagentAlertTargetRunes = 80

type SubagentAlertStyles struct {
	Header  style.Style
	Warning style.Style
	Title   style.Style
	Agent   style.Style
	Detail  style.Style
}

func NewSubagentAlertStyles(s *theme.Scheme) SubagentAlertStyles {
	c := styles.NewCommon(s)
	agent := style.S().
		Bold(true).
		WhiteSpace(style.WhiteSpacePre)

	return SubagentAlertStyles{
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
	useNotifyTranscriptResize(hasSlot, len(waiting))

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
		// Line 1: <warning> Subagent @<agent> (<title>) requires permission
		lines = append(lines, ui.Box.Style(sheet.Header,
			ui.Span.Style(
				sheet.Warning,
				icon.Warning(),
				kx.Text(" Subagent ")),
			ui.Span.Style(
				agent, kx.Text("@"+agentName)),
			ui.Span.Style(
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
		lines = append(lines, ui.Box.Style(sheet.Header,
			ui.Span.Style(
				sheet.Detail, kx.Text(toolLabel+" · "+targetOrSummary)),
		))

		// Line 3: ctrl+y allow once • ctrl+g manage subagent (+N more waiting)
		actionHint := "ctrl+y allow once • ctrl+g manage subagent" + moreWaiting
		lines = append(lines, ui.Box.Style(sheet.Header,
			ui.Span.Style(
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
		// Line 1: <warning> Subagent @<agent> (<title>) is waiting for an answer
		lines = append(lines, ui.Box.Style(sheet.Header,
			ui.Span.Style(
				sheet.Warning,
				icon.Warning(),
				kx.Text(" Subagent ")),
			ui.Span.Style(
				agent, kx.Text("@"+agentName)),
			ui.Span.Style(
				sheet.Title,
				kx.Textf(" (%s) %s", title, message)),
		))

		// Line 2: ctrl+g manage subagent (+N more waiting)
		actionHint := "ctrl+g manage subagent" + moreWaiting
		lines = append(lines, ui.Box.Style(sheet.Header,
			ui.Span.Style(
				sheet.Detail, kx.Text(actionHint)),
		))
	}

	return uicomponents.Alert.Props(
		uicomponents.AlertProps{
			Tone:         uicomponents.ToneWarning,
			MarginBottom: 1,
		},
		lines...,
	)
})
