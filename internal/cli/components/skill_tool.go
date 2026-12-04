package components

import (
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
)

var LoadSkillToolWidget = kx.FC("LoadSkillToolWidget", func(props MessageToolProps) kx.Node {
	tool := props.Tool
	input := tool.Input[api.LoadSkillInput]()
	output := tool.Output[api.LoadSkillOutput]()

	return LoadResourceToolWidget.Props(LoadResourceToolWidgetProps{
		Key:        props.Key,
		Tool:       tool,
		Kind:       "Skill",
		InputName:  input.Skill,
		OutputName: output.Skill,
		Truncated:  output.Truncated,
	})
})
