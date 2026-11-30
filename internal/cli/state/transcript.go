package state

import (
	"slices"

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
	Items  []TranscriptItem
}

// CurrentHeaderData returns a snapshot of HeaderData combining AppState metadata
// with the active session's ModelLabel and Thinking effort.
func (s *Stores) CurrentHeaderData() HeaderData {
	appState := s.GetApp()
	workspace := s.GetWorkspace()
	sess := s.GetSession()

	warnings := workspace.SandboxWarnings

	return HeaderData{
		Version:      appState.Version,
		Workspace:    appState.Workspace,
		IsRestricted: workspace.IsRestricted,
		Branch:       appState.Branch,
		Model:        sess.ModelLabels().Full,
		Thinking:     sess.Thinking,
		SandboxMode:  sess.SandboxMode,
		Warnings:     slices.Clone(warnings),
	}
}

type headerAppMeta struct {
	version   string
	workspace string
	branch    string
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
		}
	})
	sessionInfo := UseSession(func(s SessionState) headerSessionMeta {
		return headerSessionMeta{
			model:       s.ModelLabels().Full,
			thinking:    s.Thinking,
			sandboxMode: s.SandboxMode,
		}
	})

	warnings := UseWorkspace(func(s WorkspaceState) []string { return s.SandboxWarnings })

	return HeaderData{
		Version:      appMeta.version,
		Workspace:    appMeta.workspace,
		IsRestricted: UseWorkspace(func(s WorkspaceState) bool { return s.IsRestricted }),
		Branch:       appMeta.branch,
		Model:        sessionInfo.model,
		Thinking:     sessionInfo.thinking,
		SandboxMode:  sessionInfo.sandboxMode,
		Warnings:     slices.Clone(warnings),
	}
}

// UseTranscript subscribes a component to a selection from TranscriptState.
func UseTranscript[U any](selector func(TranscriptState) U) U {
	return kites.UseContext(TranscriptCtx, selector)
}

// GetTranscript returns the current TranscriptState snapshot.
func (s *Stores) GetTranscript() TranscriptState {
	return s.Transcript.Get()
}

// AppendTranscript appends items to the transcript. If an incoming item has
// an ID != "" that already exists in Items, it is skipped to avoid duplicates within
// the current epoch. In frozen mode, if the transcript is currently empty and the
// first item being appended is not a Header, a snapshot HeaderItem is prepended.
// In draft mode (!Frozen), items are simply appended without a Header item.
func (s *Stores) AppendTranscript(items ...TranscriptItem) {
	if len(items) == 0 {
		return
	}
	s.Transcript.Update(func(state *TranscriptState) { state.Append(s.CurrentHeaderData, items...) })
}

func (state *TranscriptState) Append(header func() HeaderData, items ...TranscriptItem) {
	current := state.Items

	if state.Frozen && len(current) == 0 && len(items) > 0 && items[0].Kind != TranscriptKindHeader {
		current = append(current, TranscriptItem{
			ID:   "header",
			Kind: TranscriptKindHeader,
			Data: header(),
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

	state.Items = current
}

// FreezeTranscript transitions the transcript from live draft mode to frozen static scrollback.
// If items does not already start with a Header item, one is prepended with CurrentHeaderData().
func (s *Stores) FreezeTranscript() {
	s.Transcript.Update(kites.Bind((*TranscriptState).Freeze, s.CurrentHeaderData))
}

func (state *TranscriptState) Freeze(header func() HeaderData) {
	if state.Frozen {
		return
	}

	current := state.Items

	hasHeader := len(current) > 0 && current[0].Kind == TranscriptKindHeader
	if !hasHeader {
		hdr := TranscriptItem{
			ID:   "header",
			Kind: TranscriptKindHeader,
			Data: header(),
		}
		current = append([]TranscriptItem{hdr}, current...)
	}

	state.Frozen = true
	state.Items = current
}

// ResetToDraft resets the transcript back to draft mode.
// If the transcript was frozen, Epoch is incremented to clear terminal scrollback.
// If it was not frozen (draft), Epoch is preserved and items are simply cleared.
func (s *Stores) ResetToDraft() {
	s.Transcript.Update((*TranscriptState).ResetToDraft)
}

func (state *TranscriptState) ResetToDraft() {
	epoch := state.Epoch
	if state.Frozen {
		epoch++
	}

	*state = TranscriptState{
		Epoch:  epoch,
		Frozen: false,
		Items:  nil,
	}
}

// ResetForSessionSwitch prepares the transcript for a loaded or resumed session.
// It snapshots the Header and enters Frozen mode. If previously frozen, it increments Epoch.
func (s *Stores) ResetForSessionSwitch() {
	hdr := TranscriptItem{
		ID:   "header",
		Kind: TranscriptKindHeader,
		Data: s.CurrentHeaderData(),
	}
	items := []TranscriptItem{hdr}
	s.Transcript.Set(func(state TranscriptState) TranscriptState {
		epoch := state.Epoch
		if state.Frozen {
			epoch++
		}

		return TranscriptState{
			Epoch:  epoch,
			Frozen: true,
			Items:  items,
		}
	})
}

// AppendHeader appends a header item to the transcript scrollback.
func (s *Stores) AppendHeader(d HeaderData) {
	s.AppendTranscript(TranscriptItem{
		ID:   "header",
		Kind: TranscriptKindHeader,
		Data: d,
	})
}

// AppendTimelineEntry appends an API timeline entry to the transcript scrollback.
func (s *Stores) AppendTimelineEntry(e api.TimelineEntry) {
	s.AppendTranscript(TranscriptItem{
		ID:   e.ID,
		Kind: TranscriptKindTimeline,
		Data: e,
	})
}

// AppendMessage appends a finalized message to the transcript scrollback.
func (s *Stores) AppendMessage(msg Message) {
	s.AppendTranscript(TranscriptItem{
		ID:   msg.ID,
		Kind: TranscriptKindMessage,
		Data: msg,
	})
}

// AppendNotice appends a local informational notice to the transcript scrollback.
func (s *Stores) AppendNotice(text string) {
	s.Transcript.Update(func(t *TranscriptState) { t.AppendNotice(s.CurrentHeaderData, text) })
}

func (s *TranscriptState) AppendNotice(header func() HeaderData, text string) {
	s.Append(header, TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: text},
	})
}

func (s *Stores) AppendWarning(text string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: text, Severity: NoticeSeverityWarning},
	})
}

