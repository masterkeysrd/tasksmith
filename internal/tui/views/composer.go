package components

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/kite/core/dom"
	"github.com/masterkeysrd/kite/core/event"
	"github.com/masterkeysrd/kite/core/geom"
	"github.com/masterkeysrd/kite/kites"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/element"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/kite/trail"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/tui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

type ComposerFrameStyles struct {
	Normal  style.Style
	History style.Style
	Rule    style.Style
}

type ComposerStyles struct {
	Focused           ComposerFrameStyles
	Unfocused         ComposerFrameStyles
	Disabled          ComposerFrameStyles
	Outer             style.Style
	Hidden            style.Style
	Prompt            style.Style
	BashPrompt        style.Style
	Input             style.Style
	Pill              style.Style
	PillTitle         style.Style
	Pills             style.Style
	RuleRow           style.Style
	AutocompleteAbove style.Style
}

func NewComposerStyles(s *theme.Scheme) ComposerStyles {
	c := styles.NewCommon(s)
	outer := c.Column.
		Display(style.DisplayFlex).
		Width(style.Pct(100))
	prompt := style.S().
		Bold(true).
		Margin(0, 1, 0, 0)
	base := c.Row.
		Display(style.DisplayFlex).
		Width(style.Pct(100)).
		AlignItems(style.AlignStart)
	frame := func(col color.Color) ComposerFrameStyles {
		border := style.SingleBorder().
			Top(true).
			Left(false).
			Right(false).
			Color(col)

		return ComposerFrameStyles{
			Normal:  base.Border(border.Bottom(true)),
			History: base.Border(border.Bottom(false)),
			Rule: style.S().
				Foreground(col).
				WhiteSpace(style.WhiteSpacePre),
		}
	}

	return ComposerStyles{
		Focused:    frame(s.Color.Border.Focus),
		Unfocused:  frame(s.Color.Text.Primary),
		Disabled:   frame(s.Color.Border.Default),
		Outer:      outer,
		Hidden:     outer.Display(style.DisplayNone),
		Prompt:     prompt.Foreground(s.Color.Icon.Primary),
		BashPrompt: prompt.Foreground(s.Color.Mode.Bash),
		Input: style.S().
			Flex(1).
			Width(style.Pct(100)).
			Height(style.Content).
			MinHeight(style.Cells(1)).
			Scrollbar(style.Scrollbar{Y: style.Some(false)}),
		Pill: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			AlignItems(style.AlignCenter).
			Background(s.Color.Surface.Elevated).
			PaddingHorizontal(1).
			Gap(1),
		PillTitle: c.Title,
		Pills: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			FlexWrap(style.FlexWrapOn).
			Gap(1).
			MarginTop(0),
		RuleRow: style.S().Width(style.Pct(100)),
		AutocompleteAbove: style.S().
			Width(style.Pct(100)).
			PaddingTop(1),
	}
}

// ComposerFocus shares the active composer input ref and a transient focus-hold
// flag so non-focusable transcript chrome can keep the composer border focused
// during plain clicks without blocking native text selection drags.
type ComposerFocus struct {
	Ref  kx.Ref[dom.Element]
	Hold *kites.Store[bool]
}

// ComposerFocusRefCtx supplies [ComposerFocus] from the app shell to transcript
// chrome components.
var ComposerFocusRefCtx = kx.CreateContext[ComposerFocus](ComposerFocus{})

