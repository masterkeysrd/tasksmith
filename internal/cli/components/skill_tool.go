package components

import (
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
)

type LoadSkillToolWidgetProps struct {
	Tool state.ToolPart
}

func LoadSkillToolWidget(props LoadSkillToolWidgetProps) kitex.Node {
	tool := props.Tool
	input := parseToolInput[api.LoadSkillInput](tool.Call)
	output := parseToolOutput[api.LoadSkillOutput](tool.Response)

	return loadResourceToolWidget.Props(loadResourceProps{
		tool:       tool,
		kind:       "Skill",
		inputName:  input.Skill,
		outputName: output.Skill,
		truncated:  output.Truncated,
	})
}
