package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/ui/state"
)

func TestSeedPermissionsKeepsPerPartChoicesIndependentOfTheSource(t *testing.T) {
	st := testStore(t)

	acc := st.newConversationAccumulator()
	acc.setSessionID("sess-1")

	req := api.PermissionRequest{
		ID:         "perm-parts",
		ToolCallID: "tc-parts",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "go test ./... && git push",
		PerPart:    true,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go test ./...", Covered: true},
			{ID: "p2", Command: "git push", GrantPatterns: []string{"bash(git push *)"}},
		},
	}
	acc.SeedPermissions([]api.PermissionRequest{req})

	req.Parts[1].GrantPatterns[0] = "bash(*)"

	active := st.Slot.Get().Active
	if active == nil {
		t.Fatal("expected an active permission slot")
	}

	got, ok := active.Data.(api.PermissionRequest)
	if !ok || !got.PerPart || len(got.Parts) != 2 {
		t.Fatalf("slot data = %+v, want the per-part request", active.Data)
	}

	if patterns := got.Parts[1].GrantPatterns; !slices.Equal(patterns, []string{"bash(git push *)"}) {
		t.Fatalf("per-part patterns alias the caller's slice: %v", patterns)
	}
}

func TestConversationMediaDeltas(t *testing.T) {
	st := testStore(t)
	acc := st.newConversationAccumulator()
	acc.setSessionID("s")
	first := api.Media{ID: "a", Transcript: "hello"}

	for _, block := range []api.Block{
		{Type: api.BlockAudio, Media: &first},
		{Type: api.BlockVideo, Media: &api.Media{ID: "a"}},
		{Type: api.BlockImage, Media: &api.Media{Thought: true}},
		{Type: api.BlockImage, Media: &api.Media{}},
		{Type: api.BlockAudio, Media: &api.Media{ID: "a", Transcript: " world"}},
		{Type: api.BlockAudio, Media: &api.Media{ID: "a", ByteSize: 12}},
	} {
		acc.applyEvent(api.Event{
			Type: api.EventChunk,
			Payload: api.ChunkEvent{
				SessionID: "s",
				Chunk:     api.Chunk{ID: "m", Content: []api.Block{block}},
			},
		})
	}

	msgs := st.FlushStreamSnapshot().Messages
	if len(msgs) != 1 || len(msgs[0].Parts) != 4 {
		t.Fatalf("unexpected media projection: %+v", msgs)
	}

	parts := msgs[0].Parts
	if parts[0].Media.Media.Transcript != "hello world" ||
		parts[0].Media.Media.ByteSize != 12 ||
		parts[1].Media.BlockType != api.BlockVideo ||
		!parts[2].Media.Media.Thought ||
		first.Transcript != "hello" {
		t.Fatalf("unexpected media: %+v, source: %+v", parts[0].Media, first)
	}
}

func TestThinkingTimelineMetadata(t *testing.T) {
	st := testStore(t)

	acc := st.newConversationAccumulator()
	acc.loadTimeline([]api.TimelineEntry{{
		Kind:     api.TimelineKindThinking,
		Thinking: &api.ThinkingChange{To: &api.ThinkingSetting{Type: "effort", Effort: "high"}},
	}})

	if got := st.Session.Get().Thinking; got != "high" {
		t.Fatal(got)
	}
}

func TestTerminalEventsClearPrompts(t *testing.T) {
	st := testStore(t)

	for _, ev := range []api.Event{
		{Type: api.EventCompleted, Payload: api.CompletedEvent{SessionID: "s"}},
		{Type: api.EventError, Payload: api.ErrorEvent{SessionID: "s", Error: "failed"}},
	} {
		acc := st.newConversationAccumulator()
		acc.setSessionID("s")
		acc.SeedPermissions([]api.PermissionRequest{{ID: "p"}})
		acc.SeedQuestions([]api.QuestionRequest{{ID: "q"}})
		acc.SeedPlanReviews([]api.PlanReviewRequest{{ID: "r"}})
		acc.applyEvent(ev)

		if len(acc.permissions)+len(acc.questions)+len(acc.planReviews) != 0 {
			t.Fatalf("%s left pending prompts", ev.Type)
		}
	}
}

func TestConversationOptimisticUserAndConfirmation(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// 1. Add pending user message
	acc.addPendingUser("user-msg-1", "Hello assistant")

	st := uiStore.FlushStreamSnapshot()
	if !st.Streaming {
		t.Fatal("expected Streaming to be true with pending user message")
	}

	if len(st.Messages) != 1 {
		t.Fatalf("expected 1 stream message, got %+v", st.Messages)
	}

	msg := st.Messages[0]
	if msg.ID != "user-msg-1" || msg.Role != api.RoleUser {
		t.Fatalf("unexpected message: %+v", msg)
	}

	if len(msg.Parts) != 1 || msg.Parts[0].Text == nil || msg.Parts[0].Text.Text != "Hello assistant" {
		t.Fatalf("unexpected message parts: %+v", msg.Parts)
	}

	// Transcript should not yet have the message (only the snapshot header from FreezeTranscript)
	tr := uiStore.Transcript.Get()
	if tr.Items != nil {
		for _, item := range tr.Items {
			if item.Kind == uistate.TranscriptKindMessage {
				t.Fatalf("expected no message in transcript before confirmation")
			}
		}
	}

	// 2. Confirm message via EventEntryAdded
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "user-msg-1",
					Role:      api.RoleUser,
					CreatedAt: time.Now(),
					Content: []api.Block{
						{Type: api.BlockText, Text: "Hello assistant"},
					},
				},
			},
		},
	})

	// Message should now be flushed to Transcript (preceded by auto-prepended Header)
	tr = uiStore.Transcript.Get()
	if len(tr.Items) != 2 {
		t.Fatalf("expected 2 transcript items (header + confirmed msg), got %+v", tr.Items)
	}

	if tr.Items[0].Kind != uistate.TranscriptKindHeader {
		t.Fatalf("expected item 0 kind %q, got %q", uistate.TranscriptKindHeader, tr.Items[0].Kind)
	}

	item := tr.Items[1]
	if item.Kind != uistate.TranscriptKindMessage {
		t.Fatalf("expected item kind %q, got %q", uistate.TranscriptKindMessage, item.Kind)
	}

	confMsg, ok := item.Data.(uistate.Message)
	if !ok || confMsg.ID != "user-msg-1" {
		t.Fatalf("unexpected item data: %+v", item.Data)
	}

	// And pending user message should be cleared from StreamState
	st = uiStore.FlushStreamSnapshot()
	if len(st.Messages) > 0 {
		t.Fatalf("expected 0 stream messages after confirmation, got %d", len(st.Messages))
	}
}

func TestConversationDraftAccumulationAndCompletion(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// Add chunk
	acc.applyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			SessionID: "sess-1",
			Chunk: api.Chunk{
				ID: "asst-1",
				Content: []api.Block{
					{Type: api.BlockReasoning, Text: "Thinking step 1..."},
				},
			},
		},
	})

	st := uiStore.FlushStreamSnapshot()
	if !st.Streaming {
		t.Fatal("expected Streaming to be true during draft chunk")
	}

	if len(st.Messages) != 1 {
		t.Fatalf("expected 1 stream message, got %+v", st.Messages)
	}

	asstMsg := st.Messages[0]
	if asstMsg.Role != api.RoleAssistant || len(asstMsg.Parts) != 1 {
		t.Fatalf("unexpected stream message: %+v", asstMsg)
	}

	if asstMsg.Parts[0].Thought == nil || asstMsg.Parts[0].Thought.Text != "Thinking step 1..." {
		t.Fatalf("unexpected thought part: %+v", asstMsg.Parts[0])
	}

	// Append text chunk
	acc.applyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			SessionID: "sess-1",
			Chunk: api.Chunk{
				ID: "asst-1",
				Content: []api.Block{
					{Type: api.BlockText, Text: "Hello! How can I help?"},
				},
			},
		},
	})

	st = uiStore.FlushStreamSnapshot()

	asstMsg = st.Messages[0]
	if len(asstMsg.Parts) != 2 {
		t.Fatalf("expected 2 parts (thought + text), got %d", len(asstMsg.Parts))
	}

	if asstMsg.Parts[1].Text == nil || asstMsg.Parts[1].Text.Text != "Hello! How can I help?" {
		t.Fatalf("unexpected text part: %+v", asstMsg.Parts[1])
	}

	// Complete turn
	acc.applyEvent(api.Event{
		Type: api.EventCompleted,
		Payload: api.CompletedEvent{
			SessionID: "sess-1",
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if st.Streaming {
		t.Fatal("expected Streaming to be false after completion")
	}
}

func TestConversationCompletedWithUnconfirmedPendingUserEndsTurn(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// A slash command delegated to a subagent never echoes its user message
	// back on this session's stream, so the optimistic message stays unconfirmed.
	acc.addPendingUser("cmd-msg-1", "/commit")

	if !uiStore.FlushStreamSnapshot().Streaming {
		t.Fatal("expected Streaming to be true while the command runs")
	}

	acc.applyEvent(api.Event{
		Type:    api.EventCompleted,
		Payload: api.CompletedEvent{SessionID: "sess-1"},
	})

	st := uiStore.FlushStreamSnapshot()
	if st.Streaming {
		t.Fatal("expected Streaming to be false after completion with an unconfirmed pending user message")
	}

	if st.Status != api.StatusIdle {
		t.Fatalf("expected StatusIdle after completion, got %q", st.Status)
	}

	if len(st.Messages) > 0 {
		t.Fatalf("expected stream messages to be flushed on completion, got %d", len(st.Messages))
	}

	tr := uiStore.Transcript.Get()
	if tr.Items == nil {
		t.Fatal("expected transcript items")
	}
	var flushed *uistate.Message

	for i := range tr.Items {
		if msg, ok := tr.Items[i].Data.(uistate.Message); ok && msg.Role == api.RoleUser {
			flushed = &msg
		}
	}

	if flushed == nil {
		t.Fatalf("expected the unconfirmed user message to be flushed to the transcript, got %+v", tr.Items)
	}

	if flushed.Parts[0].Text == nil || flushed.Parts[0].Text.Text != "/commit" {
		t.Fatalf("unexpected flushed message: %+v", *flushed)
	}
}

// A delegated command now records its invoking message on the parent timeline, so the
// optimistic copy and the server copy can arrive in any order. Each ordering must leave
// exactly one user message in the transcript.
func TestConversationDelegatedCommandUserMessageRecordedOnce(t *testing.T) {
	userEntry := func(id string) api.TimelineEntry {
		return api.TimelineEntry{
			ID:   "entry-" + id,
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        id,
				Role:      api.RoleUser,
				CreatedAt: time.Now().UTC(),
				Content:   []api.Block{{Type: api.BlockText, Text: "/commit"}},
			},
		}
	}
	completed := api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{SessionID: "sess-1"}}
	entryAdded := func(id string) api.Event {
		return api.Event{
			Type:    api.EventEntryAdded,
			Payload: api.EntryAddedEvent{SessionID: "sess-1", Entry: userEntry(id)},
		}
	}

	userMessageCount := func(uiStore *Controller) int {
		count := 0

		tr := uiStore.Transcript.Get()
		if tr.Items != nil {
			for _, item := range tr.Items {
				if msg, ok := item.Data.(uistate.Message); ok && msg.Role == api.RoleUser {
					count++
				}
			}
		}

		if st := uiStore.FlushStreamSnapshot(); st.Messages != nil {
			for _, msg := range st.Messages {
				if msg.Role == api.RoleUser {
					count++
				}
			}
		}

		return count
	}

	t.Run("entry added before completion", func(t *testing.T) {
		uiStore := testStore(t)
		uiStore.FreezeTranscript()

		acc := uiStore.newConversationAccumulator()
		acc.setSessionID("sess-1")
		acc.addPendingUser("cmd-msg-1", "/commit")
		acc.applyEvent(entryAdded("cmd-msg-1"))
		acc.applyEvent(completed)

		if got := userMessageCount(uiStore); got != 1 {
			t.Fatalf("expected 1 user message, got %d", got)
		}

		if uiStore.FlushStreamSnapshot().Streaming {
			t.Fatal("expected Streaming to be false after completion")
		}
	})

	t.Run("completion races ahead of entry added", func(t *testing.T) {
		uiStore := testStore(t)
		uiStore.FreezeTranscript()

		acc := uiStore.newConversationAccumulator()
		acc.setSessionID("sess-1")
		acc.addPendingUser("cmd-msg-1", "/commit")
		acc.applyEvent(completed)
		acc.applyEvent(entryAdded("cmd-msg-1"))

		if got := userMessageCount(uiStore); got != 1 {
			t.Fatalf("expected 1 user message, got %d", got)
		}

		if uiStore.FlushStreamSnapshot().Streaming {
			t.Fatal("expected Streaming to be false after completion")
		}
	})

	t.Run("reload after delegation", func(t *testing.T) {
		uiStore := testStore(t)
		uiStore.FreezeTranscript()

		acc := uiStore.newConversationAccumulator()
		acc.setSessionID("sess-1")
		acc.addPendingUser("cmd-msg-1", "/commit")
		acc.applyEvent(completed)
		acc.loadTimeline([]api.TimelineEntry{userEntry("cmd-msg-1")})

		if got := userMessageCount(uiStore); got != 1 {
			t.Fatalf("expected 1 user message after reload, got %d", got)
		}
	})
}

