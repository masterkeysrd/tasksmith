package store

import (
	"reflect"
	"testing"

	"github.com/masterkeysrd/kite/extras/kitex"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestTranscriptBasic(t *testing.T) {
	st := testStore(t)

	state := st.GetTranscript()
	if state.Epoch != 0 || state.Items != nil {
		t.Fatalf("expected initial state Epoch=0, Items=nil, got Epoch=%d, Items=%v", state.Epoch, state.Items)
	}

	headerData := HeaderData{
		Version:   "v0.1.0",
		Model:     "gpt-4",
		Thinking:  "medium",
		Workspace: "/test/ws",
	}
	st.AppendHeader(headerData)

	state = st.GetTranscript()
	if state.Items == nil || len(*state.Items) != 1 {
		t.Fatalf("expected 1 item, got %v", state.Items)
	}

	item := (*state.Items)[0]
	if item.ID != "header" || item.Kind != TranscriptKindHeader {
		t.Fatalf("unexpected header item: %+v", item)
	}

	if !reflect.DeepEqual(item.Data, headerData) {
		t.Fatalf("expected header data %+v, got %+v", headerData, item.Data)
	}

	// Appending header again should be deduplicated
	st.AppendHeader(headerData)

	state = st.GetTranscript()
	if len(*state.Items) != 1 {
		t.Fatalf("expected duplicate header to be skipped, got %d items", len(*state.Items))
	}
}

func TestTranscriptAppendTimelineEntry(t *testing.T) {
	st := testStore(t)

	// 1. In draft mode (!Frozen), timeline entries are appended without auto-prepended header
	entry1 := api.TimelineEntry{
		ID:        "tl-1",
		SessionID: "s-1",
	}
	entry2 := api.TimelineEntry{
		ID:        "tl-2",
		SessionID: "s-1",
	}

	st.AppendTimelineEntry(entry1)
	st.AppendTimelineEntry(entry2)
	// Duplicate of entry1
	st.AppendTimelineEntry(entry1)

	state := st.GetTranscript()
	if state.Items == nil || len(*state.Items) != 2 {
		t.Fatalf("expected 2 items in draft after deduplication, got %d", len(*state.Items))
	}

	if (*state.Items)[0].ID != "tl-1" || (*state.Items)[1].ID != "tl-2" {
		t.Fatalf("unexpected items: %+v", *state.Items)
	}

	// 2. In frozen mode, appending to an empty transcript auto-prepends header
	st.ClearTranscript()
	st.FreezeTranscript()
	st.AppendTimelineEntry(entry1)
	st.AppendTimelineEntry(entry2)

	state = st.GetTranscript()
	if state.Items == nil || len(*state.Items) != 3 {
		t.Fatalf("expected 3 items in frozen mode (header + 2 timeline), got %d", len(*state.Items))
	}

	if (*state.Items)[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected item 0 to be header, got %+v", (*state.Items)[0])
	}

	if (*state.Items)[1].ID != "tl-1" || (*state.Items)[2].ID != "tl-2" {
		t.Fatalf("unexpected items in frozen mode: %+v", *state.Items)
	}
}

func TestTranscriptNoticesErrorsCommands(t *testing.T) {
	st := testStore(t)

	// In draft mode (!Frozen), items are appended directly without prepending a header
	st.AppendNotice("notice 1")
	st.AppendNotice("notice 2")
	st.AppendError("err title", "err msg")
	st.AppendCommandOutput("/cmd", "output line")

	state := st.GetTranscript()
	if state.Items == nil || len(*state.Items) != 4 {
		t.Fatalf("expected 4 items in draft mode, got %v", state.Items)
	}

	if state.Frozen {
		t.Fatal("expected transcript to remain unfrozen (draft mode)")
	}

	items := *state.Items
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
	st.FreezeTranscript()

	state = st.GetTranscript()
	if !state.Frozen {
		t.Fatal("expected transcript to be Frozen after FreezeTranscript")
	}

	if state.Items == nil || len(*state.Items) != 5 {
		t.Fatalf("expected 5 items after FreezeTranscript (header + 4 items), got %d", len(*state.Items))
	}

	if (*state.Items)[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected item 0 to be header after FreezeTranscript, got %+v", (*state.Items)[0])
	}
}

func TestTranscriptPointerImmutability(t *testing.T) {
	st := testStore(t)

	st.AppendNotice("item 1")
	ptr1 := st.GetTranscript().Items

	st.AppendNotice("item 2")
	ptr2 := st.GetTranscript().Items

	if ptr1 == ptr2 {
		t.Fatal("expected Items pointer to change on append")
	}

	if len(*ptr1) != 1 || len(*ptr2) != 2 {
		t.Fatalf("slice lengths mismatch: ptr1=%d, ptr2=%d", len(*ptr1), len(*ptr2))
	}
}

func TestTranscriptResetAndClear(t *testing.T) {
	st := testStore(t)

	st.AppendNotice("item 1")

	initialState := st.GetTranscript()
	if initialState.Epoch != 0 || len(*initialState.Items) != 1 {
		t.Fatalf("unexpected initial state: %+v", initialState)
	}

	initItem := TranscriptItem{
		ID:   "init-1",
		Kind: TranscriptKindNotice,
		Data: NoticeData{Text: "init text"},
	}
	st.ResetTranscript(initItem)

	resetState := st.GetTranscript()
	if resetState.Epoch != 1 {
		t.Fatalf("expected Epoch=1, got %d", resetState.Epoch)
	}

	if resetState.Items == nil || len(*resetState.Items) != 1 {
		t.Fatalf("expected 1 item after reset, got %v", resetState.Items)
	}

	if (*resetState.Items)[0].ID != "init-1" {
		t.Fatalf("unexpected item after reset: %+v", (*resetState.Items)[0])
	}

	// Reset with empty items
	st.ResetTranscript()

	emptyResetState := st.GetTranscript()
	if emptyResetState.Epoch != 2 {
		t.Fatalf("expected Epoch=2, got %d", emptyResetState.Epoch)
	}

	if emptyResetState.Items != nil {
		t.Fatalf("expected nil Items after empty reset, got %v", emptyResetState.Items)
	}

	// ClearTranscript resets Epoch to 0 and Items to nil
	st.ClearTranscript()

	clearedState := st.GetTranscript()
	if clearedState.Epoch != 0 || clearedState.Frozen || clearedState.Items != nil {
		t.Fatalf("expected cleared state Epoch=0, Frozen=false, Items=nil, got %+v", clearedState)
	}
}

func TestResetToDraft(t *testing.T) {
	uiStore := testStore(t)

	// 1. ResetToDraft from draft preserves Epoch and clears Items
	uiStore.AppendNotice("draft item")

	if uiStore.GetTranscript().Epoch != 0 || len(*uiStore.GetTranscript().Items) != 1 {
		t.Fatalf("unexpected state before ResetToDraft")
	}
	uiStore.ResetToDraft()

	st := uiStore.GetTranscript()
	if st.Epoch != 0 || st.Frozen || st.Items != nil {
		t.Fatalf("expected Epoch=0, Frozen=false, Items=nil from draft ResetToDraft, got %+v", st)
	}

	// 2. ResetToDraft from frozen increments Epoch, sets Frozen=false and Items=nil
	uiStore.FreezeTranscript()
	uiStore.AppendNotice("frozen item")

	if !uiStore.GetTranscript().Frozen {
		t.Fatalf("expected Frozen=true")
	}
	uiStore.ResetToDraft()

	st = uiStore.GetTranscript()
	if st.Epoch != 1 || st.Frozen || st.Items != nil {
		t.Fatalf("expected Epoch=1, Frozen=false, Items=nil from frozen ResetToDraft, got %+v", st)
	}
}

func TestResetForSessionSwitch(t *testing.T) {
	uiStore := testStore(t)

	uiStore.SetHeaderMeta("1.0.0", "/ws/switch")
	uiStore.SetModelInfo("switch-model", "high")

	// 1. From draft mode: sets Frozen=true, Items=&[Header], preserves Epoch
	uiStore.ResetForSessionSwitch()

	st := uiStore.GetTranscript()
	if st.Epoch != 0 || !st.Frozen || st.Items == nil || len(*st.Items) != 1 {
		t.Fatalf("expected Epoch=0, Frozen=true, 1 Header item, got %+v", st)
	}

	if (*st.Items)[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected Header item at index 0")
	}

	// 2. From frozen mode: increments Epoch, sets Frozen=true, Items=&[Header]
	uiStore.ResetForSessionSwitch()

	st = uiStore.GetTranscript()
	if st.Epoch != 1 || !st.Frozen || st.Items == nil || len(*st.Items) != 1 {
		t.Fatalf("expected Epoch=1, Frozen=true, 1 Header item, got %+v", st)
	}
}

func TestHeaderMetaAndCurrentHeaderData(t *testing.T) {
	st := testStore(t)

	st.SetHeaderMeta("v1.2.3", "/workspace/test")
	st.SetModelInfo("test-model", "high")
	st.SetWorkspaceWarnings(
		[]string{"routine diagnostic", "sandbox warning 1", "sandbox warning 2"},
		"sandbox warning 1",
		"sandbox warning 2",
	)

	hd := st.CurrentHeaderData()
	if hd.Version != "v1.2.3" || hd.Workspace != "/workspace/test" || hd.Model != "test-model" ||
		hd.Thinking != "high" {
		t.Fatalf("unexpected CurrentHeaderData: %+v", hd)
	}

	if len(hd.Warnings) != 2 || hd.Warnings[0] != "sandbox warning 1" || hd.Warnings[1] != "sandbox warning 2" {
		t.Fatalf("unexpected Warnings in CurrentHeaderData: %v", hd.Warnings)
	}

	// ResetApp should preserve warnings, version, and workspace
	st.ResetApp()

	hd = st.CurrentHeaderData()
	if hd.Version != "v1.2.3" || hd.Workspace != "/workspace/test" {
		t.Fatalf("expected Version and Workspace to be preserved, got %+v", hd)
	}

	if len(hd.Warnings) != 2 || hd.Warnings[0] != "sandbox warning 1" || hd.Warnings[1] != "sandbox warning 2" {
		t.Fatalf("expected Warnings to be preserved after ResetApp, got: %v", hd.Warnings)
	}

	// Clearing warnings
	st.SetWorkspaceWarnings(nil)

	hd = st.CurrentHeaderData()
	if len(hd.Warnings) != 0 {
		t.Fatalf("expected Warnings to be empty after SetWorkspaceWarnings(nil), got: %v", hd.Warnings)
	}
}

func TestUseHeaderData(t *testing.T) {
	st := testStore(t)

	st.SetHeaderMeta("v1.0.0", "/ws")
	st.SetModelInfo("model-a", "low")
	st.SetWorkspaceWarnings(nil)

	var lastHeader HeaderData
	Comp := kitex.FC("Comp", func(_ kitex.NoProps) kitex.Node {
		lastHeader = UseHeaderData()
		return kitex.Text("ok")
	})

	env := testutils.NewEnv(t, 80, 24)
	env.Render(Provider(st, Comp()))

	if lastHeader.Version != "v1.0.0" {
		t.Fatalf("expected rendered header version v1.0.0, got %q", lastHeader.Version)
	}

	if len(lastHeader.Warnings) != 0 {
		t.Fatalf("expected 0 warnings initially, got %v", lastHeader.Warnings)
	}

	// Update warnings reactively: publishing store state marks the component
	// dirty, and the next flushed frame re-renders it.
	st.SetWorkspaceWarnings([]string{"routine diagnostic"})
	env.Flush()

	if len(lastHeader.Warnings) != 0 {
		t.Fatalf("routine diagnostic appeared in live header: %v", lastHeader.Warnings)
	}
	st.SetWorkspaceWarnings([]string{"routine diagnostic", "dyn warning"}, "dyn warning")
	t.Cleanup(func() { st.SetWorkspaceWarnings(nil) })
	env.Flush()

	if len(lastHeader.Warnings) != 1 || lastHeader.Warnings[0] != "dyn warning" {
		t.Fatalf("expected reactive update of warnings, got %v", lastHeader.Warnings)
	}
}

func TestAppendTranscriptAutoPrependsHeader(t *testing.T) {
	st := testStore(t)

	st.SetHeaderMeta("v1.0.0", "/workspace/auto-header")
	st.SetModelInfo("auto-model", "medium")

	// In draft mode (!Frozen), appending a notice does NOT auto-prepend a header
	st.AppendNotice("hello world")

	s := st.GetTranscript()
	if s.Items == nil || len(*s.Items) != 1 {
		t.Fatalf("expected 1 item in draft mode, got %v", s.Items)
	}

	if (*s.Items)[0].Kind != TranscriptKindNotice {
		t.Fatalf("expected notice item, got %v", (*s.Items)[0].Kind)
	}

	// In frozen mode, appending to an empty transcript auto-prepends the snapshot header
	st.ClearTranscript()
	st.FreezeTranscript()
	st.AppendNotice("hello world")

	s = st.GetTranscript()
	if s.Items == nil || len(*s.Items) != 2 {
		t.Fatalf("expected 2 items in frozen mode (header + notice), got %v", s.Items)
	}

	items := *s.Items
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
	st.AppendNotice("second line")

	s = st.GetTranscript()
	if len(*s.Items) != 3 {
		t.Fatalf("expected 3 items after second append, got %d", len(*s.Items))
	}
}

func TestClearScreen(t *testing.T) {
	st := testStore(t)

	st.SetHeaderMeta("1.0", "/ws")

	// 1. Empty transcript: ClearScreen should be a no-op
	st.ClearScreen()

	s := st.GetTranscript()
	if s.Epoch != 0 || s.Items != nil {
		t.Fatalf("expected Epoch=0 and nil items on empty ClearScreen, got Epoch=%d, items=%v", s.Epoch, s.Items)
	}

	// 2. Draft transcript (!Frozen): ClearScreen resets Items to nil without incrementing Epoch
	st.AppendNotice("draft notice 1")
	st.AppendNotice("draft notice 2")

	if len(*st.GetTranscript().Items) != 2 {
		t.Fatalf("expected 2 draft notices before clear")
	}
	st.ClearScreen()

	s = st.GetTranscript()
	if s.Epoch != 0 {
		t.Fatalf("expected Epoch=0 after ClearScreen on draft transcript, got %d", s.Epoch)
	}

	if s.Items != nil {
		t.Fatalf("expected nil Items after ClearScreen in draft, got %v", s.Items)
	}

	// 3. Frozen transcript: ClearScreen increments Epoch and resets Items to &[Header]
	st.FreezeTranscript()
	st.AppendNotice("frozen notice")

	if len(*st.GetTranscript().Items) != 2 {
		t.Fatalf("expected 2 items (header + notice) before clear in frozen mode")
	}
	st.ClearScreen()

	s = st.GetTranscript()
	if s.Epoch != 1 {
		t.Fatalf("expected Epoch=1 after ClearScreen on dirty frozen transcript, got %d", s.Epoch)
	}

	if s.Items == nil || len(*s.Items) != 1 || (*s.Items)[0].Kind != TranscriptKindHeader {
		t.Fatalf("expected &[Header] after ClearScreen in frozen mode, got %v", s.Items)
	}

	// 4. Clean frozen transcript (already &[Header]): ClearScreen is a no-op
	st.ClearScreen()

	s = st.GetTranscript()
	if s.Epoch != 1 {
		t.Fatalf("expected Epoch to remain 1 after ClearScreen on clean frozen transcript, got %d", s.Epoch)
	}
}

func TestUseTranscript(t *testing.T) {
	st := testStore(t)

	var renderedEpoch int
	Comp := kitex.FC("Comp", func(_ kitex.NoProps) kitex.Node {
		renderedEpoch = UseTranscript(func(s TranscriptState) int {
			return s.Epoch
		})

		return kitex.Text("ok")
	})

	env := testutils.NewEnv(t, 80, 24)
	env.Render(Provider(st, Comp()))

	if renderedEpoch != 0 {
		t.Fatalf("expected renderedEpoch 0, got %d", renderedEpoch)
	}

	st.ResetTranscript()
	env.Flush()

	if renderedEpoch != 1 {
		t.Fatalf("expected renderedEpoch to update to 1, got %d", renderedEpoch)
	}
}
