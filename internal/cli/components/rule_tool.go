package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type LoadRuleToolWidgetProps struct {
	Tool store.ToolPart
}

func LoadRuleToolWidget(props LoadRuleToolWidgetProps) kitex.Node {
	return loadRuleToolWidgetFC.Props(props)
}

var loadRuleToolWidgetFC = kitex.FC("LoadRuleToolWidget", func(props LoadRuleToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := props.Tool
	input := parseToolInput[api.LoadRuleInput](tool.Call)
	output := parseToolOutput[api.LoadRuleOutput](tool.Response)

	name := strings.TrimSpace(input.Rule)
	if tool.Response != nil && !tool.Response.IsError && strings.TrimSpace(output.Rule) != "" {
		name = strings.TrimSpace(output.Rule)
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)
	status := tool.Status
	verb := "Loading Rule"

	if failed {
		status = store.ToolFailed
		verb = "Failed to load Rule"
	} else if status == store.ToolSucceeded {
		verb = "Loaded Rule"
	}

	headerNodes := toolHeaderNodes(sheet, status, verb, name != "")
	if name != "" {
		headerNodes = append(headerNodes, kitex.Span.Style(
			sheet.TargetName, kitex.Text(name)))
	}

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil && !failed {
		headerNodes = append(headerNodes, stateSuffix)
	}

	var warnSubline *toolSubline
	if !failed && output.Truncated {
		warnSubline = &toolSubline{
			prefixColor: scheme.Color.Text.Warning,
			nodes: []kitex.Node{
				kitex.Span.Style(
					sheet.WarningDetail,
					kitex.Text("⚠ Rule exceeds size limit (500 lines / 32 KB) and was truncated")),
			},
		}
	}

	return wrapToolWidget(tool, scheme, headerNodes, warnSubline)
})