func TestConversationErrorWithUnconfirmedPendingUserEndsTurn(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	acc.addPendingUser("cmd-msg-err", "/commit")

	acc.applyEvent(api.Event{
		Type:    api.EventError,
		Payload: api.ErrorEvent{SessionID: "sess-1", Error: "command dispatch failed"},
	})

	st := uiStore.FlushStreamSnapshot()
	if st.Streaming {
		t.Fatal("expected Streaming to be false after error with an unconfirmed pending user message")
	}

	if len(st.Messages) > 0 {
		t.Fatalf("expected stream messages to be flushed on error, got %d", len(st.Messages))
	}
}

func TestConversationEventErrorProviderReauthSlot(t *testing.T) {
	st := testStore(t)

	st.FreezeTranscript()

	t.Run("expired_oauth_enqueues_reauth_slot_and_refreshes_warnings", func(t *testing.T) {
		var slots []uistate.SlotItem
		var refreshed int
		acc := st.newIsolatedConversationAccumulator("sess-auth")
		acc.hooks.onEnqueueSlot = func(item uistate.SlotItem) { slots = append(slots, item) }
		acc.hooks.onRefreshWarnings = func() { refreshed++ }

		acc.applyEvent(api.Event{
			Type: api.EventError,
			Payload: api.ErrorEvent{
				SessionID: "sess-auth",
				Error:     `Authentication for provider "codex" has expired.`,
				Code:      api.ErrCodeProviderAuthExpired,
				Provider:  "codex",
			},
		})

		if refreshed != 1 {
			t.Fatalf("onRefreshWarnings called %d times, want 1", refreshed)
		}

		if len(slots) != 1 || slots[0].Kind != uistate.SlotKindProviderReauth || slots[0].ID != "reauth-codex" {
			t.Fatalf("enqueued slots = %+v, want single SlotKindProviderReauth for codex", slots)
		}

		req, ok := slots[0].Data.(uistate.ProviderReauthRequest)
		if !ok || req.Provider != "codex" || !strings.Contains(req.Message, "expired") {
			t.Fatalf("ProviderReauthRequest = %+v, ok=%v", req, ok)
		}
	})

	t.Run("invalid_api_key_refreshes_warnings_without_slot", func(t *testing.T) {
		var slots []uistate.SlotItem
		var refreshed int
		acc := st.newIsolatedConversationAccumulator("sess-auth")
		acc.hooks.onEnqueueSlot = func(item uistate.SlotItem) { slots = append(slots, item) }
		acc.hooks.onRefreshWarnings = func() { refreshed++ }

		acc.applyEvent(api.Event{
			Type: api.EventError,
			Payload: api.ErrorEvent{
				SessionID: "sess-auth",
				Error:     `Authentication failed for provider "openai" (401 Unauthorized).`,
				Code:      api.ErrCodeProviderAuthInvalid,
				Provider:  "openai",
			},
		})

		if refreshed != 1 {
			t.Fatalf("onRefreshWarnings called %d times, want 1", refreshed)
		}

		if len(slots) != 0 {
			t.Fatalf("expected no reauth slot for invalid API key, got %+v", slots)
		}
	})

	t.Run("generic_error_enqueues_nothing", func(t *testing.T) {
		var slots []uistate.SlotItem
		var refreshed int
		acc := st.newIsolatedConversationAccumulator("sess-auth")
		acc.hooks.onEnqueueSlot = func(item uistate.SlotItem) { slots = append(slots, item) }
		acc.hooks.onRefreshWarnings = func() { refreshed++ }

		acc.applyEvent(api.Event{
			Type: api.EventError,
			Payload: api.ErrorEvent{
				SessionID: "sess-auth",
				Error:     "upstream 502 bad gateway",
			},
		})

		if refreshed != 0 || len(slots) != 0 {
			t.Fatalf("generic error triggered refreshed=%d slots=%+v, want 0", refreshed, slots)
		}
	})
}

func TestConversationCancelPendingUser(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	acc.addPendingUser("msg-err", "Failing prompt")

	st := uiStore.FlushStreamSnapshot()
	if len(st.Messages) != 1 {
		t.Fatalf("expected 1 stream message, got %d", len(st.Messages))
	}

	// Cancel on error
	acc.cancelPendingUser("msg-err", errors.New("network error"))

	st = uiStore.FlushStreamSnapshot()
	if len(st.Messages) > 0 {
		t.Fatalf("expected stream messages to be cleared after cancel, got %d", len(st.Messages))
	}

	if st.Streaming {
		t.Fatal("expected Streaming to be false after error cancel")
	}

	// Error banner should be appended to transcript (preceded by auto-prepended Header)
	tr := uiStore.Transcript.Get()
	if len(tr.Items) != 2 {
		t.Fatalf("expected 2 transcript items (header + error), got %+v", tr.Items)
	}

	if tr.Items[0].Kind != uistate.TranscriptKindHeader {
		t.Fatalf("expected item 0 kind %q, got %q", uistate.TranscriptKindHeader, tr.Items[0].Kind)
	}

	if tr.Items[1].Kind != uistate.TranscriptKindError {
		t.Fatalf("expected TranscriptKindError for item 1, got %q", tr.Items[1].Kind)
	}
}

func TestConversationInterruptedTurnFlushesMessages(t *testing.T) {
	st := testStore(t)

	st.FreezeTranscript()

	acc := st.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// 1. User message confirmed
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "u1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "u1",
					Role:      api.RoleUser,
					CreatedAt: time.Now(),
					Content: []api.Block{
						{Type: api.BlockText, Text: "Run a task"},
					},
				},
			},
		},
	})

	// 2. Draft chunks accumulated for assistant
	acc.applyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			SessionID: "sess-1",
			Chunk: api.Chunk{
				ID: "a1",
				Content: []api.Block{
					{Type: api.BlockReasoning, Text: "Thinking partial..."},
				},
			},
		},
	})

	if !st.FlushStreamSnapshot().Streaming {
		t.Fatal("expected Streaming true during draft")
	}

	// 3. Daemon cancels and emits persisted partial assistant message followed by interrupted entry
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "a1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "a1",
					Role:      api.RoleAssistant,
					CreatedAt: time.Now(),
					Content: []api.Block{
						{Type: api.BlockReasoning, Text: "Thinking partial..."},
					},
				},
			},
		},
	})

	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "int-1",
				Kind: api.TimelineKindInterrupted,
			},
		},
	})

	// Streaming should be false
	if st.FlushStreamSnapshot().Streaming {
		t.Fatal("expected Streaming false after TimelineKindInterrupted")
	}

	if len(st.FlushStreamSnapshot().Messages) > 0 {
		t.Fatalf("expected 0 active stream messages, got %d", len(st.FlushStreamSnapshot().Messages))
	}

	// Transcript should have header, user msg, assistant partial msg, and interrupted notice
	tr := st.Transcript.Get()
	if len(tr.Items) != 4 {
		t.Fatalf("expected 4 transcript items (header, user, assistant, interrupted), got %d", len(tr.Items))
	}

	if tr.Items[0].Kind != uistate.TranscriptKindHeader {
		t.Errorf("item 0 kind = %q, want header", tr.Items[0].Kind)
	}

	if tr.Items[1].Kind != uistate.TranscriptKindMessage {
		t.Errorf("item 1 kind = %q, want message", tr.Items[1].Kind)
	}

	if tr.Items[2].Kind != uistate.TranscriptKindMessage {
		t.Errorf("item 2 kind = %q, want message", tr.Items[2].Kind)
	}

	if tr.Items[3].Kind != uistate.TranscriptKindTimeline {
		t.Errorf("item 3 kind = %q, want timeline", tr.Items[3].Kind)
	}
}

func TestConversationInterruptedToolCall(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// User message initiates running turn
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "u-1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "u-1",
					Role:      api.RoleUser,
					CreatedAt: time.Now(),
					Content: []api.Block{
						{Type: api.BlockText, Text: "run sleep"},
					},
				},
			},
		},
	})

	// Assistant message with a tool call
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "a-tool",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "a-tool",
					Role:      api.RoleAssistant,
					CreatedAt: time.Now(),
					Content: []api.Block{
						{
							Type: api.BlockToolCall,
							ToolCall: &api.ToolCall{
								ID:   "call-1",
								Name: "bash",
								Args: map[string]any{"command": "sleep 10"},
							},
						},
					},
				},
			},
		},
	})

	// While running, tool is running and in stream messages
	st := uiStore.FlushStreamSnapshot()
	if len(st.Messages) != 1 {
		t.Fatalf("expected 1 stream message while tool running, got %+v", st.Messages)
	}

	toolPart := st.Messages[0].Parts[0].Tool
	if toolPart == nil || toolPart.Status != uistate.ToolRunning {
		t.Fatalf("expected ToolRunning status, got %+v", toolPart)
	}

	// Now interrupted timeline event arrives
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "int-2",
				Kind: api.TimelineKindInterrupted,
			},
		},
	})

	// Active stream should now be empty
	if len(uiStore.FlushStreamSnapshot().Messages) > 0 {
		t.Fatalf("expected active stream to be empty, got %d", len(uiStore.FlushStreamSnapshot().Messages))
	}

	// Tool message should be flushed to Transcript with ToolInterrupted status!
	tr := uiStore.Transcript.Get()
	if len(tr.Items) != 4 {
		t.Fatalf(
			"expected 4 transcript items (header + user + flushed tool message + interrupted), got %d",
			len(tr.Items),
		)
	}

	if tr.Items[0].Kind != uistate.TranscriptKindHeader {
		t.Fatalf("expected item 0 kind %q, got %q", uistate.TranscriptKindHeader, tr.Items[0].Kind)
	}

	msgItem, ok := tr.Items[2].Data.(uistate.Message)
	if !ok || len(msgItem.Parts) != 1 || msgItem.Parts[0].Tool == nil {
		t.Fatalf("unexpected transcript item 2: %+v", tr.Items[2].Data)
	}

	if msgItem.Parts[0].Tool.Status != uistate.ToolInterrupted {
		t.Fatalf("expected ToolInterrupted, got %q", msgItem.Parts[0].Tool.Status)
	}

	if tr.Items[3].Kind != uistate.TranscriptKindTimeline {
		t.Fatalf("expected TranscriptKindTimeline for item 3, got %q", tr.Items[3].Kind)
	}
}

