package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
)

func LoadRuleToolWidget(props MessageToolProps) kitex.Node {
	tool := props.Tool
	input := tool.Input[api.LoadRuleInput]()
	output := tool.Output[api.LoadRuleOutput]()

	return LoadResourceToolWidget.Props(LoadResourceToolWidgetProps{
		Key:        props.Key,
		Tool:       tool,
		Kind:       "Rule",
		InputName:  input.Rule,
		OutputName: output.Rule,
		Truncated:  output.Truncated,
	})
}
