package state

import (
	"encoding/json"
	"fmt"
	"github.com/masterkeysrd/kite/extras/kites"
	"reflect"
	"strings"
	"testing"

	kx "github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestTranscriptBasic(t *testing.T) {
	transcript := NewTranscript()

	state := transcript.Get()
	if state.Epoch != 0 || state.Items != nil {
		t.Fatalf("expected initial state Epoch=0, Items=nil, got Epoch=%d, Items=%v", state.Epoch, state.Items)
	}

	headerData := HeaderData{
		Version:   "v0.1.0",
		Model:     "gpt-4",
		Thinking:  "medium",
		Workspace: "/test/ws",
	}
	transcript.Update(func(s *TranscriptState) {
		s.Append(headerData, TranscriptItem{ID: "header", Kind: TranscriptKindHeader, Data: headerData})
	})

	state = transcript.Get()
	if len(state.Items) != 1 {
		t.Fatalf("expected 1 item, got %v", state.Items)
	}

	item := state.Items[0]
	if item.ID != "header" || item.Kind != TranscriptKindHeader {
		t.Fatalf("unexpected header item: %+v", item)
	}

	if !reflect.DeepEqual(item.Data, headerData) {
		t.Fatalf("expected header data %+v, got %+v", headerData, item.Data)
	}

	// Appending header again should be deduplicated
	transcript.Update(func(s *TranscriptState) {
		s.Append(headerData, TranscriptItem{ID: "header", Kind: TranscriptKindHeader, Data: headerData})
	})

	state = transcript.Get()
	if len(state.Items) != 1 {
		t.Fatalf("expected duplicate header to be skipped, got %d items", len(state.Items))
	}
}

func TestTranscriptAppendTimelineEntry(t *testing.T) {
	transcript := NewTranscript()

	// 1. In draft mode (!Frozen), timeline entries are appended without auto-prepended header
	entry1 := api.TimelineEntry{
		ID:        "tl-1",
		SessionID: "s-1",
	}
	entry2 := api.TimelineEntry{
		ID:        "tl-2",
		SessionID: "s-1",
	}

	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{ID: entry1.ID, Kind: TranscriptKindTimeline, Data: entry1})
	})
	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{ID: entry2.ID, Kind: TranscriptKindTimeline, Data: entry2})
	})
	// Duplicate of entry1
	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{ID: entry1.ID, Kind: TranscriptKindTimeline, Data: entry1})
	})

	state := transcript.Get()
	if len(state.Items) != 2 {
		t.Fatalf("expected 2 items in draft after deduplication, got %d", len(state.Items))
	}

	if state.Items[0].ID != "tl-1" || state.Items[1].ID != "tl-2" {
		t.Fatalf("unexpected items: %+v", state.Items)
	}

	// 2. In frozen mode, appending to an empty transcript auto-prepends header
	transcript.Reset()
	transcript.Update(kites.Bind((*TranscriptState).Freeze, HeaderData{}))
	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{ID: entry1.ID, Kind: TranscriptKindTimeline, Data: entry1})
	})
	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{ID: entry2.ID, Kind: TranscriptKindTimeline, Data: entry2})
	})

	state = transcript.Get()
	if len(state.Items) != 3 {
		t.Fatalf("expected 3 items in frozen mode (header + 2 timeline), got %d", len(state.Items))
	}

	if state.Items[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected item 0 to be header, got %+v", state.Items[0])
	}

	if state.Items[1].ID != "tl-1" || state.Items[2].ID != "tl-2" {
		t.Fatalf("unexpected items in frozen mode: %+v", state.Items)
	}
}

