package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/extras/kitex"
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
var ModelSwitchPrompt = kx.FC("ModelSwitchPrompt", func(props ModelSwitchPromptProps) kx.Node {
	missing := strings.Join(props.Request.MissingModalities, ", ")
	if missing == "" {
		missing = "media"
	}

	return WarningPrompt.Props(WarningPromptProps{
		Title: "Switch model?",
		Message: fmt.Sprintf(
			"%s does not support %s used in this session; those attachments will be omitted on future turns.",
			props.Request.Model, missing,
		),
		Confirm: uicomponents.Option{
			Value:       "force",
			Label:       "Switch anyway",
			Description: "Omit unsupported attachments on future turns",
		},
		Cancel: uicomponents.Option{
			Value:       "cancel",
			Label:       "Cancel",
			Description: "Keep the current model",
		},
		OnConfirm: props.OnForce,
		OnCancel:  props.OnCancel,
	})
})
