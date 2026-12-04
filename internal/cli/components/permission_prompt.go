package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/event"
	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PermissionPromptStyles struct {
	Row, Panel, Title, Scope, Warning, Tool, Secondary, Shell, Inspection, FeedbackRow, FeedbackLabel, Input style.Style
}

func NewPermissionPromptStyles(s *theme.Scheme) PermissionPromptStyles {
	c := styles.NewCommon(s)
	scope := style.S().Foreground(s.Color.Agent.Permission)

	return PermissionPromptStyles{
		Row: c.Row,
		Panel: c.Column.
			Border(style.RoundedBorder().Color(s.Color.Border.Default)).
			Padding(0, 1).
			Width(style.Percent(100)),
		Title: scope.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		Scope: scope.WhiteSpace(style.WhiteSpacePre),
		Warning: c.Error.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		Tool:      c.Title.WhiteSpace(style.WhiteSpacePre),
		Secondary: c.Secondary.WhiteSpace(style.WhiteSpacePre),
		Shell:     style.S().WhiteSpace(style.WhiteSpacePreWrap),
		Inspection: c.Primary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		FeedbackRow: c.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignCenter).
			MarginTop(1).
			Width(style.Percent(100)),
		FeedbackLabel: scope.Bold(true),
		Input:         style.S().Flex(1),
	}
}

// PermissionPromptProps defines the properties for the interactive PermissionPrompt component.
type PermissionPromptProps struct {
	Request       api.PermissionRequest
	OnDecision    func(req api.PermissionRequest, dec api.PermissionDecision)
	OnAcceptEdits func(req api.PermissionRequest)
}

// PermissionPrompt is a trail functional component rendering a tool authorization request.
var PermissionPrompt = kx.FC("PermissionPrompt", func(props PermissionPromptProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	scope, setScope := kx.UseState(api.ScopeSession)
	feedbackMode, setFeedbackMode := kx.UseState(false)
	feedbackText, setFeedbackText := kx.UseState("")

	feedbackInputRef := kx.UseRef[dom.Element](nil)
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
			BadgeStyle: &sheet.Scope,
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

	return kx.Box.Style(
		sheet.Panel,
		kx.Box.Style(sheet.Row, kx.Span.Style(sheet.Title, kx.Text("Permission required"))),
		kx.If(perm.Unsandboxed, func() kx.Node {
			return kx.Box.Style(sheet.Row, kx.Span.Style(sheet.Warning,
				kx.Text("⚠ UNSANDBOXED — runs directly on the host, outside the OS sandbox")))
		}),
		PermissionSubtitle.Props(PermissionSubtitleProps{
			Request: perm,
		}),
		kx.If(perm.Diff != "", func() kx.Node {
			return kx.Fragment(trail.Newline(1), DiffView.Props(DiffProps{
				Text: strings.TrimRight(perm.Diff, "\n"), Path: perm.Target,
			}))
		}),
		trail.Newline(1),
		components.ActionMenu.Props(components.ActionMenuProps{
			Items:           menuItems,
			Selected:        &cursor.Index,
			Disabled:        feedbackMode(),
			UnselectedStyle: &sheet.Secondary,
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
		kx.If(cursor.Index >= 1 && cursor.Index <= len(patterns), func() kx.Node {
			return kx.Span.Style(sheet.Inspection, kx.Textf("Rule %s: %s", scopeTag, patterns[cursor.Index-1]))
		}),
		kx.If(feedbackMode(), func() kx.Node {
			return kx.Box.Style(sheet.FeedbackRow, kx.Span.Style(sheet.FeedbackLabel, kx.Text("Feedback: ")),
				kx.Input(kx.InputProps{
					Ref:   feedbackInputRef,
					Value: feedbackText(),
					Style: sheet.Input,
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
		components.KeyboardHint.Props(
			components.KeyboardHintProps{Bindings: permissionBindings(feedbackMode(), props.OnAcceptEdits != nil)},
		),
	)
})

type PermissionSubtitleProps struct {
	Request api.PermissionRequest
}

var PermissionSubtitle = kx.FC("PermissionSubtitle", func(props PermissionSubtitleProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	scheme := theme.UseTheme()

	targetText := strings.TrimSpace(props.Request.Target)
	if targetText == "" {
		targetText = strings.TrimSpace(props.Request.Summary)
	}
	targetText = compactSingleLine(targetText, 80)

	if targetText == "" && props.Request.ToolName == "" {
		return nil
	}

	return kx.Box.Style(
		sheet.Row,
		kx.If(
			props.Request.ToolName != "",
			func() kx.Node { return kx.Span.Style(sheet.Tool, kx.Text(props.Request.ToolName)) },
		),
		kx.If(
			props.Request.ToolName != "" && targetText != "",
			func() kx.Node { return kx.Span.Style(sheet.Secondary, kx.Text(" · ")) },
		),
		kx.If(targetText != "", func() kx.Node {
			if props.Request.ToolName == "bash" {
				return kx.Span.Style(sheet.Shell,
					components.HighlightShellSpans(targetText, scheme, scheme.Color.Text.Primary)...)
			}

			return kx.Span.Style(sheet.Secondary, kx.Text(targetText))
		}),
	)
})

func compactSingleLine(s string, maxRunes int) string {
	return format.CompactSingleLine(s, maxRunes)
}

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