func TestTranscriptNoticesErrorsCommands(t *testing.T) {
	transcript := NewTranscript()

	// In draft mode (!Frozen), items are appended directly without prepending a header
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "notice 1")
	})
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "notice 2")
	})
	transcript.Update(func(s *TranscriptState) {
		s.AppendError(HeaderData{}, "err title", "err msg")
	})
	transcript.Update(func(s *TranscriptState) {
		s.AppendCommandOutput(HeaderData{}, "/cmd", "output line")
	})

	state := transcript.Get()
	if len(state.Items) != 4 {
		t.Fatalf("expected 4 items in draft mode, got %v", state.Items)
	}

	if state.Frozen {
		t.Fatal("expected transcript to remain unfrozen (draft mode)")
	}

	items := state.Items
	if items[0].Kind != TranscriptKindNotice || items[0].Data.(NoticeData).Text != "notice 1" {
		t.Fatalf("unexpected notice 1: %+v", items[0])
	}

	if items[1].Kind != TranscriptKindNotice || items[1].Data.(NoticeData).Text != "notice 2" {
		t.Fatalf("unexpected notice 2: %+v", items[1])
	}

	if items[2].Kind != TranscriptKindError || items[2].Data.(ErrorData).Title != "err title" {
		t.Fatalf("unexpected error item: %+v", items[2])
	}

	if items[3].Kind != TranscriptKindCommand || items[3].Data.(CommandData).Command != "/cmd" {
		t.Fatalf("unexpected command item: %+v", items[3])
	}

	// FreezeTranscript transitions to Frozen and prepends snapshot Header
	transcript.Update(kites.Bind((*TranscriptState).Freeze, HeaderData{}))

	state = transcript.Get()
	if !state.Frozen {
		t.Fatal("expected transcript to be Frozen after FreezeTranscript")
	}

	if len(state.Items) != 5 {
		t.Fatalf("expected 5 items after FreezeTranscript (header + 4 items), got %d", len(state.Items))
	}

	if state.Items[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected item 0 to be header after FreezeTranscript, got %+v", state.Items[0])
	}
}

func TestTranscriptPointerImmutability(t *testing.T) {
	transcript := NewTranscript()

	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "item 1")
	})
	ptr1 := transcript.Get().Items

	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "item 2")
	})
	ptr2 := transcript.Get().Items

	if &ptr1[0] == &ptr2[0] {
		t.Fatal("expected Items pointer to change on append")
	}

	if len(ptr1) != 1 || len(ptr2) != 2 {
		t.Fatalf("slice lengths mismatch: ptr1=%d, ptr2=%d", len(ptr1), len(ptr2))
	}
}

func TestTranscriptResetAndClear(t *testing.T) {
	transcript := NewTranscript()

	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "item 1")
	})

	initialState := transcript.Get()
	if initialState.Epoch != 0 || len(initialState.Items) != 1 {
		t.Fatalf("unexpected initial state: %+v", initialState)
	}

	initItem := TranscriptItem{
		ID:   "init-1",
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: "init text"},
	}
	transcript.Update(kites.Bind((*TranscriptState).ResetItems, []TranscriptItem{initItem}))

	resetState := transcript.Get()
	if resetState.Epoch != 1 {
		t.Fatalf("expected Epoch=1, got %d", resetState.Epoch)
	}

	if len(resetState.Items) != 1 {
		t.Fatalf("expected 1 item after reset, got %v", resetState.Items)
	}

	if resetState.Items[0].ID != "init-1" {
		t.Fatalf("unexpected item after reset: %+v", resetState.Items[0])
	}

	// Reset with empty items
	transcript.Update(kites.Bind((*TranscriptState).ResetItems, nil))

	emptyResetState := transcript.Get()
	if emptyResetState.Epoch != 2 {
		t.Fatalf("expected Epoch=2, got %d", emptyResetState.Epoch)
	}

	if emptyResetState.Items != nil {
		t.Fatalf("expected nil Items after empty reset, got %v", emptyResetState.Items)
	}

	// ClearTranscript resets Epoch to 0 and Items to nil
	transcript.Reset()

	clearedState := transcript.Get()
	if clearedState.Epoch != 0 || clearedState.Frozen || clearedState.Items != nil {
		t.Fatalf("expected cleared state Epoch=0, Frozen=false, Items=nil, got %+v", clearedState)
	}
}