func TestConversationPermissionSlotEnqueueAndResolution(t *testing.T) {
	st := testStore(t)

	acc := st.newConversationAccumulator()
	acc.setSessionID("sess-1")

	permReq := api.PermissionRequest{
		ID:         "perm-1",
		ToolCallID: "tc-1",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "go test ./...",
	}

	// 1. EventPermissionRequested enqueues SlotKindPermission
	acc.applyEvent(api.Event{
		Type: api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{
			SessionID:   "sess-1",
			Permissions: []api.PermissionRequest{permReq},
		},
	})

	active := st.Slot.Get().Active
	if active == nil || active.Kind != uistate.SlotKindPermission {
		t.Fatalf("expected active SlotKindPermission after EventPermissionRequested, got %+v", active)
	}

	if active.ID != "perm-perm-1" {
		t.Errorf("expected slot ID perm-perm-1, got %q", active.ID)
	}

	if reqData, ok := active.Data.(api.PermissionRequest); !ok || reqData.ID != "perm-1" {
		t.Errorf("expected PermissionRequest in slot Data, got %+v", active.Data)
	}

	// 2. EventEntryAdded with matching tool message removes the permission slot
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-tool-1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:         "msg-tool-1",
					Role:       api.RoleTool,
					ToolCallID: "tc-1",
					CreatedAt:  time.Now(),
				},
			},
		},
	})

	if st.Slot.Get().Active != nil {
		t.Errorf("expected permission slot to be removed after tool message, got %+v", st.Slot.Get().Active)
	}

	// 3. SeedPermissions enqueues SlotKindPermission
	permReq2 := api.PermissionRequest{
		ID:         "perm-2",
		ToolCallID: "tc-2",
		ToolName:   "write_file",
		Action:     api.ActionWrite,
		Target:     "main.go",
	}
	acc.SeedPermissions([]api.PermissionRequest{permReq2})

	active2 := st.Slot.Get().Active
	if active2 == nil || active2.Kind != uistate.SlotKindPermission {
		t.Fatalf("expected active SlotKindPermission after SeedPermissions, got %+v", active2)
	}

	if active2.ID != "perm-perm-2" {
		t.Errorf("expected slot ID perm-perm-2, got %q", active2.ID)
	}

	// 4. DecidePermission removes the slot and removes permission from accumulator
	st.DecidePermission(permReq2, api.PermissionDecision{
		Kind: api.DecisionAllowOnce,
	})

	if st.Slot.Get().Active != nil {
		t.Errorf("expected permission slot to be removed after DecidePermission, got %+v", st.Slot.Get().Active)
	}

	// 5. EventEntryAdded with TimelineKindPermission dequeues permission slot and does NOT append to transcript
	permReq3 := api.PermissionRequest{
		ID:         "perm-3",
		ToolCallID: "tc-3",
		ToolName:   "bash",
		Action:     api.ActionExec,
		Target:     "cat README.md",
	}
	acc.SeedPermissions([]api.PermissionRequest{permReq3})

	if st.Slot.Get().Active == nil || st.Slot.Get().Active.ID != "perm-perm-3" {
		t.Fatalf("expected active slot perm-perm-3, got %+v", st.Slot.Get().Active)
	}

	initialTranscriptCount := 0
	if tr := st.Transcript.Get(); tr.Items != nil {
		initialTranscriptCount = len(tr.Items)
	}

	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-perm-3",
				Kind: api.TimelineKindPermission,
				Permission: &api.PermissionRecord{
					Request: permReq3,
					Decision: api.PermissionDecision{
						RequestID:  "perm-3",
						ToolCallID: "tc-3",
						Kind:       api.DecisionAllowOnce,
					},
				},
			},
		},
	})

	// Permission slot should be removed
	if st.Slot.Get().Active != nil {
		t.Errorf(
			"expected permission slot to be removed after TimelineKindPermission, got %+v",
			st.Slot.Get().Active,
		)
	}

	// Transcript items count should NOT have increased
	afterTranscriptCount := 0
	if tr := st.Transcript.Get(); tr.Items != nil {
		afterTranscriptCount = len(tr.Items)
	}

	if afterTranscriptCount != initialTranscriptCount {
		t.Errorf(
			"expected transcript items not to increase on TimelineKindPermission (was %d, now %d)",
			initialTranscriptCount,
			afterTranscriptCount,
		)
	}
}

func TestConversationOptimisticQueueingAndEventRemovals(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-queue-test")

	// 1. Initial turn starts
	acc.addPendingUser("user-1", "Primary prompt")

	st := uiStore.FlushStreamSnapshot()
	if !st.Streaming {
		t.Fatal("expected Streaming to be true")
	}

	if st.Queue != nil {
		t.Fatalf("expected nil Queue on initial turn, got %+v", st.Queue)
	}

	// 2. Queue user message while turn is running
	acc.addPendingUser("user-2", "Queued prompt message")

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 1 {
		t.Fatalf("expected 1 item in Queue, got %+v", st.Queue)
	}

	q1 := st.Queue[0]
	if q1.ID != "user-2" || q1.Kind != api.QueueKindMessage {
		t.Fatalf("expected QueueKindMessage item user-2, got %+v", q1)
	}

	// 3. Queue command while turn is running
	acc.addPendingCommand("cmd-1", "git status")

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 2 {
		t.Fatalf("expected 2 items in Queue, got %+v", st.Queue)
	}

	q2 := st.Queue[1]
	if q2.ID != "cmd-1" || q2.Kind != api.QueueKindCommand {
		t.Fatalf("expected QueueKindCommand item cmd-1, got %+v", q2)
	}

	// 4. Dedup check: re-adding existing ID does not duplicate
	acc.addPendingUser("user-2", "Queued prompt message")

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 2 {
		t.Fatalf("expected 2 items in Queue after dedup attempt, got %d", len(st.Queue))
	}

	// 5. Cancel user-2 by ID
	acc.cancelPendingUser("user-2", errors.New("network failure"))

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 1 || st.Queue[0].ID != "cmd-1" {
		t.Fatalf("expected only cmd-1 in Queue after cancel, got %+v", st.Queue)
	}

	// 6. EventCommandStarted for cmd-1 removes it from queue and sets pendingCommand
	acc.applyEvent(api.Event{
		Type: api.EventCommandStarted,
		Payload: api.CommandStartedEvent{
			SessionID: "sess-queue-test",
			ID:        "cmd-1",
			Command:   "git status",
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if st.Queue != nil {
		t.Fatalf("expected empty Queue after cmd-1 started, got %+v", st.Queue)
	}

	if st.PendingCommand != "git status" {
		t.Fatalf("expected PendingCommand 'git status', got %q", st.PendingCommand)
	}

	// 7. Enqueue user-3 and remove via EventEntryAdded
	acc.addPendingUser("user-3", "Third message")

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 1 || st.Queue[0].ID != "user-3" {
		t.Fatalf("expected user-3 in Queue, got %+v", st.Queue)
	}

	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-queue-test",
			Entry: api.TimelineEntry{
				ID:   "entry-u3",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "user-3",
					Role:      api.RoleUser,
					CreatedAt: time.Now().UTC(),
					Content: []api.Block{
						{
							Type: api.BlockText,
							Text: "Third message",
						},
					},
				},
			},
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if st.Queue != nil {
		t.Fatalf("expected empty Queue after EventEntryAdded for user-3, got %+v", st.Queue)
	}

	// 8. SeedQueue and CancelTurn
	acc.SeedQueue([]api.QueueItem{
		{
			ID:      "seed-1",
			Kind:    api.QueueKindCommand,
			Command: "ls -l",
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 1 || st.Queue[0].ID != "seed-1" {
		t.Fatalf("expected seed-1 in Queue, got %+v", st.Queue)
	}

	acc.cancelTurn()

	st = uiStore.FlushStreamSnapshot()
	if st.Queue != nil {
		t.Fatalf("expected nil Queue after cancelTurn, got %+v", st.Queue)
	}
}

type trackingRoundTripper struct {
	updateSessionCount atomic.Int32
}

func (t *trackingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPatch {
		t.updateSessionCount.Add(1)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"sess-1","config":{"mode":"acceptEdits"}}`)),
			Header:     make(http.Header),
		}
		resp.Header.Set("Content-Type", "application/json")

		return resp, nil
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"id":"sess-1","config":{"mode":"default"}}`)),
		Header:     make(http.Header),
	}
	resp.Header.Set("Content-Type", "application/json")

	return resp, nil
}

func TestTimelineKindModeDoesNotTriggerUpdateSession(t *testing.T) {
	synctest.Test(t, testTimelineKindModeDoesNotTriggerUpdateSession)
}

func testTimelineKindModeDoesNotTriggerUpdateSession(t *testing.T) {
	st := testStore(t)

	rt := &trackingRoundTripper{}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.sessMu.Lock()
	st.activeClient = c
	st.activeCtx = context.Background()
	st.sessMu.Unlock()

	st.SetSession(&api.Session{
		ID:     "sess-1",
		Config: api.SessionConfig{Mode: api.ModeDefault},
	})

	if st.Session.Get().Config.Mode != api.ModeDefault {
		t.Fatalf("expected ModeDefault, got %s", st.Session.Get().Config.Mode)
	}

	acc := st.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// 1. Receiving api.TimelineKindMode via applyEvent (SSE event)
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-mode-1",
				Kind: api.TimelineKindMode,
				Mode: &api.ModeChange{From: api.ModeDefault, To: api.ModePlan},
			},
		},
	})

	if got := st.Session.Get().Config.Mode; got != api.ModePlan {
		t.Fatalf("expected mode updated to ModePlan by applyEvent, got %q", got)
	}

	// Give any async goroutines time to run
	synctest.Sleep(st.modeDebounceDelay)

	if count := rt.updateSessionCount.Load(); count != 0 {
		t.Fatalf("expected 0 UpdateSession calls from applyEvent TimelineKindMode, got %d", count)
	}

	// 2. Receiving api.TimelineKindMode via loadTimeline
	acc.loadTimeline([]api.TimelineEntry{
		{
			ID:   "entry-mode-2",
			Kind: api.TimelineKindMode,
			Mode: &api.ModeChange{From: api.ModePlan, To: api.ModeAcceptEdits},
		},
	})

	if got := st.Session.Get().Config.Mode; got != api.ModeAcceptEdits {
		t.Fatalf("expected mode updated to ModeAcceptEdits by loadTimeline, got %q", got)
	}

	synctest.Sleep(st.modeDebounceDelay)

	if count := rt.updateSessionCount.Load(); count != 0 {
		t.Fatalf("expected 0 UpdateSession calls from loadTimeline TimelineKindMode, got %d", count)
	}

	// 3. In contrast, calling SetMode directly SHOULD call UpdateSession
	st.SetMode(api.ModeAuto)

	if got := st.Session.Get().Config.Mode; got != api.ModeAuto {
		t.Fatalf("expected mode updated to ModeAuto by SetMode, got %q", got)
	}

	synctest.Sleep(st.modeDebounceDelay)

	if count := rt.updateSessionCount.Load(); count != 1 {
		t.Fatalf("expected 1 UpdateSession call from SetMode, got %d", count)
	}
}