// AppendError appends a local or turn error message to the transcript scrollback.
func (s *Stores) AppendError(title, msg string) {
	s.Transcript.Update(func(t *TranscriptState) { t.AppendError(s.CurrentHeaderData, title, msg) })
}

func (s *TranscriptState) AppendError(header func() HeaderData, title, msg string) {
	s.Append(header, TranscriptItem{
		Kind: TranscriptKindError,
		Data: ErrorData{Title: title, Message: msg},
	})
}

// AppendCommandOutput appends the output of a local slash command to the transcript scrollback.
func (s *Stores) AppendCommandOutput(cmd, out string) {
	s.Transcript.Update(func(t *TranscriptState) { t.AppendCommandOutput(s.CurrentHeaderData, cmd, out) })
}

func (s *TranscriptState) AppendCommandOutput(header func() HeaderData, cmd, out string) {
	s.Append(header, TranscriptItem{
		Kind: TranscriptKindCommand,
		Data: CommandData{Command: cmd, Output: out},
	})
}

func (s *Stores) AppendOutput(out string) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: out},
	})
}

// AppendContextUsage appends a /context usage view to the transcript scrollback.
func (s *Stores) AppendContextUsage(d ContextUsageData) {
	s.AppendTranscript(TranscriptItem{
		Kind: TranscriptKindContextUsage,
		Data: d,
	})
}

// ResetTranscript increments Epoch by 1 and sets Items to a copy of initial,
// or nil if len(initial) == 0.
func (s *Stores) ResetTranscript(initial ...TranscriptItem) {
	s.Transcript.Update(func(state *TranscriptState) { state.Reset(initial...) })
}

func (state *TranscriptState) Reset(initial ...TranscriptItem) {
	state.Epoch++
	state.Items = append([]TranscriptItem(nil), initial...)
}

// ClearScreen clears the transcript screen.
// In draft mode (!Frozen), it simply clears draft items without incrementing Epoch.
// In frozen mode, it clears terminal scrollback and repaints only the header banner.
func (s *Stores) ClearScreen() {
	s.Transcript.Update(kites.Bind((*TranscriptState).Clear, s.CurrentHeaderData))
}

func (state *TranscriptState) Clear(header func() HeaderData) {
	if !state.Frozen {
		state.Items = nil
		return
	}

	if len(state.Items) == 1 && state.Items[0].Kind == TranscriptKindHeader {
		return
	}
	state.Reset(TranscriptItem{ID: "header", Kind: TranscriptKindHeader, Data: header()})
}

// ClearTranscript resets TranscriptState to Epoch 0, Frozen false, and nil Items.
func (s *Stores) ClearTranscript() {
	s.Transcript.Reset()
}

func (s TranscriptState) SelectItems() []TranscriptItem { return s.Items }
