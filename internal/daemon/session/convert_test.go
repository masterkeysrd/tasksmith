package session_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

func TestAnnotationConversion(t *testing.T) {
	linked := message.Citation{
		URL:   "source",
		Title: "title",
		Span:  &message.CitationSpan{StartByte: 1, EndByte: 6},
	}
	bare := message.Citation{URL: "whole"}
	custom := message.GenericAnnotation{Type: "note", Fields: map[string]any{"label": "value"}}
	other := message.GenericAnnotation{Type: "other"}
	anns := message.Annotations{linked, &bare, custom, &other}
	want := []api.Annotation{
		{
			Type:  api.AnnotationCitation,
			URL:   "source",
			Title: "title",
			Span:  &api.CitationSpan{StartByte: 1, EndByte: 6},
		},
		{Type: api.AnnotationCitation, URL: "whole"},
		{Type: "note", Fields: custom.Fields},
		{Type: "other"},
	}

	for _, test := range []struct {
		block message.Block
		text  string
	}{
		{&message.TextBlock{Text: "sample", Annotations: anns}, "sample"},
		{&message.TextAnnotationChunk{Annotations: anns}, ""},
	} {
		wire, ok := session.ToAPIBlock(test.block)
		if !ok || wire.Type != api.BlockText || wire.Text != test.text || !reflect.DeepEqual(wire.Annotations, want) {
			t.Fatalf("%T converted to %#v", test.block, wire)
		}

		expected := &message.TextBlock{
			Text:        test.text,
			Annotations: message.Annotations{&linked, &bare, &custom, &other},
		}

		block, ok := session.FromAPIBlock(wire)
		if !ok || !reflect.DeepEqual(block, expected) {
			t.Fatalf("restored %#v, want %#v", block, expected)
		}
	}

	if block, ok := session.ToAPIBlock(&message.TextAnnotationChunk{}); ok || !reflect.DeepEqual(block, api.Block{}) {
		t.Fatalf("empty annotation chunk converted to %#v", block)
	}

	invalid := api.Block{
		Type:        api.BlockText,
		Annotations: []api.Annotation{{}},
	}
	if block, ok := session.FromAPIBlock(invalid); block != nil || ok {
		t.Fatalf("invalid annotation-only block returned (%#v, %t), want (nil, false)", block, ok)
	}
}

func TestSessionDiagnosticsConversion(t *testing.T) {
	sess := &session.Session{
		ID:    "test",
		State: session.NewState(),
		Diagnostics: []api.SessionDiagnostic{
			{
				Code:    "temperature_unsupported",
				Setting: "temperature",
				Message: "omitted",
			},
		},
	}
	want := api.SessionDiagnostic{Code: "temperature_unsupported", Setting: "temperature", Message: "omitted"}

	converted := session.ToAPISession(sess)
	if len(converted.Diagnostics) != 1 || converted.Diagnostics[0] != want {
		t.Fatalf("session diagnostics: %+v", converted.Diagnostics)
	}
}

func TestToAPISessionWithTasks(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	sess := &session.Session{
		ID:    "sess-1",
		Title: "Test Session",
		Config: api.SessionConfig{
			Agent: "developer",
			Model: "mock-model",
		},
		CreatedAt: now,
		UpdatedAt: now,
		State: &session.State{
			Status: api.StatusThinking,
			Tasks: []api.Task{
				{
					ID:           "task-1",
					Kind:         "bash",
					Title:        "go build",
					Command:      "go build ./...",
					Status:       api.TaskStatusRunning,
					ExitCode:     0,
					LogPath:      "/tmp/task-1.log",
					StartedAt:    now,
					DurationMs:   250,
					Backgrounded: true,
				},
			},
		},
	}

	apiSess := session.ToAPISession(sess)
	if apiSess.ID != "sess-1" || apiSess.Title != "Test Session" {
		t.Fatalf("unexpected API session ID or Title: %+v", apiSess)
	}

	if len(apiSess.Tasks) != 1 {
		t.Fatalf("expected 1 task in api.Session, got %d", len(apiSess.Tasks))
	}

	task := apiSess.Tasks[0]
	if task.ID != "task-1" || task.Kind != "bash" || task.Status != api.TaskStatusRunning || !task.Backgrounded {
		t.Fatalf("unexpected API task fields: %+v", task)
	}
}

func TestToAPISessionWithTodos(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	sess := &session.Session{
		ID:    "sess-todos",
		Title: "Todos Session",
		Config: api.SessionConfig{
			Agent: "developer",
		},
		CreatedAt: now,
		UpdatedAt: now,
		State: &session.State{
			Status: api.StatusThinking,
			Todos: []api.TodoItem{
				{
					Content:    "Implement feature",
					ActiveText: "Implementing feature",
					Status:     string(api.TodoStatusInProgress),
				},
				{
					Content:    "Run tests",
					ActiveText: "Running tests",
					Status:     string(api.TodoStatusPending),
				},
			},
		},
	}

	apiSess := session.ToAPISession(sess)
	if len(apiSess.Todos) != 2 {
		t.Fatalf("expected 2 todos, got %d", len(apiSess.Todos))
	}

	if apiSess.Todos[0].Content != "Implement feature" || apiSess.Todos[0].Status != "in_progress" {
		t.Fatalf("unexpected todo[0]: %+v", apiSess.Todos[0])
	}

	if apiSess.Todos[1].Content != "Run tests" || apiSess.Todos[1].Status != "pending" {
		t.Fatalf("unexpected todo[1]: %+v", apiSess.Todos[1])
	}
}

