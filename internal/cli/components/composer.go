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
	"syscall"

	"github.com/masterkeysrd/kite/dom"
	"github.com/masterkeysrd/kite/element"
	"github.com/masterkeysrd/kite/event"
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/kite/extras/trail"
	"github.com/masterkeysrd/kite/style"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/ui/autocomplete"
	"github.com/masterkeysrd/tasksmith/internal/ui/clipboard"
	uicomponents "github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
	"github.com/masterkeysrd/tasksmith/internal/ui/styles"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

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

// ComposerProps defines the properties for the Composer functional component.
type ComposerProps struct {
	Disabled        bool
	OnSubmit        func(text string, attachments []api.Attachment)
	OnCycleMode     func()
	OnCancel        func()
	Autocomplete    *autocomplete.Engine
	CompletionViews map[string]uicomponents.AutocompleteView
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
	history, setHistory := kitex.UseState([]HistoryEntry(nil))
	historyIdx, setHistoryIdx := kitex.UseState(0)
	draft, setDraft := kitex.UseState(HistoryEntry{})
	browsing, setBrowsing := kitex.UseState(false)

	// Load persisted history from disk on first mount.
	kitex.UseLayoutEffect(func() {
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

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}

	defer func() { _ = lock.Close() }()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}

	if err != nil {
		return nil, err
	}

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

// Composer is a trail functional component managing multi-line user prompt drafting,
// autocomplete, prompt history navigation, and mode cycling.
func Composer(props ComposerProps) kitex.Node {
	return composerFC.Props(props)
}

var composerFC = kitex.FC("Composer", func(props ComposerProps) kitex.Node {
	st := controller.Use()
	hide := state.UseHideComposer()
	ctrlCPending := state.UseApp(state.AppState.IsCtrlCPending)
	sheet := styles.Use(newComposerStyles)
	winSize := kitex.UseViewportSize()

	draft, setDraft := kitex.UseState(DraftEdit{})
	attachments, setAttachments := kitex.UseState([]api.Attachment(nil))
	bashMode, setBashMode := kitex.UseState(false)
	history := usePromptHistory()
	nextImageNum := kitex.UseRef(1)
	attachmentsRef := kitex.UseRef[[]api.Attachment](nil)
	ownedMedia := kitex.UseRef(make(map[string]string))
	visible := draft().Value

	saved := ""
	if history.Browsing() {
		saved = history.Draft.Text
	}
	kitex.UseLayoutEffect(func() {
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
	kitex.UseEffectCleanup(func() func() {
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

	inputRef := kitex.UseRef[dom.Element](nil)
	trail.UseFocus(inputRef, trail.FocusOptions{
		AutoFocus: true,
		IsActive:  !disabled,
	})

	kitex.UseEffect(func() {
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
	navValue := kitex.UseRef("")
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
		if input, ok := inputRef.Current.(*element.TextAreaElement); ok {
			input.SetValue(next.Value)
			input.SetSelectionRange(next.Cursor, next.Cursor)
		}
		navValue.Current = next.Value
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
	kitex.UseLayoutEffect(func() {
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

	// Entering history browsing shows the history hint; leaving it restores
	// the default hint unless another mode (bash) owns it. Bash mode keeps
	// its own hint even while browsing. The first run is skipped so mounting
	// never overwrites a slot view's hint.
	wasBrowsing := kitex.UseRef(false)
	kitex.UseEffect(func() {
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

	handleKeyDown := func(e event.Event) {
		ke, ok := e.(*event.KeyEvent)
		if !ok || disabled {
			return
		}
		kitex.PostMacro(syncDraft)
		current := readDraft()
		isCurrent := current.Value == auto.Result.Input && current.Cursor == auto.Result.Cursor

		if !bashMode() && current.Value == "" && (ke.Text == "!" || ke.MatchString("!")) {
			e.PreventDefault()
			e.StopPropagation()
			setBashMode(true)
			st.App.Update(kites.Bind((*state.AppState).SetHint, BashModeHint))

			return
		}

		switch {
		case ke.MatchString("ctrl+y"):
			waiting := st.Session.Get().WaitingSubagents()
			if len(waiting) > 0 && len(waiting[0].PendingPermissions) > 0 {
				e.PreventDefault()
				e.StopPropagation()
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
				e.PreventDefault()
				e.StopPropagation()
				st.OpenSubagent(waiting[0].ID)

				return
			}

		case ke.MatchString("shift+tab"):
			e.PreventDefault()
			e.StopPropagation()

			if props.OnCycleMode != nil {
				props.OnCycleMode()
			} else {
				st.CycleMode()
			}

		case ke.MatchString("esc", "escape"):
			e.PreventDefault()
			e.StopPropagation()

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
				e.PreventDefault()
				e.StopPropagation()
				setBashMode(false)
				st.App.Update(kites.Bind((*state.AppState).SetHint, state.DefaultHint))

				return
			}

		case ke.MatchString("tab"):
			if isCurrent && auto.IsOpen {
				e.PreventDefault()
				e.StopPropagation()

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
				e.PreventDefault()
				e.StopPropagation()

				return
			}

			if txa, ok := inputRef.Current.(*element.TextAreaElement); ok {
				if txa.CursorState().Y > 0 {
					return
				}
			}
			e.PreventDefault()
			e.StopPropagation()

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
				e.PreventDefault()
				e.StopPropagation()

				return
			}

			if txa, ok := inputRef.Current.(*element.TextAreaElement); ok {
				lineCount := strings.Count(txa.TextContent(), "\n") + 1
				if txa.CursorState().Y < lineCount-1 {
					return
				}
			}
			e.PreventDefault()
			e.StopPropagation()

			if nextEntry, ok := history.Down(); ok {
				recall(nextEntry)
			}

		case ke.MatchString("shift+enter", "alt+enter"):
			e.PreventDefault()
			e.StopPropagation()

			start, end := current.Cursor, current.Cursor
			if input, ok := inputRef.Current.(*element.TextAreaElement); ok && input.SelectedText() != "" {
				start, end = input.SelectionRange()
			}
			replaceDraft(DraftEdit{
				Value:  current.Value[:start] + "\n" + current.Value[end:],
				Cursor: start + 1,
			})

		case ke.MatchString("enter"):
			e.PreventDefault()
			e.StopPropagation()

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

	handlePaste := func(e event.Event) {
		ce, ok := e.(*event.ClipboardEvent)
		if !ok || disabled || bashMode() || len(ce.Items) == 0 {
			return
		}

		candidates := clipboard.ResolvePastedImages(ce.Items, ce.Text())
		if len(candidates) == 0 {
			return
		}
		e.PreventDefault()
		e.StopPropagation()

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

		live := readDraft()

		start, end := live.Cursor, live.Cursor
		if input, ok := inputRef.Current.(*element.TextAreaElement); ok && input.SelectedText() != "" {
			start, end = input.SelectionRange()
		}
		insert := refs.String()
		replaceDraft(DraftEdit{
			Value:  live.Value[:start] + insert + live.Value[end:],
			Cursor: start + len(insert),
		})
	}

	keyHandler := kitex.UseRef[event.Listener](nil)
	keyHandler.Current = handleKeyDown
	pasteHandler := kitex.UseRef[event.Listener](nil)
	pasteHandler.Current = handlePaste
	kitex.UseEffectCleanup(func() func() {
		if input := inputRef.Current; input != nil {
			selection := input.AddEventListener(event.EventSelectionChange, func(event.Event) { syncDraft() })
			keys := input.AddEventListener(
				event.EventKeyDown,
				func(e event.Event) { keyHandler.Current(e) },
				event.Capture(),
			)
			paste := input.AddEventListener(
				event.EventPaste,
				func(e event.Event) { pasteHandler.Current(e) },
				event.Capture(),
			)
			mouse := input.AddEventListener(event.EventMouseDown, func(event.Event) { kitex.PostMacro(syncDraft) })
			drag := input.AddEventListener(event.EventDrag, func(event.Event) { kitex.PostMacro(syncDraft) })

			return func() {
				selection.Cancel()
				keys.Cancel()
				paste.Cancel()
				mouse.Cancel()
				drag.Cancel()
			}
		}

		return nil
	})

	frame := sheet.focused
	if disabled {
		frame = sheet.disabled
	}

	composerStyle := frame.normal
	if browsing {
		composerStyle = frame.history
	}

	promptIndicator := ">"
	promptStyle := sheet.prompt

	if bashMode() {
		promptIndicator = "!"
		promptStyle = sheet.bashPrompt
	}

	outerStyle := sheet.outer
	if hide {
		outerStyle = sheet.hidden
	}

	var stagedMediaPills []api.Attachment

	draftVal := draft().Value
	for _, att := range attachments() {
		if att.Kind == api.AttachmentMedia && att.Ref != "" && strings.Contains(draftVal, att.Ref) {
			stagedMediaPills = append(stagedMediaPills, att)
		}
	}

	return kitex.Box.Style(
		outerStyle,
		kitex.Box.Style(
			composerStyle,
			kitex.Span.Style(
				promptStyle, kitex.Text(promptIndicator)),
			kitex.TextArea(kitex.TextAreaProps{
				Ref:           inputRef,
				Value:         draft().Value,
				Disabled:      disabled,
				Style:         sheet.input,
				OnValueChange: func(string) { syncDraft() },
			}),
		),
		kitex.If(len(stagedMediaPills) > 0, func() kitex.Node {
			var pillNodes []kitex.Node

			for _, att := range stagedMediaPills {
				label := strings.Trim(att.Ref, "[]")
				if att.Media != nil && att.Media.ByteSize > 0 {
					label = fmt.Sprintf("%s · %s", label, format.Bytes(att.Media.ByteSize))
				}

				name := "image.png"
				if att.Media != nil && att.Media.DisplayName != "" {
					name = att.Media.DisplayName
				}
				pillNodes = append(pillNodes, kitex.Box.Style(
					sheet.pill,
					icon.FileIcon(icon.FileIconProps{Path: name}),
					kitex.Span.Style(
						sheet.pillTitle, kitex.Text(label)),
				))
			}

			return kitex.Box.Style(
				sheet.pills, pillNodes...)
		}),
		kitex.If(browsing, func() kitex.Node {
			label := fmt.Sprintf(" history (%d/%d) ", history.HistoryIdx+1, len(history.History))

			width := winSize.Width
			if width <= 0 {
				width = 40
			}
			side := max(1, (width-len(label))/2)
			rule := strings.Repeat("─", side) + label + strings.Repeat("─", side)

			return kitex.Box.Style(
				sheet.ruleRow, kitex.Span.Style(
					frame.rule, kitex.Text(rule)))
		}),
		uicomponents.Autocomplete(uicomponents.AutocompleteProps{
			State:    auto,
			Views:    props.CompletionViews,
			Bindings: composerAutocompleteBindings,
		}),
	)
})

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

type composerFrame struct {
	normal  style.Style
	history style.Style
	rule    style.Style
}

type composerStyles struct {
	focused    composerFrame
	disabled   composerFrame
	outer      style.Style
	hidden     style.Style
	prompt     style.Style
	bashPrompt style.Style
	input      style.Style
	pill       style.Style
	pillTitle  style.Style
	pills      style.Style
	ruleRow    style.Style
}

func newComposerStyles(s *theme.Scheme) composerStyles {
	c := styles.NewCommon(s)
	outer := c.Column.
		Display(style.DisplayFlex).
		Width(style.Percent(100))
	prompt := style.S().
		Bold(true).
		Margin(0, 1, 0, 0)
	base := c.Row.
		Display(style.DisplayFlex).
		Width(style.Percent(100)).
		AlignItems(style.AlignStart)
	frame := func(col color.Color) composerFrame {
		border := style.SingleBorder().
			Top(true).
			Left(false).
			Right(false).
			Color(col)

		return composerFrame{
			normal:  base.Border(border.Bottom(true)),
			history: base.Border(border.Bottom(false)),
			rule: style.S().
				Foreground(col).
				WhiteSpace(style.WhiteSpacePre),
		}
	}

	return composerStyles{
		focused:    frame(s.Color.Border.Focus),
		disabled:   frame(s.Color.Border.Default),
		outer:      outer,
		hidden:     outer.Display(style.DisplayNone),
		prompt:     prompt.Foreground(s.Color.Icon.Primary),
		bashPrompt: prompt.Foreground(s.Color.Mode.Bash),
		input: style.S().
			Flex(1).
			Width(style.Percent(100)).
			Height(style.Content).
			MinHeight(style.Cells(1)).
			Scrollbar(style.Scrollbar{Y: style.Some(false)}),
		pill: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			AlignItems(style.AlignCenter).
			Background(s.Color.Surface.Elevated).
			PaddingHorizontal(1).
			Gap(1),
		pillTitle: c.Title,
		pills: style.S().
			Display(style.DisplayFlex).
			FlexDirection(style.FlexRow).
			FlexWrap(style.FlexWrapOn).
			Gap(1).
			MarginTop(0),
		ruleRow: style.S().Width(style.Percent(100)),
	}
}
