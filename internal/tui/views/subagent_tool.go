package components

import (
	"cmp"
	"fmt"
	"image/color"
	"path"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

var InvokeAgentToolWidget = kx.FC("InvokeAgentToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	status := tool.Status

	input := useToolInput[api.InvokeAgentInput](tool)
	output := useToolOutput[api.InvokeAgentOutput](tool)

	isFailed := status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.Status == "failed"
	if isFailed {
		status = state.ToolFailed
	}
	isDone := status == state.ToolSucceeded || status == state.ToolFailed

	verb := "Spawning"
	if isDone {
		verb = "Spawned"
	}

	agentName := input.Agent
	if agentName == "" && output.Agent != "" {
		agentName = output.Agent
	}

	title := input.Title
	if title == "" && output.Title != "" {
		title = output.Title
	}

	headerNodes := toolHeaderNodes(sheet, status, verb, true)

	headerNodes = append(headerNodes, ui.Span.Style(sheet.agentStyle(agentName), kx.Text("@"+agentName)))
	if badge := subagentModelBadge(sheet, output.ModelLabel, output.Model); badge != nil {
		headerNodes = append(headerNodes, badge)
	}

	if title != "" {
		headerNodes = append(headerNodes, ui.Span.Style(sheet.Primary, kx.Text(" "+title)))
	}

	var suffix string

	isWorktree := input.Workspace == "worktree"
	if output.SessionID != "" && isWorktree {
		suffix = fmt.Sprintf(" (%s, worktree)", output.SessionID)
	} else if output.SessionID != "" {
		suffix = fmt.Sprintf(" (%s)", output.SessionID)
	} else if isWorktree {
		suffix = " (worktree)"
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var ManageAgentsToolWidget = kx.FC("ManageAgentsToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	status := tool.Status

	input := useToolInput[api.ManageAgentsInput](tool)
	output := useToolOutput[api.ManageAgentsOutput](tool)

	if status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError) {
		status = state.ToolFailed
	}
	isDone := status == state.ToolSucceeded || status == state.ToolFailed

	var verb string
	var target string
	var suffix string

	switch input.Action {
	case "list":
		verb = "Listing agents"
		if isDone {
			verb = "Listed agents"
		}

		if tool.Response != nil && !tool.Response.IsError {
			n := len(output.Agents)
			if n == 1 {
				suffix = " (1 agent)"
			} else {
				suffix = fmt.Sprintf(" (%d agents)", n)
			}
		}
	case "models":
		if q := strings.TrimSpace(input.Query); q != "" {
			verb = "Searching models"
			if isDone {
				verb = "Searched models"
			}
			target = fmt.Sprintf("%q", q)
		} else {
			verb = "Listing models"
			if isDone {
				verb = "Listed models"
			}
		}

		if tool.Response != nil && !tool.Response.IsError {
			n := len(output.Models)
			if n == 1 {
				suffix = " (1 model)"
			} else {
				suffix = fmt.Sprintf(" (%d models)", n)
			}
		}
	case "status":
		verb = "Checking agent"
		if isDone {
			verb = "Checked agent"
		}
		target = input.SessionID

		if tool.Response != nil && !tool.Response.IsError && output.Status != "" {
			suffix = fmt.Sprintf(" (%s)", output.Status)
		}
	case "send":
		verb = "Messaging agent"
		if isDone {
			verb = "Messaged agent"
		}
		target = input.SessionID

		if tool.Response != nil && !tool.Response.IsError && output.Status != "" {
			suffix = fmt.Sprintf(" (%s)", output.Status)
		}
	case "kill":
		verb = "Killing agent"
		if isDone {
			verb = "Killed agent"
		}
		target = input.SessionID

		if tool.Response != nil && !tool.Response.IsError && output.Status != "" {
			suffix = fmt.Sprintf(" (%s)", output.Status)
		}
	default:
		verb = "Managing agents"
		if isDone {
			verb = "Managed agents"
		}
		target = input.SessionID
	}

	hasTarget := target != ""
	headerNodes := toolHeaderNodes(sheet, status, verb, hasTarget)

	if hasTarget {
		targetSpan := ui.Span.Style(sheet.Primary, kx.Text(target))
		headerNodes = append(headerNodes, targetSpan)
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

type SubagentModelBadgeProps struct {
	Session api.Session
}

var SubagentModelBadge = kx.FC("SubagentModelBadge", func(props SubagentModelBadgeProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	sub := props.Session
	id := sub.Config.Model

	var label string
	if sub.Model != nil {
		label = sub.Model.Label
		id = cmp.Or(sub.Model.ID, id, sub.Model.Name)
	}

	return subagentModelBadge(sheet, label, id)
})

func (sheet *MessageToolStyles) agentStyle(name string) style.Style {
	return sheet.Agents[subagentIndex(name)]
}

func subagentModelBadge(sheet *MessageToolStyles, label, id string) kx.Node {
	label = format.CompactSingleLine(label, 24)
	if label == "" {
		id = strings.TrimSpace(id)
		if id == "" || strings.HasPrefix(id, "@") {
			return nil
		}
		label = format.CompactSingleLine(path.Base(id), 24)
	}

	return ui.Span.Style(sheet.Secondary, kx.Text(" ["+label+"]"))
}

// SubagentColor deterministically picks a palette color for an agent persona.
func SubagentColor(scheme *theme.Scheme, agentName string) color.Color {
	if scheme == nil {
		return nil
	}

	return subagentPalette(scheme)[subagentIndex(agentName)]
}

func invokeAgentExpandedView(
	input api.InvokeAgentInput,
	output api.InvokeAgentOutput,
	sheet *MessageToolStyles,
) kx.Node {
	var rows []kx.Node

	var meta []string
	if dir := strings.TrimSpace(output.WorkDir); dir != "" {
		meta = append(meta, format.ShortenHomePath(dir))
	}

	model := cmp.Or(strings.TrimSpace(output.Model), strings.TrimSpace(input.Model))
	if model != "" {
		meta = append(meta, model)
	}

	if output.Status != "" {
		meta = append(meta, output.Status)
	}

	if len(meta) > 0 {
		rows = append(rows, ui.Span.Style(sheet.MatchLine, kx.Text(strings.Join(meta, " · "))))
	}

	if prompt := strings.TrimSpace(input.Prompt); prompt != "" {
		rows = append(rows, expandedTextBlock(prompt, sheet))
	} else if msg := strings.TrimSpace(output.Message); msg != "" {
		rows = append(rows, ui.Span.Style(sheet.DetailText, kx.Text(msg)))
	}

	if len(rows) == 0 {
		return ui.Span.Style(sheet.DetailText, kx.Text("No details available."))
	}

	return ui.Box.Style(sheet.Column, rows...)
}

func manageAgentsExpandedView(
	input api.ManageAgentsInput,
	output api.ManageAgentsOutput,
	sheet *MessageToolStyles,
) kx.Node {
	var rows []kx.Node

	switch input.Action {
	case "list":
		if len(output.Agents) == 0 {
			return ui.Span.Style(sheet.DetailText, kx.Text("No active subagents."))
		}

		for _, agent := range output.Agents {
			name := strings.TrimSpace(agent.Agent)
			if name == "" {
				name = "subagent"
			}

			header := []kx.Node{
				ui.Span.Style(sheet.agentStyle(name), kx.Text("@"+name)),
			}

			if title := strings.TrimSpace(agent.Title); title != "" {
				header = append(header, ui.Span.Style(sheet.TargetDetail, kx.Text(" "+title)))
			}

			var meta []string
			if agent.SessionID != "" {
				meta = append(meta, agent.SessionID)
			}

			if agent.Status != "" {
				meta = append(meta, agent.Status)
			}

			if len(meta) > 0 {
				header = append(header, ui.Span.Style(sheet.Secondary, kx.Text(" ("+strings.Join(meta, ", ")+")")))
			}

			rows = append(rows, ui.Box.Style(sheet.ClippedRow, header...))

			if errText := strings.TrimSpace(agent.Error); errText != "" {
				rows = append(rows, ui.Span.Style(sheet.WrappedError, kx.Text("  ✗ "+errText)))
			}
		}

		return ui.Box.Style(sheet.Column, rows...)
	case "models":
		if len(output.Models) == 0 {
			return ui.Span.Style(sheet.DetailText, kx.Text("No matching models."))
		}

		for _, model := range output.Models {
			header := []kx.Node{
				ui.Span.Style(sheet.MatchPath, kx.Text(model.ID)),
			}

			if model.Name != "" && model.Name != model.ID {
				header = append(header, ui.Span.Style(sheet.Secondary, kx.Text(" "+model.Name)))
			}

			if len(model.Aliases) > 0 {
				aliases := " (" + strings.Join(model.Aliases, ", ") + ")"
				header = append(header, ui.Span.Style(sheet.MatchLine, kx.Text(aliases)))
			}

			rows = append(rows, ui.Box.Style(sheet.ClippedRow, header...))

			if desc := strings.TrimSpace(model.Description); desc != "" {
				rows = append(rows, ui.Span.Style(sheet.DetailText, kx.Text("  "+desc)))
			}
		}

		return ui.Box.Style(sheet.Column, rows...)
	case "send":
		if msg := strings.TrimSpace(input.Message); msg != "" {
			rows = append(rows, expandedTextBlock(msg, sheet))
		}

		if summary := strings.TrimSpace(output.Message); summary != "" && summary != strings.TrimSpace(input.Message) {
			rows = append(rows, ui.Span.Style(sheet.MatchLine, kx.Text(summary)))
		}
	default:
		var meta []string
		if output.Agent != "" {
			meta = append(meta, "@"+output.Agent)
		}

		if output.Title != "" {
			meta = append(meta, output.Title)
		}

		if dir := strings.TrimSpace(output.WorkDir); dir != "" {
			meta = append(meta, format.ShortenHomePath(dir))
		}

		if len(meta) > 0 {
			rows = append(rows, ui.Span.Style(sheet.MatchLine, kx.Text(strings.Join(meta, " · "))))
		}

		if out := strings.TrimSpace(output.Output); out != "" {
			clipped, omitted := capExpandedText(out)
			rows = append(rows,
				uicomponents.Markdown.Props(uicomponents.MarkdownProps{Source: clipped}),
				kx.If(omitted > 0, func() kx.Node {
					return ui.Span.Style(sheet.DetailText, kx.Textf("... (%d more lines)", omitted))
				}),
			)
		} else if summary := strings.TrimSpace(output.Message); summary != "" {
			rows = append(rows, ui.Span.Style(sheet.DetailText, kx.Text(summary)))
		}
	}

	if len(rows) == 0 {
		return ui.Span.Style(sheet.DetailText, kx.Text("No details available."))
	}

	return ui.Box.Style(sheet.Column, rows...)
}

func subagentIndex(agentName string) int {
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case "explore":
		return 2
	case "general":
		return 1
	}
	var h uint32 = 2166136261
	for i := 0; i < len(agentName); i++ {
		h ^= uint32(agentName[i])
		h *= 16777619
	}

	return int(h % 8)
}

func subagentPalette(scheme *theme.Scheme) [8]color.Color {
	return [8]color.Color{
		scheme.Color.Agent.Subagents.Blue,
		scheme.Color.Agent.Subagents.Purple,
		scheme.Color.Agent.Subagents.Cyan,
		scheme.Color.Agent.Subagents.Green,
		scheme.Color.Agent.Subagents.Orange,
		scheme.Color.Agent.Subagents.Pink,
		scheme.Color.Agent.Subagents.Yellow,
		scheme.Color.Agent.Subagents.Red,
	}
}
