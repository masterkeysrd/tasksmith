package store

import (
	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

// TranscriptKind identifies the kind of item in the transcript scrollback.
type TranscriptKind string

const (
	TranscriptKindHeader       TranscriptKind = "header"
	TranscriptKindTimeline     TranscriptKind = "timeline"
	TranscriptKindNotice       TranscriptKind = "notice"
	TranscriptKindError        TranscriptKind = "error"
	TranscriptKindCommand      TranscriptKind = "command"
	TranscriptKindMessage      TranscriptKind = "message"
	TranscriptKindContextUsage TranscriptKind = "context_usage"
)

// ContextUsageData holds the data for the /context usage view.
type ContextUsageData struct {
	ModelName string
	Context   api.ContextState
}

// HeaderData holds the data for the startup banner.
type HeaderData struct {
	Version      string
	Model        string
	Thinking     string
	Workspace    string
	Branch       string
	SandboxMode  api.SandboxMode
	IsRestricted bool
	Warnings     []string
}

type NoticeSeverity string

const NoticeSeverityWarning NoticeSeverity = "warning"

// NoticeData holds a local informational notice.
type NoticeData struct {
	Text     string
	Severity NoticeSeverity
}

// ErrorData holds a local or turn error message.
type ErrorData struct {
	Title   string
	Message string
}

// CommandData holds the output of a local slash command.
type CommandData struct {
	Command string
	Output  string
}

// TranscriptItem represents a single finalized item in the transcript scrollback.
type TranscriptItem struct {
	ID   string
	Kind TranscriptKind
	Data any
}

// TranscriptState holds the current transcript epoch, frozen status, and finalized items.
type TranscriptState struct {
	Epoch  int
	Frozen bool
	Items  *[]TranscriptItem
}

// CurrentHeaderData returns a snapshot of HeaderData combining AppState metadata
// with the active session's ModelLabel and Thinking effort.
func (s *Store) CurrentHeaderData() HeaderData {
	appState := s.GetApp()
	sess := s.GetSession()

	var warnings []string
	if appState.SandboxWarnings != nil {
		warnings = make([]string, len(*appState.SandboxWarnings))
		copy(warnings, *appState.SandboxWarnings)
	}

	return HeaderData{
		Version:      appState.Version,
		Workspace:    appState.Workspace,
		IsRestricted: appState.IsRestricted,
		Branch:       appState.Branch,
		Model:        sess.ModelLabels().Full,
		Thinking:     sess.Thinking,
		SandboxMode:  sess.SandboxMode,
		Warnings:     warnings,
	}
}

type headerAppMeta struct {
	version   string
	workspace string
	branch    string
	warnings  *[]string
}

type headerSessionMeta struct {
	model       string
	thinking    string
	sandboxMode api.SandboxMode
}

// UseHeaderData returns reactive HeaderData subscribed to changes in AppState metadata,
// ModelLabel, Thinking effort, and the session's sandbox backend.
func UseHeaderData() HeaderData {
	appMeta := UseApp(func(s AppState) headerAppMeta {
		return headerAppMeta{
			version:   s.Version,
			workspace: s.Workspace,
			branch:    s.Branch,
			warnings:  s.SandboxWarnings,
		}
	})
	sessionInfo := UseSession(func(s SessionState) headerSessionMeta {
		return headerSessionMeta{
			model:       s.ModelLabels().Full,
			thinking:    s.Thinking,
			sandboxMode: s.SandboxMode,
		}
	})

	var warnings []string
	if appMeta.warnings != nil {
		warnings = make([]string, len(*appMeta.warnings))
		copy(warnings, *appMeta.warnings)
	}

	return HeaderData{
		Version:      appMeta.version,
		Workspace:    appMeta.workspace,
		IsRestricted: UseApp(func(s AppState) bool { return s.IsRestricted }),
		Branch:       appMeta.branch,
		Model:        sessionInfo.model,
		Thinking:     sessionInfo.thinking,
		SandboxMode:  sessionInfo.sandboxMode,
		Warnings:     warnings,
	}
}

// UseTranscript subscribes a component to a comparable slice of TranscriptState.
func UseTranscript[U comparable](selector func(TranscriptState) U) U {
	s := Use()
	return kites.Use(s.transcript, selector)
}

// GetTranscript returns the current TranscriptState snapshot.
func (s *Store) GetTranscript() TranscriptState {
	return s.transcript.Get()
}

// AppendTranscript appends items to the transcript. It allocates a new
// slice copy so Items gets a new pointer for kites.Use. If an incoming item has
// an ID != "" that already exists in Items, it is skipped to avoid duplicates within
// the current epoch. In frozen mode, if the transcript is currently empty and the
// first item being appended is not a Header, a snapshot HeaderItem is prepended.
// In draft mode (!Frozen), items are simply appended without a Header item.
func (s *Store) AppendTranscript(items ...TranscriptItem) {
	if len(items) == 0 {
		return
	}
	s.transcript.Set(func(state TranscriptState) TranscriptState {
		var current []TranscriptItem
		if state.Items != nil {
			current = make([]TranscriptItem, len(*state.Items), len(*state.Items)+len(items)+1)
			copy(current, *state.Items)
		} else {
			current = make([]TranscriptItem, 0, len(items)+1)
		}

		if state.Frozen && len(current) == 0 && len(items) > 0 && items[0].Kind != TranscriptKindHeader {
			current = append(current, TranscriptItem{
				ID:   "header",
				Kind: TranscriptKindHeader,
				Data: s.CurrentHeaderData(),
			})
		}

		seen := make(map[string]struct{}, len(current)+len(items))
		for _, existing := range current {
			seen[existing.ID] = struct{}{}
		}

		for _, item := range items {
			if item.ID != "" {
				if _, duplicate := seen[item.ID]; duplicate {
					continue
				}
				seen[item.ID] = struct{}{}
			}
			current = append(current, item)
		}

		var itemsPtr *[]TranscriptItem
		if len(current) > 0 {
			itemsPtr = &current
		}

		return TranscriptState{
			Epoch:  state.Epoch,
			Frozen: state.Frozen,
			Items:  itemsPtr,
		}
	})
}

// FreezeTranscript transitions the transcript from live draft mode to frozen static scrollback.
// If items does not already start with a Header item, one is prepended with CurrentHeaderData().
func (s *Store) FreezeTranscript() {
	s.transcript.Set(func(state TranscriptState) TranscriptState {
		if state.Frozen {
			return state
		}

		var current []TranscriptItem
		if state.Items != nil {
			current = make([]TranscriptItem, len(*state.Items))
			copy(current, *state.Items)
		}

		hasHeader := len(current) > 0 && current[0].Kind == TranscriptKindHeader
		if !hasHeader {
			hdr := TranscriptItem{
				ID:   "header",
				Kind: TranscriptKindHeader,
				Data: s.CurrentHeaderData(),
			}
			current = append([]TranscriptItem{hdr}, current...)
		}

		var itemsPtr *[]TranscriptItem
		if len(current) > 0 {
			itemsPtr = &current
		}

		return TranscriptState{
			Epoch:  state.Epoch,
			Frozen: true,
			Items:  itemsPtr,
		}
	})
}

// ResetToDraft resets the transcript back to draft mode.
// If the transcript was frozen, Epoch is incremented to clear terminal scrollback.
// If it was not frozen (draft), Epoch is preserved and items are simply cleared.
func (s *Store) ResetToDraft() {
	s.transcript.Set(func(state TranscriptState) TranscriptState {
		epoch := state.Epoch
		if state.Frozen {
			epoch++
		}

		return TranscriptState{
			Epoch:  epoch,
			Frozen: false,
			Items:  nil,
		}
	})
}

// ResetForSessionSwitch prepares the transcript for a loaded or resumed session.
// It snapshots the Header and enters Frozen mode. If previously frozen, it increments Epoch.
func (s *Store) ResetForSessionSwitch() {
	hdr := TranscriptItem{
		ID:   "header",
		Kind: TranscriptKindHeader,
		Data: s.CurrentHeaderData(),
	}
	items := []TranscriptItem{hdr}
	s.transcript.Set(func(state TranscriptState) TranscriptState {
		epoch := state.Epoch
		if state.Frozen {
			epoch++
		}

		return TranscriptState{
			Epoch:  epoch,
			Frozen: true,
			Items:  &items,
		}
	})
}

// AppendHeader appends a header item to the transcript scrollback.
func (s *Store) AppendHeader(d HeaderData) {
	s.AppendTranscript(TranscriptItem{
		ID:   "header",
		Kind: TranscriptKindHeader,
		Data: d,
	})
}

// AppendTimelineEntry appends an API timeline entry to the transcript scrollback.
func (s *Store) AppendTimelineEntry(e api.TimelineEntry) {
	s.AppendTranscript(TranscriptItem{
		ID:   e.ID,
		Kind: TranscriptKindTimeline,
		Data: e,
	})
}

// AppendMessage appends a finalized message to the transcript scrollback.
func (s *Store) AppendMessage(msg Message) {
	s.AppendTranscript(TranscriptItem{
		ID:   msg.ID,
		Kind: TranscriptKindMessage,
		Data: msg,
	})
}

// AppendNotice appends a local informational notice to the transcript scrollback.
func (s *Store) AppendNotice(text string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: text},
	})
}

