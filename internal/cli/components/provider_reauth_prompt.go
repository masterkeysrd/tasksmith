package components

import (
	"fmt"
	"strings"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
)

// ProviderReauthPromptProps configures the inline re-authentication prompt
// shown in <Slot /> when a turn fails because an OAuth provider session expired.
type ProviderReauthPromptProps struct {
	Request   state.ProviderReauthRequest
	OnSignIn  func()
	OnDismiss func()
}

// ProviderReauthPrompt offers a one-step sign-in action or dismissal when an
// OAuth provider reports an expired session during a turn.
var ProviderReauthPrompt = kx.FC("ProviderReauthPrompt", func(props ProviderReauthPromptProps) kx.Node {
	display := ProviderDisplayName(props.Request.Provider, "")
	if display == "" {
		display = "provider"
	}

	message := strings.TrimSpace(props.Request.Message)
	if message == "" {
		message = fmt.Sprintf("Authentication for %s has expired.", display)
	}

	return WarningPrompt.Props(WarningPromptProps{
		Title:   fmt.Sprintf("%s sign-in required", display),
		Message: message,
		Confirm: uicomponents.Option{
			Value:       "signin",
			Label:       fmt.Sprintf("Sign in to %s now", display),
			Description: "Open the provider sign-in flow",
		},
		Cancel: uicomponents.Option{
			Value:       "dismiss",
			Label:       "Dismiss",
			Description: "Stay in the conversation",
		},
		OnConfirm: props.OnSignIn,
		OnCancel:  props.OnDismiss,
	})
})