func useKeepComposerFocus(
	disabled bool,
) (func(*event.MouseEvent), func(*event.MouseEvent), func(*event.MouseEvent)) {
	target := kx.UseContext(ComposerFocusRefCtx)
	appStore := state.AppCtx.Store()
	doc := ui.UseDocument()
	clipRef := kx.UseRef[term.Clipboard](nil)
	clipRef.Current = ui.UseClipboard()
	host := kx.UseHostResolver()
	downPos := kx.UseRef(geom.Point{})
	downActive := kx.UseRef(false)

	setHold := func(v bool) {
		if target.Hold != nil {
			target.Hold.Set(func(bool) bool { return v })
		}
	}

	onDown := func(ev *event.MouseEvent) {
		if ev.Button == event.ButtonLeft {
			downPos.Current = ev.Screen
			downActive.Current = true

			if !disabled {
				setHold(true)
			}
		}
	}

	onMove := func(ev *event.MouseEvent) {
		if downActive.Current && ev.Screen != downPos.Current {
			setHold(false)
		}
	}

	onUp := func(ev *event.MouseEvent) {
		if !downActive.Current || ev.Button != event.ButtonLeft {
			return
		}

		downActive.Current = false

		if ev.Screen != downPos.Current {
			setHold(false)

			postMacroTask(host, func() {
				if !appStore.Get().CopyOnSelect || clipRef.Current == nil {
					return
				}

				d := doc()
				if d == nil {
					return
				}

				sel := d.Selection()
				if sel == nil || sel.IsCollapsed() {
					return
				}

				text := sel.String()
				if text == "" {
					return
				}

				clipRef.Current.WriteText(text)
				appStore.Update(kites.Bind((*state.AppState).SetCopyNotice, FormatCopyNotice(text)))
			})

			return
		}

		if disabled {
			setHold(false)
			return
		}

		postMacroTask(host, func() {
			defer setHold(false)

			if disabled || target.Ref == nil || target.Ref.Current == nil {
				return
			}

			if doc := target.Ref.Current.OwnerDocument(); doc != nil {
				if sel := doc.Selection(); sel != nil && !sel.IsCollapsed() {
					return
				}
			}

			if txa, ok := target.Ref.Current.(*element.TextAreaElement); ok {
				if txa.IsDisabled() {
					return
				}

				txa.Focus()
				txa.UpdateSelectionRange()

				return
			}

			target.Ref.Current.Focus()
		})
	}

	return onDown, onMove, onUp
}

// ComposerProps defines the properties for the Composer functional component.
type ComposerProps struct {
	InputRef          kx.Ref[dom.Element]
	Disabled          bool
	OnSubmit          func(text string, attachments []api.Attachment)
	OnCycleMode       func()
	OnCancel          func()
	OnRecallQueued    func()
	Autocomplete      *autocomplete.Engine
	CompletionViews   map[string]uicomponents.AutocompleteView
	AutocompleteAbove bool
}

