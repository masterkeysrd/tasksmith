package state

import (
	"slices"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
)

var TranscriptCtx = kites.NewContext(TranscriptState{})

func NewTranscript() *kites.Store[TranscriptState] {
	return kites.Create(TranscriptCtx.Default().Initial())
}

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

func BuildHeaderData(app AppState, ws WorkspaceState, sess SessionState) HeaderData {
	return HeaderData{
		Version:      app.Version,
		Workspace:    app.Workspace,
		Branch:       app.Branch,
		Model:        sess.ModelLabels().Full,
		Thinking:     sess.Thinking,
		SandboxMode:  sess.SandboxMode,
		IsRestricted: ws.IsRestricted,
		Warnings:     slices.Clone(ws.SandboxWarnings),
	}
}

func UseHeaderData() HeaderData {
	app := UseApp(func(s AppState) AppState {
		return AppState{Version: s.Version, Workspace: s.Workspace, Branch: s.Branch}
	})
	ws := UseWorkspace(func(s WorkspaceState) WorkspaceState {
		return WorkspaceState{IsRestricted: s.IsRestricted, SandboxWarnings: s.SandboxWarnings}
	})
	sess := UseSession(func(s SessionState) SessionState {
		return SessionState{ModelLabel: s.ModelLabels().Full, Thinking: s.Thinking, SandboxMode: s.SandboxMode}
	})

	return BuildHeaderData(app, ws, sess)
}

// UseTranscript subscribes a component to a selection from TranscriptState.
func UseTranscript[U any](selector func(TranscriptState) U) U {
	return kites.UseContext(TranscriptCtx, selector)
}

func (state *TranscriptState) Append(header HeaderData, items ...TranscriptItem) {
	current := state.Items

	if state.Frozen && len(current) == 0 && len(items) > 0 && items[0].Kind != TranscriptKindHeader {
		current = append(current, TranscriptItem{
			ID:   "header",
			Kind: TranscriptKindHeader,
			Data: header,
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

func (state *TranscriptState) Freeze(header HeaderData) {
	if state.Frozen {
		return
	}

	current := state.Items

	hasHeader := len(current) > 0 && current[0].Kind == TranscriptKindHeader
	if !hasHeader {
		hdr := TranscriptItem{
			ID:   "header",
			Kind: TranscriptKindHeader,
			Data: header,
		}
		current = append([]TranscriptItem{hdr}, current...)
	}

	state.Frozen = true
	state.Items = current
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

func (s *TranscriptState) AppendNotice(header HeaderData, text string) {
	s.Append(header, TranscriptItem{
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: text},
	})
}

func (s *TranscriptState) AppendError(header HeaderData, title, msg string) {
	s.Append(header, TranscriptItem{
		Kind: TranscriptKindError,
		Data: ErrorData{Title: title, Message: msg},
	})
}

func (s *TranscriptState) AppendCommandOutput(header HeaderData, cmd, out string) {
	s.Append(header, TranscriptItem{
		Kind: TranscriptKindCommand,
		Data: CommandData{Command: cmd, Output: out},
	})
}

func (state *TranscriptState) ResetItems(initial []TranscriptItem) {
	state.Epoch++
	state.Items = append([]TranscriptItem(nil), initial...)
}

func (state *TranscriptState) Clear(header HeaderData) {
	if !state.Frozen {
		state.Items = nil
		return
	}

	if len(state.Items) == 1 && state.Items[0].Kind == TranscriptKindHeader {
		return
	}
	state.ResetItems([]TranscriptItem{{ID: "header", Kind: TranscriptKindHeader, Data: header}})
}

func (s TranscriptState) SelectItems() []TranscriptItem { return s.Items }

func (s *TranscriptState) ResetForSessionSwitch(header HeaderData) {
	if s.Frozen {
		s.Epoch++
	}
	s.Frozen = true
	s.Items = []TranscriptItem{{ID: "header", Kind: TranscriptKindHeader, Data: header}}
}
