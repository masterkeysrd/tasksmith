package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type planToolProps struct {
	Tool state.ToolPart
}

func enterPlanToolWidget(props planToolProps) kitex.Node {
	return enterPlanToolWidgetFC.Props(props)
}

var enterPlanToolWidgetFC = kitex.FC("EnterPlanToolWidget", func(props planToolProps) kitex.Node {
	scheme := theme.UseTheme()
	tool := props.Tool

	verb := "Entering plan mode"

	switch tool.Status {
	case state.ToolSucceeded:
		verb = "Entered plan mode"
	case state.ToolFailed:
		verb = "Enter plan mode"
	}

	headerNodes := toolHeaderLeading(tool.Status, verb, false, scheme)
	if suffix := toolStateSuffix(tool.Status, scheme); suffix != nil {
		headerNodes = append(headerNodes, suffix)
	}

	return wrapToolWidget(tool, scheme, headerNodes)
})

func exitPlanToolWidget(props planToolProps) kitex.Node {
	return exitPlanToolWidgetFC.Props(props)
}

var exitPlanToolWidgetFC = kitex.FC("ExitPlanToolWidget", func(props planToolProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool

	input := parseToolInput[api.ExitPlanModeInput](tool.Call)

	var output api.ExitPlanModeOutput
	if tool.Response != nil && !tool.Response.IsError {
		output = parseToolOutput[api.ExitPlanModeOutput](tool.Response)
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

	var planSubline *toolSubline
	if subline != "" {
		planSubline = &toolSubline{
			prefixColor: scheme.Color.Text.Secondary,
			wrap:        true,
			nodes: []kitex.Node{
				kitex.Span.Style(
					sheet.WrappedDetail, kitex.Text(subline)),
			},
		}
	}

	return wrapToolWidget(tool, scheme, headerNodes, planSubline)
})

// PlanToolRenderer renders enter_plan_mode and exit_plan_mode tool invocations.
func PlanToolRenderer(tool state.ToolPart) kitex.Node {
	var name string
	if tool.Call != nil {
		name = tool.Call.Name
	}

	if name == "" && tool.Response != nil {
		name = tool.Response.Name
	}

	if name == "enter_plan_mode" {
		return enterPlanToolWidget(planToolProps{Tool: tool})
	}

	return exitPlanToolWidget(planToolProps{Tool: tool})
}
