package state

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
)

var TranscriptCtx = kites.NewContext(TranscriptState{})

func NewTranscript() *kites.Store[TranscriptState] {
	return kites.Create(TranscriptCtx.Default().Initial())
}

const (
	// MaxRetainedTranscriptItems bounds how many of the newest transcript items
	// keep their render data in memory. Older items keep only their ID and become
	// TranscriptKindTrimmed: the slice never shrinks, so trail.Static's emitted
	// index and ID de-duplication stay valid, and a resize redraw or session
	// resume prints a notice in their place.
	MaxRetainedTranscriptItems = 1000

	// transcriptTrimBatch amortizes trimming so it runs once per batch of
	// appended items instead of on every append.
	transcriptTrimBatch = MaxRetainedTranscriptItems / 4

	// MaxRetainedToolText caps every string kept from a finalized tool call or
	// response. Tool cards render short summaries, so full payloads stay in the
	// daemon timeline instead of client memory.
	MaxRetainedToolText = 4096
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
	TranscriptKindTrimmed      TranscriptKind = "trimmed"
)

// TrimmedData marks the newest trimmed transcript item and counts every item
// trimmed before the retained window.
type TrimmedData struct {
	Count int
}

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
	UpdateNotice string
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
//
// Items before TrimmedThrough have been trimmed to TranscriptKindTrimmed
// placeholders; TrimmedCount counts them, excluding the header.
type TranscriptState struct {
	Epoch          int
	Frozen         bool
	Items          []TranscriptItem
	TrimmedThrough int
	TrimmedCount   int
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
		UpdateNotice: app.UpdateNotice,
		Warnings:     slices.Clone(ws.SandboxWarnings),
	}
}

func UseHeaderData() HeaderData {
	app := UseApp(func(s AppState) AppState {
		return AppState{
			Version:      s.Version,
			Workspace:    s.Workspace,
			Branch:       s.Branch,
			UpdateNotice: s.UpdateNotice,
		}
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
		current = append(current, compactTranscriptItem(item))
	}

	state.Items = current
	state.trimToRetainedWindow()
}

// trimToRetainedWindow replaces items older than the newest
// MaxRetainedTranscriptItems with ID-only placeholders. The slice keeps its
// length so trail.Static never re-emits or skips items, and the newest
// placeholder carries TrimmedData so a redraw prints one notice for the run.
func (state *TranscriptState) trimToRetainedWindow() {
	retained := len(state.Items) - state.TrimmedThrough
	if retained <= MaxRetainedTranscriptItems+transcriptTrimBatch {
		return
	}

	boundary := len(state.Items) - MaxRetainedTranscriptItems

	start := max(state.TrimmedThrough-1, 0)
	marker := -1

	for i := start; i < boundary; i++ {
		item := state.Items[i]
		if item.Kind == TranscriptKindHeader {
			continue
		}

		if item.Kind != TranscriptKindTrimmed {
			state.TrimmedCount++
		}

		state.Items[i] = TranscriptItem{
			ID:   item.ID,
			Kind: TranscriptKindTrimmed,
		}
		marker = i
	}

	if marker >= 0 {
		state.Items[marker].Data = TrimmedData{Count: state.TrimmedCount}
	}

	state.TrimmedThrough = boundary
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

		if state.TrimmedThrough > 0 {
			state.TrimmedThrough++
		}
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
	state.TrimmedThrough = 0
	state.TrimmedCount = 0
}

func (state *TranscriptState) Clear(header HeaderData) {
	if !state.Frozen {
		state.Items = nil
		state.TrimmedThrough = 0
		state.TrimmedCount = 0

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
	s.TrimmedThrough = 0
	s.TrimmedCount = 0
}

// compactTranscriptItem drops render-unused payloads from an item entering the
// transcript, which keeps every finalized item for the life of the session.
func compactTranscriptItem(item TranscriptItem) TranscriptItem {
	switch data := item.Data.(type) {
	case Message:
		item.Data = CompactMessage(data)
	case api.TimelineEntry:
		if data.Compacted != nil && data.Compacted.Summary != "" {
			compacted := *data.Compacted
			compacted.Summary = ""
			data.Compacted = &compacted
			item.Data = data
		}
	}

	return item
}

// CompactMessage returns a copy of a finalized message that keeps only what
// its scrollback rendering reads. Thought signatures are dropped, and every
// string in tool call arguments, tool response text, and structured tool output
// is capped at MaxRetainedToolText, while array lengths, numbers, and flags
// are kept so tool card summaries render unchanged.
func CompactMessage(msg Message) Message {
	if len(msg.Parts) == 0 {
		return msg
	}

	parts := make([]MessagePart, len(msg.Parts))

	for i, part := range msg.Parts {
		switch {
		case part.Thought != nil && part.Thought.Signature != "":
			thought := *part.Thought
			thought.Signature = ""
			part.Thought = &thought
		case part.Tool != nil:
			part.Tool = compactToolPart(*part.Tool)
		}

		parts[i] = part
	}

	msg.Parts = parts

	return msg
}

func compactToolPart(tool ToolPart) *ToolPart {
	if tool.Call != nil {
		call := *tool.Call
		if args, ok := compactJSONValue(call.Args).(map[string]any); ok {
			call.Args = args
		}
		tool.Call = &call
	}

	if tool.Response != nil {
		response := *tool.Response
		response.Content = compactBlocks(response.Content)
		response.StructuredContent = compactStructuredContent(response.StructuredContent)
		tool.Response = &response
	}

	return &tool
}

func compactBlocks(blocks []api.Block) []api.Block {
	needsCompaction := slices.ContainsFunc(blocks, func(block api.Block) bool {
		return len(block.Text) > MaxRetainedToolText || block.Signature != ""
	})
	if !needsCompaction {
		return blocks
	}

	compacted := slices.Clone(blocks)
	for i := range compacted {
		compacted[i].Text = compactText(compacted[i].Text)
		compacted[i].Signature = ""
	}

	return compacted
}

// compactStructuredContent caps the strings inside a tool's structured output.
// Content that cannot be decoded is dropped because widgets decode it with the
// same JSON rules and would render it as a zero value anyway.
func compactStructuredContent(raw json.RawMessage) json.RawMessage {
	if len(raw) <= MaxRetainedToolText {
		return raw
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil
	}

	compacted, err := json.Marshal(compactJSONValue(value))
	if err != nil {
		return nil
	}

	return compacted
}

func compactJSONValue(value any) any {
	switch v := value.(type) {
	case string:
		return compactText(v)
	case map[string]any:
		if v == nil {
			return v
		}

		compacted := make(map[string]any, len(v))
		for key, item := range v {
			compacted[key] = compactJSONValue(item)
		}

		return compacted
	case []any:
		if v == nil {
			return v
		}

		compacted := make([]any, len(v))
		for i, item := range v {
			compacted[i] = compactJSONValue(item)
		}

		return compacted
	default:
		return value
	}
}

func compactText(s string) string {
	truncated, _ := strutils.TruncateLine(s, MaxRetainedToolText, "…")

	return truncated
}
