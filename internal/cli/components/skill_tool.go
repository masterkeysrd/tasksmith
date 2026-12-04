package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
)

func LoadSkillToolWidget(props MessageToolProps) kitex.Node {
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
}
