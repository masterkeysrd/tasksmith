package components

import (
	"cmp"
	"fmt"
	"image/color"
	"path"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func SubagentModelBadge(scheme *theme.Scheme, sub api.Session) kitex.Node {
	id := sub.Config.Model

	var label string
	if sub.Model != nil {
		label = sub.Model.Label
		id = cmp.Or(sub.Model.ID, id, sub.Model.Name)
	}

	return subagentModelBadge(newMessageToolStyles(scheme), label, id)
}

func subagentModelBadge(sheet *messageToolStyles, label, id string) kitex.Node {
	label = format.CompactSingleLine(label, 24)
	if label == "" {
		id = strings.TrimSpace(id)
		if id == "" || strings.HasPrefix(id, "@") {
			return nil
		}
		label = format.CompactSingleLine(path.Base(id), 24)
	}

	return kitex.Span.Style(sheet.Secondary, kitex.Text(" ["+label+"]"))
}

// SubagentColor deterministically picks a palette color for an agent persona.
func SubagentColor(scheme *theme.Scheme, agentName string) color.Color {
	if scheme == nil {
		return nil
	}

	return subagentPalette(scheme)[subagentIndex(agentName)]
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

type InvokeAgentToolWidgetProps struct {
	Tool store.ToolPart
}

func InvokeAgentToolWidget(props InvokeAgentToolWidgetProps) kitex.Node {
	return invokeAgentToolWidgetFC.Props(props)
}

var invokeAgentToolWidgetFC = kitex.FC("InvokeAgentToolWidget", func(props InvokeAgentToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	status := tool.Status

	input := parseToolInput[api.InvokeAgentInput](tool.Call)
	output := parseToolOutput[api.InvokeAgentOutput](tool.Response)

	isFailed := status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError) ||
		output.Status == "failed"
	if isFailed {
		status = store.ToolFailed
	}
	isDone := status == store.ToolSucceeded || status == store.ToolFailed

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

	headerNodes = append(headerNodes, kitex.Span.Style(sheet.agentStyle(agentName), kitex.Text("@"+agentName)))
	if badge := subagentModelBadge(sheet, output.ModelLabel, output.Model); badge != nil {
		headerNodes = append(headerNodes, badge)
	}

	if title != "" {
		headerNodes = append(headerNodes, kitex.Span.Style(sheet.Primary, kitex.Text(" "+title)))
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

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func (sheet *messageToolStyles) agentStyle(name string) style.Style {
	return sheet.agents[subagentIndex(name)]
}

func InvokeAgentToolRenderer(tool store.ToolPart) kitex.Node {
	return InvokeAgentToolWidget(InvokeAgentToolWidgetProps{Tool: tool})
}

type ManageAgentsToolWidgetProps struct {
	Tool store.ToolPart
}

func ManageAgentsToolWidget(props ManageAgentsToolWidgetProps) kitex.Node {
	return manageAgentsToolWidgetFC.Props(props)
}

var manageAgentsToolWidgetFC = kitex.FC("ManageAgentsToolWidget", func(props ManageAgentsToolWidgetProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	status := tool.Status

	input := parseToolInput[api.ManageAgentsInput](tool.Call)
	output := parseToolOutput[api.ManageAgentsOutput](tool.Response)

	if status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError) {
		status = store.ToolFailed
	}
	isDone := status == store.ToolSucceeded || status == store.ToolFailed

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
		targetSpan := kitex.Span.Style(sheet.Primary, kitex.Text(target))
		headerNodes = append(headerNodes, targetSpan)
	}

	headerNodes = append(headerNodes, toolSuffixView.Props(suffix))

	headerNodes = append(headerNodes, toolSuffixView.Props(stateSuffixText(tool.Status)))

	return toolWidgetFrame.Props(toolFrameProps{tool: tool}, headerNodes...)
})

func ManageAgentsToolRenderer(tool store.ToolPart) kitex.Node {
	return ManageAgentsToolWidget(ManageAgentsToolWidgetProps{Tool: tool})
}
