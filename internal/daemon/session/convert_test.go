package session_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
)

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