func TestLoadTimelineChronologicalOrderAndToolPairing(t *testing.T) {
	st := testStore(t)

	st.FreezeTranscript()

	acc := st.newConversationAccumulator()
	acc.setSessionID("sess-timeline-order")

	now := time.Now()
	entries := []api.TimelineEntry{
		// 1. User message
		{
			ID:   "e-user",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        "msg-user",
				Role:      api.RoleUser,
				CreatedAt: now,
				Content: []api.Block{
					{Type: api.BlockText, Text: "Please view file"},
				},
			},
		},
		// 2. Assistant tool call
		{
			ID:   "e-assistant-call",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        "msg-assistant-call",
				Role:      api.RoleAssistant,
				CreatedAt: now.Add(time.Second),
				Content: []api.Block{
					{
						Type: api.BlockToolCall,
						ToolCall: &api.ToolCall{
							ID:   "tc-1",
							Name: "view",
							Args: map[string]any{"path": "main.go"},
						},
					},
				},
			},
		},
		// 3. Mode change interleaved between tool call and tool response!
		{
			ID:   "e-mode",
			Kind: api.TimelineKindMode,
			Mode: &api.ModeChange{From: api.ModeDefault, To: api.ModeAcceptEdits},
		},
		// 4. Tool response message
		{
			ID:   "e-tool-resp",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:         "msg-tool-resp",
				Role:       api.RoleTool,
				ToolCallID: "tc-1",
				CreatedAt:  now.Add(2 * time.Second),
				Content: []api.Block{
					{Type: api.BlockText, Text: "package main"},
				},
			},
		},
		// 5. Non-message command
		{
			ID:   "e-cmd",
			Kind: api.TimelineKindCommand,
			Command: &api.CommandRecord{
				Command:  "ls -la",
				ExitCode: 0,
			},
		},
		// 6. Assistant final text message
		{
			ID:   "e-assistant-final",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        "msg-assistant-final",
				Role:      api.RoleAssistant,
				CreatedAt: now.Add(3 * time.Second),
				Content: []api.Block{
					{Type: api.BlockText, Text: "Done viewing file."},
				},
			},
		},
	}

	acc.loadTimeline(entries)

	tr := st.Transcript.Get()
	if tr.Items == nil {
		t.Fatal("expected non-nil transcript items")
	}

	// Filter out the auto-prepended Header item
	var items []uistate.TranscriptItem

	for _, it := range tr.Items {
		if it.Kind != uistate.TranscriptKindHeader {
			items = append(items, it)
		}
	}

	for i, it := range items {
		t.Logf("item %d: ID=%s, Kind=%s", i, it.ID, it.Kind)
	}

	if len(items) != 5 {
		t.Fatalf(
			"expected 5 transcript items (user, assistant-with-tool, mode, cmd, assistant-final), got %d: %+v",
			len(items),
			items,
		)
	}

	// 1. User message
	if items[0].Kind != uistate.TranscriptKindMessage {
		t.Fatalf("expected item 0 to be Message, got %v", items[0].Kind)
	}

	userMsg := items[0].Data.(uistate.Message)
	if userMsg.ID != "msg-user" {
		t.Fatalf("expected item 0 ID msg-user, got %q", userMsg.ID)
	}

	// 2. Assistant message with paired tool call and response
	if items[1].Kind != uistate.TranscriptKindMessage {
		t.Fatalf("expected item 1 to be Message, got %v", items[1].Kind)
	}

	asstMsg := items[1].Data.(uistate.Message)
	if asstMsg.ID != "msg-assistant-call" {
		t.Fatalf("expected item 1 ID msg-assistant-call, got %q", asstMsg.ID)
	}

	if len(asstMsg.Parts) != 1 || asstMsg.Parts[0].Tool == nil {
		t.Fatalf("expected 1 tool part, got %+v", asstMsg.Parts)
	}

	toolPart := asstMsg.Parts[0].Tool
	if toolPart.Call == nil || toolPart.Call.Name != "view" {
		t.Fatalf("expected tool call view, got %+v", toolPart.Call)
	}

	if toolPart.Response == nil {
		t.Fatal("expected tool response to be paired with tool call even with interleaved mode change")
	}

	if toolPart.Status != uistate.ToolSucceeded {
		t.Fatalf("expected ToolSucceeded, got %v", toolPart.Status)
	}

	// 3. Mode change
	if items[2].Kind != uistate.TranscriptKindTimeline {
		t.Fatalf("expected item 2 to be TranscriptKindTimeline (mode), got %v", items[2].Kind)
	}

	modeEntry := items[2].Data.(api.TimelineEntry)
	if modeEntry.ID != "e-mode" || modeEntry.Kind != api.TimelineKindMode {
		t.Fatalf("expected item 2 ID e-mode, got %+v", modeEntry)
	}

	// 4. Command
	if items[3].Kind != uistate.TranscriptKindTimeline {
		t.Fatalf("expected item 3 to be TranscriptKindTimeline (command), got %v", items[3].Kind)
	}

	cmdEntry := items[3].Data.(api.TimelineEntry)
	if cmdEntry.ID != "e-cmd" || cmdEntry.Command == nil || cmdEntry.Command.Command != "ls -la" {
		t.Fatalf("expected command ls -la, got %+v", cmdEntry.Command)
	}

	// 5. Final assistant message
	if items[4].Kind != uistate.TranscriptKindMessage {
		t.Fatalf("expected item 4 to be Message, got %v", items[4].Kind)
	}

	finalMsg := items[4].Data.(uistate.Message)
	if finalMsg.ID != "msg-assistant-final" {
		t.Fatalf("expected item 4 ID msg-assistant-final, got %q", finalMsg.ID)
	}
}

func TestConversationTodosStateAndEvents(t *testing.T) {
	uiStore := testStore(t)

	// 1. SeedTodos
	initialTodos := []api.TodoItem{
		{
			Content:    "Step 1",
			ActiveText: "Doing step 1",
			Status:     "in_progress",
		},
		{
			Content:    "Step 2",
			ActiveText: "Queued step 2",
			Status:     "pending",
		},
	}
	uiStore.SeedTodos(initialTodos)

	st := uiStore.FlushStreamSnapshot()
	if st.Todos == nil {
		t.Fatal("expected non-nil stream.Todos after SeedTodos")
	}

	if len(st.Todos) != 2 || st.Todos[0].Content != "Step 1" || st.Todos[0].Status != "in_progress" {
		t.Fatalf("unexpected stream.Todos: %+v", st.Todos)
	}

	// 2. EventTodosUpdated
	updatedTodos := []api.TodoItem{
		{
			Content:    "Step 1",
			ActiveText: "Doing step 1",
			Status:     "completed",
		},
		{
			Content:    "Step 2",
			ActiveText: "Doing step 2",
			Status:     "in_progress",
		},
	}
	uiStore.ApplyEvent(api.Event{
		Type: api.EventTodosUpdated,
		Payload: api.TodosUpdatedEvent{
			SessionID: "test-sess",
			Todos:     updatedTodos,
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if st.Todos == nil {
		t.Fatal("expected non-nil stream.Todos after EventTodosUpdated")
	}

	if len(st.Todos) != 2 || st.Todos[0].Status != "completed" || st.Todos[1].Status != "in_progress" {
		t.Fatalf("unexpected stream.Todos after update: %+v", st.Todos)
	}

	// 3. Tool response message with todos
	outBytes, _ := json.Marshal(api.TodosOutput{
		Todos: []api.TodoItem{
			{
				Content:    "Step 1",
				ActiveText: "Doing step 1",
				Status:     "completed",
			},
			{
				Content:    "Step 2",
				ActiveText: "Doing step 2",
				Status:     "completed",
			},
		},
		Total:      2,
		Completed:  2,
		InProgress: 0,
		Pending:    0,
		Message:    "All done",
	})
	uiStore.ApplyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "test-sess",
			Entry: api.TimelineEntry{
				ID:   "e-tool-todos",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:                "msg-tool-todos",
					Role:              api.RoleTool,
					ToolCallID:        "call-todos-1",
					Name:              "todos",
					StructuredContent: outBytes,
				},
			},
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if st.Todos == nil {
		t.Fatal("expected non-nil stream.Todos after tool response")
	}

	if len(st.Todos) != 2 || st.Todos[0].Status != "completed" || st.Todos[1].Status != "completed" {
		t.Fatalf("unexpected stream.Todos after tool response: %+v", st.Todos)
	}

	// 4. ResetStream clears todos
	uiStore.ResetStream()

	st = uiStore.FlushStreamSnapshot()
	if st.Todos != nil {
		t.Fatalf("expected nil stream.Todos after ResetStream, got %+v", st.Todos)
	}
}

func TestCompactionEventsAndTimeline(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-comp")

	// 1. EventCompactionStarted sets stream status to StreamRunning and sessionStatus to StatusCompacting
	acc.applyEvent(api.Event{
		Type: api.EventCompactionStarted,
		Payload: api.CompactionStartedEvent{
			SessionID: "sess-comp",
			ID:        "comp-1",
		},
	})

	st := uiStore.FlushStreamSnapshot()
	if !st.Streaming || st.Status != api.StatusCompacting {
		t.Fatalf(
			"expected Streaming=true and Status=StatusCompacting, got Streaming=%v, Status=%q",
			st.Streaming,
			st.Status,
		)
	}

	// 2. EventContextUpdated updates session context
	ctxState := api.ContextState{
		UsedTokens:    45000,
		MaxTokens:     200000,
		OutputLimit:   32000,
		ReserveTokens: 40000,
		TriggerTokens: 160000,
		FreeTokens:    115000,
		Breakdown: api.ContextBreakdown{
			Summary: 15000,
		},
	}
	acc.applyEvent(api.Event{
		Type: api.EventContextUpdated,
		Payload: api.ContextUpdatedEvent{
			SessionID: "sess-comp",
			Context:   ctxState,
		},
	})

	if uiStore.Session.Get().Context.UsedTokens != 45000 ||
		uiStore.Session.Get().Context.Breakdown.Summary != 15000 {
		t.Fatalf("expected session context updated, got %+v", uiStore.Session.Get().Context)
	}

	// 3. EventEntryAdded with TimelineKindCompacted flushes to transcript
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-comp",
			Entry: api.TimelineEntry{
				ID:        "tl-comp-1",
				SessionID: "sess-comp",
				Kind:      api.TimelineKindCompacted,
				Compacted: &api.CompactedRecord{
					BeforeTokens: 140000,
					AfterTokens:  15000,
				},
			},
		},
	})

	tr := uiStore.Transcript.Get()
	if len(tr.Items) == 0 {
		t.Fatalf("expected timeline entry flushed to transcript")
	}

	lastItem := tr.Items[len(tr.Items)-1]
	if lastItem.Kind != uistate.TranscriptKindTimeline {
		t.Fatalf("expected TranscriptKindTimeline, got %v", lastItem.Kind)
	}

	entry, ok := lastItem.Data.(api.TimelineEntry)
	if !ok || entry.Kind != api.TimelineKindCompacted || entry.Compacted.BeforeTokens != 140000 {
		t.Fatalf("unexpected timeline entry data: %+v", lastItem.Data)
	}

	// 4. EventEntryAdded with TimelineKindCacheBroken flushes to transcript
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-comp",
			Entry: api.TimelineEntry{
				ID:        "tl-cb-1",
				SessionID: "sess-comp",
				Kind:      api.TimelineKindCacheBroken,
				CacheBroken: &api.CacheBrokenRecord{
					PrevCached: 50000,
					CurrCached: 0,
				},
			},
		},
	})
	tr = uiStore.Transcript.Get()
	lastItem = tr.Items[len(tr.Items)-1]

	entry, ok = lastItem.Data.(api.TimelineEntry)
	if !ok || entry.Kind != api.TimelineKindCacheBroken || entry.CacheBroken.PrevCached != 50000 {
		t.Fatalf("unexpected cache_broken entry data: %+v", lastItem.Data)
	}
}

func TestDraftFirstMessagePreservesPendingUser(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	// 1. User sends first prompt in draft session (sessionID == "")
	acc.addPendingUser("user-msg-1", "Check what changes are in progress")

	// 2. getOrCreateSession assigns the newly created session ID
	acc.setSessionID("sess-created-1")

	// Pending user message must still be preserved in StreamState
	st := uiStore.FlushStreamSnapshot()
	if len(st.Messages) != 1 || st.Messages[0].Role != api.RoleUser {
		t.Fatalf("expected pending user message preserved after setSessionID, got %+v", st.Messages)
	}

	// 3. Even if the first event received is an assistant chunk (e.g. if user EntryAdded raced),
	// pendingUser is promoted to history and flushed to the transcript before the assistant reply.
	acc.applyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			SessionID: "sess-created-1",
			Chunk: api.Chunk{
				ID:      "asst-1",
				Content: []api.Block{{Type: api.BlockText, Text: "Checking repository..."}},
			},
		},
	})

	tr := uiStore.Transcript.Get()
	if len(tr.Items) < 2 {
		t.Fatalf("expected user message flushed to transcript (after header), got %+v", tr.Items)
	}

	userItem := tr.Items[1]
	if userItem.Kind != uistate.TranscriptKindMessage {
		t.Fatalf("expected TranscriptKindMessage, got %v", userItem.Kind)
	}

	msg, ok := userItem.Data.(uistate.Message)
	if !ok || msg.Role != api.RoleUser || msg.Parts[0].Text.Text != "Check what changes are in progress" {
		t.Fatalf("unexpected flushed user message: %+v", userItem.Data)
	}
}

func runningSubagent() api.Session {
	return api.Session{
		ID:        "sub-1",
		ParentID:  "sess-1",
		Title:     "/commit",
		Status:    api.StatusThinking,
		Activity:  "Staging changes",
		CreatedAt: time.Now(),
		Config:    api.SessionConfig{Agent: "main"},
	}
}

func TestConversationDelegatedWhileWaitingOnSubagent(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	// A delegated command starts a child session and never starts a turn on this
	// one, so the spinner must report the delegation rather than local thinking.
	acc.applyEvent(childUpdated(runningSubagent()))

	acc.addPendingUser("cmd-msg-1", "/commit")

	if st := uiStore.FlushStreamSnapshot(); !st.Delegated {
		t.Fatalf("expected Delegated while a subagent runs, got %+v", st)
	}

	// Once the last child settles, the delegation label must go away even though
	// the parent still has a turn in flight to report the result.
	idle := runningSubagent()
	idle.Status = api.StatusIdle
	idle.Activity = ""
	acc.applyEvent(childUpdated(idle))

	if st := uiStore.FlushStreamSnapshot(); st.Delegated {
		t.Fatalf("expected Delegated to clear after the subagent finished, got %+v", st)
	}

	if !uiStore.FlushStreamSnapshot().Streaming {
		t.Fatal("expected the parent turn to stay in flight after the child finished")
	}
}

