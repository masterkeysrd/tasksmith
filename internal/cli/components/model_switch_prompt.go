package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

// ModelSwitchPromptProps configures the capability-mismatch confirmation prompt
// shown in <Slot /> when switching models drops active session modalities.
type ModelSwitchPromptProps struct {
	Request  state.ModelSwitchRequest
	OnForce  func()
	OnCancel func()
}

// ModelSwitchPrompt asks the user whether to proceed with a model switch that
// omits incompatible attachments on future turns or keep the current model.
func ModelSwitchPrompt(props ModelSwitchPromptProps) kitex.Node {
	return modelSwitchPromptFC.Props(props)
}

var modelSwitchPromptFC = kitex.FC("ModelSwitchPrompt", func(props ModelSwitchPromptProps) kitex.Node {
	missing := strings.Join(props.Request.MissingModalities, ", ")
	if missing == "" {
		missing = "media"
	}

	return warningConfirmPrompt.Props(warningConfirmProps{
		title: "Switch model?",
		message: fmt.Sprintf(
			"%s does not support %s used in this session; those attachments will be omitted on future turns.",
			props.Request.Model, missing,
		),
		confirm: uicomponents.Option{
			Value:       "force",
			Label:       "Switch anyway",
			Description: "Omit unsupported attachments on future turns",
		},
		cancel: uicomponents.Option{
			Value:       "cancel",
			Label:       "Cancel",
			Description: "Keep the current model",
		},
		onConfirm: props.OnForce,
		onCancel:  props.OnCancel,
	})
})
