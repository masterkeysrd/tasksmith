package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
)

// ToolSearchToolWidget reports how many deferred tools a tool_search call
// loaded, so a productive search is distinguishable from an empty one. The
// matched names ride along because a timeline row is immutable once it reaches
// scrollback, so there is no later view in which to expand them.
var ToolSearchToolWidget = kx.FC("ToolSearchToolWidget", func(props MessageToolProps) kx.Node {
	sheet := styles.Use(NewMessageToolStyles)
	tool := props.Tool
	input := useToolInput[api.ToolSearchInput](tool)
	output := useToolOutput[api.ToolSearchOutput](tool)

	query := strings.TrimSpace(input.Query)
	completed := tool.Response != nil
	failed := tool.Status == state.ToolFailed || (tool.Response != nil && tool.Response.IsError)

	status := tool.Status
	if failed {
		status = state.ToolFailed
	}

	matched := len(output.Tools)

	verb := "Searching tools"

	switch {
	case failed:
		verb = "Failed to search tools"
	case completed:
		verb = "Searched tools"
	}

	// The query stays on the row so a re-read of the transcript says what was
	// looked for; the outcome is the suffix.
	target := ""
	if query != "" {
		target = `"` + query + `"`
	}

	headerNodes := toolTargetHeader(sheet, status, verb, target, sheet.TargetName)

	var suffix string

	switch {
	case failed:
	case completed && matched == 0:
		suffix = " (no matches)"
	case completed:
		toolWord := fmt.Sprintf("%d tools", matched)
		if matched == 1 {
			toolWord = "1 tool"
		}
		suffix = " (" + toolWord + ": " + strings.Join(output.Tools, ", ") + ")"
	}

	headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: suffix}))

	if !failed {
		headerNodes = append(headerNodes, ToolSuffix.Props(ToolSuffixProps{Text: stateSuffixText(tool.Status)}))
	}

	return ToolWidgetFrame.Props(ToolWidgetFrameProps{Tool: tool}, headerNodes...)
})
