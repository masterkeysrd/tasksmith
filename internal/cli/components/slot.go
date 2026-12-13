package components

import (
	"fmt"

	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

// Slot is the host component that renders the currently active slot item.
var Slot = kx.FC("Slot", func(_ kx.NoProps) kx.Node {
	active := state.UseActiveSlot()
	if active == nil {
		return nil
	}

	return kx.ErrorBoundary(kx.ErrorBoundaryProps{
		Key:       active.ID,
		ResetKeys: []any{active.ID},
		Fallback: func(err any, reset func()) kx.Node {
			return SlotErrorFallback.Props(SlotErrorFallbackProps{
				SlotID:  active.ID,
				Message: fmt.Sprint(err),
				Reset:   reset,
			})
		},
	}, SlotContent.Props(SlotContentProps{Active: active}))
})

type SlotErrorFallbackProps struct {
	SlotID  string
	Message string
	Reset   func()
}

var SlotErrorFallback = kx.FC("SlotErrorFallback", func(props SlotErrorFallbackProps) kx.Node {
	closeSlot := state.SlotCtx.Action(kites.Bind((*state.SlotState).Remove, props.SlotID))
	bindings := uicomponents.UseKeyMap([]uicomponents.KeyAction{
		{
			Keys:    []string{"r"},
			Label:   "Retry",
			OnPress: props.Reset,
		},
		{
			Keys:    []string{"esc", "escape"},
			Label:   "Close",
			OnPress: closeSlot,
		},
	}, true)

	return uicomponents.Panel.Props(uicomponents.PanelProps{
		Title:    "View crashed",
		Error:    props.Message,
		Bindings: bindings,
	})
})

type SlotContentProps struct{ Active *state.SlotItem }

var SlotContent = kx.FC("SlotContent", func(props SlotContentProps) kx.Node {
	active := props.Active
	st := controller.Use()
	mode := state.UseMode()

	var child kx.Node

	switch active.Kind {
	case state.SlotKindTrust:
		if status, ok := active.Data.(api.WorkspaceStatus); ok {
			child = InlineTrustPrompt.Props(InlineTrustPromptProps{Status: status})
		}
	case state.SlotKindPermission:
		if p, ok := active.Data.(PermissionPromptProps); ok {
			child = PermissionPrompt.Props(p)
		} else if req, ok := active.Data.(api.PermissionRequest); ok {
			props := PermissionPromptProps{
				Request:    req,
				OnDecision: st.DecidePermission,
			}
			if req.Action == api.ActionWrite && req.Safety != api.SafetyUnsafe && !req.BypassSandbox &&
				mode != api.ModeAcceptEdits && mode != api.ModeAuto {
				props.OnAcceptEdits = st.ApprovePermissionAndAcceptEdits
			}
			child = PermissionPrompt.Props(props)
		}
	case state.SlotKindQuestion:
		if props, ok := active.Data.(QuestionPromptProps); ok {
			child = QuestionPrompt.Props(props)
		} else if req, ok := active.Data.(api.QuestionRequest); ok {
			child = QuestionPrompt.Props(QuestionPromptProps{Request: req, OnSubmit: st.SubmitQuestion})
		}
	case state.SlotKindPlanReview:
		if props, ok := active.Data.(PlanReviewPromptProps); ok {
			child = PlanReviewPrompt.Props(props)
		} else if req, ok := active.Data.(api.PlanReviewRequest); ok {
			child = PlanReviewPrompt.Props(PlanReviewPromptProps{Request: req, OnSubmit: st.SubmitPlanReview})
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
			child = Picker.Props(v)
		case SlotComponent:
			child = v(active.ID)
		case func(slotID string) kx.Node:
			child = v(active.ID)
		case kx.Node:
			child = v
		}
	case state.SlotKindAutocomplete:
		// Placeholder until Autocomplete component is added.
		child = nil
	case state.SlotKindModelSwitch:
		if req, ok := active.Data.(state.ModelSwitchRequest); ok {
			child = ModelSwitchPrompt.Props(ModelSwitchPromptProps{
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
			child = ProviderReauthPrompt.Props(ProviderReauthPromptProps{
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

	return term.Box(term.BoxProps{
		Key: active.ID,
		Style: style.S().
			FlexDirection(style.FlexColumn).
			Width(style.Pct(100)),
	}, child)
})

// SlotComponent is a functional slot node generator parameterized by slotID.
type SlotComponent func(slotID string) kx.Node