func childUpdated(sub api.Session) api.Event {
	return api.Event{
		Type:    api.EventSessionUpdated,
		Payload: api.SessionUpdatedEvent{Session: sub},
	}
}

// The workspace-wide session topic updates children without touching the
// conversation stream, so the label must be republished from there too.
func TestRefreshSubagentStateClearsDelegated(t *testing.T) {
	uiStore := testStore(t)

	uiStore.conversation.setSessionID("sess-1")
	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, runningSubagent()))
	uiStore.conversation.addPendingUser("cmd-msg-1", "/commit")

	if st := uiStore.FlushStreamSnapshot(); !st.Delegated {
		t.Fatalf("expected Delegated while a subagent runs, got %+v", st)
	}

	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent,
		api.Session{ID: "sub-1", ParentID: "sess-1", Status: api.StatusIdle, Config: api.SessionConfig{Agent: "main"}},
	))
	uiStore.refreshSubagentState()

	if st := uiStore.FlushStreamSnapshot(); st.Delegated {
		t.Fatalf("expected Delegated to clear from the session watcher path, got %+v", st)
	}
}

func TestConversationNotDelegatedWithoutSubagents(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	acc.addPendingUser("msg-1", "hello")

	if st := uiStore.FlushStreamSnapshot(); st.Delegated {
		t.Fatalf("expected Delegated false for a plain message, got %+v", st)
	}
}

func TestInvokeAgentSubagentDoesNotMakeIdleParentCancelable(t *testing.T) {
	uiStore := testStore(t)

	bgSub := api.Session{
		ID:        "sub-bg-1",
		ParentID:  "sess-1",
		Title:     "Explore repository",
		Status:    api.StatusThinking,
		Activity:  "Searching files",
		CreatedAt: time.Now(),
		Config:    api.SessionConfig{Agent: "explore"},
	}
	parentSnap := &api.Session{
		ID:        "sess-1",
		Status:    api.StatusIdle,
		Subagents: []api.Session{bgSub},
	}

	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, bgSub))
	uiStore.conversation.setSessionID("sess-1")
	uiStore.conversation.loadTimelineSnapshot(parentSnap, nil, nil)

	if st := uiStore.FlushStreamSnapshot(); st.Streaming || st.Delegated {
		t.Fatalf("idle parent with invoke_agent subagent must not be Streaming or Delegated, got %+v", st)
	}

	uiStore.conversation.ReconcileStreamStatus(parentSnap)

	if st := uiStore.FlushStreamSnapshot(); st.Streaming || st.Delegated {
		t.Fatalf("ReconcileStreamStatus must keep idle parent non-Streaming with invoke_agent subagent, got %+v", st)
	}

	// Sending a regular prompt while an invoke_agent subagent runs must not
	// label the stream as Delegated ("subagent running • esc to cancel").
	uiStore.conversation.addPendingUser("msg-2", "follow-up question")

	if st := uiStore.FlushStreamSnapshot(); !st.Streaming || st.Delegated {
		t.Fatalf("expected regular prompt Streaming=true Delegated=false while invoke_agent subagent runs, got %+v", st)
	}
}

func TestConversationParentTurnClearsDelegated(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, runningSubagent()))
	acc.addPendingUser("cmd-msg-1", "/commit")

	if st := uiStore.FlushStreamSnapshot(); !st.Delegated {
		t.Fatalf("expected Delegated before the parent starts its own turn, got %+v", st)
	}

	// The child finished and enqueued its result, so the parent now streams a
	// turn of its own; that work must be labelled as the parent's again.
	acc.applyEvent(api.Event{
		Type: api.EventChunk,
		Payload: api.ChunkEvent{
			SessionID: "sess-1",
			Chunk:     api.Chunk{ID: "asst-1", Content: []api.Block{{Type: api.BlockText, Text: "Committed."}}},
		},
	})

	if st := uiStore.FlushStreamSnapshot(); st.Delegated {
		t.Fatalf("expected Delegated false once the parent streams, got %+v", st)
	}
}

func TestConversationDelegatedEchoDoesNotMarkParentTurn(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	acc.addPendingUser("cmd-msg-1", "/commit")
	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, runningSubagent()))

	// The daemon records the invocation on the parent timeline before the child
	// starts, so echoing it back must not be read as the parent doing work.
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-1",
			Entry: api.TimelineEntry{
				ID:   "entry-1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:        "cmd-msg-1",
					Role:      api.RoleUser,
					CreatedAt: time.Now().UTC(),
					Content:   []api.Block{{Type: api.BlockText, Text: "/commit"}},
				},
			},
		},
	})

	if st := uiStore.FlushStreamSnapshot(); !st.Delegated {
		t.Fatalf("expected the invocation echo to keep Delegated true, got %+v", st)
	}
}

// Resuming a session replays its whole timeline, which contains assistant
// messages from turns that finished long ago. Replaying them must not be read as
// the session working now, or every later delegated command would be labelled as
// local thinking for the rest of the process.
func TestConversationResumeHistoryDoesNotMarkParentTurn(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")

	acc.loadTimeline([]api.TimelineEntry{
		{
			ID:   "entry-old-user",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID: "old-user", Role: api.RoleUser, CreatedAt: time.Now().UTC(),
				Content: []api.Block{{Type: api.BlockText, Text: "earlier request"}},
			},
		},
		{
			ID:   "entry-old-assistant",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID: "old-assistant", Role: api.RoleAssistant, CreatedAt: time.Now().UTC(),
				Content: []api.Block{{Type: api.BlockText, Text: "earlier answer"}},
			},
		},
	})

	// Now delegate a command the way /commit does: a child starts, and the
	// invoking message is recorded without a parent turn.
	acc.applyEvent(childUpdated(runningSubagent()))
	acc.addPendingUser("cmd-msg-1", "/commit")

	if st := uiStore.FlushStreamSnapshot(); !st.Delegated {
		t.Fatalf("expected Delegated after resuming history and delegating, got %+v", st)
	}
}

// TestReconcileStreamStatusSeedsRunningOnAttach verifies attaching or switching
// to an already-running session publishes the running spinner immediately from
// the session snapshot, without waiting for a live SSE event.
func TestReconcileStreamStatusSeedsRunningOnAttach(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	for _, status := range []api.SessionStatus{
		api.StatusThinking,
		api.StatusExecuting,
		api.StatusGenerating,
		api.StatusCompacting,
	} {
		acc := uiStore.newConversationAccumulator()
		acc.setSessionID("sess-run")

		acc.ReconcileStreamStatus(&api.Session{ID: "sess-run", Status: status})

		st := uiStore.FlushStreamSnapshot()
		if !st.Streaming {
			t.Fatalf("status %s: expected Streaming immediately after snapshot reconcile, got %+v", status, st)
		}

		if st.Status != status {
			t.Fatalf("status %s: published Status = %s, want %s", status, st.Status, status)
		}

		if st.TurnStartedAt.IsZero() {
			t.Fatalf("status %s: expected turn bookkeeping to start with the seeded turn", status)
		}
	}
}

// TestReconcileStreamStatusSettlesStalledStream verifies a stream frozen in
// running (its terminal event was dropped) settles to the snapshot's truth
// instead of spinning forever.
func TestReconcileStreamStatusSettlesStalledStream(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-stall")
	acc.applyEvent(
		api.Event{
			Type:    api.EventStatusChanged,
			Payload: api.StatusChangedEvent{SessionID: "sess-stall", Status: api.StatusThinking},
		},
	)

	if st := uiStore.FlushStreamSnapshot(); !st.Streaming {
		t.Fatalf("expected running stream before settle, got %+v", st)
	}

	acc.ReconcileStreamStatus(&api.Session{ID: "sess-stall", Status: api.StatusIdle})

	if st := uiStore.FlushStreamSnapshot(); st.Streaming || st.Status != api.StatusIdle {
		t.Fatalf("expected settled idle stream, got %+v", st)
	}

	acc.applyEvent(
		api.Event{
			Type:    api.EventStatusChanged,
			Payload: api.StatusChangedEvent{SessionID: "sess-stall", Status: api.StatusExecuting},
		},
	)
	acc.ReconcileStreamStatus(&api.Session{ID: "sess-stall", Status: api.StatusWaitingPermission})

	if st := uiStore.FlushStreamSnapshot(); !st.WaitingPermission {
		t.Fatalf("expected waiting-permission settle, got %+v", st)
	}
}

// TestReconcileStreamStatusKeepsLocalTurnAndWaits verifies reconciliation never
// clobbers a locally started turn, a snapshot-seeded waiting state, or another
// session's snapshot.
func TestReconcileStreamStatusKeepsLocalTurnAndWaits(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-a")
	acc.addPendingUser("user-1", "in flight from this client")

	acc.ReconcileStreamStatus(&api.Session{ID: "sess-a", Status: api.StatusIdle})

	if st := uiStore.FlushStreamSnapshot(); !st.Streaming {
		t.Fatalf("locally started turn must survive an idle snapshot, got %+v", st)
	}

	uiStore.ResetStream()
	acc2 := uiStore.newConversationAccumulator()
	acc2.setSessionID("sess-a")
	acc2.SeedPermissions([]api.PermissionRequest{{ID: "perm-1", ToolCallID: "call-1"}})
	acc2.ReconcileStreamStatus(&api.Session{ID: "sess-a", Status: api.StatusThinking})

	if st := uiStore.FlushStreamSnapshot(); !st.WaitingPermission {
		t.Fatalf("snapshot-seeded waiting state must survive reconcile, got %+v", st)
	}

	uiStore.ResetStream()
	acc3 := uiStore.newConversationAccumulator()
	acc3.setSessionID("sess-a")
	acc3.ReconcileStreamStatus(&api.Session{ID: "sess-b", Status: api.StatusThinking})

	if st := uiStore.FlushStreamSnapshot(); st.Streaming {
		t.Fatalf("snapshot of another session must not seed this session, got %+v", st)
	}
}

// snapshotTimeline builds a journal timeline whose last assistant message has
// an unresolved tool call: exactly what a daemon mid-turn persists.
func snapshotTimeline() []api.TimelineEntry {
	return []api.TimelineEntry{
		{
			ID: "entry-user", Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID: "msg-user", Role: api.RoleUser, CreatedAt: time.Now().UTC(),
				Content: []api.Block{{Type: api.BlockText, Text: "run the tool"}},
			},
		},
		{
			ID: "entry-assistant", Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        "msg-assistant",
				Role:      api.RoleAssistant,
				CreatedAt: time.Now().UTC(),
				Content: []api.Block{
					{
						Type:     api.BlockToolCall,
						ToolCall: &api.ToolCall{ID: "call-1", Name: "bash", Args: map[string]any{"command": "echo hi"}},
					},
				},
			},
		},
	}
}

func streamToolStatus(t *testing.T, uiStore *Controller, want uistate.ToolStatus) {
	t.Helper()

	st := uiStore.FlushStreamSnapshot()
	if st.Messages == nil {
		t.Fatalf("expected stream messages, got nil state %+v", st)
	}

	for _, msg := range st.Messages {
		for _, part := range msg.Parts {
			if part.Tool != nil && part.Tool.ID == "call-1" {
				if part.Tool.Status != want {
					t.Fatalf("stream tool status = %s, want %s", part.Tool.Status, want)
				}

				return
			}
		}
	}
	t.Fatalf("unresolved tool call missing from live stream messages: %+v", st.Messages)
}

func assertNoInterruptedToolInTranscript(t *testing.T, st *Controller) {
	t.Helper()

	items := st.Transcript.Get().Items
	if items == nil {
		return
	}

	for _, item := range items {
		if item.Kind != uistate.TranscriptKindMessage {
			continue
		}

		msg, ok := item.Data.(uistate.Message)
		if !ok {
			continue
		}

		for _, part := range msg.Parts {
			if part.Tool != nil && part.Tool.Status == uistate.ToolInterrupted {
				t.Fatalf("in-flight tool call flushed to scrollback as interrupted: %+v", msg)
			}
		}
	}
}

// Attaching mid-turn must keep the in-flight tool call in the live stream:
// projecting the timeline while the status is still idle used to mark the
// unresolved call interrupted and flush it to scrollback, where the later
// status reconcile duplicated it under the live spinner.
func TestLoadTimelineSnapshotKeepsInFlightToolInStream(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-run")

	acc.loadTimelineSnapshot(&api.Session{ID: "sess-run", Status: api.StatusExecuting}, snapshotTimeline(), nil)

	st := uiStore.FlushStreamSnapshot()
	if !st.Streaming || st.Status != api.StatusExecuting {
		t.Fatalf("expected running stream seeded from snapshot, got %+v", st)
	}
	streamToolStatus(t, uiStore, uistate.ToolRunning)
	assertNoInterruptedToolInTranscript(t, uiStore)
}

