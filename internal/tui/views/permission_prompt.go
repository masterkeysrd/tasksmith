package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type PermissionPromptStyles struct {
	Row, Header, Panel, PanelUnsandboxed, Title, Scope, Hint, Muted, Warning, Tool, Delimiter, Secondary style.Style
	Shell, Inspection, Subtitle, Target, CommandViewer, FeedbackRow, FeedbackLabel                       style.Style
}

func NewPermissionPromptStyles(s *theme.Scheme) PermissionPromptStyles {
	c := styles.NewCommon(s)
	scope := style.S().Foreground(s.Color.Agent.Permission)
	panel := c.Column.
		Padding(1, 2).
		Width(style.Pct(100))

	return PermissionPromptStyles{
		Row: c.Row,
		Header: c.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			JustifyContent(style.JustifyBetween),
		Panel:            panel.Border(style.RoundedBorder().Color(s.Color.Agent.Permission)),
		PanelUnsandboxed: panel.Border(style.RoundedBorder().Color(s.Color.Border.Error)),
		Title: scope.
			Bold(true).
			WhiteSpace(style.WhiteSpacePre),
		Scope: scope.WhiteSpace(style.WhiteSpacePre),
		Hint:  scope.WhiteSpace(style.WhiteSpacePreWrap),
		Muted: c.Muted.WhiteSpace(style.WhiteSpacePreWrap),
		Warning: c.Error.
			Bold(true).
			WhiteSpace(style.WhiteSpacePreWrap),
		Tool: c.Title.
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre),
		Delimiter: c.Secondary.
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre),
		Secondary: c.Secondary.WhiteSpace(style.WhiteSpacePre),
		Subtitle: c.Row.
			Display(style.DisplayFlex).
			Width(style.Pct(100)).
			MaxWidth(style.Pct(100)).
			MinWidth(style.Cells(0)).
			Overflow(style.OverflowHidden),
		Target: c.Secondary.
			Flex(0, 1).
			MinWidth(style.Cells(0)).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Overflow(style.OverflowHidden).
			TextOverflow(style.TextOverflowEllipsis),
		Shell: style.S().
			Flex(0, 1).
			MinWidth(style.Cells(0)).
			WhiteSpace(style.WhiteSpaceNoWrap).
			Overflow(style.OverflowHidden).
			TextOverflow(style.TextOverflowEllipsis),
		CommandViewer: style.S().
			Width(style.Pct(100)).
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		Inspection: c.Primary.
			WhiteSpace(style.WhiteSpacePreWrap).
			OverflowWrap(style.OverflowWrapAnywhere),
		FeedbackRow: c.Row.
			Display(style.DisplayFlex).
			AlignItems(style.AlignStart).
			MarginTop(1).
			Width(style.Pct(100)).
			MinWidth(style.Cells(0)),
		FeedbackLabel: scope.
			Bold(true).
			Flex(0, 0).
			WhiteSpace(style.WhiteSpacePre),
	}
}

// PermissionPromptProps defines the properties for the interactive PermissionPrompt component.
type PermissionPromptProps struct {
	Request       api.PermissionRequest
	OnDecision    func(req api.PermissionRequest, dec api.PermissionDecision)
	OnAcceptEdits func(req api.PermissionRequest)
}

// PermissionPrompt is a trail functional component rendering a tool authorization request. A request the daemon
// split into per-part choices gets one row per uncovered command; every other request is decided as a whole.
var PermissionPrompt = kx.FC("PermissionPrompt", func(props PermissionPromptProps) kx.Node {
	return kx.IfElseFn(
		props.Request.PerPart && len(uncoveredParts(props.Request)) > 0,
		func() kx.Node { return PermissionPartsPrompt.Props(props) },
		func() kx.Node { return PermissionCommandPrompt.Props(props) },
	)
})