func TestResetToDraft(t *testing.T) {
	transcript := NewTranscript()

	// 1. ResetToDraft from draft preserves Epoch and clears Items
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "draft item")
	})

	if transcript.Get().Epoch != 0 || len(transcript.Get().Items) != 1 {
		t.Fatalf("unexpected state before ResetToDraft")
	}
	transcript.Update((*TranscriptState).ResetToDraft)

	st := transcript.Get()
	if st.Epoch != 0 || st.Frozen || st.Items != nil {
		t.Fatalf("expected Epoch=0, Frozen=false, Items=nil from draft ResetToDraft, got %+v", st)
	}

	// 2. ResetToDraft from frozen increments Epoch, sets Frozen=false and Items=nil
	transcript.Update(kites.Bind((*TranscriptState).Freeze, HeaderData{}))
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(HeaderData{}, "frozen item")
	})

	if !transcript.Get().Frozen {
		t.Fatalf("expected Frozen=true")
	}
	transcript.Update((*TranscriptState).ResetToDraft)

	st = transcript.Get()
	if st.Epoch != 1 || st.Frozen || st.Items != nil {
		t.Fatalf("expected Epoch=1, Frozen=false, Items=nil from frozen ResetToDraft, got %+v", st)
	}
}

func TestResetForSessionSwitch(t *testing.T) {
	app := NewApp()
	session := NewSession()
	transcript := NewTranscript()

	SetHeaderMeta(app, "1.0.0", "/ws/switch")
	session.Update(kites.Bind((*SessionState).SetModelInfo, ModelInfo{
		Label:    "switch-model",
		Thinking: "high",
	}))

	// 1. From draft mode: sets Frozen=true, Items=&[Header], preserves Epoch

	header := BuildHeaderData(app.Get(), WorkspaceState{}, session.Get())
	transcript.Update(kites.Bind((*TranscriptState).ResetForSessionSwitch, header))

	st := transcript.Get()
	if st.Epoch != 0 || !st.Frozen || len(st.Items) != 1 {
		t.Fatalf("expected Epoch=0, Frozen=true, 1 Header item, got %+v", st)
	}

	if st.Items[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected Header item at index 0")
	}

	// 2. From frozen mode: increments Epoch, sets Frozen=true, Items=&[Header]
	transcript.Update(kites.Bind((*TranscriptState).ResetForSessionSwitch, header))

	st = transcript.Get()
	if st.Epoch != 1 || !st.Frozen || len(st.Items) != 1 {
		t.Fatalf("expected Epoch=1, Frozen=true, 1 Header item, got %+v", st)
	}
}

func TestHeaderMetaAndCurrentHeaderData(t *testing.T) {
	app := NewApp()
	workspace := NewWorkspace()
	session := NewSession()

	SetHeaderMeta(app, "v1.2.3", "/workspace/test")
	session.Update(kites.Bind((*SessionState).SetModelInfo, ModelInfo{
		Label:    "test-model",
		Thinking: "high",
	}))
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{"routine diagnostic", "sandbox warning 1", "sandbox warning 2"},
		Sandbox:  []string{"sandbox warning 1", "sandbox warning 2"},
	}))

	hd := BuildHeaderData(app.Get(), workspace.Get(), session.Get())
	if hd.Version != "v1.2.3" || hd.Workspace != "/workspace/test" || hd.Model != "test-model" ||
		hd.Thinking != "high" {
		t.Fatalf("unexpected CurrentHeaderData: %+v", hd)
	}

	if len(hd.Warnings) != 2 || hd.Warnings[0] != "sandbox warning 1" || hd.Warnings[1] != "sandbox warning 2" {
		t.Fatalf("unexpected Warnings in CurrentHeaderData: %v", hd.Warnings)
	}

	// ResetApp should preserve warnings, version, and workspace
	app.Update((*AppState).ResetApp)

	hd = BuildHeaderData(app.Get(), workspace.Get(), session.Get())
	if hd.Version != "v1.2.3" || hd.Workspace != "/workspace/test" {
		t.Fatalf("expected Version and Workspace to be preserved, got %+v", hd)
	}

	if len(hd.Warnings) != 2 || hd.Warnings[0] != "sandbox warning 1" || hd.Warnings[1] != "sandbox warning 2" {
		t.Fatalf("expected Warnings to be preserved after ResetApp, got: %v", hd.Warnings)
	}

	// Clearing warnings
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{}))

	hd = BuildHeaderData(app.Get(), workspace.Get(), session.Get())
	if len(hd.Warnings) != 0 {
		t.Fatalf("expected Warnings to be empty after SetWorkspaceWarnings(nil), got: %v", hd.Warnings)
	}
}

