package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

var EnterPlanToolWidget = kitex.FC("EnterPlanToolWidget", func(props MessageToolProps) kitex.Node {
	sheet := styles.Use(newMessageToolStyles)
	scheme := theme.UseTheme()
	tool := props.Tool

	verb := "Entering plan mode"

	switch tool.Status {
	case state.ToolSucceeded:
		verb = "Entered plan mode"
	case state.ToolFailed:
		verb = "Enter plan mode"
	}

	headerNodes := toolHeaderNodes(sheet, tool.Status, verb, false)
	if suffix := toolStateSuffix(tool.Status, scheme); suffix != nil {
		headerNodes = append(headerNodes, suffix)
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})

var ExitPlanToolWidget = kitex.FC("ExitPlanToolWidget", func(props MessageToolProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool

	input := tool.Input[api.ExitPlanModeInput]()

	var output api.ExitPlanModeOutput
	if tool.Response != nil && !tool.Response.IsError {
		output = tool.Output[api.ExitPlanModeOutput]()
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

	if suffix := toolStateSuffix(tool.Status, scheme); suffix != nil {
		headerNodes = append(headerNodes, suffix)
	}

	var planSubline *ToolSublineData
	if subline != "" {
		planSubline = &ToolSublineData{
			PrefixColor: scheme.Color.Text.Secondary,
			Wrap:        true,
			Nodes: []kitex.Node{
				kitex.Span.Style(
					sheet.WrappedDetail, kitex.Text(subline)),
			},
		}
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: []*ToolSublineData{planSubline},
	}, headerNodes...)
})
