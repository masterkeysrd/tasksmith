package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/cli/store"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// ProviderReauthPromptProps configures the inline re-authentication prompt
// shown in <Slot /> when a turn fails because an OAuth provider session expired.
type ProviderReauthPromptProps struct {
	Request   store.ProviderReauthRequest
	OnSignIn  func()
	OnDismiss func()
}

// ProviderReauthPrompt offers a one-step sign-in action or dismissal when an
// OAuth provider reports an expired session during a turn.
func ProviderReauthPrompt(props ProviderReauthPromptProps) kitex.Node {
	return providerReauthPromptFC.Props(props)
}

var providerReauthPromptFC = kitex.FC("ProviderReauthPrompt", func(props ProviderReauthPromptProps) kitex.Node {
	scheme := theme.UseTheme()

	display := ProviderDisplayName(props.Request.Provider, "")
	if display == "" {
		display = "provider"
	}

	message := strings.TrimSpace(props.Request.Message)
	if message == "" {
		message = fmt.Sprintf("Authentication for %s has expired.", display)
	}

	header := kitex.Box.Style(
		style.S().FlexDirection(style.FlexColumn).MarginBottom(1),
		kitex.Span.Style(
			style.S().Foreground(scheme.Color.Text.Warning).WhiteSpace(style.WhiteSpacePreWrap), kitex.Text(message)),
	)

	options := []uicomponents.Option{
		{
			Value:       "signin",
			Label:       fmt.Sprintf("Sign in to %s now", display),
			Description: "Open the provider sign-in flow",
		},
		{
			Value:       "dismiss",
			Label:       "Dismiss",
			Description: "Stay in the conversation",
		},
	}

	return Picker(PickerProps{
		Title:  fmt.Sprintf("%s sign-in required", display),
		Header: header,
		Bindings: []uicomponents.KeyBinding{
			{Key: "↑/↓", Label: "navigate"},
			{Key: "enter", Label: "select"},
			{Key: "esc", Label: "dismiss"},
		},
		Options: options,
		OnSelect: func(opt uicomponents.Option) {
			if opt.Value == "signin" {
				if props.OnSignIn != nil {
					props.OnSignIn()
				}

				return
			}

			if props.OnDismiss != nil {
				props.OnDismiss()
			}
		},
		OnCancel: props.OnDismiss,
	})
})
