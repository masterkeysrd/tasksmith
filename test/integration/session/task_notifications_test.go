package session_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
)

func TestSessionTasksInitAndBackgroundUpdate(t *testing.T) {
	ctx := context.Background()
	_, _, _, pub, mgr := setupTestEnv(t, nil)

	sMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Tasks Session"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	sess, err := mgr.Get(ctx, sMeta.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if sess.Tasks == nil {
		t.Fatal("expected sess.Tasks to be initialized")
	}

	task := &tasks.Task{
		Kind:    "bash",
		Title:   "echo test",
		Command: "echo hello",
		Wait:    0,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			_, _ = output.Write([]byte("hello background\n"))
			return 0, nil
		},
	}

	if err := sess.Tasks.Add(task); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := task.Run(ctx); err != nil {
		t.Fatalf("task.Run: %v", err)
	}

	<-task.Done()

	// Wait briefly for onTaskUpdate to propagate
	time.Sleep(20 * time.Millisecond)

	sess.Lock()
	stateTasks := sess.State.Tasks
	sess.Unlock()

	if len(stateTasks) != 1 {
		t.Fatalf("expected 1 task in State.Tasks, got %d", len(stateTasks))
	}

	if stateTasks[0].ID != task.ID {
		t.Fatalf("expected task ID %q, got %q", task.ID, stateTasks[0].ID)
	}

	if stateTasks[0].Status != api.TaskStatusCompleted {
		t.Fatalf("expected task status completed, got %v", stateTasks[0].Status)
	}

	// Verify TaskUpdatedEvent was published
	events := pub.recorded()
	var foundEvent bool

	for _, ev := range events {
		if tue, ok := ev.(api.TaskUpdatedEvent); ok && tue.Task.ID == task.ID {
			foundEvent = true

			if tue.Task.Status != api.TaskStatusCompleted && tue.Task.Status != api.TaskStatusRunning {
				t.Fatalf("unexpected status in TaskUpdatedEvent: %v", tue.Task.Status)
			}
		}
	}

	if !foundEvent {
		t.Fatal("expected TaskUpdatedEvent to be published")
	}
}

func TestSessionOnTaskUpdateCompletedNotification(t *testing.T) {
	ctx := context.Background()
	_, _, _, pub, mgr := setupTestEnv(t, nil)

	sMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Notification Session"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	sess, err := mgr.Get(ctx, sMeta.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	// Simulate session running so Enqueue queues into inbox
	sess.Lock()
	sess.Running = true
	sess.Unlock()

	task := &tasks.Task{
		Kind:    "download",
		Title:   "fetch archive",
		Command: "curl https://example.com/archive.tar.gz",
		Wait:    0,
		Fn: func(ctx context.Context, output io.Writer, stdin io.Reader) (int, error) {
			_, _ = output.Write([]byte("download complete: 100%\n"))
			return 0, nil
		},
	}

	if err := sess.Tasks.Add(task); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := task.Run(ctx); err != nil {
		t.Fatalf("task.Run: %v", err)
	}
	<-task.Done()

	// Wait briefly for onTaskUpdate to enqueue notification
	time.Sleep(20 * time.Millisecond)

	queued := sess.PopMessages()
	if len(queued) != 1 {
		t.Fatalf("expected 1 notification in inbox, got %d", len(queued))
	}

	content := msgText(queued[0])
	if !strings.Contains(content, "<background_task_completed") {
		t.Fatalf("expected notification format, got %q", content)
	}

	if !strings.Contains(content, "task_id=\""+task.ID+"\"") {
		t.Fatalf("expected task_id in notification, got %q", content)
	}

	if !strings.Contains(content, "download complete: 100%") {
		t.Fatalf("expected tail in notification, got %q", content)
	}

	// Check published events
	events := pub.recorded()
	var publishedTaskEvent bool

	for _, ev := range events {
		if tue, ok := ev.(api.TaskUpdatedEvent); ok && tue.Task.ID == task.ID {
			publishedTaskEvent = true
			break
		}
	}

	if !publishedTaskEvent {
		t.Fatal("expected TaskUpdatedEvent to be published")
	}
}