// PermissionCommandPrompt renders a request that is approved or denied as a whole.
var PermissionCommandPrompt = kx.FC("PermissionCommandPrompt", func(props PermissionPromptProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	scope, setScope := kx.UseState(api.ScopeSession)
	feedbackMode, setFeedbackMode := kx.UseState(false)
	showParts, setShowParts := kx.UseState(false)
	viewingCommand, setViewingCommand := kx.UseState(false)

	patterns := props.Request.GrantPatterns
	hasParts := len(props.Request.Parts) > 0
	repeatHint := permissionRepeatHint(props.Request)
	reviewReason := permissionReviewReasonLine(props.Request)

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
		if feedbackMode() || viewingCommand() {
			return
		}

		switch {
		case props.Request.ToolName == "bash" && (input == "p" || input == "P" || k.MatchString("p")):
			setViewingCommand(true)

		case k.MatchString("tab"):
			setScope.Update(nextScope)

		case (input == "v" || input == "V" || k.MatchString("v")) && hasParts:
			setShowParts.Update(func(v bool) bool { return !v })

		case input == "a" || input == "A" || k.MatchString("a"):
			if len(patterns) == 0 {
				return
			}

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
			cursor.Set(totalRows - 1)
		}
	}, trail.InputOptions{IsActive: !feedbackMode() && !viewingCommand()})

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

	if viewingCommand() {
		return PermissionCommandViewer.Props(PermissionCommandViewerProps{
			Command: props.Request.Target,
			OnClose: func() { setViewingCommand(false) },
		})
	}

	panelStyle := sheet.Panel
	if props.Request.Unsandboxed || props.Request.BypassSandbox {
		panelStyle = sheet.PanelUnsandboxed
	}

	return ui.Box.Style(
		panelStyle,
		PermissionHeader.Props(PermissionHeaderProps{Request: props.Request}),
		kx.If(hasParts, func() kx.Node {
			return kx.Fragment(
				ui.Box.Style(sheet.Row,
					ui.Span.Style(sheet.Secondary,
						kx.Text(permissionPartsSummaryLine(props.Request.Parts)),
					),
				),
				kx.If(showParts(), func() kx.Node {
					return PermissionPartsSummary.Props(PermissionPartsSummaryProps{
						ToolName: props.Request.ToolName,
						Parts:    props.Request.Parts,
					})
				}),
			)
		}),
		kx.If(repeatHint != "", func() kx.Node {
			return ui.Box.Style(sheet.Row, ui.Span.Style(sheet.Hint, kx.Text(repeatHint)))
		}),
		kx.If(reviewReason != "", func() kx.Node {
			return ui.Box.Style(sheet.Row, ui.Span.Style(sheet.Muted, kx.Text(reviewReason)))
		}),
		PermissionUnsandboxedWarning.Props(PermissionUnsandboxedWarningProps{
			Request: props.Request,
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
			return ui.Span.Style(sheet.Inspection,
				kx.Textf("Rule %s: %s", scopeTag, patterns[cursor.Index-1]),
			)
		}),
		kx.If(feedbackMode(), func() kx.Node {
			return PermissionFeedback.Props(PermissionFeedbackProps{
				OnSubmit: func(feedback string) {
					submitDecision(api.PermissionDecision{
						Kind:     api.DecisionReject,
						Feedback: feedback,
					})
				},
				OnCancel: func() { setFeedbackMode(false) },
			})
		}),
		components.KeyboardHint.Props(
			components.KeyboardHintProps{
				Bindings: permissionBindings(
					feedbackMode(),
					props.OnAcceptEdits != nil,
					len(patterns) > 0,
					hasParts,
					props.Request.ToolName == "bash" && props.Request.Target != "",
				),
			},
		),
	)
})

// PermissionHeaderProps defines the properties for the shared permission card header.
type PermissionHeaderProps struct {
	Request api.PermissionRequest
	Title   string
	Step    int
	Total   int
}

// PermissionHeader renders the card title, agent description, tool and target line, and diff.
var PermissionHeader = kx.FC("PermissionHeader", func(props PermissionHeaderProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	perm := props.Request

	title := props.Title
	if title == "" {
		title = "Permission required"
	}

	description := format.ShortenHomeInText(permissionDescription(perm))

	return kx.Fragment(
		ui.Box.Style(sheet.Header,
			ui.Span.Style(sheet.Title, kx.Text(title)),
			kx.If(props.Total > 1 && props.Step >= 0, func() kx.Node {
				return ui.Span.Style(sheet.Secondary,
					kx.Textf("%d/%d", props.Step+1, props.Total),
				)
			}),
		),
		trail.Newline(1),
		kx.If(description != "", func() kx.Node {
			return ui.Box.Style(sheet.Row,
				ui.Span.Style(sheet.Secondary, kx.Text(description)),
			)
		}),
		PermissionSubtitle.Props(PermissionSubtitleProps{Request: perm}),
		kx.If(perm.Diff != "", func() kx.Node {
			return kx.Fragment(trail.Newline(1), DiffView.Props(DiffProps{
				Text: strings.TrimRight(perm.Diff, "\n"), Path: perm.Target,
			}))
		}),
	)
})

