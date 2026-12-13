package components

import (
	"cmp"
	"fmt"
	"image/color"
	"path"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

var InvokeAgentToolWidget = kx.FC("InvokeAgentToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	status := tool.Status

	input := tool.Input[api.InvokeAgentInput]()
	output := tool.Output[api.InvokeAgentOutput]()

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

	headerNodes = append(headerNodes, term.Span.Style(sheet.agentStyle(agentName), kx.Text("@"+agentName)))
	if badge := subagentModelBadge(sheet, output.ModelLabel, output.Model); badge != nil {
		headerNodes = append(headerNodes, badge)
	}

	if title != "" {
		headerNodes = append(headerNodes, term.Span.Style(sheet.Primary, kx.Text(" "+title)))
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

	input := tool.Input[api.ManageAgentsInput]()
	output := tool.Output[api.ManageAgentsOutput]()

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
		targetSpan := term.Span.Style(sheet.Primary, kx.Text(target))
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

	return term.Span.Style(sheet.Secondary, kx.Text(" ["+label+"]"))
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
