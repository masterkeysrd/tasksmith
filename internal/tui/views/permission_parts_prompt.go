package components

import (
	"fmt"
	"slices"

	"github.com/masterkeysrd/kite/core/event"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

const maxPartCommandRunes = 80

// PermissionPartsStyles holds themed styles for stepped and breakdown compound permission views.
type PermissionPartsStyles struct {
	List       style.Style
	Entry      style.Style
	Line       style.Style
	Marker     style.Style
	Covered    style.Style
	PartRow    style.Style
	PartLabel  style.Style
	Shell      style.Style
	Command    style.Style
	CommandDim style.Style
	Note       style.Style
}

// NewPermissionPartsStyles builds the stylesheet for compound permission views.
func NewPermissionPartsStyles(s *theme.Scheme) PermissionPartsStyles {
	common := styles.NewCommon(s)
	pre := style.WhiteSpacePre

	return PermissionPartsStyles{
		List: common.Column.
			Width(style.Pct(100)).
			MarginTop(1),
		Entry:      common.Column,
		Line:       common.Row,
		Marker:     common.Secondary.WhiteSpace(pre),
		Covered:    common.Success.WhiteSpace(pre),
		PartRow:    common.Row.MarginTop(1),
		PartLabel:  style.S().Bold(true).Foreground(s.Color.Agent.Permission).WhiteSpace(pre),
		Shell:      style.S().WhiteSpace(style.WhiteSpacePreWrap),
		Command:    common.Primary.WhiteSpace(pre),
		CommandDim: common.Secondary.WhiteSpace(pre),
		Note:       common.Muted.WhiteSpace(pre),
	}
}

// PermissionPartsPrompt steps through the uncovered commands of a compound
// request one at a time using the same ActionMenu model as single commands.
var PermissionPartsPrompt = kx.FC("PermissionPartsPrompt", func(props PermissionPromptProps) kx.Node {
	sheet := styles.Use(NewPermissionPromptStyles)
	uncovered := uncoveredParts(props.Request)
	state, setState := kx.UseStateFunc(func() permissionPartsState {
		return newPermissionPartsState(len(uncovered))
	})
	viewingCommand, setViewingCommand := kx.UseState(false)

	cur := state()
	hasParts := len(uncovered) > 0
	step := 0
	var currentPart api.PermissionPart

	if hasParts {
		step = min(cur.Step, len(uncovered)-1)
		currentPart = uncovered[step]
	}

	coveredCount := coveredPartCount(props.Request.Parts)
	patterns := currentPart.GrantPatterns
	scopeTag := fmt.Sprintf("[%s]", cur.Scope)
	canAllowAllOnce := step < len(uncovered)-1
	repeatHint := permissionRepeatHint(props.Request)
	reviewReason := permissionReviewReasonLine(props.Request)
	menuItems := buildPartMenuItems(patterns, scopeTag, canAllowAllOnce, props.OnAcceptEdits != nil, &sheet.Scope)
	menuIndex := components.ClampCursor(cur.MenuIndex, len(menuItems))

	submit := func(dec api.PermissionDecision) {
		if props.OnDecision != nil {
			props.OnDecision(props.Request, dec)
		}
	}

	approveCurrent := func(choice api.PermissionPartDecision) {
		s := state()
		if s.Step < len(uncovered)-1 {
			setState(s.advance(choice))

			return
		}

		submit(s.finishAllow(choice))
	}

	trail.UseInput(func(input string, k event.KeyEvent) {
		s := state()
		if !hasParts || s.Feedback || viewingCommand() {
			return
		}

		switch {
		case props.Request.ToolName == "bash" && (input == "p" || input == "P" || k.MatchString("p")):
			setViewingCommand(true)

		case k.MatchString("tab"):
			setState.Update(permissionPartsState.cycleScope)

		case input == "a" || input == "A" || k.MatchString("a"):
			if len(patterns) == 0 {
				return
			}

			idx := components.ClampCursor(s.MenuIndex, len(menuItems))
			if idx < 1 || idx > len(patterns) {
				setState(s.withMenuIndex(1))

				return
			}

			approveCurrent(api.PermissionPartDecision{
				PartID:       currentPart.ID,
				Kind:         api.DecisionAllowSession,
				GrantPattern: patterns[idx-1],
				Scope:        s.Scope,
			})

		case input == "r" || input == "R" || k.MatchString("r"):
			setState(s.withFeedback(true, len(menuItems)-1))

		case k.MatchString("esc", "escape", "backspace"):
			setState.Update(permissionPartsState.goBack)
		}
	}, trail.InputOptions{IsActive: hasParts && !cur.Feedback && !viewingCommand()})

	if !hasParts {
		return nil
	}

	if viewingCommand() {
		return PermissionCommandViewer.Props(PermissionCommandViewerProps{
			Command: props.Request.Target,
			OnClose: func() { setViewingCommand(false) },
		})
	}

	return ui.Box.Style(
		sheet.Panel,
		PermissionHeader.Props(PermissionHeaderProps{
			Request: props.Request,
			Step:    step,
			Total:   len(uncovered),
		}),
		kx.If(coveredCount > 0, func() kx.Node {
			return ui.Box.Style(
				sheet.Row,
				components.Badge.Props(components.BadgeProps{
					Icon:  "✓",
					Label: fmt.Sprintf("%d already allowed", coveredCount),
					Tone:  components.ToneSuccess,
				}),
			)
		}),
		PermissionPartHighlight.Props(PermissionPartHighlightProps{
			ToolName: props.Request.ToolName,
			Command:  currentPart.Command,
		}),
		kx.If(repeatHint != "", func() kx.Node {
			return ui.Box.Style(sheet.Row, ui.Span.Style(sheet.Hint, kx.Text(repeatHint)))
		}),
		kx.If(reviewReason != "", func() kx.Node {
			return ui.Box.Style(sheet.Row, ui.Span.Style(sheet.Muted, kx.Text(reviewReason)))
		}),
		PermissionUnsandboxedWarning.Props(PermissionUnsandboxedWarningProps{Request: props.Request}),
		trail.Newline(1),
		components.ActionMenu.Props(components.ActionMenuProps{
			Items:           menuItems,
			Selected:        &menuIndex,
			Disabled:        cur.Feedback,
			UnselectedStyle: &sheet.Secondary,
			OnChange: func(idx int) {
				setState.Update(func(s permissionPartsState) permissionPartsState {
					return s.withMenuIndex(idx)
				})
			},
			OnSelect: func(index int, item components.ActionMenuItem) {
				switch item.ID {
				case "allow_once":
					approveCurrent(api.PermissionPartDecision{
						PartID: currentPart.ID,
						Kind:   api.DecisionAllowOnce,
					})
				case "allow_all_once":
					submit(state().finishAllRemainingOnce(uncovered))
				case "accept_edits":
					if props.OnAcceptEdits != nil {
						props.OnAcceptEdits(props.Request)
					}
				case "deny":
					submit(state().finishReject(uncovered))
				default:
					approveCurrent(api.PermissionPartDecision{
						PartID:       currentPart.ID,
						Kind:         api.DecisionAllowSession,
						GrantPattern: patterns[index-1],
						Scope:        state().Scope,
					})
				}
			},
		}),
		kx.If(menuIndex >= 1 && menuIndex <= len(patterns), func() kx.Node {
			return ui.Span.Style(sheet.Inspection,
				kx.Textf("Rule %s: %s", scopeTag, patterns[menuIndex-1]),
			)
		}),
		kx.If(cur.Feedback, func() kx.Node {
			return PermissionFeedback.Props(PermissionFeedbackProps{
				OnSubmit: func(feedback string) {
					submit(api.PermissionDecision{Kind: api.DecisionReject, Feedback: feedback})
				},
				OnCancel: func() {
					setState.Update(func(s permissionPartsState) permissionPartsState {
						return s.withFeedback(false, s.MenuIndex)
					})
				},
			})
		}),
		components.KeyboardHint.Props(components.KeyboardHintProps{
			Bindings: permissionPartsBindings(
				cur.Feedback,
				step > 0,
				canAllowAllOnce,
				len(patterns) > 0,
				props.OnAcceptEdits != nil,
				props.Request.ToolName == "bash",
			),
		}),
	)
})

// PermissionPartHighlightProps defines the properties for displaying the current step's command.
type PermissionPartHighlightProps struct {
	ToolName string
	Command  string
}

// PermissionPartHighlight renders the active uncovered command with step progress.
var PermissionPartHighlight = kx.FC("PermissionPartHighlight", func(props PermissionPartHighlightProps) kx.Node {
	partsSheet := styles.Use(NewPermissionPartsStyles)
	shellFlavor := state.UseWorkspace(state.WorkspaceState.SelectShellFlavor)

	label := "Needs approval: "

	cmdText := compactSingleLine(format.ShortenHomeInText(props.Command), maxPartCommandRunes)

	return ui.Box.Style(
		partsSheet.PartRow,
		ui.Span.Style(partsSheet.PartLabel, kx.Text(label)),
		kx.IfElseFn(props.ToolName == "bash",
			func() kx.Node {
				return components.ShellHighlight.Props(components.ShellHighlightProps{
					Command: cmdText,
					Flavor:  shellFlavor,
					Style:   partsSheet.Shell,
				})
			},
			func() kx.Node {
				return ui.Span.Style(partsSheet.Command, kx.Text(cmdText))
			},
		),
	)
})

// PermissionPartLineProps defines the properties for one read-only command line in a breakdown.
type PermissionPartLineProps struct {
	ToolName string
	Part     api.PermissionPart
}

// PermissionPartLine renders one read-only command of a compound request breakdown.
var PermissionPartLine = kx.FC("PermissionPartLine", func(props PermissionPartLineProps) kx.Node {
	sheet := styles.Use(NewPermissionPartsStyles)
	scheme := theme.UseTheme()
	part := props.Part

	marker := "• "
	markerStyle := sheet.Marker
	commandStyle := sheet.Command
	baseColor := scheme.Color.Text.Primary
	note := ""

	if part.Covered {
		marker = "✓ "
		markerStyle = sheet.Covered
		commandStyle = sheet.CommandDim
		baseColor = scheme.Color.Text.Secondary
		note = "  allowed"
	}

	cmdText := compactSingleLine(format.ShortenHomeInText(part.Command), maxPartCommandRunes)

	return ui.Box.Style(
		sheet.Line,
		ui.Span.Style(markerStyle, kx.Text(marker)),
		kx.IfElseFn(props.ToolName == "bash",
			func() kx.Node {
				return components.ShellHighlight.Props(components.ShellHighlightProps{
					Command: cmdText,
					Style:   sheet.Shell,
					Base:    baseColor,
				})
			},
			func() kx.Node {
				return ui.Span.Style(commandStyle, kx.Text(cmdText))
			},
		),
		kx.If(note != "", func() kx.Node {
			return ui.Span.Style(sheet.Note, kx.Text(note))
		}),
	)
})

type permissionPartsState struct {
	Step       int
	Selections []api.PermissionPartDecision
	MenuIndex  int
	Scope      api.PermissionScope
	Feedback   bool
}

func newPermissionPartsState(count int) permissionPartsState {
	return permissionPartsState{
		Selections: make([]api.PermissionPartDecision, count),
		Scope:      api.ScopeSession,
	}
}

func (s permissionPartsState) advance(choice api.PermissionPartDecision) permissionPartsState {
	selections := slices.Clone(s.Selections)
	selections[s.Step] = choice
	s.Selections = selections
	s.Step++
	s.MenuIndex = 0
	s.Scope = api.ScopeSession

	return s
}

func (s permissionPartsState) goBack() permissionPartsState {
	if s.Step <= 0 {
		return s
	}

	s.Step--
	s.MenuIndex = 0
	s.Scope = api.ScopeSession

	return s
}

func (s permissionPartsState) cycleScope() permissionPartsState {
	s.Scope = nextScope(s.Scope)

	return s
}

func (s permissionPartsState) withMenuIndex(idx int) permissionPartsState {
	s.MenuIndex = idx

	return s
}

func (s permissionPartsState) withFeedback(on bool, menuIdx int) permissionPartsState {
	s.Feedback = on
	s.MenuIndex = menuIdx

	return s
}

func (s permissionPartsState) finishAllow(choice api.PermissionPartDecision) api.PermissionDecision {
	selections := slices.Clone(s.Selections)
	selections[s.Step] = choice

	return api.PermissionDecision{
		Kind:  api.DecisionAllowOnce,
		Parts: selections,
	}
}

func (s permissionPartsState) finishAllRemainingOnce(uncovered []api.PermissionPart) api.PermissionDecision {
	selections := slices.Clone(s.Selections)
	for i := s.Step; i < len(uncovered); i++ {
		selections[i] = api.PermissionPartDecision{
			PartID: uncovered[i].ID,
			Kind:   api.DecisionAllowOnce,
		}
	}

	return api.PermissionDecision{
		Kind:  api.DecisionAllowOnce,
		Parts: selections,
	}
}

func (s permissionPartsState) finishReject(uncovered []api.PermissionPart) api.PermissionDecision {
	parts := make([]api.PermissionPartDecision, 0, s.Step+1)
	parts = append(parts, s.Selections[:s.Step]...)
	parts = append(parts, api.PermissionPartDecision{
		PartID: uncovered[s.Step].ID,
		Kind:   api.DecisionReject,
	})

	return api.PermissionDecision{
		Kind:  api.DecisionReject,
		Parts: parts,
	}
}

func buildPartMenuItems(
	patterns []string,
	scopeTag string,
	canAllowAllOnce bool,
	acceptEdits bool,
	scopeStyle *style.Style,
) []components.ActionMenuItem {
	items := make([]components.ActionMenuItem, 0, len(patterns)+4)
	items = append(items, components.ActionMenuItem{
		ID:       "allow_once",
		Label:    "Yes, allow once",
		Shortcut: "y",
	})

	for _, pat := range patterns {
		items = append(items, components.ActionMenuItem{
			ID:         "allow_scope:" + pat,
			Label:      "Always allow " + compactSingleLine(pat, 60),
			Badge:      scopeTag,
			BadgeStyle: scopeStyle,
		})
	}

	if canAllowAllOnce {
		items = append(items, components.ActionMenuItem{
			ID:       "allow_all_once",
			Label:    "Yes, allow all remaining once",
			Shortcut: "Y",
		})
	}

	if acceptEdits {
		items = append(items, components.ActionMenuItem{
			ID:       "accept_edits",
			Label:    "Yes, and switch to accept_edits",
			Shortcut: "e",
		})
	}

	items = append(items, components.ActionMenuItem{
		ID:       "deny",
		Label:    "No, deny",
		Shortcut: "n",
	})

	return items
}

func permissionPartsBindings(
	feedback bool,
	canGoBack bool,
	canAllowAllOnce bool,
	hasPatterns bool,
	acceptEdits bool,
	hasCommandPreview bool,
) []components.KeyBinding {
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

	if canAllowAllOnce {
		bindings = append(bindings, components.KeyBinding{Key: "Y", Label: "Allow all once"})
	}

	if canGoBack {
		bindings = append(bindings, components.KeyBinding{Key: "esc", Label: "Back"})
	}

	bindings = append(bindings, components.KeyBinding{Key: "r", Label: "Feedback"})

	if acceptEdits {
		bindings = append(bindings, components.KeyBinding{Key: "e", Label: "Accept edits"})
	}

	return bindings
}

// uncoveredParts returns the commands of req that still need a decision.
func uncoveredParts(req api.PermissionRequest) []api.PermissionPart {
	var parts []api.PermissionPart

	for _, part := range req.Parts {
		if !part.Covered {
			parts = append(parts, part)
		}
	}

	return parts
}

func coveredPartCount(parts []api.PermissionPart) int {
	count := 0

	for _, part := range parts {
		if part.Covered {
			count++
		}
	}

	return count
}

func nextScope(current api.PermissionScope) api.PermissionScope {
	switch current {
	case api.ScopeSession:
		return api.ScopeProject
	case api.ScopeProject:
		return api.ScopeGlobal
	default:
		return api.ScopeSession
	}
}
