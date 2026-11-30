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
	sheet := styles.Use(newPermissionPromptStyles)
	scheme := theme.UseTheme()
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
			BadgeStyle: &sheet.scope,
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

	return kitex.Box.Style(
		sheet.panel,
		kitex.Box.Style(sheet.row, kitex.Span.Style(sheet.title, kitex.Text("Permission required"))),
		kitex.If(perm.Unsandboxed, func() kitex.Node {
			return kitex.Box.Style(sheet.row, kitex.Span.Style(sheet.warning,
				kitex.Text("⚠ UNSANDBOXED — runs directly on the host, outside the OS sandbox")))
		}),
		permissionSubtitle(sheet, scheme, perm),
		kitex.If(perm.Diff != "", func() kitex.Node {
			return kitex.Fragment(trail.Newline(1), DiffView(DiffProps{
				Text: strings.TrimRight(perm.Diff, "\n"), Path: perm.Target,
			}))
		}),
		trail.Newline(1),
		components.ActionMenu(components.ActionMenuProps{
			Items:           menuItems,
			Selected:        &cursor.Index,
			Disabled:        feedbackMode(),
			UnselectedStyle: &sheet.secondary,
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
		}),
		kitex.If(cursor.Index >= 1 && cursor.Index <= len(patterns), func() kitex.Node {
			return kitex.Span.Style(sheet.inspection, kitex.Textf("Rule %s: %s", scopeTag, patterns[cursor.Index-1]))
		}),
		kitex.If(feedbackMode(), func() kitex.Node {
			return kitex.Box.Style(sheet.feedbackRow, kitex.Span.Style(sheet.feedbackLabel, kitex.Text("Feedback: ")),
				kitex.Input(kitex.InputProps{
					Ref:   feedbackInputRef,
					Value: feedbackText(),
					Style: sheet.input,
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
			)
		}),
		components.KeyboardHint(
			components.KeyboardHintProps{Bindings: permissionBindings(feedbackMode(), props.OnAcceptEdits != nil)},
		),
	)
})

func permissionBindings(feedback, acceptEdits bool) []components.KeyBinding {
	if feedback {
		return []components.KeyBinding{
			{Key: "enter", Label: "Submit"},
			{Key: "esc", Label: "Cancel"},
		}
	}

	bindings := []components.KeyBinding{
		{Key: "↑/↓", Label: "Navigate"},
		{Key: "tab", Label: "Scope"},
		{Key: "enter", Label: "Confirm"},
		{Key: "r", Label: "Feedback"},
	}
	if acceptEdits {
		bindings = append(bindings, components.KeyBinding{Key: "e", Label: "Accept edits"})
	}

	return bindings
}

func permissionSubtitle(sheet permissionPromptStyles, scheme *theme.Scheme, perm api.PermissionRequest) kitex.Node {
	targetText := strings.TrimSpace(perm.Target)
	if targetText == "" {
		targetText = strings.TrimSpace(perm.Summary)
	}
	targetText = compactSingleLine(targetText, 80)

	if targetText == "" && perm.ToolName == "" {
		return nil
	}

	return kitex.Box.Style(
		sheet.row,
		kitex.If(
			perm.ToolName != "",
			func() kitex.Node { return kitex.Span.Style(sheet.tool, kitex.Text(perm.ToolName)) },
		),
		kitex.If(
			perm.ToolName != "" && targetText != "",
			func() kitex.Node { return kitex.Span.Style(sheet.secondary, kitex.Text(" · ")) },
		),
		kitex.If(targetText != "", func() kitex.Node {
			if perm.ToolName == "bash" {
				return kitex.Span.Style(sheet.shell,
					components.HighlightShellSpans(targetText, scheme, scheme.Color.Text.Primary)...)
			}

			return kitex.Span.Style(sheet.secondary, kitex.Text(targetText))
		}),
	)
}

type permissionPromptStyles struct {
	row, panel, title, scope, warning, tool, secondary, shell, inspection, feedbackRow, feedbackLabel, input style.Style
}

func newPermissionPromptStyles(s *theme.Scheme) permissionPromptStyles {
	c := styles.NewCommon(s)
	scope := style.S().Foreground(s.Color.Agent.Permission)

	return permissionPromptStyles{
		row: c.Row,
		panel: c.Column.
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(0, 1).
			Width(style.Percent(100)),
		title: scope.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		scope: scope.WhiteSpace(style.WhiteSpacePre),
		warning: c.Error.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		tool:      c.Title.WhiteSpace(style.WhiteSpacePre),
		secondary: c.Secondary.WhiteSpace(style.WhiteSpacePre),
		shell:     style.S().WhiteSpace(style.WhiteSpacePreWrap),
		inspection: c.Primary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		feedbackRow: c.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignCenter).
			MarginTop(1).
			Width(style.Percent(100)),
		feedbackLabel: scope.Bold(true),
		input:         style.S().Flex(1),
	}
}