func (s *Store) AppendWarning(text string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: text, Severity: NoticeSeverityWarning},
	})
}

// AppendError appends a local or turn error message to the transcript scrollback.
func (s *Store) AppendError(title, msg string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindError,
		Data: ErrorData{Title: title, Message: msg},
	})
}

// AppendCommandOutput appends the output of a local slash command to the transcript scrollback.
func (s *Store) AppendCommandOutput(cmd, out string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindCommand,
		Data: CommandData{Command: cmd, Output: out},
	})
}

func (s *Store) AppendOutput(out string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: out},
	})
}

// AppendContextUsage appends a /context usage view to the transcript scrollback.
func (s *Store) AppendContextUsage(d ContextUsageData) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindContextUsage,
		Data: d,
	})
}

// ResetTranscript increments Epoch by 1 and sets Items to a copy of initial,
// or nil if len(initial) == 0.
func (s *Store) ResetTranscript(initial ...TranscriptItem) {
	s.transcript.Set(func(state TranscriptState) TranscriptState {
		var itemsPtr *[]TranscriptItem

		if len(initial) > 0 {
			cp := make([]TranscriptItem, len(initial))
			copy(cp, initial)
			itemsPtr = &cp
		}

		return TranscriptState{
			Epoch:  state.Epoch + 1,
			Frozen: state.Frozen,
			Items:  itemsPtr,
		}
	})
}

