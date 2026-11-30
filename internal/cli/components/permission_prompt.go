package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

// PermissionPromptProps defines the properties for the interactive PermissionPrompt component.
type PermissionPromptProps struct {
	Request       api.PermissionRequest
	OnDecision    func(req api.PermissionRequest, dec api.PermissionDecision)
	OnAcceptEdits func(req api.PermissionRequest)
}

func compactSingleLine(s string, maxRunes int) string {
	return format.CompactSingleLine(s, maxRunes)
}

// PermissionPrompt is a trail functional component rendering a tool authorization request.
func PermissionPrompt(props PermissionPromptProps) kitex.Node {
	return permissionPromptFC.Props(props)
}

var permissionPromptFC = kitex.FC("PermissionPrompt", func(props PermissionPromptProps) kitex.Node {
	scheme := theme.UseTheme()

	inspectionStyle := styles.Use(func(s *theme.Scheme) style.Style {
		return style.S().
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere).
			Foreground(s.Color.Text.Primary)
	})
	scope, setScope := kitex.UseState(api.ScopeSession)
	feedbackMode, setFeedbackMode := kitex.UseState(false)
	feedbackText, setFeedbackText := kitex.UseState("")

	feedbackInputRef := kitex.UseRef[dom.Element](nil)
	trail.UseFocus(feedbackInputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  feedbackMode(),
	})

	patterns := props.Request.GrantPatterns
	if len(patterns) == 0 {
		if props.Request.ToolName != "" {
			patterns = []string{props.Request.ToolName + "(*)"}
		} else {
			patterns = []string{"*(*)"}
		}
	}

	totalRows := len(patterns) + 2
	if props.OnAcceptEdits != nil {
		totalRows++
	}
	cursor := components.UseCursor(totalRows, 0)

	submitDecision := func(dec api.PermissionDecision) {
		if props.OnDecision != nil {
			props.OnDecision(props.Request, dec)
		}
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		if feedbackMode() {
			return
		}

		switch {
		case k.MatchString("tab"):
			switch scope() {
			case api.ScopeSession:
				setScope(api.ScopeProject)
			case api.ScopeProject:
				setScope(api.ScopeGlobal)
			default:
				setScope(api.ScopeSession)
			}

		case input == "a" || input == "A" || k.MatchString("a"):
			if cursor.Index < 1 || cursor.Index > len(patterns) {
				cursor.Set(1)
				return
			}
			submitDecision(api.PermissionDecision{
				Kind:         api.DecisionAllowSession,
				GrantPattern: patterns[cursor.Index-1],
				Scope:        scope(),
			})

		case input == "r" || input == "R" || k.MatchString("r"):
			setFeedbackMode(true)
			setFeedbackText("")
			cursor.Set(totalRows - 1)
		}
	})

	// Styles
	border := style.RoundedBorder().Color(scheme.Color.Border.Default)
	titleStyle := style.S().Bold(true).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Agent.Permission)
	toolStyle := style.S().Bold(true).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Primary)
	dotStyle := style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
	targetStyle := style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
	unselectedStyle := style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Secondary)
	scopeStyle := style.S().WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Agent.Permission)

	menuItems := make([]components.ActionMenuItem, 0, totalRows)
	menuItems = append(menuItems, components.ActionMenuItem{
		ID:       "allow_once",
		Label:    "Yes, allow once",
		Shortcut: "y",
	})

	scopeTag := fmt.Sprintf("[%s]", scope())
	for _, pat := range patterns {
		menuItems = append(menuItems, components.ActionMenuItem{
			ID:         "allow_scope:" + pat,
			Label:      "Always allow " + compactSingleLine(pat, 60),
			Badge:      scopeTag,
			BadgeStyle: &scopeStyle,
		})
	}

	if props.OnAcceptEdits != nil {
		menuItems = append(menuItems, components.ActionMenuItem{
			ID:       "accept_edits",
			Label:    "Yes, and switch to accept_edits",
			Shortcut: "e",
		})
	}
	menuItems = append(menuItems, components.ActionMenuItem{
		ID:       "deny",
		Label:    "No, deny",
		Shortcut: "n",
	})

	perm := props.Request

	var boxChildren []kitex.Node

	// Row 1 (Title): "Permission required"
	boxChildren = append(boxChildren, kitex.Box.Style(
		style.S().FlexDirection(style.FlexRow), kitex.Span.Style(titleStyle, kitex.Text("Permission required"))))

	if perm.Unsandboxed {
		badgeStyle := style.S().Bold(true).WhiteSpace(style.WhiteSpacePre).Foreground(scheme.Color.Text.Error)
		boxChildren = append(boxChildren, kitex.Box.Style(
			style.S().FlexDirection(style.FlexRow), kitex.Span(
				kitex.SpanProps{Style: badgeStyle},
				kitex.Text("⚠ UNSANDBOXED — runs directly on the host, outside the OS sandbox"),
			)))
	}

	// Row 2 (Subtitle / Target)
	targetText := strings.TrimSpace(perm.Target)
	if targetText == "" {
		targetText = strings.TrimSpace(perm.Summary)
	}
	targetText = compactSingleLine(targetText, 80)

	var subtitleNodes []kitex.Node

	if perm.ToolName != "" && targetText != "" {
		target := kitex.Span.Style(targetStyle, kitex.Text(targetText))
		if perm.ToolName == "bash" {
			target = kitex.Span(
				kitex.SpanProps{Style: style.S().WhiteSpace(style.WhiteSpacePreWrap)},
				components.HighlightShellSpans(targetText, scheme, scheme.Color.Text.Primary)...)
		}
		subtitleNodes = append(subtitleNodes,
			kitex.Span.Style(toolStyle, kitex.Text(perm.ToolName)),
			kitex.Span.Style(dotStyle, kitex.Text(" · ")),
			target,
		)
	} else if targetText != "" {
		subtitleNodes = append(subtitleNodes,
			kitex.Span.Style(targetStyle, kitex.Text(targetText)),
		)
	} else if perm.ToolName != "" {
		subtitleNodes = append(subtitleNodes,
			kitex.Span.Style(toolStyle, kitex.Text(perm.ToolName)),
		)
	}

	if len(subtitleNodes) > 0 {
		boxChildren = append(boxChildren, kitex.Box.Style(
			style.S().FlexDirection(style.FlexRow), subtitleNodes...))
	}

	// Unified Diff
	if perm.Diff != "" {
		boxChildren = append(boxChildren, trail.Newline(1), DiffView(DiffProps{
			Text: strings.TrimRight(perm.Diff, "\n"),
			Path: perm.Target,
		}))
	}

	// Option rows & vertically aligned colored [scope]
	boxChildren = append(boxChildren, trail.Newline(1), components.ActionMenu(components.ActionMenuProps{
		Items:           menuItems,
		Selected:        &cursor.Index,
		Disabled:        feedbackMode(),
		UnselectedStyle: &unselectedStyle,
		OnChange:        cursor.Set,
		OnSelect: func(index int, item components.ActionMenuItem) {
			switch item.ID {
			case "allow_once":
				submitDecision(api.PermissionDecision{Kind: api.DecisionAllowOnce})
			case "accept_edits":
				props.OnAcceptEdits(props.Request)
			case "deny":
				submitDecision(api.PermissionDecision{Kind: api.DecisionReject})
			default:
				submitDecision(api.PermissionDecision{
					Kind:         api.DecisionAllowSession,
					GrantPattern: patterns[index-1],
					Scope:        scope(),
				})
			}
		},
	}))

	boxChildren = append(boxChildren, kitex.If(cursor.Index >= 1 && cursor.Index <= len(patterns), func() kitex.Node {
		return kitex.Span.Style(inspectionStyle,
			kitex.Text("Rule "+scopeTag+": "+patterns[cursor.Index-1]))
	}))

	// Inline feedback input
	if feedbackMode() {
		feedbackPromptStyle := style.S().Bold(true).Foreground(scheme.Color.Agent.Permission)

		boxChildren = append(boxChildren, kitex.Box.Style(
			style.S().
				Display(style.DisplayFlex).
				FlexDirection(style.FlexRow).
				AlignItems(style.AlignCenter).
				MarginTop(1).
				Width(style.Percent(100)),
			kitex.Span.Style(
				feedbackPromptStyle, kitex.Text("Feedback: ")),
			kitex.Input(kitex.InputProps{
				Ref:   feedbackInputRef,
				Value: feedbackText(),
				Style: style.S().Flex(1),
				OnValueChange: func(val string) {
					setFeedbackText(val)
				},
				OnKeyDown: func(ke *event.KeyEvent) {
					switch {
					case ke.MatchString("enter"):
						ke.PreventDefault()
						ke.StopPropagation()
						submitDecision(api.PermissionDecision{
							Kind:     api.DecisionReject,
							Feedback: feedbackText(),
						})
					case ke.MatchString("esc", "escape"):
						ke.PreventDefault()
						ke.StopPropagation()
						setFeedbackMode(false)
					}
				},
			}),
		))
	}

	// Inline KeyboardHint at bottom
	if !feedbackMode() {
		bindings := []components.KeyBinding{
			{Key: "↑/↓", Label: "Navigate"},
			{Key: "tab", Label: "Scope"},
			{Key: "enter", Label: "Confirm"},
			{Key: "r", Label: "Feedback"},
		}
		if props.OnAcceptEdits != nil {
			bindings = append(bindings, components.KeyBinding{Key: "e", Label: "Accept edits"})
		}
		boxChildren = append(boxChildren, components.KeyboardHint(components.KeyboardHintProps{Bindings: bindings}))
	} else {
		boxChildren = append(boxChildren, components.KeyboardHint(components.KeyboardHintProps{
			Bindings: []components.KeyBinding{
				{Key: "enter", Label: "Submit"},
				{Key: "esc", Label: "Cancel"},
			},
		}))
	}

	return kitex.Box.Style(
		style.S().
			Border(border).
			Padding(0, 1).
			Width(style.Percent(100)).
			FlexDirection(style.FlexColumn), boxChildren...)
})