// Composer is a trail functional component managing multi-line user prompt drafting,
// autocomplete, prompt history navigation, and mode cycling.
var Composer = kx.FC("Composer", func(props ComposerProps) kx.Node {
	st := controller.Use()
	hide := state.UseHideComposer()
	ctrlCPending := state.UseApp(state.AppState.IsCtrlCPending)
	recalledDraft := state.UseApp(state.AppState.SelectRecalledDraft)
	queueItems := state.UseStream(state.StreamState.SelectQueue)
	sheet := styles.Use(NewComposerStyles)
	winSize := ui.UseViewportSize()
	host := kx.UseHostResolver()
	postMacro := func(fn func()) { postMacroTask(host, fn) }

	draft, setDraft := kx.UseState(DraftEdit{})
	attachments, setAttachments := kx.UseState([]api.Attachment(nil))
	bashMode, setBashMode := kx.UseState(false)
	history := usePromptHistory()
	nextImageNum := kx.UseRef(1)
	attachmentsRef := kx.UseRef[[]api.Attachment](nil)
	ownedMedia := kx.UseRef(make(map[string]string))
	visible := draft().Value

	saved := ""
	if history.Browsing() {
		saved = history.Draft.Text
	}
	kx.UseLayoutEffect(func() {
		for ref, sha := range ownedMedia.Current {
			if !strings.Contains(visible, ref) && !strings.Contains(saved, ref) {
				st.ReleaseClipboardMedia(sha)
				delete(ownedMedia.Current, ref)
			}
		}
		current := attachments()

		missing := func(att api.Attachment) bool {
			return att.Kind == api.AttachmentMedia && !strings.Contains(visible, att.Ref)
		}
		if slices.ContainsFunc(current, missing) {
			setAttachments(slices.DeleteFunc(slices.Clone(current), missing))
		}
	}, st, visible, saved)
	kx.UseEffectCleanup(func() func() {
		return func() {
			for ref, sha := range ownedMedia.Current {
				st.ReleaseClipboardMedia(sha)
				delete(ownedMedia.Current, ref)
			}
		}
	}, st)
	attachmentsRef.Current = attachments()

	disabled := props.Disabled || hide
	browsing := history.Browsing()
	auto := uicomponents.UseAutocomplete(uicomponents.AutocompleteOptions{
		Engine:   props.Autocomplete,
		Value:    draft().Value,
		Cursor:   draft().Cursor,
		Disabled: disabled || bashMode() || browsing,
	})

	composerFocus := kx.UseContext(ComposerFocusRefCtx)
	localHold, _ := kx.UseStateFunc(func() *kites.Store[bool] {
		return kites.Create(false)
	})

	holdStore := localHold()
	if composerFocus.Hold != nil {
		holdStore = composerFocus.Hold
	}
	holdFocus := kites.Use(holdStore, func(v bool) bool { return v })

	localRef := kx.UseRef[dom.Element](nil)

	inputRef := props.InputRef
	if inputRef == nil {
		inputRef = localRef
	}
	focused := trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  !disabled,
	})

	kx.UseEffect(func() {
		if inputRef.Current != nil {
			if !disabled {
				inputRef.Current.Focus()
			} else {
				inputRef.Current.Blur()
			}
		}
	}, disabled)

	recordCandidate := func(idx int) []api.Attachment {
		currentAtts := attachments()
		if idx < 0 || idx >= len(auto.Result.Candidates) {
			return currentAtts
		}

		newAtt, ok := candidateAttachment(auto.Result.Candidates[idx])
		if !ok {
			return currentAtts
		}

		next := slices.Clone(currentAtts)
		if attIdx := slices.IndexFunc(next, func(a api.Attachment) bool { return a.Ref == newAtt.Ref }); attIdx >= 0 {
			next[attIdx] = newAtt
		} else {
			next = append(next, newAtt)
		}
		setAttachments(next)

		return next
	}

	readDraft := func() DraftEdit {
		if input, ok := inputRef.Current.(*element.TextAreaElement); ok {
			return DraftEdit{Value: input.TextContent(), Cursor: input.Buffer().ByteOffset()}
		}

		return draft()
	}
	navValue := kx.UseRef("")
	syncDraft := func() {
		next := readDraft()
		if history.Browsing() && next.Value != navValue.Current {
			history.Exit(HistoryEntry{Text: next.Value, Attachments: slices.Clone(attachments())})
		}

		if next != draft() {
			setDraft(next)
		}
	}
	replaceDraft := func(next DraftEdit) {
		navValue.Current = next.Value
		if input, ok := inputRef.Current.(*element.TextAreaElement); ok {
			input.SetValue(next.Value)
			input.SetSelectionRange(next.Cursor, next.Cursor)
		}
		setDraft(next)
	}
	// recall renders a history entry, entering or leaving bash mode to match
	// the entry's "!" prefix. The hint follows via the browsing effect.
	recall := func(entry HistoryEntry) {
		setAttachments(slices.Clone(entry.Attachments))

		value := entry.Text
		if strings.HasPrefix(value, "!") {
			if !bashMode() {
				setBashMode(true)
			}
			stripped := strings.TrimPrefix(value, "!")
			replaceDraft(DraftEdit{Value: stripped, Cursor: len(stripped)})

			return
		}

		if bashMode() {
			setBashMode(false)
		}
		replaceDraft(DraftEdit{Value: value, Cursor: len(value)})
	}

	// First Ctrl+C clears the current input
	kx.UseLayoutEffect(func() {
		if ctrlCPending {
			replaceDraft(DraftEdit{})
			setAttachments(nil)

			if bashMode() {
				setBashMode(false)
				st.App.Update(kites.Bind((*state.AppState).SetHint, state.DefaultHint))
			}

			if history.Browsing() {
				history.Exit(HistoryEntry{})
			}
		}
	}, st, ctrlCPending)

	// Load recalled queued items (via Up arrow) into the composer.
	kx.UseLayoutEffect(func() {
		if recalledDraft == nil {
			return
		}

		if history.Browsing() {
			history.Exit(HistoryEntry{})
		}

		recall(HistoryEntry{
			Text:        recalledDraft.Text,
			Attachments: recalledDraft.Attachments,
		})
		st.App.Update(kites.Bind((*state.AppState).ClearRecalledDraft, recalledDraft.Seq))
	}, st, recalledDraft)

	// Entering history browsing shows the history hint; leaving it restores
	// the default hint unless another mode (bash) owns it. Bash mode keeps
	// its own hint even while browsing. The first run is skipped so mounting
	// never overwrites a slot view's hint.
	wasBrowsing := kx.UseRef(false)
	kx.UseEffect(func() {
		prev := wasBrowsing.Current

		wasBrowsing.Current = browsing
		switch {
		case bashMode():
			st.App.Update(kites.Bind((*state.AppState).SetHint, BashModeHint))
		case browsing:
			st.App.Update(kites.Bind((*state.AppState).SetHint, HistoryModeHint))
		case prev:
			st.App.Update(kites.Bind((*state.AppState).SetHint, state.DefaultHint))
		}
	}, st, browsing, bashMode())

	handleKeyDown := func(ke *event.KeyEvent) {
		if disabled {
			return
		}
		postMacro(syncDraft)
		current := readDraft()
		isCurrent := current.Value == auto.Result.Input && current.Cursor == auto.Result.Cursor

		if !bashMode() && current.Value == "" && (ke.Text == "!" || ke.MatchString("!")) {
			ke.PreventDefault()
			ke.StopPropagation()
			setBashMode(true)
			st.App.Update(kites.Bind((*state.AppState).SetHint, BashModeHint))

			return
		}

		switch {
		case ke.MatchString("ctrl+y"):
			waiting := st.Session.Get().WaitingSubagents()
			if len(waiting) > 0 && len(waiting[0].PendingPermissions) > 0 {
				ke.PreventDefault()
				ke.StopPropagation()
				st.DecideSubagentPermission(
					waiting[0].ID,
					waiting[0].PendingPermissions[0],
					api.PermissionDecision{Kind: api.DecisionAllowOnce},
				)

				return
			}

		case ke.MatchString("ctrl+g"):
			waiting := st.Session.Get().WaitingSubagents()
			if len(waiting) > 0 {
				ke.PreventDefault()
				ke.StopPropagation()
				st.OpenSubagent(waiting[0].ID)

				return
			}

		case ke.MatchString("shift+tab"):
			ke.PreventDefault()
			ke.StopPropagation()

			if props.OnCycleMode != nil {
				props.OnCycleMode()
			} else {
				st.CycleMode()
			}

		case ke.MatchString("esc", "escape"):
			ke.PreventDefault()
			ke.StopPropagation()

			if bashMode() {
				setBashMode(false)
				st.App.Update(kites.Bind((*state.AppState).SetHint, state.DefaultHint))

				return
			}

			if browsing {
				recall(history.Cancel())
				return
			}

			if auto.Dismiss() {
				return
			}

			if props.OnCancel != nil {
				props.OnCancel()
			}

		case ke.MatchString("backspace"):
			if bashMode() && current.Value == "" {
				ke.PreventDefault()
				ke.StopPropagation()
				setBashMode(false)
				st.App.Update(kites.Bind((*state.AppState).SetHint, state.DefaultHint))

				return
			}

		case ke.MatchString("tab"):
			if isCurrent && auto.IsOpen {
				ke.PreventDefault()
				ke.StopPropagation()

				if !auto.IsLoading && auto.Error == nil && len(auto.Result.Candidates) > 0 {
					candIdx := auto.Selected
					if edit, err := auto.Accept(); err == nil {
						recordCandidate(candIdx)
						replaceDraft(edit)
					}
				}
			}

		case ke.MatchString("up", "ctrl+p"):
			if !browsing && isCurrent && auto.Up() {
				ke.PreventDefault()
				ke.StopPropagation()

				return
			}

			if txa, ok := inputRef.Current.(*element.TextAreaElement); ok {
				if txa.CaretPosition().Y > 0 {
					return
				}
			}
			ke.PreventDefault()
			ke.StopPropagation()

			if !browsing &&
				!bashMode() &&
				current.Value == "" &&
				len(attachments()) == 0 &&
				hasVisibleQueuedItems(queueItems) {
				recallQueued := props.OnRecallQueued
				if recallQueued == nil {
					recallQueued = st.RecallQueuedItems
				}

				recallQueued()

				return
			}

			valToPass := current.Value
			if bashMode() && current.Value != "" {
				valToPass = "!" + current.Value
			}

			entryToPass := HistoryEntry{
				Text:        valToPass,
				Attachments: slices.Clone(attachments()),
			}
			if prevEntry, ok := history.Up(entryToPass); ok {
				recall(prevEntry)
			}

		case ke.MatchString("down", "ctrl+n"):
			if !browsing && isCurrent && auto.Down() {
				ke.PreventDefault()
				ke.StopPropagation()

				return
			}

			if txa, ok := inputRef.Current.(*element.TextAreaElement); ok {
				lineCount := strings.Count(txa.TextContent(), "\n") + 1
				if int(txa.CaretPosition().Y) < lineCount-1 {
					return
				}
			}
			ke.PreventDefault()
			ke.StopPropagation()

			if nextEntry, ok := history.Down(); ok {
				recall(nextEntry)
			}

		case ke.MatchString("shift+enter", "alt+enter"):
			ke.PreventDefault()
			ke.StopPropagation()

			start, end := current.Cursor, current.Cursor
			if input, ok := inputRef.Current.(*element.TextAreaElement); ok && input.SelectedText() != "" {
				start, end = input.SelectionRange()
			}
			replaceDraft(DraftEdit{
				Value:  current.Value[:start] + "\n" + current.Value[end:],
				Cursor: start + 1,
			})

		case ke.MatchString("enter"):
			ke.PreventDefault()
			ke.StopPropagation()

			if bashMode() {
				text := strings.TrimSpace(current.Value)
				replaceDraft(DraftEdit{})
				setAttachments(nil)
				setBashMode(false)
				st.App.Update(kites.Bind((*state.AppState).SetHint, state.DefaultHint))

				if text != "" {
					history.Add(HistoryEntry{Text: "!" + text})

					if props.OnSubmit != nil {
						props.OnSubmit("!"+text, nil)
					}
				}

				return
			}
			activeAtts := attachments()

			if isCurrent && auto.IsOpen && !auto.IsLoading && auto.Error == nil && len(auto.Result.Candidates) > 0 {
				if !selectionMatchesQuery(auto) {
					candIdx := auto.Selected
					if edit, err := auto.Accept(); err == nil {
						recordCandidate(candIdx)
						replaceDraft(edit)
					}

					return
				}
				activeAtts = recordCandidate(auto.Selected)
			}

			text := strings.TrimSpace(current.Value)
			reconciled := mentions.Resolve(text, activeAtts, nil)
			replaceDraft(DraftEdit{})
			setAttachments(nil)

			if text != "" {
				history.Add(HistoryEntry{Text: text, Attachments: reconciled})

				if props.OnSubmit != nil {
					props.OnSubmit(text, reconciled)
				}
			}
		}
	}

	insertDraftText := func(text string) {
		if text == "" {
			return
		}

		normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		live := readDraft()

		start, end := live.Cursor, live.Cursor
		if input, ok := inputRef.Current.(*element.TextAreaElement); ok && input.SelectedText() != "" {
			start, end = input.SelectionRange()
		}

		replaceDraft(DraftEdit{
			Value:  live.Value[:start] + normalized + live.Value[end:],
			Cursor: start + len(normalized),
		})
	}

	attachCandidates := func(candidates []clipboard.ImageCandidate) {
		var valid []clipboard.ImageCandidate

		for _, cand := range candidates {
			if cand.TooLarge > 0 {
				st.AppendNotice(
					fmt.Sprintf(
						"Clipboard image (%s) exceeds the %s limit.",
						format.Bytes(cand.TooLarge),
						format.Bytes(clipboard.MaxImageBytes),
					),
				)

				continue
			}
			valid = append(valid, cand)
		}

		if len(valid) == 0 {
			return
		}

		if modelID, supported := st.Session.Get().ActiveModelSupports("image"); !supported {
			st.AppendNotice(
				fmt.Sprintf("Model %s does not support image input; clipboard image was not attached.", modelID),
			)

			return
		}

		nextAtts := slices.Clone(attachmentsRef.Current)
		var refs strings.Builder

		for _, cand := range valid {
			imgIdx := nextImageNum.Current
			nextImageNum.Current++
			ref := fmt.Sprintf("[Image #%d]", imgIdx)

			displayName := cand.DisplayName
			if displayName == "" {
				displayName = fmt.Sprintf("image-%d%s", imgIdx, clipboard.ExtForImageMIME(cand.MIMEType))
			}

			att, err := st.StageClipboardMedia(ref, cand.Data, cand.MIMEType, displayName)
			if err != nil {
				st.AppendNotice(err.Error())
				continue
			}
			ownedMedia.Current[ref] = att.Target
			nextAtts = append(nextAtts, att)
			refs.WriteString(ref)
			refs.WriteByte(' ')
		}

		if refs.Len() == 0 {
			return
		}

		attachmentsRef.Current = nextAtts
		setAttachments(nextAtts)
		insertDraftText(refs.String())
	}

	handlePaste := func(ce *event.ClipboardEvent) {
		if disabled || bashMode() {
			return
		}

		candidates := clipboard.ResolvePaste(ce)
		if len(candidates) == 0 {
			return
		}

		ce.PreventDefault()
		ce.StopPropagation()
		attachCandidates(candidates)
	}

	frame := sheet.Focused

	switch {
	case disabled:
		frame = sheet.Disabled
	case !focused && !holdFocus:
		frame = sheet.Unfocused
	}

	composerStyle := frame.Normal
	if browsing {
		composerStyle = frame.History
	}

	promptIndicator := ">"
	promptStyle := sheet.Prompt

	if bashMode() {
		promptIndicator = "!"
		promptStyle = sheet.BashPrompt
	}

	outerStyle := sheet.Outer
	if hide {
		outerStyle = sheet.Hidden
	}

	var stagedMediaPills []api.Attachment

	draftVal := draft().Value
	for _, att := range attachments() {
		if att.Kind == api.AttachmentMedia && att.Ref != "" && strings.Contains(draftVal, att.Ref) {
			stagedMediaPills = append(stagedMediaPills, att)
		}
	}

	autocompleteNode := uicomponents.Autocomplete.Props(uicomponents.AutocompleteProps{
		State:    auto,
		Views:    props.CompletionViews,
		Bindings: composerAutocompleteBindings,
		OnSelect: func(index int) {
			if disabled || auto.IsLoading || auto.Error != nil || index < 0 || index >= len(auto.Result.Candidates) {
				return
			}

			if edit, err := auto.AcceptAt(index); err == nil {
				recordCandidate(index)
				replaceDraft(edit)

				if inputRef.Current != nil {
					inputRef.Current.Focus()
				}
			}
		},
		OnHover: func(index int) {
			if !disabled {
				auto.Select(index)
			}
		},
	})

	return ui.Box.Style(
		outerStyle,
		kx.If(props.AutocompleteAbove && auto.IsOpen, func() kx.Node {
			return ui.Box.Style(sheet.AutocompleteAbove, autocompleteNode)
		}),
		ui.Box(
			ui.BoxProps{
				Style: composerStyle,
				OnMouseDown: func(ev *event.MouseEvent) {
					if !disabled && ev.Button == event.ButtonLeft && inputRef.Current != nil {
						ev.PreventDefault()
						inputRef.Current.Focus()
					}
				},
			},
			ui.Span.Style(
				promptStyle, kx.Text(promptIndicator)),
			ui.TextArea(ui.TextAreaProps{
				Ref:               inputRef,
				Value:             draft().Value,
				Disabled:          disabled,
				Style:             sheet.Input,
				OnMouseDown:       func(*event.MouseEvent) { postMacro(syncDraft) },
				OnDrag:            func(*event.DragEvent) { postMacro(syncDraft) },
				OnValueChange:     func(string) { syncDraft() },
				OnSelectionChange: func(*event.SelectionChangeEvent) { syncDraft() },
				OnKeyDownCapture:  handleKeyDown,
				OnPasteCapture:    handlePaste,
			}),
		),
		kx.If(len(stagedMediaPills) > 0, func() kx.Node {
			var pillNodes []kx.Node

			for _, att := range stagedMediaPills {
				label := strings.Trim(att.Ref, "[]")
				if att.Media != nil && att.Media.ByteSize > 0 {
					label = fmt.Sprintf("%s · %s", label, format.Bytes(att.Media.ByteSize))
				}

				name := "image.png"
				if att.Media != nil && att.Media.DisplayName != "" {
					name = att.Media.DisplayName
				}
				pillNodes = append(pillNodes, ui.Box.Style(
					sheet.Pill,
					icon.FileIcon.Props(icon.FileIconProps{Path: name}),
					ui.Span.Style(
						sheet.PillTitle, kx.Text(label)),
				))
			}

			return ui.Box.Style(
				sheet.Pills, pillNodes...)
		}),
		kx.If(browsing, func() kx.Node {
			label := fmt.Sprintf(" history (%d/%d) ", history.HistoryIdx+1, len(history.History))

			width := int(winSize.Width)
			if width <= 0 {
				width = 40
			}
			side := max(1, (width-len(label))/2)
			rule := strings.Repeat("─", side) + label + strings.Repeat("─", side)

			return ui.Box.Style(
				sheet.RuleRow, ui.Span.Style(
					frame.Rule, kx.Text(rule)))
		}),
		kx.If(!props.AutocompleteAbove, func() kx.Node { return autocompleteNode }),
	)
})