func TestUseHeaderData(t *testing.T) {
	app := NewApp()
	workspace := NewWorkspace()
	session := NewSession()

	SetHeaderMeta(app, "v1.0.0", "/ws")
	session.Update(kites.Bind((*SessionState).SetModelInfo, ModelInfo{
		Label:    "model-a",
		Thinking: "low",
	}))
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{}))

	var lastHeader HeaderData
	Comp := kx.FC("Comp", func(_ kx.NoProps) kx.Node {
		lastHeader = UseHeaderData()
		return kx.Text("ok")
	})

	env := testutils.NewEnv(t, 80, 24)
	env.Render(AppCtx.Provider(app, WorkspaceCtx.Provider(workspace, SessionCtx.Provider(session, Comp()))))

	if lastHeader.Version != "v1.0.0" {
		t.Fatalf("expected rendered header version v1.0.0, got %q", lastHeader.Version)
	}

	if len(lastHeader.Warnings) != 0 {
		t.Fatalf("expected 0 warnings initially, got %v", lastHeader.Warnings)
	}

	// Update warnings reactively: publishing store state marks the component
	// dirty, and the next flushed frame re-renders it.
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{"routine diagnostic"},
	}))
	env.Flush()

	if len(lastHeader.Warnings) != 0 {
		t.Fatalf("routine diagnostic appeared in live header: %v", lastHeader.Warnings)
	}
	workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{
		Warnings: []string{"routine diagnostic", "dyn warning"},
		Sandbox:  []string{"dyn warning"},
	}))
	t.Cleanup(func() {
		workspace.Update(kites.Bind((*WorkspaceState).SetWarnings, WorkspaceWarnings{}))
	})
	env.Flush()

	if len(lastHeader.Warnings) != 1 || lastHeader.Warnings[0] != "dyn warning" {
		t.Fatalf("expected reactive update of warnings, got %v", lastHeader.Warnings)
	}
}

func TestAppendTranscriptAutoPrependsHeader(t *testing.T) {
	app := NewApp()
	session := NewSession()
	transcript := NewTranscript()

	SetHeaderMeta(app, "v1.0.0", "/workspace/auto-header")
	session.Update(kites.Bind((*SessionState).SetModelInfo, ModelInfo{
		Label:    "auto-model",
		Thinking: "medium",
	}))

	// In draft mode (!Frozen), appending a notice does NOT auto-prepend a header

	header := BuildHeaderData(app.Get(), WorkspaceState{}, session.Get())
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(header, "hello world")
	})

	s := transcript.Get()
	if len(s.Items) != 1 {
		t.Fatalf("expected 1 item in draft mode, got %v", s.Items)
	}

	if s.Items[0].Kind != TranscriptKindNotice {
		t.Fatalf("expected notice item, got %v", s.Items[0].Kind)
	}

	// In frozen mode, appending to an empty transcript auto-prepends the snapshot header
	transcript.Reset()
	transcript.Update(func(s *TranscriptState) { s.Frozen = true })
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(header, "hello world")
	})

	s = transcript.Get()
	if len(s.Items) != 2 {
		t.Fatalf("expected 2 items in frozen mode (header + notice), got %v", s.Items)
	}

	items := s.Items
	if items[0].Kind != TranscriptKindHeader || items[0].ID != "header" {
		t.Fatalf("expected items[0] to be header, got %+v", items[0])
	}

	hd, ok := items[0].Data.(HeaderData)
	if !ok {
		t.Fatalf("expected HeaderData in items[0], got %T", items[0].Data)
	}

	if hd.Version != "v1.0.0" || hd.Workspace != "/workspace/auto-header" || hd.Model != "auto-model" ||
		hd.Thinking != "medium" {
		t.Fatalf("unexpected HeaderData in prepended item: %+v", hd)
	}

	if items[1].Kind != TranscriptKindNotice || items[1].Data.(NoticeData).Text != "hello world" {
		t.Fatalf("unexpected items[1]: %+v", items[1])
	}

	// Appending another item should NOT prepend another header
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(header, "second line")
	})

	s = transcript.Get()
	if len(s.Items) != 3 {
		t.Fatalf("expected 3 items after second append, got %d", len(s.Items))
	}
}