// A snapshot waiting on a permission must hydrate the tool call as
// waiting-permission with the request attached, not as interrupted history.
func TestLoadTimelineSnapshotSeedsWaitingPermissionTool(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-perm")

	acc.loadTimelineSnapshot(&api.Session{
		ID:     "sess-perm",
		Status: api.StatusWaitingPermission,
		PendingPermissions: []api.PermissionRequest{
			{ID: "perm-1", ToolCallID: "call-1", ToolName: "bash", Summary: "run echo"},
		},
	}, snapshotTimeline(), nil)

	st := uiStore.FlushStreamSnapshot()
	if !st.WaitingPermission {
		t.Fatalf("expected waiting-permission stream, got %+v", st)
	}
	streamToolStatus(t, uiStore, uistate.ToolWaitingPermission)
	assertNoInterruptedToolInTranscript(t, uiStore)
}

// A parent session executing its own turn while children also run must not be
// labelled as merely delegated: the snapshot proves the parent is working.
func TestLoadTimelineSnapshotRunningSnapshotIsNotDelegated(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")
	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, runningSubagent()))

	acc.loadTimelineSnapshot(&api.Session{ID: "sess-1", Status: api.StatusExecuting}, snapshotTimeline(), nil)

	if st := uiStore.FlushStreamSnapshot(); st.Delegated {
		t.Fatalf("running parent snapshot with running children must not report Delegated, got %+v", st)
	}
}

// ReconcileStreamStatus seeding a running stream is evidence the parent turn
// itself is executing, so delegated labelling must not fire even while child
// subagents are also running.
func TestReconcileStreamStatusRunningSeedsParentTurnActive(t *testing.T) {
	uiStore := testStore(t)

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-1")
	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, runningSubagent()))

	acc.ReconcileStreamStatus(&api.Session{ID: "sess-1", Status: api.StatusExecuting})

	if st := uiStore.FlushStreamSnapshot(); st.Delegated {
		t.Fatalf("snapshot-seeded parent turn must not report Delegated, got %+v", st)
	}
}

// Re-entering a running session must preserve when the active turn started
// (skipping finished turns and between-turn config changes) rather than
// resetting the spinner timer to zero, while still stamping fresh live turns
// after completion.
func TestLoadTimelineSnapshotPreservesInFlightTurnStart(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	now := time.Now().UTC().Truncate(time.Millisecond)
	turn1Start := now.Add(-2 * time.Minute)
	turn1Done := now.Add(-90 * time.Second)
	modelChangeAt := now.Add(-60 * time.Second)
	turn2Start := now.Add(-22 * time.Second)
	assistantAt := now.Add(-18 * time.Second)

	entries := []api.TimelineEntry{
		{
			ID: "e1", Kind: api.TimelineKindMessage, CreatedAt: turn1Start,
			Message: &api.Message{
				ID: "m1", Role: api.RoleUser, CreatedAt: turn1Start,
				Content: []api.Block{{Type: api.BlockText, Text: "first turn"}},
			},
		},
		{
			ID: "e2", Kind: api.TimelineKindTurnCompleted, CreatedAt: turn1Done,
			TurnCompleted: &api.TurnCompletedRecord{TurnID: "t1", Status: api.TurnStatusDone},
		},
		{
			ID: "e3", Kind: api.TimelineKindModel, CreatedAt: modelChangeAt,
			Model: &api.ModelChange{To: "provider/model-b"},
		},
		{
			ID: "e4", Kind: api.TimelineKindMessage, CreatedAt: turn2Start,
			Message: &api.Message{
				ID: "m2", Role: api.RoleUser, CreatedAt: turn2Start,
				Content: []api.Block{{Type: api.BlockText, Text: "second turn"}},
			},
		},
		{
			ID: "e5", Kind: api.TimelineKindMessage, CreatedAt: assistantAt,
			Message: &api.Message{
				ID:        "m3",
				Role:      api.RoleAssistant,
				CreatedAt: assistantAt,
				Content: []api.Block{
					{
						Type:     api.BlockToolCall,
						ToolCall: &api.ToolCall{ID: "call-1", Name: "bash", Args: map[string]any{"command": "sleep 5"}},
					},
				},
			},
		},
	}

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-timer")
	acc.loadTimelineSnapshot(&api.Session{
		ID:        "sess-timer",
		Status:    api.StatusExecuting,
		CreatedAt: turn1Start,
		UpdatedAt: assistantAt,
	}, entries, nil)

	st := uiStore.FlushStreamSnapshot()
	if !st.TurnStartedAt.Equal(turn2Start) {
		t.Fatalf("TurnStartedAt = %v, want %v", st.TurnStartedAt, turn2Start)
	}

	acc.applyEvent(api.Event{
		Type:    api.EventCompleted,
		Payload: api.CompletedEvent{SessionID: "sess-timer"},
	})

	if got := uiStore.FlushStreamSnapshot().TurnStartedAt; !got.IsZero() {
		t.Fatalf("expected TurnStartedAt cleared on completion, got %v", got)
	}

	beforeLive := time.Now()
	acc.addPendingUser("m4", "third turn")

	if got := uiStore.FlushStreamSnapshot().TurnStartedAt; got.Before(beforeLive) {
		t.Fatalf("live turn TurnStartedAt = %v, want >= %v", got, beforeLive)
	}
}

func TestSubagentConversationLoadTimelineSnapshotSeedsTurnStart(t *testing.T) {
	st := testStore(t)

	subStart := time.Now().UTC().Add(-35 * time.Second).Truncate(time.Millisecond)
	conv := st.NewSubagentConversation("sub-timer")
	conv.LoadTimelineSnapshot(&api.Session{
		ID:        "sub-timer",
		Status:    api.StatusThinking,
		CreatedAt: subStart,
		UpdatedAt: subStart,
	}, []api.TimelineEntry{
		{
			ID: "e-sub", Kind: api.TimelineKindMessage, CreatedAt: subStart,
			Message: &api.Message{
				ID: "m-sub", Role: api.RoleUser, CreatedAt: subStart,
				Content: []api.Block{{Type: api.BlockText, Text: "inspect changes"}},
			},
		},
	}, nil)

	if !conv.IsStreaming() {
		t.Fatal("expected SubagentConversation to be streaming immediately from snapshot")
	}

	startedAt, _, _ := conv.TurnStats()
	if !startedAt.Equal(subStart) {
		t.Fatalf("SubagentConversation TurnStats startedAt = %v, want %v", startedAt, subStart)
	}
}

func TestConversationPermissionReviewProjectionAndNetTimeline(t *testing.T) {
	st := testStore(t)

	review := &api.PermissionReview{
		RequestID:     "perm-tool-1",
		Source:        "decision_model",
		Verdict:       "approve_once",
		Model:         "typesafe/jev-latest",
		DecisionScope: "system",
		RubricDigest:  "deadbeef",
		Probability:   0.96,
		Threshold:     0.90,
		LatencyMs:     42,
	}
	netReview := &api.PermissionReview{
		RequestID:     "perm-net-1",
		Source:        "decision_model",
		Verdict:       "approve_once",
		Model:         "typesafe/jev-latest",
		DecisionScope: "system",
		Probability:   0.97,
		Threshold:     0.90,
		LatencyMs:     18,
	}

	entries := []api.TimelineEntry{
		{
			ID:   "e-asst",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:   "m-asst",
				Role: api.RoleAssistant,
				Content: []api.Block{{
					Type: api.BlockToolCall,
					ToolCall: &api.ToolCall{
						ID:   "tc-1",
						Name: "bash",
						Args: map[string]any{"command": "rm -rf build"},
					},
				}},
			},
		},
		{
			ID:   "e-net",
			Kind: api.TimelineKindPermission,
			Permission: &api.PermissionRecord{
				Request: api.PermissionRequest{
					ID:       "perm-net-1",
					ToolName: "net",
					Action:   api.ActionNet,
					Target:   "registry.npmjs.org",
				},
				Decision: api.PermissionDecision{RequestID: "perm-net-1", Kind: api.DecisionAllowOnce},
				Review:   netReview,
			},
		},
		{
			ID:   "e-tool",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:               "m-tool",
				Role:             api.RoleTool,
				ToolCallID:       "tc-1",
				Name:             "bash",
				Content:          []api.Block{{Type: api.BlockText, Text: "ok"}},
				PermissionReview: review,
			},
		},
	}

	acc := st.newConversationAccumulator()
	acc.setSessionID("sess-review")
	acc.loadTimelineSnapshot(&api.Session{ID: "sess-review", Status: api.StatusIdle}, entries, nil)

	tr := st.Transcript.Get()
	if tr.Items == nil {
		t.Fatal("expected transcript items")
	}
	var sawNetTimeline bool
	var sawToolReview *api.PermissionReview

	for _, item := range tr.Items {
		if item.Kind == uistate.TranscriptKindTimeline {
			if e, ok := item.Data.(api.TimelineEntry); ok && e.ID == "e-net" {
				sawNetTimeline = true
			}
		}

		if item.Kind == uistate.TranscriptKindMessage {
			if m, ok := item.Data.(uistate.Message); ok {
				for _, p := range m.Parts {
					if p.Tool != nil && p.Tool.ID == "tc-1" {
						sawToolReview = p.Tool.PermissionReview
					}
				}
			}
		}
	}

	if !sawNetTimeline {
		t.Fatal("expected TimelineKindPermission for net with Review to be appended to transcript")
	}

	if sawToolReview == nil || sawToolReview.Model != "typesafe/jev-latest" || sawToolReview.Probability != 0.96 {
		t.Fatalf("expected ToolPart.PermissionReview preserved, got %+v", sawToolReview)
	}

	// Also verify live EventEntryAdded for net auto-approval appends to transcript.
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-review",
			Entry: api.TimelineEntry{
				ID:   "e-net-live",
				Kind: api.TimelineKindPermission,
				Permission: &api.PermissionRecord{
					Request: api.PermissionRequest{
						ID:       "perm-net-2",
						ToolName: "net",
						Action:   api.ActionNet,
						Target:   "proxy.golang.org",
					},
					Decision: api.PermissionDecision{RequestID: "perm-net-2", Kind: api.DecisionAllowOnce},
					Review:   netReview,
				},
			},
		},
	})
	var sawLiveNet bool

	for _, item := range st.Transcript.Get().Items {
		if item.Kind == uistate.TranscriptKindTimeline {
			if e, ok := item.Data.(api.TimelineEntry); ok && e.ID == "e-net-live" {
				sawLiveNet = true
			}
		}
	}

	if !sawLiveNet {
		t.Fatal("expected live TimelineKindPermission for net with Review to append to transcript")
	}

	// Verify TimelineKindPermission with ToolCallID + Review populates ToolPart.PermissionReview
	// even when the subsequent tool message (e.g. exit_plan_mode) omits PermissionReview.
	st.Transcript.Reset()
	st.ResetStream()
	planAcc := st.newConversationAccumulator()
	planAcc.setSessionID("sess-plan-review")
	planRev := &api.PermissionReview{
		RequestID:     "perm-plan-1",
		Source:        "decision_model",
		Verdict:       "approve_once",
		Model:         "typesafe/jev-latest",
		DecisionScope: "system",
		Probability:   0.95,
		Threshold:     0.90,
	}
	planAcc.loadTimelineSnapshot(&api.Session{ID: "sess-plan-review", Status: api.StatusIdle}, []api.TimelineEntry{
		{
			ID:   "e-p-asst",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:   "m-p-asst",
				Role: api.RoleAssistant,
				Content: []api.Block{{
					Type:     api.BlockToolCall,
					ToolCall: &api.ToolCall{ID: "tc-exit-plan", Name: "exit_plan_mode"},
				}},
			},
		},
		{
			ID:   "e-p-perm",
			Kind: api.TimelineKindPermission,
			Permission: &api.PermissionRecord{
				Request: api.PermissionRequest{
					ID:         "perm-plan-1",
					ToolCallID: "tc-exit-plan",
					ToolName:   "exit_plan_mode",
				},
				Decision: api.PermissionDecision{
					RequestID:  "perm-plan-1",
					ToolCallID: "tc-exit-plan",
					Kind:       api.DecisionAllowOnce,
				},
				Review: planRev,
			},
		},
		{
			ID:   "e-p-tool",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:         "m-p-tool",
				Role:       api.RoleTool,
				ToolCallID: "tc-exit-plan",
				Name:       "exit_plan_mode",
				Content:    []api.Block{{Type: api.BlockText, Text: "approved"}},
			},
		},
	}, nil)
	var gotPlanReview *api.PermissionReview

	for _, item := range st.Transcript.Get().Items {
		if item.Kind == uistate.TranscriptKindMessage {
			if m, ok := item.Data.(uistate.Message); ok {
				for _, p := range m.Parts {
					if p.Tool != nil && p.Tool.ID == "tc-exit-plan" {
						gotPlanReview = p.Tool.PermissionReview
					}
				}
			}
		}
	}

	if gotPlanReview == nil || gotPlanReview.RequestID != "perm-plan-1" {
		t.Fatalf("expected ToolPart.PermissionReview populated from TimelineKindPermission, got %+v", gotPlanReview)
	}
}

