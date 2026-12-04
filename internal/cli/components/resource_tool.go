package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type LoadResourceToolWidgetProps struct {
	Key                         string
	Tool                        state.ToolPart
	Kind, InputName, OutputName string
	Truncated                   bool
}

var LoadResourceToolWidget = kitex.FC("LoadResourceToolWidget", func(p LoadResourceToolWidgetProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := p.Tool

	name := strings.TrimSpace(p.InputName)
	if tool.Response != nil && !tool.Response.IsError && strings.TrimSpace(p.OutputName) != "" {
		name = strings.TrimSpace(p.OutputName)
	}

	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)
	status := tool.Status
	verb := "Loading " + p.Kind

	if failed {
		status = state.ToolFailed
		verb = "Failed to load " + p.Kind
	} else if status == state.ToolSucceeded {
		verb = "Loaded " + p.Kind
	}

	headerNodes := toolTargetHeader(sheet, status, verb, name, sheet.TargetName)

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil && !failed {
		headerNodes = append(headerNodes, stateSuffix)
	}

	var warnSubline *ToolSublineData
	if !failed && p.Truncated {
		warnSubline = &ToolSublineData{
			PrefixColor: scheme.Color.Text.Warning,
			Nodes: []kitex.Node{
				kitex.Span.Style(
					sheet.WarningDetail,
					kitex.Textf("⚠ %s exceeds size limit (500 lines / 32 KB) and was truncated", p.Kind)),
			},
		}
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: []*ToolSublineData{warnSubline},
	}, headerNodes...)
})