func TestClearScreen(t *testing.T) {
	app := NewApp()
	transcript := NewTranscript()

	SetHeaderMeta(app, "1.0", "/ws")

	// 1. Empty transcript: ClearScreen should be a no-op

	header := BuildHeaderData(app.Get(), WorkspaceState{}, SessionState{})
	transcript.Update(kites.Bind((*TranscriptState).Clear, header))

	s := transcript.Get()
	if s.Epoch != 0 || s.Items != nil {
		t.Fatalf("expected Epoch=0 and nil items on empty ClearScreen, got Epoch=%d, items=%v", s.Epoch, s.Items)
	}

	// 2. Draft transcript (!Frozen): ClearScreen resets Items to nil without incrementing Epoch
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(header, "draft notice 1")
	})
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(header, "draft notice 2")
	})

	if len(transcript.Get().Items) != 2 {
		t.Fatalf("expected 2 draft notices before clear")
	}
	transcript.Update(kites.Bind((*TranscriptState).Clear, header))

	s = transcript.Get()
	if s.Epoch != 0 {
		t.Fatalf("expected Epoch=0 after ClearScreen on draft transcript, got %d", s.Epoch)
	}

	if s.Items != nil {
		t.Fatalf("expected nil Items after ClearScreen in draft, got %v", s.Items)
	}

	// 3. Frozen transcript: ClearScreen increments Epoch and resets Items to &[Header]
	transcript.Update(kites.Bind((*TranscriptState).Freeze, header))
	transcript.Update(func(s *TranscriptState) {
		s.AppendNotice(header, "frozen notice")
	})

	if len(transcript.Get().Items) != 2 {
		t.Fatalf("expected 2 items (header + notice) before clear in frozen mode")
	}
	transcript.Update(kites.Bind((*TranscriptState).Clear, header))

	s = transcript.Get()
	if s.Epoch != 1 {
		t.Fatalf("expected Epoch=1 after ClearScreen on dirty frozen transcript, got %d", s.Epoch)
	}

	if len(s.Items) != 1 || s.Items[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected &[Header] after ClearScreen in frozen mode, got %v", s.Items)
	}

	// 4. Clean frozen transcript (already &[Header]): ClearScreen is a no-op
	transcript.Update(kites.Bind((*TranscriptState).Clear, header))

	s = transcript.Get()
	if s.Epoch != 1 {
		t.Fatalf("expected Epoch to remain 1 after ClearScreen on clean frozen transcript, got %d", s.Epoch)
	}
}

func TestUseTranscript(t *testing.T) {
	transcript := NewTranscript()

	var renderedEpoch int
	Comp := kx.FC("Comp", func(_ kx.NoProps) kx.Node {
		renderedEpoch = UseTranscript(func(s TranscriptState) int {
			return s.Epoch
		})

		return kx.Text("ok")
	})

	env := testutils.NewEnv(t, 80, 24)
	env.Render(TranscriptCtx.Provider(transcript, Comp()))

	if renderedEpoch != 0 {
		t.Fatalf("expected renderedEpoch 0, got %d", renderedEpoch)
	}

	transcript.Update(kites.Bind((*TranscriptState).ResetItems, nil))
	env.Flush()

	if renderedEpoch != 1 {
		t.Fatalf("expected renderedEpoch to update to 1, got %d", renderedEpoch)
	}
}