type PermissionCommandViewerProps struct {
	Command string
	OnClose func()
}

var PermissionCommandViewer = kx.FC("PermissionCommandViewer", func(props PermissionCommandViewerProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	scheme := theme.UseTheme()
	closeViewer := props.OnClose

	return ui.Box.Style(
		sheet.Panel,
		components.ScrollViewer.Props(components.ScrollViewerProps{
			Header: []kx.Node{
				ui.Span.Style(sheet.Title, kx.Text("Command preview")),
			},
			OnClose: closeViewer,
			Actions: []components.ScrollViewerAction{
				{Keys: []string{"p", "P", "q", "enter"}, Handler: closeViewer},
			},
			Bindings: []components.KeyBinding{
				{Key: "↑/↓ or j/k", Label: "Scroll"},
				{Key: "pgup/pgdn", Label: "Page"},
				{Key: "g/G", Label: "Top/Bottom"},
				{Key: "p/esc", Label: "Back to permission"},
			},
		},
			components.ShellHighlight.Props(components.ShellHighlightProps{
				Command: format.ShortenHomeInText(props.Command),
				Style:   sheet.CommandViewer,
				Base:    scheme.Color.Text.Primary,
			}),
		),
	)
})

type PermissionUnsandboxedWarningProps struct {
	Request api.PermissionRequest
}

var PermissionUnsandboxedWarning = kx.FC(
	"PermissionUnsandboxedWarning",
	func(props PermissionUnsandboxedWarningProps) kx.Node {
		if !props.Request.Unsandboxed && !props.Request.BypassSandbox {
			return nil
		}

		return kx.Fragment(
			trail.Newline(1),
			components.Alert.Props(components.AlertProps{
				Tone:    components.ToneError,
				Icon:    icon.WarningGlyph.For(icon.ResolvedMode()),
				Title:   "UNSANDBOXED",
				Message: "runs directly on the host, outside the OS sandbox",
				Inline:  true,
			}),
		)
	},
)

// PermissionFeedbackProps defines the properties for the inline rejection feedback input.
type PermissionFeedbackProps struct {
	OnSubmit func(feedback string)
	OnCancel func()
}

// PermissionFeedback renders the focused feedback input that rejects a request with a message for the model.
var PermissionFeedback = kx.FC("PermissionFeedback", func(props PermissionFeedbackProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	text, setText := kx.UseState("")

	inputRef := kx.UseRef[dom.Element](nil)
	trail.UseFocus(inputRef, trail.FocusOptions{AutoFocus: true, IsActive: true})

	return ui.Box.Style(sheet.FeedbackRow, ui.Span.Style(sheet.FeedbackLabel, kx.Text("Feedback: ")),
		FeedbackInput.Props(FeedbackInputProps{
			Ref:           inputRef,
			Value:         text(),
			OnValueChange: setText,
			OnSubmit:      func() { props.OnSubmit(text()) },
			OnCancel:      props.OnCancel,
		}),
	)
})

// PermissionPartsSummaryProps defines the properties for the read-only command list of a compound request.
type PermissionPartsSummaryProps struct {
	ToolName string
	Parts    []api.PermissionPart
}

// PermissionPartsSummary lists the commands of a compound request, marking the ones an existing rule covers.
var PermissionPartsSummary = kx.FC("PermissionPartsSummary", func(props PermissionPartsSummaryProps) kx.Node {
	sheet := styles.Use(NewPermissionPartsStyles)

	return ui.Box.Style(sheet.List,
		kx.Map(props.Parts, func(part api.PermissionPart, _ int) kx.Node {
			return PermissionPartLine.Props(PermissionPartLineProps{
				ToolName: props.ToolName,
				Part:     part,
			})
		}),
	)
})

type PermissionSubtitleProps struct {
	Request api.PermissionRequest
}

