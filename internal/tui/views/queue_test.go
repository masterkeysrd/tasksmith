package components

import (
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
)

func TestQueueComponent(t *testing.T) {
	st := testStore(t)

	render := renderComponent(t, st, 100)

	// When queue is empty, Queue renders nothing
	got := render(Queue())
	if got != "" {
		t.Fatalf("expected empty string when queue is empty, got %q", got)
	}

	// Seed queue with a message (with raw prompt & attachments) and a command
	st.SeedQueue([]api.QueueItem{
		{
			ID:     "item-1",
			Kind:   api.QueueKindMessage,
			Prompt: "/review @main.go",
			Attachments: []api.Attachment{
				{Kind: api.AttachmentFile, Ref: "@main.go", Target: "main.go"},
				{Kind: api.AttachmentRule, Ref: "@rule:sec", Target: "sec"},
			},
			Message: &api.Message{
				ID:   "item-1",
				Role: api.RoleUser,
				Content: []api.Block{
					{
						Type: api.BlockText,
						Text: "expanded command prompt",
					},
				},
			},
			CreatedAt: time.Now().UTC(),
		},
		{
			ID:        "item-2",
			Kind:      api.QueueKindCommand,
			Command:   "git status",
			CreatedAt: time.Now().UTC(),
		},
	})

	got = render(Queue())
	if !strings.Contains(got, "> /review @main.go") {
		t.Fatalf("expected raw prompt item with > prefix, got %q", got)
	}

	if !strings.Contains(got, "[2 attachments]") {
		t.Fatalf("expected attachment badge [2 attachments], got %q", got)
	}

	if !strings.Contains(got, "! git status") {
		t.Fatalf("expected command item with ! prefix, got %q", got)
	}

	if !strings.Contains(got, "↑ edit queued") {
		t.Fatalf("expected queue hint line, got %q", got)
	}

	// Empty the queue
	st.SeedQueue(nil)

	got = render(Queue())
	if got != "" {
		t.Fatalf("expected empty string after queue cleared, got %q", got)
	}
}

func TestQueueClickRecallsItems(t *testing.T) {
	item := api.QueueItem{
		ID:        "q-1",
		Kind:      api.QueueKindCommand,
		Command:   "git status",
		CreatedAt: time.Now().UTC(),
	}

	var recalled int

	b := headless.New(80, 10)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(QueueRow.Props(QueueRowProps{
		Item:     item,
		OnRecall: func() { recalled++ },
	}))
	env.Flush()

	if !strings.Contains(env.DumpText(), "git status") {
		t.Fatalf("missing queued item in:\n%s", env.DumpText())
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      4,
		Y:      0,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      4,
		Y:      0,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if recalled != 1 {
		t.Fatalf("recalled = %d, want 1", recalled)
	}
}