func TestTranscriptAppendCompactsFinalizedToolPayloads(t *testing.T) {
	huge := strings.Repeat("x", 3*MaxRetainedToolText)

	structured, err := json.Marshal(map[string]any{
		"path":        "internal/app.go",
		"content":     huge,
		"entries":     []map[string]string{{"name": "a"}, {"name": "b"}, {"name": "c"}},
		"total_lines": int64(9007199254740993),
		"truncated":   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	thought := &ThoughtPart{
		Text:      "reasoning",
		Signature: "opaque-signature",
	}
	tool := &ToolPart{
		ID: "call-1",
		Call: &api.ToolCall{
			ID:   "call-1",
			Name: "write",
			Args: map[string]any{
				"path":    "internal/app.go",
				"content": huge,
				"nested":  []any{huge, float64(3)},
			},
		},
		Response: &api.Message{
			ID:                "resp-1",
			Role:              api.RoleTool,
			Content:           []api.Block{{Type: api.BlockText, Text: huge}},
			StructuredContent: structured,
		},
		Status: ToolSucceeded,
	}
	msg := Message{
		ID:   "m-1",
		Role: api.RoleAssistant,
		Parts: []MessagePart{
			{ID: "m-1:0", Type: PartThought, Thought: thought},
			{ID: "m-1:1", Type: PartTool, Tool: tool},
		},
	}

	transcript := NewTranscript()
	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{ID: msg.ID, Kind: TranscriptKindMessage, Data: msg})
	})

	got, ok := transcript.Get().Items[0].Data.(Message)
	if !ok {
		t.Fatalf("item data = %T, want Message", transcript.Get().Items[0].Data)
	}

	if sig := got.Parts[0].Thought.Signature; sig != "" || got.Parts[0].Thought.Text != "reasoning" {
		t.Fatalf("thought = %+v, want text kept and signature dropped", got.Parts[0].Thought)
	}

	compactTool := got.Parts[1].Tool
	maxLen := MaxRetainedToolText + len("…")

	if content, _ := compactTool.Call.Args["content"].(string); len(content) > maxLen {
		t.Fatalf("call content kept %d bytes, want at most %d", len(content), maxLen)
	}

	if nested, _ := compactTool.Call.Args["nested"].([]any); len(nested) != 2 || len(nested[0].(string)) > maxLen {
		t.Fatalf("nested args not compacted: %v", len(nested))
	}

	if text := compactTool.Response.Content[0].Text; len(text) > maxLen {
		t.Fatalf("response text kept %d bytes, want at most %d", len(text), maxLen)
	}

	type compactedOutput struct {
		Path       string              `json:"path"`
		Content    string              `json:"content"`
		Entries    []map[string]string `json:"entries"`
		TotalLines int64               `json:"total_lines"`
		Truncated  bool                `json:"truncated"`
	}

	output := compactTool.Output[compactedOutput]()

	if output.Path != "internal/app.go" ||
		len(output.Entries) != 3 ||
		output.TotalLines != 9007199254740993 ||
		!output.Truncated ||
		len(output.Content) > maxLen {
		t.Fatalf("structured output summary changed: path=%q entries=%d total=%d truncated=%v content=%d",
			output.Path, len(output.Entries), output.TotalLines, output.Truncated, len(output.Content))
	}

	if compactTool.Call.Args["path"] != "internal/app.go" || compactTool.Status != ToolSucceeded {
		t.Fatalf("short tool fields changed: %+v", compactTool)
	}

	if thought.Signature != "opaque-signature" ||
		tool.Call.Args["content"] != huge ||
		tool.Response.Content[0].Text != huge ||
		len(tool.Response.StructuredContent) != len(structured) {
		t.Fatal("compaction mutated the caller's message")
	}
}

func TestTranscriptAppendDropsCompactedSummary(t *testing.T) {
	transcript := NewTranscript()
	transcript.Update(func(s *TranscriptState) {
		s.Append(HeaderData{}, TranscriptItem{
			ID:   "tl-compacted",
			Kind: TranscriptKindTimeline,
			Data: api.TimelineEntry{
				ID:   "tl-compacted",
				Kind: api.TimelineKindCompacted,
				Compacted: &api.CompactedRecord{
					Summary:      strings.Repeat("summary ", 1000),
					BeforeTokens: 1000,
					AfterTokens:  100,
				},
			},
		})
	})

	entry, ok := transcript.Get().Items[0].Data.(api.TimelineEntry)
	if !ok {
		t.Fatalf("item data = %T, want api.TimelineEntry", transcript.Get().Items[0].Data)
	}

	if entry.Compacted.Summary != "" || entry.Compacted.BeforeTokens != 1000 || entry.Compacted.AfterTokens != 100 {
		t.Fatalf("compacted record = %+v, want summary dropped and token counts kept", entry.Compacted)
	}
}

