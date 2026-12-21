package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

var EnterPlanToolWidget = kx.FC("EnterPlanToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool

	verb := "Entering plan mode"

	switch tool.Status {
	case state.ToolSucceeded:
		verb = "Entered plan mode"
	case state.ToolFailed:
		verb = "Enter plan mode"
	}

	headerNodes := toolHeaderNodes(sheet, tool.Status, verb, false)
	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var ExitPlanToolWidget = kx.FC("ExitPlanToolWidget", func(props MessageToolProps) kx.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool

	input := useToolInput[api.ExitPlanModeInput](tool)
	decodedOutput := useToolOutput[api.ExitPlanModeOutput](tool)

	var output api.ExitPlanModeOutput
	if tool.Response != nil && !tool.Response.IsError {
		output = decodedOutput
	}

	targetPath := strings.TrimSpace(output.PlanPath)
	if targetPath == "" {
		targetPath = strings.TrimSpace(input.Path)
	}

	verb := "Reviewing plan"
	var subline string

	if tool.Response != nil && !tool.Response.IsError {
		if output.Approved {
			verb = "Approved plan"

			if output.Mode != "" {
				subline = "Switched to " + output.Mode + " mode"
			}
		} else {
			verb = "Kept planning"

			if strings.TrimSpace(output.Feedback) != "" {
				subline = output.Feedback
			}
		}
	} else if tool.Status == state.ToolFailed {
		verb = "Submit plan"
	}

	headerNodes := toolTargetHeader(sheet, tool.Status, verb, targetPath, sheet.TargetDetail)

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))

	var planSubline *ToolSublineData
	if subline != "" {
		planSubline = &ToolSublineData{
			PrefixColor: scheme.Color.Text.Secondary,
			Wrap:        true,
			Nodes: []kx.Node{
				ui.Span.Style(
					sheet.WrappedDetail, kx.Text(subline)),
			},
		}
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: []*ToolSublineData{planSubline},
	}, headerNodes...)
})
