package components

import (
	"image/color"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// ButtonVariant defines visual styles for the Button component.
type ButtonVariant string

const (
	// ButtonText is a button with no background or border.
	ButtonText ButtonVariant = "text"
	// ButtonSolid is a button with a solid background.
	ButtonSolid ButtonVariant = "solid"
	// ButtonOutline is a button with a border.
	ButtonOutline ButtonVariant = "outline"
	// ButtonTonal is a button with a soft/tinted background (e.g. selected pills, theme button, enable all).
	ButtonTonal ButtonVariant = "tonal"
)

// ButtonColor defines color variants for the Button component.
type ButtonColor string

const (
	ButtonPrimary   ButtonColor = "primary"
	ButtonSecondary ButtonColor = "secondary"
	ButtonTertiary  ButtonColor = "tertiary"
	ButtonSuccess   ButtonColor = "success"
	ButtonInfo      ButtonColor = "info"
	ButtonError     ButtonColor = "error"
	ButtonBase      ButtonColor = "base"
)

var (
	// ButtonBaseStyle is the base style for all buttons.
	ButtonBaseStyle = style.S().
		Display(style.DisplayFlex).
		AlignItems(style.AlignCenter).
		Gap(1).
		Border(false).
		Padding(0, 1)
)

// ButtonProps defines the properties for the Button component.
type ButtonProps struct {
	Type string
	// Key is an optional unique identifier for the component.
	Key string
	// Variant specifies the visual variant of the button.
	Variant ButtonVariant
	// Color specifies the color variant of the button.
	Color ButtonColor
	// Disabled indicates if the button is interactive.
	Disabled bool
	// Active indicates if the button is in an active or selected state.
	Active bool
	// OnClick is the callback triggered when the button is clicked.
	OnClick func()
	// Style allows passing additional style overrides.
	Style style.Style
	// HoverStyle allows passing additional style overrides for the hovered state.
	HoverStyle style.Style
	// ActiveStyle allows passing additional style overrides when the button is active.
	ActiveStyle style.Style
	// StartIcon is an optional icon to display before the text.
	StartIcon kitex.Node
	// EndIcon is an optional icon to display after the text.
	EndIcon kitex.Node
	// Children is the content of the button.
	Children []kitex.Node
}

// Button is an interactive component that triggers an action.
// It integrates with the theme system to react to theme changes.
func Button(props ButtonProps, children ...kitex.Node) kitex.Node {
	return buttonFC.Props(props, children...)
}

var buttonFC = kitex.FCC("Button", func(props ButtonProps, children ...kitex.Node) kitex.Node {
	t := theme.UseTheme()

	var textCol, bgCol, borderCol color.Color

	switch props.Color {
	case ButtonSecondary:
		textCol = t.Color.Text.Secondary
		bgCol = t.Color.Surface.Selected
		borderCol = t.Color.Border.Default
	case ButtonTertiary:
		textCol = t.Color.Text.Warning
		bgCol = t.Color.Tint.Warning
		borderCol = t.Color.Border.Warning
	case ButtonSuccess:
		textCol = t.Color.Text.Success
		bgCol = t.Color.Tint.Success
		borderCol = t.Color.Border.Success
	case ButtonInfo:
		textCol = t.Color.Text.Info
		bgCol = t.Color.Tint.Info
		borderCol = t.Color.Border.Info
	case ButtonError:
		textCol = t.Color.Text.Error
		bgCol = t.Color.Tint.Error
		borderCol = t.Color.Border.Error
	case ButtonBase:
		textCol = t.Color.Text.Primary
		bgCol = t.Color.Surface.Panel
		borderCol = t.Color.Border.Default
	default: // ButtonPrimary
		textCol = t.Color.Text.Accent
		bgCol = t.Color.Tint.Accent
		borderCol = t.Color.Border.Accent
	}

	s := ButtonBaseStyle.Foreground(textCol)
	hover := style.S()
	disabled := style.S().Foreground(t.Color.Text.Disabled)

	switch props.Variant {
	case ButtonOutline:
		s = s.Border(style.SingleBorder().Color(borderCol))
		hover = hover.Background(t.Color.Surface.Hover).Border(style.SingleBorder().Color(t.Color.Border.Focus))
		disabled = disabled.Border(style.SingleBorder().Color(t.Color.Border.Subtle))
	case ButtonText:
		hover = hover.Background(t.Color.Surface.Hover)
	default:
		s = s.Background(bgCol)
		disabled = disabled.Background(t.Color.Surface.Disabled)
	}

	hover = hover.Merge(props.HoverStyle).When(props.Active, props.ActiveStyle)

	s = s.Merge(props.Style).When(props.Active, props.ActiveStyle)
	if !props.Disabled {
		s = s.Hover(hover).Focus(hover)
	}

	s = s.Disabled(disabled)

	var content []kitex.Node
	if props.StartIcon != nil {
		content = append(content, kitex.Box(kitex.BoxProps{}, props.StartIcon))
	}

	content = append(content, props.Children...)
	content = append(content, children...)

	if props.EndIcon != nil {
		content = append(content, kitex.Box(kitex.BoxProps{}, props.EndIcon))
	}

	return kitex.Button(kitex.ButtonProps{
		Key:      props.Key,
		Type:     props.Type,
		Style:    s,
		Disabled: props.Disabled,
		Active:   props.Active,
		OnPress: func() {
			if !props.Disabled && props.OnClick != nil {
				props.OnClick()
			}
		},
	}, content...)
})
