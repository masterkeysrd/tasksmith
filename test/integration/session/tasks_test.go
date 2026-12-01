package session_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tasks"
)

func TestSessionBackgroundNotificationDoesNotAppearInTimeline(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, _ *llm.Request) ([]message.AssistantChunk, error) {
			return []message.AssistantChunk{
				{
					ID: "asst-notify-reply",
					Content: []message.Block{
						&message.TextBlock{Text: "Noted background task completion."},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, _, _, _, mgr := setupTestEnv(t, prov)

	sMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Timeline Session"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	sess, err := mgr.Get(ctx, sMeta.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	// Enqueue notification directly while session is idle
	sess.Enqueue(message.NewUserTextMeta(
		"<background_task_completed task_id=\"t-1\" status=\"completed\" exit_code=\"0\">\n"+
			"output\n</background_task_completed>",
		map[string]any{harness.MetaSystemKind: harness.SystemKindTask},
	))

	// Wait for the turn to finish
	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait error: %v", err)
	}

	// Verify timeline entries
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline.List error: %v", err)
	}

	var hasAssistant bool

	for _, entry := range entries {
		if entry.Kind == api.TimelineKindMessage && entry.Message != nil {
			txt := msgText(entry.Message)
			if strings.Contains(txt, "<background_task_completed") {
				t.Fatalf("found background task completed notification in timeline: %+v", entry)
			}

			if strings.Contains(txt, "Noted background task completion") {
				hasAssistant = true
			}
		}
	}

	if !hasAssistant {
		t.Fatal("expected assistant response in timeline")
	}
}

func TestSubagentStaysActiveWhileBackgroundTaskRunning(t *testing.T) {
	ctx := context.Background()
	var childTurns atomic.Int32
	parentWoke := make(chan string, 4)

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			for _, m := range req.Messages {
				txt := m.GetContent().Text()
				if strings.Contains(txt, "<subagent_completed") {
					parentWoke <- txt

					return []message.AssistantChunk{
						{
							ID:      "parent-done",
							Content: []message.Block{&message.TextBlock{Text: "Parent saw completion."}},
							Done:    true,
						},
					}, nil
				}
			}

			turn := childTurns.Add(1)

			reply := "Waiting on background verification."
			if turn >= 2 {
				reply = "Verification passed and committed."
			}

			return []message.AssistantChunk{
				{
					ID:      "child-reply",
					Content: []message.Block{&message.TextBlock{Text: reply}},
					Done:    true,
				},
			}, nil
		},
	}

	_, _, _, pub, mgr := setupTestEnv(t, prov)

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}

	parent, err := mgr.Get(ctx, parentMeta.ID)
	if err != nil {
		t.Fatalf("Get parent: %v", err)
	}

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "/commit",
	})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}

	child, err := mgr.Get(ctx, childMeta.ID)
	if err != nil {
		t.Fatalf("Get child: %v", err)
	}
	child.SetParent(parent)
	parent.AddChild(child)

	releaseTask := make(chan struct{})

	bgTask := &tasks.Task{
		Kind:    "bash",
		Title:   "Run verification gate",
		Command: "go test ./...",
		Wait:    0,
		Fn: func(ctx context.Context, output io.Writer, _ io.Reader) (int, error) {
			select {
			case <-releaseTask:
				_, _ = output.Write([]byte("all tests passed\n"))
				return 0, nil
			case <-ctx.Done():
				return -1, ctx.Err()
			}
		},
	}
	if err := child.Tasks.Add(bgTask); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := bgTask.Run(ctx); err != nil {
		t.Fatalf("bgTask.Run: %v", err)
	}

	if err := child.Send(ctx, api.SendRequest{Content: "commit changes"}); err != nil {
		t.Fatalf("child.Send: %v", err)
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait turn 1: %v", err)
	}

	snap := session.ToAPISession(child)
	if snap.Status == api.StatusIdle {
		t.Fatalf("child status = %q while background task is still running, want non-idle", snap.Status)
	}

	if !strings.Contains(snap.Activity, "Run verification gate") {
		t.Fatalf("child activity = %q, want task title", snap.Activity)
	}

	select {
	case msg := <-parentWoke:
		t.Fatalf("parent received premature <subagent_completed> while task still running: %q", msg)
	case <-time.After(30 * time.Millisecond):
	}

	for _, ev := range pub.recorded() {
		if ce, ok := ev.(api.CompletedEvent); ok && ce.SessionID == child.ID {
			t.Fatalf("child emitted premature CompletedEvent while background task still running")
		}
	}

	close(releaseTask)
	<-bgTask.Done()

	select {
	case completedMsg := <-parentWoke:
		if !strings.Contains(completedMsg, "Verification passed and committed.") {
			t.Fatalf("unexpected <subagent_completed> body: %q", completedMsg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for parent to receive <subagent_completed>")
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	if got := session.ToAPISession(child).Status; got != api.StatusIdle {
		t.Fatalf("child status after final turn = %q, want idle", got)
	}

	select {
	case extra := <-parentWoke:
		t.Fatalf("parent received unexpected duplicate <subagent_completed>: %q", extra)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestSubagentCancelKillsBackgroundTaskAndSettlesIdle(t *testing.T) {
	ctx := context.Background()
	parentNotified := make(chan string, 2)

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			for _, m := range req.Messages {
				if strings.Contains(m.GetContent().Text(), "<subagent_completed") {
					parentNotified <- m.GetContent().Text()
				}
			}

			return []message.AssistantChunk{
				{
					ID:      "child-reply",
					Content: []message.Block{&message.TextBlock{Text: "Waiting on long check."}},
					Done:    true,
				},
			}, nil
		},
	}

	_, _, _, _, mgr := setupTestEnv(t, prov)

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}
	parent, _ := mgr.Get(ctx, parentMeta.ID)

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Worker"})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}
	child, _ := mgr.Get(ctx, childMeta.ID)
	child.SetParent(parent)
	parent.AddChild(child)

	bgTask := &tasks.Task{
		Kind:    "bash",
		Title:   "Long test",
		Command: "sleep 60",
		Wait:    0,
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := child.Tasks.Add(bgTask); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := bgTask.Run(ctx); err != nil {
		t.Fatalf("bgTask.Run: %v", err)
	}

	if err := child.Send(ctx, api.SendRequest{Content: "run check"}); err != nil {
		t.Fatalf("child.Send: %v", err)
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	if got := session.ToAPISession(child).Status; got == api.StatusIdle {
		t.Fatalf("expected child to stay active while waiting on task, got %q", got)
	}

	if err := child.Cancel(ctx); err != nil {
		t.Fatalf("child.Cancel: %v", err)
	}

	select {
	case <-bgTask.Done():
	case <-time.After(time.Second):
		t.Fatal("expected child.Cancel to kill running background task")
	}

	if got := session.ToAPISession(child).Status; got != api.StatusIdle {
		t.Fatalf("child status after Cancel = %q, want idle", got)
	}

	select {
	case msg := <-parentNotified:
		t.Fatalf("canceled subagent should not notify parent completed: %q", msg)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestSubagentExternalTaskKillSettlesToIdle(t *testing.T) {
	ctx := context.Background()
	parentNotified := make(chan string, 2)

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			for _, m := range req.Messages {
				if strings.Contains(m.GetContent().Text(), "<subagent_completed") {
					parentNotified <- m.GetContent().Text()

					return []message.AssistantChunk{
						{
							ID:      "parent-ack",
							Content: []message.Block{&message.TextBlock{Text: "Ack."}},
							Done:    true,
						},
					}, nil
				}
			}

			return []message.AssistantChunk{
				{
					ID:      "child-reply",
					Content: []message.Block{&message.TextBlock{Text: "Deferred summary before kill."}},
					Done:    true,
				},
			}, nil
		},
	}

	_, _, _, _, mgr := setupTestEnv(t, prov)

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}
	parent, _ := mgr.Get(ctx, parentMeta.ID)

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Worker"})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}
	child, _ := mgr.Get(ctx, childMeta.ID)
	child.SetParent(parent)
	parent.AddChild(child)

	bgTask := &tasks.Task{
		Kind:    "bash",
		Title:   "Long check",
		Command: "sleep 60",
		Wait:    0,
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := child.Tasks.Add(bgTask); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := bgTask.Run(ctx); err != nil {
		t.Fatalf("bgTask.Run: %v", err)
	}

	if err := child.Send(ctx, api.SendRequest{Content: "run check"}); err != nil {
		t.Fatalf("child.Send: %v", err)
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	bgTask.Cancel()
	<-bgTask.Done()

	select {
	case msg := <-parentNotified:
		if !strings.Contains(msg, "Deferred summary before kill.") {
			t.Fatalf("unexpected settlement message: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subagent to settle after external task kill")
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	if got := session.ToAPISession(child).Status; got != api.StatusIdle {
		t.Fatalf("child status after external task kill = %q, want idle", got)
	}
}

func TestNestedSubagentCancelDoesNotReportParentCompleted(t *testing.T) {
	ctx := context.Background()
	rootNotified := make(chan string, 4)

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			for _, m := range req.Messages {
				txt := m.GetContent().Text()
				if strings.Contains(txt, "<subagent_completed") {
					rootNotified <- txt
				}
			}

			return []message.AssistantChunk{
				{
					ID:      "reply",
					Content: []message.Block{&message.TextBlock{Text: "Working on nested step."}},
					Done:    true,
				},
			}, nil
		},
	}

	_, _, _, _, mgr := setupTestEnv(t, prov)

	rootMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Root"})
	if err != nil {
		t.Fatalf("Create root: %v", err)
	}
	root, _ := mgr.Get(ctx, rootMeta.ID)

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Subagent A"})
	if err != nil {
		t.Fatalf("Create A: %v", err)
	}
	subA, _ := mgr.Get(ctx, parentMeta.ID)
	subA.SetParent(root)
	root.AddChild(subA)

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Subagent B"})
	if err != nil {
		t.Fatalf("Create B: %v", err)
	}
	subB, _ := mgr.Get(ctx, childMeta.ID)
	subB.SetParent(subA)
	subA.AddChild(subB)

	bgTask := &tasks.Task{
		Kind:    "bash",
		Title:   "Nested work",
		Command: "sleep 60",
		Wait:    0,
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := subB.Tasks.Add(bgTask); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := bgTask.Run(ctx); err != nil {
		t.Fatalf("bgTask.Run: %v", err)
	}

	if err := subB.Send(ctx, api.SendRequest{Content: "nested run"}); err != nil {
		t.Fatalf("subB.Send: %v", err)
	}

	if err := subB.Wait(ctx); err != nil {
		t.Fatalf("subB.Wait: %v", err)
	}

	if err := subA.Send(ctx, api.SendRequest{Content: "wait for B"}); err != nil {
		t.Fatalf("subA.Send: %v", err)
	}

	if err := subA.Wait(ctx); err != nil {
		t.Fatalf("subA.Wait: %v", err)
	}

	if got := session.ToAPISession(subA).Status; got == api.StatusIdle {
		t.Fatalf("subA status = %q while waiting on nested subB, want non-idle", got)
	}

	if err := subA.Cancel(ctx); err != nil {
		t.Fatalf("subA.Cancel: %v", err)
	}

	if got := session.ToAPISession(subA).Status; got != api.StatusIdle {
		t.Fatalf("subA status after Cancel = %q, want idle", got)
	}

	if got := session.ToAPISession(subB).Status; got != api.StatusIdle {
		t.Fatalf("subB status after parent Cancel = %q, want idle", got)
	}

	select {
	case msg := <-rootNotified:
		t.Fatalf("canceled subA must not report completion to root: %q", msg)
	case <-time.After(40 * time.Millisecond):
	}
}

func TestNestedSubagentCancelWithTaskSettlesWaitingParent(t *testing.T) {
	ctx := context.Background()
	rootNotified := make(chan string, 4)

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			for _, m := range req.Messages {
				txt := m.GetContent().Text()
				if strings.Contains(txt, "<subagent_completed") {
					rootNotified <- txt

					return []message.AssistantChunk{
						{
							ID:      "root-ack",
							Content: []message.Block{&message.TextBlock{Text: "Root ack."}},
							Done:    true,
						},
					}, nil
				}
			}

			return []message.AssistantChunk{
				{
					ID:      "sub-reply",
					Content: []message.Block{&message.TextBlock{Text: "Subagent A deferred summary."}},
					Done:    true,
				},
			}, nil
		},
	}

	_, _, _, pub, mgr := setupTestEnv(t, prov)

	rootMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Root"})
	if err != nil {
		t.Fatalf("Create root: %v", err)
	}
	root, _ := mgr.Get(ctx, rootMeta.ID)

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Subagent A"})
	if err != nil {
		t.Fatalf("Create A: %v", err)
	}
	subA, _ := mgr.Get(ctx, parentMeta.ID)
	subA.SetParent(root)
	root.AddChild(subA)

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Subagent B"})
	if err != nil {
		t.Fatalf("Create B: %v", err)
	}
	subB, _ := mgr.Get(ctx, childMeta.ID)
	subB.SetParent(subA)
	subA.AddChild(subB)

	bgTask := &tasks.Task{
		Kind:    "bash",
		Title:   "Nested task",
		Command: "sleep 60",
		Wait:    0,
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := subB.Tasks.Add(bgTask); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := bgTask.Run(ctx); err != nil {
		t.Fatalf("bgTask.Run: %v", err)
	}

	if err := subB.Send(ctx, api.SendRequest{Content: "nested run"}); err != nil {
		t.Fatalf("subB.Send: %v", err)
	}

	if err := subB.Wait(ctx); err != nil {
		t.Fatalf("subB.Wait: %v", err)
	}

	if err := subA.Send(ctx, api.SendRequest{Content: "wait for B"}); err != nil {
		t.Fatalf("subA.Send: %v", err)
	}

	if err := subA.Wait(ctx); err != nil {
		t.Fatalf("subA.Wait: %v", err)
	}

	if err := subB.Cancel(ctx); err != nil {
		t.Fatalf("subB.Cancel: %v", err)
	}

	select {
	case msg := <-rootNotified:
		if !strings.Contains(msg, "Subagent A deferred summary.") {
			t.Fatalf("unexpected settlement notification: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subA to settle after nested subB was canceled")
	}

	if err := root.Wait(ctx); err != nil {
		t.Fatalf("root.Wait: %v", err)
	}

	if got := session.ToAPISession(subA).Status; got != api.StatusIdle {
		t.Fatalf("subA status = %q, want idle", got)
	}
	var lastSubAStatus api.SessionStatus

	for _, ev := range pub.recorded() {
		if sc, ok := ev.(api.StatusChangedEvent); ok && sc.SessionID == subA.ID {
			lastSubAStatus = sc.Status
		}
	}

	if lastSubAStatus != api.StatusIdle {
		t.Fatalf("last StatusChangedEvent for subA = %q, want idle", lastSubAStatus)
	}
}

func TestSubagentErrorFailureCancelsBackgroundTasks(t *testing.T) {
	ctx := context.Background()
	parentNotifications := make(chan string, 4)

	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			for _, m := range req.Messages {
				txt := m.GetContent().Text()
				if strings.Contains(txt, "<subagent_completed") {
					parentNotifications <- txt

					return []message.AssistantChunk{
						{
							ID:      "parent-ack",
							Content: []message.Block{&message.TextBlock{Text: "Noted failure."}},
							Done:    true,
						},
					}, nil
				}
			}

			return nil, errors.New("upstream provider failure")
		},
	}

	_, _, _, _, mgr := setupTestEnv(t, prov)

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}
	parent, _ := mgr.Get(ctx, parentMeta.ID)

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Worker"})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}
	child, _ := mgr.Get(ctx, childMeta.ID)
	child.SetParent(parent)
	parent.AddChild(child)

	bgTask := &tasks.Task{
		Kind:    "bash",
		Title:   "Background command",
		Command: "sleep 60",
		Wait:    0,
		Fn: func(ctx context.Context, _ io.Writer, _ io.Reader) (int, error) {
			<-ctx.Done()
			return -1, ctx.Err()
		},
	}
	if err := child.Tasks.Add(bgTask); err != nil {
		t.Fatalf("Tasks.Add: %v", err)
	}

	if err := bgTask.Run(ctx); err != nil {
		t.Fatalf("bgTask.Run: %v", err)
	}

	if err := child.Send(ctx, api.SendRequest{Content: "trigger failure"}); err != nil {
		t.Fatalf("child.Send: %v", err)
	}
	_ = child.Wait(ctx)

	select {
	case <-bgTask.Done():
	case <-time.After(time.Second):
		t.Fatal("expected subagent failure to cancel and drain running background task")
	}

	select {
	case msg := <-parentNotifications:
		if !strings.Contains(msg, `status="failed"`) {
			t.Fatalf("expected failed subagent notification, got %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for failed subagent notification")
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	select {
	case extra := <-parentNotifications:
		t.Fatalf("unexpected duplicate notification after failure: %q", extra)
	case <-time.After(40 * time.Millisecond):
	}
}
