package controller_test

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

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
