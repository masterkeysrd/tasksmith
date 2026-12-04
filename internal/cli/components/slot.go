package components

import (
	"fmt"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

// SlotComponent is a functional slot node generator parameterized by slotID.
type SlotComponent func(slotID string) kitex.Node

// Slot is the host component that renders the currently active slot item.
var Slot = kitex.FC("Slot", func(_ kitex.NoProps) kitex.Node {
	active := state.UseActiveSlot()
	if active == nil {
		return nil
	}

	return kitex.ErrorBoundary(kitex.ErrorBoundaryProps{
		Key:       active.ID,
		ResetKeys: []any{active.ID},
		Fallback: func(err any, reset func()) kitex.Node {
			return slotErrorFallback.Props(slotErrorProps{
				slotID:  active.ID,
				message: fmt.Sprint(err),
				reset:   reset,
			})
		},
	}, slotContent.Props(active))
})

type slotErrorProps struct {
	slotID  string
	message string
	reset   func()
}

var slotErrorFallback = kitex.FC("SlotErrorFallback", func(props slotErrorProps) kitex.Node {
	closeSlot := state.SlotCtx.Action(kites.Bind((*state.SlotState).Remove, props.slotID))
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Keys:    []string{"r"},
			Label:   "Retry",
			OnPress: props.reset,
		},
		{
			Keys:    []string{"esc", "escape"},
			Label:   "Close",
			OnPress: closeSlot,
		},
	}, true)

	return uicomponents.Panel(uicomponents.PanelProps{
		Title:    "View crashed",
		Error:    props.message,
		Bindings: bindings,
	})
})

var slotContent = kitex.FC("SlotContent", func(active *state.SlotItem) kitex.Node {
	st := controller.Use()
	mode := state.UseMode()

	var child kitex.Node

	switch active.Kind {
	case state.SlotKindTrust:
		if status, ok := active.Data.(api.WorkspaceStatus); ok {
			child = inlineTrustPrompt(status)
		}
	case state.SlotKindPermission:
		if p, ok := active.Data.(PermissionPromptProps); ok {
			child = PermissionPrompt(p)
		} else if req, ok := active.Data.(api.PermissionRequest); ok {
			props := PermissionPromptProps{
				Request:    req,
				OnDecision: st.DecidePermission,
			}
			if req.Action == api.ActionWrite && req.Safety != api.SafetyUnsafe && !req.BypassSandbox &&
				mode != api.ModeAcceptEdits && mode != api.ModeAuto {
				props.OnAcceptEdits = st.ApprovePermissionAndAcceptEdits
			}
			child = PermissionPrompt(props)
		}
	case state.SlotKindQuestion:
		if props, ok := active.Data.(QuestionPromptProps); ok {
			child = QuestionPrompt(props)
		} else if req, ok := active.Data.(api.QuestionRequest); ok {
			child = QuestionPrompt(QuestionPromptProps{Request: req, OnSubmit: st.SubmitQuestion})
		}
	case state.SlotKindPlanReview:
		if props, ok := active.Data.(PlanReviewPromptProps); ok {
			child = PlanReviewPrompt(props)
		} else if req, ok := active.Data.(api.PlanReviewRequest); ok {
			child = PlanReviewPrompt(PlanReviewPromptProps{Request: req, OnSubmit: st.SubmitPlanReview})
		}
	case state.SlotKindPicker:
		switch v := active.Data.(type) {
		case PickerProps:
			origSelect := v.OnSelect
			v.OnSelect = func(opt uicomponents.Option) {
				st.Slot.Update(kites.Bind((*state.SlotState).Remove, active.ID))

				if origSelect != nil {
					origSelect(opt)
				}
			}
			origCancel := v.OnCancel
			v.OnCancel = func() {
				st.Slot.Update(kites.Bind((*state.SlotState).Remove, active.ID))

				if origCancel != nil {
					origCancel()
				}
			}
			child = Picker(v)
		case SlotComponent:
			child = v(active.ID)
		case func(slotID string) kitex.Node:
			child = v(active.ID)
		case kitex.Node:
			child = v
		}
	case state.SlotKindAutocomplete:
		// Placeholder until Autocomplete component is added.
		child = nil
	case state.SlotKindModelSwitch:
		if req, ok := active.Data.(state.ModelSwitchRequest); ok {
			child = ModelSwitchPrompt(ModelSwitchPromptProps{
				Request: req,
				OnForce: func() {
					st.Slot.Update(kites.Bind((*state.SlotState).Remove, active.ID))
					st.ForceSetModel(req.Model)
				},
				OnCancel: func() {
					st.Slot.Update(kites.Bind((*state.SlotState).Remove, active.ID))
					st.AppendCommandOutput("/model "+req.Model, "Canceled model switch")
				},
			})
		}
	case state.SlotKindProviderReauth:
		if req, ok := active.Data.(state.ProviderReauthRequest); ok {
			child = ProviderReauthPrompt(ProviderReauthPromptProps{
				Request: req,
				OnSignIn: func() {
					st.Slot.Update(kites.Bind((*state.SlotState).Remove, active.ID))
					st.LaunchProviderAuth(req.Provider)
				},
				OnDismiss: func() {
					st.Slot.Update(kites.Bind((*state.SlotState).Remove, active.ID))
				},
			})
		}
	default:
		return nil
	}

	if child == nil {
		return nil
	}

	return kitex.Box(kitex.BoxProps{
		Key: active.ID,
		Style: style.S().
			FlexDirection(style.FlexColumn).
			Width(style.Percent(100)),
	}, child)
})