// maxHistoryEntries is the maximum number of entries kept in prompt history.
const maxHistoryEntries = 500

// BashModeHint is the status line hint shown when interactive bash mode is active.
const BashModeHint = "activated bash mode · esc to cancel"

// HistoryModeHint is the status line hint shown while browsing prompt history.
const HistoryModeHint = "prompt history · enter to send · esc to cancel"

var composerAutocompleteBindings = []uicomponents.KeyBinding{
	{Key: "↑/↓", Label: "Navigate"},
	{Key: "Ctrl+P/Ctrl+N", Label: "Navigate"},
	{Key: "Tab", Label: "Select"},
	{Key: "Esc", Label: "Dismiss"},
}

// DraftEdit holds the current draft value and cursor offset.
type DraftEdit = uicomponents.AutocompleteEdit

// HistoryEntry holds a prompt's text and its structured attachments.
type HistoryEntry struct {
	Text        string           `json:"text"`
	Attachments []api.Attachment `json:"attachments,omitempty"`
}

// UnmarshalJSON unmarshals either a rich HistoryEntry object or a legacy JSON string.
func (h *HistoryEntry) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		h.Text = s
		h.Attachments = nil

		return nil
	}
	type rawEntry HistoryEntry

	var raw rawEntry
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	*h = HistoryEntry(raw)

	return nil
}