func TestQuestionResponseConversionPreservesNo(t *testing.T) {
	questions := []api.Question{{Type: "text", Question: "Why?"}, {Type: "confirm", Question: "Proceed?"}}
	input := api.QuestionResponse{
		Answers: []api.QuestionAnswer{
			{Question: "Why?", Text: "Reason"},
			{Question: "Proceed?", Confirmed: new(false)},
		},
	}
	output := session.ToAPIQuestionResponse(input, questions)

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(data), `"text":"Reason","confirmed"`) ||
		!strings.Contains(string(data), `"confirmed":false`) ||
		output.Answers[0].Confirmed != nil ||
		output.Answers[1].Confirmed == nil {
		t.Fatalf("unexpected encoded response: %s", data)
	}

	if output.Answers[1].Confirmed == nil || *output.Answers[1].Confirmed {
		t.Fatalf("no answer changed: %+v", output)
	}
}

func TestStructuredContentConversionFailure(t *testing.T) {
	tool := &message.Tool{
		ID: "result", ToolCallID: "call",
		StructuredContent: make(chan int),
	}
	converted, err := session.ToAPIMessage(tool)

	var unsupported *json.UnsupportedTypeError
	if converted != nil || !errors.As(err, &unsupported) {
		t.Fatalf("ToAPIMessage = (%+v, %v), want an unsupported type error", converted, err)
	}
	entry := timeline.NewMessageEntry(tool)

	_, entryErr := session.ToAPITimelineEntry(*entry)
	if entryErr == nil || !errors.As(entryErr, &unsupported) {
		t.Fatalf("ToAPITimelineEntry = %v, want unsupported type error", entryErr)
	}
}

func TestMediaPathsResolveOnlyForAgentProducedImages(t *testing.T) {
	sha := strings.Repeat("b", 64)
	var asked []string

	resolve := session.WithMediaPaths(func(sha256 string) string {
		asked = append(asked, sha256)

		return "/store/" + sha256
	})
	generated := &message.ImageBlock{
		MIMEType: "image/png",
		Extras: map[string]any{
			"tasksmith.media.sha256":    sha,
			"tasksmith.media.byte_size": int64(12),
			"tasksmith.media.source":    api.MediaSourceGenerated,
		},
	}
	viewed := &message.ImageBlock{
		MIMEType: "image/png",
		Extras:   map[string]any{"tasksmith.media.sha256": sha, "tasksmith.media.byte_size": int64(12)},
	}

	got, ok := session.ToAPIBlock(generated, resolve)
	if !ok || got.Media.Path != "/store/"+sha || got.Media.Source != api.MediaSourceGenerated {
		t.Fatalf("generated image = %+v (ok %v), want its saved path", got.Media, ok)
	}

	asked = nil

	got, ok = session.ToAPIBlock(viewed, resolve)
	if !ok || got.Media.Path != "" || len(asked) != 0 {
		t.Fatalf("viewed image = %+v (ok %v), resolver asked %v; want no path", got.Media, ok, asked)
	}

	got, _ = session.ToAPIBlock(generated)
	if got.Media.Path != "" {
		t.Fatalf("path %q resolved without a resolver", got.Media.Path)
	}
}

func TestTimelineEntryCarriesMediaPaths(t *testing.T) {
	sha := strings.Repeat("c", 64)
	tool := &message.Tool{
		ID:         "result",
		ToolCallID: "call",
		Content: message.Content{
			&message.ImageBlock{
				MIMEType: "image/png",
				Extras: map[string]any{
					"tasksmith.media.sha256":    sha,
					"tasksmith.media.byte_size": int64(1),
					"tasksmith.media.source":    api.MediaSourceTool,
				},
			},
		},
	}

	entry, err := session.ToAPITimelineEntry(
		*timeline.NewMessageEntry(tool),
		session.WithMediaPaths(func(sha256 string) string { return "/media/" + sha256 }),
	)
	if err != nil {
		t.Fatal(err)
	}

	if got := entry.Message.Content[0].Media.Path; got != "/media/"+sha {
		t.Fatalf("path = %q, want it resolved for the timeline entry", got)
	}
}

func TestMediaBlockConversionRoundTripsVideoAndAudioMetadata(t *testing.T) {
	sha := strings.Repeat("a", 64)
	tests := []struct {
		name  string
		block api.Block
	}{
		{
			name: "video",
			block: api.Block{
				Type:  api.BlockVideo,
				Media: &api.Media{SHA256: sha, MIMEType: "video/mp4", ByteSize: 64, FileID: "file-1"},
			},
		},
		{
			name: "audio with transcript and thought",
			block: api.Block{
				Type: api.BlockAudio,
				Media: &api.Media{
					SHA256:     sha,
					MIMEType:   "audio/pcm;rate=24000",
					ByteSize:   64,
					ID:         "audio_1",
					Transcript: "hello",
					Thought:    true,
					URL:        "https://example.test/a",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			blk, ok := session.FromAPIBlock(tc.block)
			if !ok {
				t.Fatalf("FromAPIBlock(%+v) rejected block", tc.block)
			}

			got, ok := session.ToAPIBlock(blk)
			if !ok {
				t.Fatalf("ToAPIBlock(%T) rejected block", blk)
			}

			if !reflect.DeepEqual(got, tc.block) {
				t.Fatalf("round trip = %+v (media %+v), want %+v", got, got.Media, tc.block)
			}

			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}

			var decoded api.Block
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}

			if !reflect.DeepEqual(decoded, tc.block) {
				t.Fatalf("json round trip = %+v, want %+v", decoded, tc.block)
			}
		})
	}
}
