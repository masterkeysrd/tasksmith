package components

import (
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type loadResourceProps struct {
	tool                        store.ToolPart
	kind, inputName, outputName string
	truncated                   bool
}

var loadResourceToolWidget = kitex.FC("LoadResourceToolWidget", func(p loadResourceProps) kitex.Node {
	scheme := theme.UseTheme()
	sheet := styles.Use(newMessageToolStyles)
	tool := p.tool

	name := strings.TrimSpace(p.inputName)
	if tool.Response != nil && !tool.Response.IsError && strings.TrimSpace(p.outputName) != "" {
		name = strings.TrimSpace(p.outputName)
	}

	failed := tool.Status == store.ToolFailed || (tool.Response != nil && tool.Response.IsError)
	status := tool.Status
	verb := "Loading " + p.kind

	if failed {
		status = store.ToolFailed
		verb = "Failed to load " + p.kind
	} else if status == store.ToolSucceeded {
		verb = "Loaded " + p.kind
	}

	headerNodes := toolTargetHeader(sheet, status, verb, name, sheet.TargetName)

	if stateSuffix := toolStateSuffix(tool.Status, scheme); stateSuffix != nil && !failed {
		headerNodes = append(headerNodes, stateSuffix)
	}

	var warnSubline *toolSubline
	if !failed && p.truncated {
		warnSubline = &toolSubline{
			prefixColor: scheme.Color.Text.Warning,
			nodes: []kitex.Node{
				kitex.Span.Style(
					sheet.WarningDetail,
					kitex.Textf("⚠ %s exceeds size limit (500 lines / 32 KB) and was truncated", p.kind)),
			},
		}
	}

	return wrapToolWidget(tool, scheme, headerNodes, warnSubline)
})