// PromptHistory holds state and operations for traversing input prompt history.
type PromptHistory struct {
	History    []HistoryEntry
	HistoryIdx int
	Draft      HistoryEntry
	Browsing   func() bool
	Up         func(current HistoryEntry) (HistoryEntry, bool)
	Down       func() (HistoryEntry, bool)
	Add        func(entry HistoryEntry)
	Cancel     func() HistoryEntry
	Exit       func(entry HistoryEntry)
}

// usePromptHistory manages input prompt history navigation, draft preservation,
// and disk persistence of submitted prompts.
func usePromptHistory() PromptHistory {
	history, setHistory := kx.UseState([]HistoryEntry(nil))
	historyIdx, setHistoryIdx := kx.UseState(0)
	draft, setDraft := kx.UseState(HistoryEntry{})
	browsing, setBrowsing := kx.UseState(false)

	// Load persisted history from disk on first mount.
	kx.UseLayoutEffect(func() {
		if entries := loadHistoryFromFile(); entries != nil {
			setHistory(entries)
			setHistoryIdx(len(entries))
		}
	})

	up := func(current HistoryEntry) (HistoryEntry, bool) {
		hist := history()
		if len(hist) == 0 {
			return HistoryEntry{}, false
		}

		hIdx := historyIdx()
		if hIdx >= len(hist) {
			setDraft(current)
			newIdx := len(hist) - 1
			setHistoryIdx(newIdx)
			setBrowsing(true)

			return hist[newIdx], true
		} else if hIdx > 0 {
			newIdx := hIdx - 1
			setHistoryIdx(newIdx)
			setBrowsing(true)

			return hist[newIdx], true
		}

		return HistoryEntry{}, false
	}

	down := func() (HistoryEntry, bool) {
		hist := history()
		if len(hist) == 0 {
			return HistoryEntry{}, false
		}

		hIdx := historyIdx()
		if hIdx < len(hist)-1 {
			newIdx := hIdx + 1
			setHistoryIdx(newIdx)
			setBrowsing(true)

			return hist[newIdx], true
		} else if hIdx == len(hist)-1 {
			setHistoryIdx(len(hist))
			setBrowsing(false)

			return draft(), true
		}

		return HistoryEntry{}, false
	}

	add := func(entry HistoryEntry) {
		hist, err := appendHistory(entry)
		if err != nil {
			hist = mergeHistory(history(), entry)
		}
		setHistory(hist)
		setHistoryIdx(len(hist))
		setDraft(HistoryEntry{})
		setBrowsing(false)
	}

	// cancel abandons browsing and restores the pre-navigation draft.
	cancel := func() HistoryEntry {
		restored := draft()
		setHistoryIdx(len(history()))
		setBrowsing(false)

		return restored
	}

	// exit leaves browsing mode after active editing, adopting the edited
	// entry as the new working draft.
	exit := func(entry HistoryEntry) {
		setHistoryIdx(len(history()))
		setDraft(entry)
		setBrowsing(false)
	}

	return PromptHistory{
		History:    history(),
		HistoryIdx: historyIdx(),
		Draft:      draft(),
		Browsing:   browsing,
		Up:         up,
		Down:       down,
		Add:        add,
		Cancel:     cancel,
		Exit:       exit,
	}
}