func TestConversationChunkFrames(t *testing.T) {
	st := testStore(t)

	synctest.Test(t, func(t *testing.T) {
		acc := st.newConversationAccumulator()
		acc.frame = 25 * time.Millisecond
		var frames []string
		acc.hooks.onPublishStream = func(state uistate.StreamState) {
			if state.Messages != nil {
				frames = append(frames, state.Messages[0].Parts[0].Text.Text)
			}
		}
		chunk := api.Event{Type: api.EventChunk, Payload: api.ChunkEvent{Chunk: api.Chunk{
			Content: []api.Block{{Type: api.BlockText, Text: "x"}},
		}}}
		acc.applyEvent(chunk)
		acc.applyEvent(chunk)
		acc.applyEvent(chunk)
		acc.mu.Lock()
		leading := slices.Clone(frames)
		acc.mu.Unlock()

		if !slices.Equal(leading, []string{"x"}) {
			t.Fatalf("leading frames: %v", leading)
		}
		synctest.Sleep(acc.frame)

		if !slices.Equal(frames, []string{"x", "xxx"}) {
			t.Fatalf("trailing frames: %v", frames)
		}
		acc.applyEvent(chunk)
		acc.applyEvent(api.Event{Type: api.EventCompleted, Payload: api.CompletedEvent{}})

		if frames[len(frames)-1] != "xxxx" || acc.timer != nil {
			t.Fatalf("pending frame: %v", frames)
		}
	})
}

func TestConversationSnapshotPrunesOrderedBatch(t *testing.T) {
	st := testStore(t)

	acc := st.newConversationAccumulator()
	message := api.TimelineEntry{Kind: api.TimelineKindMessage, Message: &api.Message{ID: "m", Role: api.RoleUser}}
	entry := api.TimelineEntry{Kind: api.TimelineKindInterrupted, ID: "i"}
	acc.loadTimeline([]api.TimelineEntry{message, entry, message, entry})

	items := st.Transcript.Get().Items
	if len(acc.messages) != 0 || len(items) != 2 || items[0].ID != "m" || items[1].ID != "i" {
		t.Fatalf("remaining=%d, transcript=%v", len(acc.messages), items)
	}
}

func BenchmarkConversationDraftBurst(b *testing.B) {
	st := testStore(b)

	acc := st.newIsolatedConversationAccumulator("bench")
	chunk := api.Chunk{Content: []api.Block{{Type: api.BlockText, Text: "delta"}}}
	b.ReportAllocs()
	for b.Loop() {
		for range 1024 {
			if err := acc.addChunkLocked(chunk); err != nil {
				b.Fatal(err)
			}
		}
		acc.discardDraftLocked()
	}
}

func TestPermissionResyncReconcilesSlots(t *testing.T) {
	st := testStore(t)

	acc := st.newConversationAccumulator()
	acc.setSessionID("session")
	old := api.PermissionRequest{ID: "old", ToolCallID: "old-call"}
	current := api.PermissionRequest{ID: "new", ToolCallID: "new-call"}
	q := api.QuestionRequest{
		ID:         "question",
		ToolCallID: "question-call",
		Questions:  []api.Question{{Type: "text", Question: "Why?"}},
	}
	acc.SeedPermissions([]api.PermissionRequest{old})
	acc.SeedQuestions([]api.QuestionRequest{q})
	acc.reconcilePermissions([]api.PermissionRequest{current})

	if len(acc.permissions) != 1 || acc.permissions[0].ID != current.ID || !st.FlushStreamSnapshot().WaitingPermission {
		t.Fatalf("permission resync failed: %+v", acc.permissions)
	}

	if len(st.Slot.Get().Queue) != 2 {
		t.Fatalf("unexpected queue: %+v", st.Slot.Get())
	}

	for _, item := range st.Slot.Get().Queue {
		if item.ID == permSlotID(old.ID) {
			t.Fatal("stale permission still queued")
		}
	}
	acc.reconcilePermissions(nil)

	if len(acc.permissions) != 0 || st.FlushStreamSnapshot().WaitingPermission ||
		!st.FlushStreamSnapshot().WaitingQuestion {
		t.Fatalf("question waiting state lost: %+v", st.FlushStreamSnapshot())
	}
}

func TestQuestionEventsAndSessionReconciliation(t *testing.T) {
	st := testStore(t)

	acc := st.newConversationAccumulator()
	acc.setSessionID("session")
	q := api.QuestionRequest{
		ID:         "q1",
		ToolCallID: "call1",
		Questions:  []api.Question{{Type: "confirm", Question: "Proceed?"}},
	}
	p := api.PermissionRequest{ID: "p1", ToolCallID: "call2"}
	acc.SeedPermissions([]api.PermissionRequest{p})
	acc.applyEvent(
		api.Event{
			Type:    api.EventQuestionRequested,
			Payload: api.QuestionRequestedEvent{SessionID: "other", Questions: []api.QuestionRequest{q}},
		},
	)

	if len(acc.questions) != 0 {
		t.Fatal("accepted another session's question")
	}
	acc.applyEvent(
		api.Event{
			Type:    api.EventQuestionRequested,
			Payload: api.QuestionRequestedEvent{SessionID: "session", Questions: []api.QuestionRequest{q}},
		},
	)
	acc.applyEvent(
		api.Event{
			Type:    api.EventQuestionRequested,
			Payload: api.QuestionRequestedEvent{SessionID: "session", Questions: []api.QuestionRequest{q}},
		},
	)

	if len(acc.questions) != 1 || len(st.Slot.Get().Queue) != 2 {
		t.Fatalf("unexpected queue: %+v", st.Slot.Get())
	}
	acc.removePermission(p.ID)
	st.Slot.Update(kites.Bind((*uistate.SlotState).Remove, permSlotID(p.ID)))

	if st.Slot.Get().Active == nil || st.Slot.Get().Active.ID != questionSlotID(q.ID) ||
		!st.FlushStreamSnapshot().WaitingQuestion {
		t.Fatalf("question not active: %+v", st.Slot.Get())
	}
	acc.applyEvent(
		api.Event{
			Type: api.EventEntryAdded,
			Payload: api.EntryAddedEvent{
				SessionID: "session",
				Entry: api.TimelineEntry{
					ID:       "answer",
					Kind:     api.TimelineKindQuestion,
					Question: &api.QuestionRecord{Request: q},
				},
			},
		},
	)

	if st.Slot.Get().Active != nil || len(acc.questions) != 0 {
		t.Fatalf("resolved question remains: %+v", st.Slot.Get())
	}
	acc.applyEvent(
		api.Event{
			Type:    api.EventQuestionRequested,
			Payload: api.QuestionRequestedEvent{SessionID: "session", Questions: []api.QuestionRequest{q}},
		},
	)

	if st.Slot.Get().Active != nil {
		t.Fatal("replayed event restored a resolved question")
	}
	acc.SeedQuestions([]api.QuestionRequest{q})
	acc.SeedQuestions(nil)

	if st.Slot.Get().Active != nil || len(acc.questions) != 0 {
		t.Fatal("reconciliation did not remove stale question")
	}
}

func TestQuestionRecordsStayWithToolOnReload(t *testing.T) {
	st := testStore(t)

	q1 := api.QuestionRequest{
		ID:         "q1",
		ToolCallID: "call1",
		Questions:  []api.Question{{Type: "text", Question: "Why?"}},
	}
	q2 := api.QuestionRequest{
		ID:         "q2",
		ToolCallID: "call2",
		Questions:  []api.Question{{Type: "text", Question: "Where?"}},
	}
	record := api.QuestionRecord{
		Request:  q1,
		Response: api.QuestionResponse{Answers: []api.QuestionAnswer{{Question: "Why?", Text: "Because"}}},
	}
	message := &api.Message{ID: "assistant", Role: api.RoleAssistant, Content: []api.Block{
		{Type: api.BlockToolCall, ToolCall: &api.ToolCall{ID: "call1", Name: "ask_question"}},
		{Type: api.BlockToolCall, ToolCall: &api.ToolCall{ID: "call2", Name: "ask_question"}},
	}}
	entries := []api.TimelineEntry{
		{ID: "assistant-entry", Kind: api.TimelineKindMessage, Message: message},
		{ID: "question-entry", Kind: api.TimelineKindQuestion, Question: &record},
	}
	acc := st.newConversationAccumulator()
	acc.setSessionID("session")
	acc.loadTimeline(entries, []api.QuestionRequest{q2})

	if len(st.FlushStreamSnapshot().Messages) != 1 {
		t.Fatalf("pending tools not in stream: %+v", st.FlushStreamSnapshot())
	}

	parts := st.FlushStreamSnapshot().Messages[0].Parts
	if len(parts) != 2 || parts[0].Tool.Question == nil ||
		parts[0].Tool.Question.Response.Answers[0].Text != "Because" ||
		parts[1].Tool.Question != nil {
		t.Fatalf("question records not paired: %+v", parts)
	}

	if st.Transcript.Get().Items != nil {
		t.Fatalf("question record duplicated in transcript: %+v", st.Transcript.Get().Items)
	}
	acc.applyEvent(
		api.Event{
			Type: api.EventEntryAdded,
			Payload: api.EntryAddedEvent{
				SessionID: "session",
				Entry: api.TimelineEntry{
					ID:   "q2-answer",
					Kind: api.TimelineKindQuestion,
					Question: &api.QuestionRecord{
						Request: q2,
						Response: api.QuestionResponse{
							Answers: []api.QuestionAnswer{{Question: "Where?", Text: "Here"}},
						},
					},
				},
			},
		},
	)

	if st.FlushStreamSnapshot().Messages == nil || st.FlushStreamSnapshot().Messages[0].Parts[1].Tool.Question == nil {
		t.Fatal("live answer was not paired with its tool")
	}
}

