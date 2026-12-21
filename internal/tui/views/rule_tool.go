package components

import (
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/tasksmith/api"
)

var LoadRuleToolWidget = kx.FC("LoadRuleToolWidget", func(props MessageToolProps) kx.Node {
	tool := props.Tool
	input := useToolInput[api.LoadRuleInput](tool)
	output := useToolOutput[api.LoadRuleOutput](tool)

	return LoadResourceToolWidget.Props(LoadResourceToolWidgetProps{
		Key:        props.Key,
		Tool:       tool,
		Kind:       "Rule",
		InputName:  input.Rule,
		OutputName: output.Rule,
		Truncated:  output.Truncated,
	})
})