// loadHistoryFromFile reads persisted prompt history from disk.
// Returns nil on any error (including missing file).
func loadHistoryFromFile() []HistoryEntry {
	path, err := xdg.HistoryFilePath("repl.jsonl")
	if err != nil {
		return nil
	}
	entries, _ := readHistory(path)

	return entries
}

func readHistory(path string) ([]HistoryEntry, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}
	var entries []HistoryEntry

	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		var entry HistoryEntry
		if err := json.Unmarshal([]byte(line), &entry); err == nil {
			entries = append(entries, entry)
		}
	}

	if len(entries) > maxHistoryEntries {
		entries = entries[len(entries)-maxHistoryEntries:]
	}

	return entries, nil
}

func mergeHistory(entries []HistoryEntry, entry HistoryEntry) []HistoryEntry {
	if len(entries) == 0 || entries[len(entries)-1].Text != entry.Text {
		entries = append(entries, entry)
	}

	return entries[max(0, len(entries)-maxHistoryEntries):]
}

func appendHistory(entry HistoryEntry) ([]HistoryEntry, error) {
	path, err := xdg.HistoryFilePath("repl.jsonl")
	if err != nil {
		return nil, err
	}

	lock, err := sys.AcquireLockBlocking(path + ".lock")
	if err != nil {
		return nil, err
	}

	defer func() { _ = sys.ReleaseLock(lock) }()

	entries, err := readHistory(path)
	if err != nil {
		return nil, err
	}

	entries = mergeHistory(entries, entry)

	return entries, persistHistory(entries)
}