func TestPlanReviewEventsHydrationAndSubmit(t *testing.T) {
	st := testStore(t)

	pr := api.PlanReviewRequest{
		ID:         "pr-1",
		ToolCallID: "tc-exit-1",
		Path:       "plans/feature.md",
		Content:    "# Plan\n",
	}

	acc := st.newConversationAccumulator()
	acc.setSessionID("session")
	acc.applyEvent(api.Event{
		Type:    api.EventPlanReviewRequested,
		Payload: api.PlanReviewRequestedEvent{SessionID: "other", PlanReviews: []api.PlanReviewRequest{pr}},
	})

	if len(acc.planReviews) != 0 {
		t.Fatal("accepted another session's plan review")
	}
	acc.applyEvent(api.Event{
		Type:    api.EventPlanReviewRequested,
		Payload: api.PlanReviewRequestedEvent{SessionID: "session", PlanReviews: []api.PlanReviewRequest{pr}},
	})

	if st.Slot.Get().Active == nil || st.Slot.Get().Active.Kind != uistate.SlotKindPlanReview ||
		!st.FlushStreamSnapshot().WaitingPlanReview ||
		st.FlushStreamSnapshot().WaitingQuestion {
		t.Fatalf(
			"plan review slot/stream mismatch: slot=%+v stream=%+v",
			st.Slot.Get().Active,
			st.FlushStreamSnapshot(),
		)
	}
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "session",
			Entry: api.TimelineEntry{
				ID:   "pr-entry",
				Kind: api.TimelineKindPlanReview,
				PlanReview: &api.PlanReviewRecord{
					Request: pr,
					Decision: api.PlanReviewDecision{
						RequestID:  pr.ID,
						ToolCallID: pr.ToolCallID,
						Approved:   true,
						Mode:       api.ModeAcceptEdits,
					},
				},
			},
		},
	})

	if st.Slot.Get().Active != nil || len(acc.planReviews) != 0 || st.FlushStreamSnapshot().WaitingPlanReview {
		t.Fatalf(
			"resolved plan review remains: slot=%+v stream=%+v",
			st.Slot.Get().Active,
			st.FlushStreamSnapshot(),
		)
	}

	if st.Transcript.Get().Items != nil {
		t.Fatalf("TimelineKindPlanReview should not append to transcript: %+v", st.Transcript.Get().Items)
	}

	// Verify SubmitPlanReview sends SendRequest{PlanReview: ...}
	payload := make(chan api.SendRequest, 1)
	rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
		var body api.SendRequest
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		payload <- body

		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{}`)),
		}, nil
	}}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatal(err)
	}
	st.sessMu.Lock()
	st.activeClient, st.activeCtx = c, context.Background()
	st.sessMu.Unlock()
	st.SetSession(&api.Session{ID: "session"})
	st.conversation.setSessionID("session")
	st.conversation.SeedPlanReviews([]api.PlanReviewRequest{pr})
	done := make(chan error, 1)
	st.SubmitPlanReview(pr, api.PlanReviewDecision{Approved: true, Mode: api.ModeAuto}, func(err error) { done <- err })

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("submission timed out")
	}

	got := <-payload
	if got.PlanReview == nil || got.PlanReview.RequestID != pr.ID || got.PlanReview.ToolCallID != pr.ToolCallID ||
		!got.PlanReview.Approved ||
		got.PlanReview.Mode != api.ModeAuto {
		t.Fatalf("unexpected payload: %+v", got.PlanReview)
	}
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent,
		api.Session{ID: "child", Status: api.StatusWaitingPlanReview, PendingPlanReviews: []api.PlanReviewRequest{pr}},
	))
	st.SubmitSubagentPlanReview("child", pr, api.PlanReviewDecision{Approved: true}, func(err error) { done <- err })

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("child submission timed out")
	}

	child := <-payload
	if child.PlanReview == nil || child.PlanReview.RequestID != pr.ID || child.PlanReview.ToolCallID != pr.ToolCallID ||
		len(st.Session.Get().WaitingSubagents()) != 0 {
		t.Fatal(child)
	}

	if st.Slot.Get().Active != nil {
		t.Fatal("successful submission did not remove slot")
	}
}

func TestCompletionTimelineEntriesLiveAndResume(t *testing.T) {
	uiStore := testStore(t)
	uiStore.FreezeTranscript()

	acc := uiStore.newConversationAccumulator()
	acc.setSessionID("sess-bg")

	subEntry := api.TimelineEntry{
		ID:        "tl-sub-1",
		SessionID: "sess-bg",
		Kind:      api.TimelineKindSubagentCompleted,
		CreatedAt: time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC),
		SubagentCompleted: &api.SubagentCompletedRecord{
			SessionID:  "sub-1",
			Agent:      "explore",
			Title:      "Inspect auth flow",
			ModelLabel: "Sonnet 4",
			Status:     api.SubagentStatusCompleted,
			DurationMs: 14000,
		},
	}
	taskEntry := api.TimelineEntry{
		ID:        "tl-task-1",
		SessionID: "sess-bg",
		Kind:      api.TimelineKindTaskCompleted,
		CreatedAt: time.Date(2026, 4, 1, 10, 0, 5, 0, time.UTC),
		TaskCompleted: &api.TaskCompletedRecord{
			TaskID:     "task-1",
			Kind:       "bash",
			Title:      "Run unit tests",
			Command:    "go test ./...",
			Status:     api.TaskStatusFailed,
			ExitCode:   2,
			DurationMs: 4200,
			Error:      "exit status 2",
		},
	}

	// 1. Resume via loadTimeline flushes both entries in order.
	acc.loadTimeline([]api.TimelineEntry{subEntry, taskEntry})

	// 2. Re-delivering the same entries via live SSE must not duplicate them.
	acc.applyEvent(api.Event{
		Type:    api.EventEntryAdded,
		Payload: api.EntryAddedEvent{SessionID: "sess-bg", Entry: subEntry},
	})
	acc.applyEvent(api.Event{
		Type:    api.EventEntryAdded,
		Payload: api.EntryAddedEvent{SessionID: "sess-bg", Entry: taskEntry},
	})

	// 3. A brand new live completion entry appends once.
	liveSub := api.TimelineEntry{
		ID:        "tl-sub-2",
		SessionID: "sess-bg",
		Kind:      api.TimelineKindSubagentCompleted,
		CreatedAt: time.Date(2026, 4, 1, 10, 1, 0, 0, time.UTC),
		SubagentCompleted: &api.SubagentCompletedRecord{
			SessionID: "sub-2",
			Agent:     "general",
			Title:     "Refactor tests",
			Status:    api.SubagentStatusCanceled,
		},
	}
	acc.applyEvent(api.Event{
		Type:    api.EventEntryAdded,
		Payload: api.EntryAddedEvent{SessionID: "sess-bg", Entry: liveSub},
	})

	var timelineEntries []api.TimelineEntry

	for _, item := range uiStore.Transcript.Get().Items {
		if item.Kind == uistate.TranscriptKindTimeline {
			if e, ok := item.Data.(api.TimelineEntry); ok {
				timelineEntries = append(timelineEntries, e)
			}
		}
	}

	if len(timelineEntries) != 3 {
		t.Fatalf(
			"expected 3 deduplicated completion timeline items, got %d (%+v)",
			len(timelineEntries),
			timelineEntries,
		)
	}

	if timelineEntries[0].ID != "tl-sub-1" ||
		timelineEntries[1].ID != "tl-task-1" ||
		timelineEntries[2].ID != "tl-sub-2" {
		t.Fatalf("unexpected timeline order/IDs: %+v", timelineEntries)
	}

	// 4. Completion entries sit between turns and must not anchor inFlightTurnStart.
	if got := inFlightTurnStart(nil, []api.TimelineEntry{subEntry, taskEntry}); !got.IsZero() {
		t.Fatalf("inFlightTurnStart = %v, want zero for between-turn completion markers", got)
	}
}

func TestConversationQueueFiltersActiveCommandAndMarksParentTurn(t *testing.T) {
	uiStore := testStore(t)
	acc := uiStore.conversation
	acc.setSessionID("sess-cmd-queue")

	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, api.Session{
		ID:       "sub-1",
		ParentID: "sess-cmd-queue",
		Title:    "/review",
		Status:   api.StatusThinking,
		Config:   api.SessionConfig{Agent: "main"},
	}))

	// 1. Sending a direct command while idle marks the parent turn active.
	acc.addPendingCommand("cmd-active", "go test ./...")

	st := uiStore.FlushStreamSnapshot()
	if st.PendingCommand != "go test ./..." {
		t.Fatalf("expected PendingCommand 'go test ./...', got %q", st.PendingCommand)
	}

	if st.Delegated {
		t.Fatal("expected direct command not to render as delegated subagent wait")
	}

	// 2. A stale QueueUpdatedEvent referencing the active command must not show it in Queue,
	// while genuinely queued follow-up items remain visible.
	acc.applyEvent(api.Event{
		Type: api.EventQueueUpdated,
		Payload: api.QueueUpdatedEvent{
			SessionID: "sess-cmd-queue",
			Queue: []api.QueueItem{
				{ID: "cmd-active", Kind: api.QueueKindCommand, Command: "go test ./..."},
				{ID: "cmd-next", Kind: api.QueueKindCommand, Command: "git status"},
			},
		},
	})

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 1 || st.Queue[0].ID != "cmd-next" {
		t.Fatalf("expected active command filtered out of Queue, got %+v", st.Queue)
	}

	// 3. SeedQueue also filters out the active command.
	acc.SeedQueue([]api.QueueItem{
		{ID: "cmd-active", Kind: api.QueueKindCommand, Command: "go test ./..."},
	})

	st = uiStore.FlushStreamSnapshot()
	if len(st.Queue) != 0 {
		t.Fatalf("expected empty Queue after SeedQueue with only active command, got %+v", st.Queue)
	}
}

func TestConversationDuplicateToolResponseDoesNotResurrectOrphan(t *testing.T) {
	uiStore := testStore(t)
	uiStore.FreezeTranscript()

	acc := uiStore.conversation
	acc.setSessionID("sess-dup-tool")

	base := time.Date(2026, 12, 20, 17, 41, 0, 0, time.UTC)
	entries := []api.TimelineEntry{
		{
			ID:        "m-call",
			SessionID: "sess-dup-tool",
			Kind:      api.TimelineKindMessage,
			CreatedAt: base,
			Message: &api.Message{
				ID:        "m-call",
				Role:      api.RoleAssistant,
				CreatedAt: base,
				Content: []api.Block{{
					Type: api.BlockToolCall,
					ToolCall: &api.ToolCall{
						ID:   "call-go-mod",
						Name: "view",
						Args: map[string]any{"path": "go.mod", "offset": 1, "limit": 60},
					},
				}},
			},
		},
		{
			ID:        "m-resp-ok",
			SessionID: "sess-dup-tool",
			Kind:      api.TimelineKindMessage,
			CreatedAt: base.Add(10 * time.Millisecond),
			Message: &api.Message{
				ID:                "m-resp-ok",
				Role:              api.RoleTool,
				ToolCallID:        "call-go-mod",
				Name:              "view",
				CreatedAt:         base.Add(10 * time.Millisecond),
				StructuredContent: []byte(`{"path":"go.mod","start_line":1,"end_line":60,"total_lines":169}`),
			},
		},
		{
			ID:        "e-int",
			SessionID: "sess-dup-tool",
			Kind:      api.TimelineKindInterrupted,
			CreatedAt: base.Add(20 * time.Millisecond),
		},
		{
			ID:        "m-resp-cancel",
			SessionID: "sess-dup-tool",
			Kind:      api.TimelineKindMessage,
			CreatedAt: base.Add(30 * time.Millisecond),
			Message: &api.Message{
				ID:         "m-resp-cancel",
				Role:       api.RoleTool,
				ToolCallID: "call-go-mod",
				Name:       "view",
				IsError:    true,
				CreatedAt:  base.Add(30 * time.Millisecond),
				Content:    []api.Block{{Type: api.BlockText, Text: "tool execution canceled"}},
			},
		},
	}

	acc.loadTimelineSnapshot(&api.Session{ID: "sess-dup-tool", Status: api.StatusIdle}, entries, nil)

	// Start a later turn and verify the earlier succeeded tool response does not
	// resurrect in ActiveStream or get appended to Transcript again.
	acc.applyEvent(api.Event{
		Type:    api.EventStatusChanged,
		Payload: api.StatusChangedEvent{SessionID: "sess-dup-tool", Status: api.StatusThinking},
	})

	if got := uiStore.FlushStreamSnapshot().Messages; len(got) != 0 {
		t.Fatalf("expected no resurrected orphan tool message in stream, got %+v", got)
	}

	// A late duplicate tool response arriving live after flush must also be dropped.
	acc.applyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "sess-dup-tool",
			Entry: api.TimelineEntry{
				ID:        "m-resp-late",
				SessionID: "sess-dup-tool",
				Kind:      api.TimelineKindMessage,
				CreatedAt: base.Add(time.Second),
				Message: &api.Message{
					ID:         "m-resp-late",
					Role:       api.RoleTool,
					ToolCallID: "call-go-mod",
					Name:       "view",
					IsError:    true,
					CreatedAt:  base.Add(time.Second),
					Content:    []api.Block{{Type: api.BlockText, Text: "late duplicate"}},
				},
			},
		},
	})

	if got := uiStore.FlushStreamSnapshot().Messages; len(got) != 0 {
		t.Fatalf("expected late duplicate tool response ignored, got %+v", got)
	}

	if len(acc.messages) != 0 {
		t.Fatalf("expected duplicate tool messages pruned from acc.messages, got %d remaining", len(acc.messages))
	}

	var toolItems int

	for _, it := range uiStore.Transcript.Get().Items {
		if it.Kind == uistate.TranscriptKindMessage {
			if m, ok := it.Data.(uistate.Message); ok && m.Role == api.RoleTool {
				toolItems++
			}
		}
	}

	if toolItems != 0 {
		t.Fatalf("expected zero standalone RoleTool items in transcript, got %d", toolItems)
	}
}