// ClearScreen clears the transcript screen.
// In draft mode (!Frozen), it simply clears draft items without incrementing Epoch.
// In frozen mode, it clears terminal scrollback and repaints only the header banner.
func (s *Store) ClearScreen() {
	s.transcript.Set(func(state TranscriptState) TranscriptState {
		if !state.Frozen {
			return TranscriptState{
				Epoch:  state.Epoch,
				Frozen: false,
				Items:  nil,
			}
		}

		if state.Items != nil && len(*state.Items) == 1 && (*state.Items)[0].Kind == TranscriptKindHeader {
			return state
		}

		hdr := TranscriptItem{
			ID:   "header",
			Kind: TranscriptKindHeader,
			Data: s.CurrentHeaderData(),
		}
		items := []TranscriptItem{hdr}

		return TranscriptState{
			Epoch:  state.Epoch + 1,
			Frozen: true,
			Items:  &items,
		}
	})
}

// ClearTranscript resets TranscriptState to Epoch 0, Frozen false, and nil Items.
func (s *Store) ClearTranscript() {
	s.transcript.Set(func(TranscriptState) TranscriptState {
		return TranscriptState{
			Epoch:  0,
			Frozen: false,
			Items:  nil,
		}
	})
}

func CurrentHeaderData() HeaderData { return defaultStore.CurrentHeaderData() }

func GetTranscript() TranscriptState { return defaultStore.GetTranscript() }

func AppendTranscript(items ...TranscriptItem) { defaultStore.AppendTranscript(items...) }

func FreezeTranscript() { defaultStore.FreezeTranscript() }

func ResetToDraft() { defaultStore.ResetToDraft() }

func ResetForSessionSwitch() { defaultStore.ResetForSessionSwitch() }

func AppendHeader(d HeaderData) { defaultStore.AppendHeader(d) }

func AppendTimelineEntry(e api.TimelineEntry) { defaultStore.AppendTimelineEntry(e) }

func AppendMessage(msg Message) { defaultStore.AppendMessage(msg) }

func AppendNotice(text string) { defaultStore.AppendNotice(text) }

func AppendWarning(text string) { defaultStore.AppendWarning(text) }

func AppendError(title, msg string) { defaultStore.AppendError(title, msg) }

func AppendCommandOutput(cmd, out string) { defaultStore.AppendCommandOutput(cmd, out) }

func AppendOutput(out string) { defaultStore.AppendOutput(out) }

func AppendContextUsage(d ContextUsageData) { defaultStore.AppendContextUsage(d) }

func ResetTranscript(initial ...TranscriptItem) { defaultStore.ResetTranscript(initial...) }

func ClearScreen() { defaultStore.ClearScreen() }

func ClearTranscript() { defaultStore.ClearTranscript() }