// persistHistory writes the given entries to the history file in JSONL format.
// Each entry is encoded as a JSON object on its own line.
func persistHistory(entries []HistoryEntry) error {
	path, err := xdg.HistoryFilePath("repl.jsonl")
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	var data bytes.Buffer

	encoder := json.NewEncoder(&data)
	for _, entry := range entries {
		if err := encoder.Encode(entry); err != nil {
			return err
		}
	}

	return fsutils.WriteFileAtomic(path, data.Bytes(), 0o600)
}

func candidateAttachment(cand autocomplete.Candidate) (api.Attachment, bool) {
	switch data := cand.Data.(type) {
	case api.WorkspaceFile:
		target := data.Path
		if data.IsDir && !strings.HasSuffix(target, "/") {
			target += "/"
		}

		return api.Attachment{
			Kind:   api.AttachmentFile,
			Ref:    "@" + strings.TrimSpace(cand.InsertText),
			Target: target,
		}, true
	case api.Rule:
		return api.Attachment{
			Kind:   api.AttachmentRule,
			Ref:    "@rule:" + data.Name,
			Target: data.Name,
		}, true
	case api.Skill:
		return api.Attachment{
			Kind:   api.AttachmentSkill,
			Ref:    "@skill:" + data.Name,
			Target: data.Name,
		}, true
	default:
		return api.Attachment{}, false
	}
}

