package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
)

type LoadRuleToolWidgetProps struct {
	Tool state.ToolPart
}

func LoadRuleToolWidget(props LoadRuleToolWidgetProps) kitex.Node {
	tool := props.Tool
	input := tool.Input[api.LoadRuleInput]()
	output := tool.Output[api.LoadRuleOutput]()

	return loadResourceToolWidget.Props(loadResourceProps{
		tool:       tool,
		kind:       "Rule",
		inputName:  input.Rule,
		outputName: output.Rule,
		truncated:  output.Truncated,
	})
}
