package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
)

type LoadRuleToolWidgetProps struct {
	Tool store.ToolPart
}

func LoadRuleToolWidget(props LoadRuleToolWidgetProps) kitex.Node {
	tool := props.Tool
	input := parseToolInput[api.LoadRuleInput](tool.Call)
	output := parseToolOutput[api.LoadRuleOutput](tool.Response)

	return loadResourceToolWidget.Props(loadResourceProps{
		tool:       tool,
		kind:       "Rule",
		inputName:  input.Rule,
		outputName: output.Rule,
		truncated:  output.Truncated,
	})
}