func selectionMatchesQuery(auto uicomponents.AutocompleteState) bool {
	candidates := auto.Result.Candidates
	if auto.Selected < 0 || auto.Selected >= len(candidates) || auto.Result.Query == "" {
		return false
	}

	candidate := candidates[auto.Selected]
	if auto.Result.Source == "files" {
		raw, _ := strings.CutPrefix(auto.Result.Query, "file:")

		raw = strings.Trim(raw, "\"'")
		if raw == "" {
			return false
		}

		if wf, ok := candidate.Data.(api.WorkspaceFile); ok {
			if wf.ShortPath != "" && raw == wf.ShortPath {
				return true
			}

			target := wf.Path
			if wf.IsDir && !strings.HasSuffix(target, "/") {
				target += "/"
			}

			if raw == target || raw == wf.Path {
				return true
			}
		}

		return raw == candidate.Value || strings.TrimSuffix(raw, "/") == strings.TrimSuffix(candidate.Value, "/")
	}

	if strings.EqualFold(auto.Result.Query, candidate.Value) {
		return true
	}

	for _, alias := range candidate.Aliases {
		if strings.EqualFold(auto.Result.Query, alias) {
			return true
		}
	}

	return false
}

func hasVisibleQueuedItems(items []api.QueueItem) bool {
	for _, item := range items {
		if item.Kind == api.QueueKindMessage || item.Kind == api.QueueKindCommand {
			return true
		}
	}

	return false
}
