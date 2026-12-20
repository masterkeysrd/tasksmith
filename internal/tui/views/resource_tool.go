package components

import (
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type LoadResourceToolWidgetProps struct {
	Key                         string
	Tool                        state.ToolPart
	Kind, InputName, OutputName string
	Truncated                   bool
}

var LoadResourceToolWidget = kx.FC("LoadResourceToolWidget", func(p LoadResourceToolWidgetProps) kx.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(NewMessageToolStyles)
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

	if !failed {
		headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))
	}

	var warnSubline *ToolSublineData
	if !failed && p.Truncated {
		warnSubline = &ToolSublineData{
			PrefixColor: scheme.Color.Text.Warning,
			Nodes: []kx.Node{
				ui.Span.Style(
					sheet.WarningDetail,
					icon.Warning(),
					kx.Textf(" %s exceeds size limit (500 lines / 32 KB) and was truncated", p.Kind)),
			},
		}
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{
		Tool:     tool,
		Sublines: []*ToolSublineData{warnSubline},
	}, headerNodes...)
})
