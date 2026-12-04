package controller_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func TestStreamingCitations(t *testing.T) {
	st := testStore(t)
	chunk := func(text string, anns []api.Annotation) {
		st.ApplyEvent(api.Event{
			Type: api.EventChunk,
			Payload: api.ChunkEvent{Chunk: api.Chunk{
				ID: "draft",
				Content: []api.Block{{
					Type:        api.BlockText,
					Text:        text,
					Annotations: anns,
				}},
			}},
		})
	}

	for i, text := range []string{"Answer", ""} {
		anns := []api.Annotation{{
			Type:   api.AnnotationCitation,
			URL:    "source",
			Span:   &api.CitationSpan{EndByte: i + 1},
			Fields: map[string]any{"key": "value"},
		}}
		chunk(text, anns)
		anns[0].URL = "changed"
		anns[0].Span.EndByte = 0
		anns[0].Fields["key"] = "changed"
	}

	chunk("!", nil)

	stream := st.FlushStreamSnapshot()
	if stream.Status != api.StatusGenerating || len(stream.Messages) != 1 || len(stream.Messages[0].Parts) != 1 {
		t.Fatalf("unexpected streaming state: %+v", stream)
	}

	part := stream.Messages[0].Parts[0].Text
	if part == nil || part.Text != "Answer!" || len(part.Annotations) != 2 {
		t.Fatalf("unexpected text part: %+v", part)
	}

	for i, ann := range part.Annotations {
		if ann.URL != "source" || ann.Span.EndByte != i+1 || ann.Fields["key"] != "value" {
			t.Fatalf("annotation %d shares event data: %+v", i, ann)
		}
	}

	part.Annotations[0].Fields["key"] = "changed projection"
	chunk("!", nil)

	next := st.FlushStreamSnapshot().Messages[0].Parts[0].Text
	if next.Annotations[0].Fields["key"] != "value" {
		t.Fatalf("draft shares projected fields: %+v", next.Annotations)
	}
}

func TestConfirmedCitations(t *testing.T) {
	st := testStore(t)
	anns := []api.Annotation{{Type: api.AnnotationCitation, URL: "source"}}
	st.ApplyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{Entry: api.TimelineEntry{
			ID:   "entry",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:   "answer",
				Role: api.RoleAssistant,
				Content: []api.Block{{
					Type:        api.BlockText,
					Text:        "Answer",
					Annotations: anns,
				}},
			},
		}},
	})
	anns[0].URL = "changed"

	items := st.Transcript.Get().Items
	if len(items) != 1 {
		t.Fatalf("unexpected transcript: %+v", items)
	}

	message := items[0].Data.(uistate.Message)

	got := message.Parts[0].Text.Annotations
	if len(got) != 1 || got[0].URL != "source" {
		t.Fatalf("confirmed citations: %+v", got)
	}
}

func TestConversationProjectsMediaBlocks(t *testing.T) {
	st := testStore(t)

	st.ApplyEvent(api.Event{
		Type: api.EventEntryAdded,
		Payload: api.EntryAddedEvent{
			SessionID: "s1",
			Entry: api.TimelineEntry{
				ID:   "e1",
				Kind: api.TimelineKindMessage,
				Message: &api.Message{
					ID:   "m1",
					Role: api.RoleUser,
					Content: []api.Block{
						{Type: api.BlockText, Text: "see attached"},
						{
							Type: api.BlockImage,
							Media: &api.Media{
								SHA256:      strings.Repeat("a", 64),
								MIMEType:    "image/png",
								ByteSize:    128,
								DisplayName: "ui.png",
							},
						},
					},
				},
			},
		},
	})
	items := st.Transcript.Get().Items
	var all []uistate.Message

	for _, item := range items {
		if item.ID == "m1" && item.Kind == uistate.TranscriptKindMessage {
			all = append(all, item.Data.(uistate.Message))
		}
	}

	if len(all) != 1 || len(all[0].Parts) != 2 {
		t.Fatalf("expected 1 message with 2 parts, got %+v", all)
	}

	if all[0].Parts[1].Type != uistate.PartMedia || all[0].Parts[1].Media == nil ||
		all[0].Parts[1].Media.Media.DisplayName != "ui.png" {
		t.Fatalf("unexpected PartMedia: %+v", all[0].Parts[1])
	}
}