var PermissionSubtitle = kx.FC("PermissionSubtitle", func(props PermissionSubtitleProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	shellFlavor := state.UseWorkspace(state.WorkspaceState.SelectShellFlavor)

	targetText := strings.TrimSpace(props.Request.Target)
	if targetText == "" {
		targetText = strings.TrimSpace(props.Request.Summary)
	}
	targetText = compactSingleLine(format.ShortenHomeInText(targetText), 0)

	if targetText == "" && props.Request.ToolName == "" {
		return nil
	}

	return ui.Box.Style(
		sheet.Subtitle,
		kx.If(
			props.Request.ToolName != "",
			func() kx.Node { return ui.Span.Style(sheet.Tool, kx.Text(props.Request.ToolName)) },
		),
		kx.If(
			props.Request.ToolName != "" && targetText != "",
			func() kx.Node { return ui.Span.Style(sheet.Delimiter, kx.Text(" · ")) },
		),
		kx.If(targetText != "", func() kx.Node {
			if props.Request.ToolName == "bash" {
				return components.ShellHighlight.Props(components.ShellHighlightProps{
					Command: targetText,
					Flavor:  shellFlavor,
					Style:   sheet.Shell,
				})
			}

			return ui.Span.Style(sheet.Target, kx.Text(targetText))
		}),
	)
})

// permissionRepeatHint explains that the daemon has already approved this exact
// request once in the session and points at the session-scoped grant. It only
// informs: the default choice stays allow once. It is empty when the daemon sent
// no hint or no grant pattern exists to choose.
func permissionRepeatHint(req api.PermissionRequest) string {
	if req.RepeatInSession <= 0 || req.SuggestedScope == "" || len(req.GrantPatterns) == 0 {
		return ""
	}

	count := "once"
	if req.RepeatInSession > 1 {
		count = fmt.Sprintf("%d times", req.RepeatInSession)
	}

	return fmt.Sprintf(
		"Already allowed %s this session. Choose “Always allow” with [%s] scope to stop being asked.",
		count,
		req.SuggestedScope,
	)
}

func permissionReviewReasonLine(req api.PermissionRequest) string {
	reason := strings.TrimSpace(req.ReviewReason)
	if reason == "" {
		return ""
	}

	return compactSingleLine(reason, 120)
}

func compactSingleLine(s string, maxRunes int) string {
	return format.CompactSingleLine(s, maxRunes)
}

func permissionDescription(req api.PermissionRequest) string {
	if req.ToolName != "bash" {
		return ""
	}

	description := strings.TrimSpace(req.Summary)
	description = strings.TrimPrefix(description, "Run UNSANDBOXED on host: ")

	if description == "" || description == "Run shell command: "+strings.TrimSpace(req.Target) {
		return ""
	}

	return compactSingleLine(description, 120)
}

func permissionPartsSummaryLine(parts []api.PermissionPart) string {
	uncovered := 0
	covered := 0

	for _, part := range parts {
		if part.Covered {
			covered++
		} else {
			uncovered++
		}
	}

	phrase := fmt.Sprintf("%d commands need approval", uncovered)
	if uncovered == 1 {
		phrase = "1 command needs approval"
	}

	if covered > 0 {
		return fmt.Sprintf("%s · %d already allowed", phrase, covered)
	}

	return phrase
}

func permissionBindings(feedback, acceptEdits, hasPatterns, hasParts, hasCommandPreview bool) []components.KeyBinding {
	if feedback {
		return []components.KeyBinding{
			{Key: "enter", Label: "Submit"},
			{Key: "shift+enter", Label: "Newline"},
			{Key: "esc", Label: "Cancel"},
		}
	}

	bindings := []components.KeyBinding{
		{Key: "↑/↓", Label: "Navigate"},
	}
	if hasPatterns {
		bindings = append(bindings, components.KeyBinding{Key: "tab", Label: "Scope"})
	}

	bindings = append(bindings, components.KeyBinding{Key: "enter", Label: "Confirm"})

	if hasCommandPreview {
		bindings = append(bindings, components.KeyBinding{Key: "p", Label: "View command"})
	}

	if hasParts {
		bindings = append(bindings, components.KeyBinding{Key: "v", Label: "Commands"})
	}

	bindings = append(bindings, components.KeyBinding{Key: "r", Label: "Feedback"})

	if acceptEdits {
		bindings = append(bindings, components.KeyBinding{Key: "e", Label: "Accept edits"})
	}

	return bindings
}