func TestTranscriptTrimsItemsBeyondRetainedWindow(t *testing.T) {
	appendNotices := func(transcript *kites.Store[TranscriptState], from, to int) {
		transcript.Update(func(s *TranscriptState) {
			items := make([]TranscriptItem, 0, to-from)
			for i := from; i < to; i++ {
				items = append(items, TranscriptItem{
					ID:   fmt.Sprintf("n-%d", i),
					Kind: TranscriptKindNotice,
					Data: NoticeData{Text: fmt.Sprintf("notice %d", i)},
				})
			}
			s.Append(HeaderData{}, items...)
		})
	}

	assertWindow := func(t *testing.T, state TranscriptState, total int) {
		t.Helper()

		if len(state.Items) != total+1 {
			t.Fatalf("len(Items) = %d, want %d (slice must never shrink)", len(state.Items), total+1)
		}

		if state.Items[0].Kind != TranscriptKindHeader {
			t.Fatalf("header was trimmed: %+v", state.Items[0])
		}

		boundary := len(state.Items) - MaxRetainedTranscriptItems
		if state.TrimmedThrough != boundary || state.TrimmedCount != boundary-1 {
			t.Fatalf("TrimmedThrough=%d TrimmedCount=%d, want %d and %d",
				state.TrimmedThrough, state.TrimmedCount, boundary, boundary-1)
		}

		markers := 0

		for i, item := range state.Items[1:boundary] {
			if item.Kind != TranscriptKindTrimmed || item.ID != fmt.Sprintf("n-%d", i) {
				t.Fatalf("item %d = %+v, want trimmed placeholder keeping its ID", i+1, item)
			}

			if data, ok := item.Data.(TrimmedData); ok {
				markers++

				if i+1 != boundary-1 || data.Count != boundary-1 {
					t.Fatalf("marker at %d with count %d, want at %d with count %d",
						i+1, data.Count, boundary-1, boundary-1)
				}
			}
		}

		if markers != 1 {
			t.Fatalf("trimmed markers = %d, want 1", markers)
		}

		for _, item := range state.Items[boundary:] {
			if item.Kind != TranscriptKindNotice {
				t.Fatalf("retained item trimmed: %+v", item)
			}
		}
	}

	transcript := NewTranscript()
	transcript.Update(kites.Bind((*TranscriptState).Freeze, HeaderData{}))

	limit := MaxRetainedTranscriptItems + transcriptTrimBatch
	appendNotices(transcript, 0, limit-1)

	if got := transcript.Get(); got.TrimmedThrough != 0 || got.TrimmedCount != 0 {
		t.Fatalf("trimmed before exceeding the batch threshold: %+v", got.TrimmedCount)
	}

	appendNotices(transcript, limit-1, limit)
	assertWindow(t, transcript.Get(), limit)

	appendNotices(transcript, limit, 2*limit)
	assertWindow(t, transcript.Get(), 2*limit)

	appendNotices(transcript, 0, 1)

	if got := len(transcript.Get().Items); got != 2*limit+1 {
		t.Fatalf("re-appending a trimmed item ID changed the transcript length to %d", got)
	}

	transcript.Update(kites.Bind((*TranscriptState).ResetForSessionSwitch, HeaderData{}))

	if got := transcript.Get(); got.TrimmedThrough != 0 || got.TrimmedCount != 0 || len(got.Items) != 1 {
		t.Fatalf("session switch kept trimming state: through=%d count=%d items=%d",
			got.TrimmedThrough, got.TrimmedCount, len(got.Items))
	}
}
