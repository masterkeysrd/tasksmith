package session_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
)

func TestClosedSessionRejectsTaskAndTurnAdmission(t *testing.T) {
	_, _, _, _, mgr := setupTestEnv(t, nil)
	defer closeTestResource(t, mgr)

	s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{Title: "close"})
	if err != nil {
		t.Fatal(err)
	}

	task := &tasks.Task{
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := s.Tasks.Add(task); err != nil {
		t.Fatal(err)
	}

	if err := task.Run(t.Context()); err != nil {
		t.Fatal(err)
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s.Enqueue(message.NewUserText("late"))

	if err := s.Send(t.Context(), api.SendRequest{Content: "late"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("start after close: %v", err)
	}

	if s.HasItems() {
		t.Fatal("closed session accepted a message")
	}
}
