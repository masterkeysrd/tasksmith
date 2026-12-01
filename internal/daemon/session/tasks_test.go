package session

import (
	"context"
	"iter"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
)

func TestSessionEnqueueAndInbox(t *testing.T) {
	sess := &Session{
		State:     NewState(),
		wg:        &sync.WaitGroup{},
		publisher: &testPublisher{},
	}

	// 1. When Running is true, Enqueue should append to inbox
	sess.Lock()
	sess.Running = true
	sess.Unlock()

	msg1 := message.NewUserText("msg1")
	msg2 := message.NewUserText("msg2")
	sess.Enqueue(msg1)
	sess.Enqueue(msg2)

	queued := sess.PopMessages()
	if len(queued) != 2 {
		t.Fatalf("expected 2 messages in inbox, got %d", len(queued))
	}

	if msgText(queued[0]) != "msg1" || msgText(queued[1]) != "msg2" {
		t.Fatalf("unexpected messages in inbox: %+v", queued)
	}

	// After PopMessages, inbox should be empty
	if after := sess.PopMessages(); len(after) != 0 {
		t.Fatalf("expected empty inbox after pop, got %d", len(after))
	}

	// 2. When waiting permission, Enqueue should append to inbox
	sess.Lock()
	sess.Running = false
	sess.Status = api.StatusWaitingPermission
	sess.Unlock()

	sess.Enqueue(message.NewUserText("msg3"))

	queued2 := sess.PopMessages()
	if len(queued2) != 1 || msgText(queued2[0]) != "msg3" {
		t.Fatalf("expected msg3 in inbox when waiting permission, got %+v", queued2)
	}
}

func TestSubagentPendingDeliveryBlocksPrematureSettlement(t *testing.T) {
	ctx := context.Background()
	parentNotifications := make(chan string, 4)
	mgr := stateCoordinator(t)
	pub := mgr.cfg.Publisher.(*testPublisher)
	parentH := &conversationHarness{reply: "Ack.", observed: parentNotifications}
	mgr.cfg.Harness = parentH

	parentMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}
	parent, _ := mgr.Get(ctx, parentMeta.ID)

	mgr.cfg.Harness = &conversationHarness{reply: "Final turn after delivery."}

	childMeta, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Worker"})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}
	child, _ := mgr.Get(ctx, childMeta.ID)
	parentH.queue = parent
	child.Harness.(*conversationHarness).queue = child
	child.SetParent(parent)
	parent.AddChild(child)

	// Simulate the exact window between a task becoming terminal and Enqueue
	// appending <background_task_completed>: pendingDeliveries is already 1
	// while Tasks has no active task.
	child.beginPendingDelivery()

	if err := child.Send(ctx, api.SendRequest{Content: "turn 1"}); err != nil {
		t.Fatalf("child.Send: %v", err)
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait turn 1: %v", err)
	}

	if got := ToAPISession(child).Status; got == api.StatusIdle {
		t.Fatalf("child settled to idle while pending delivery was in flight")
	}

	select {
	case premature := <-parentNotifications:
		t.Fatalf("premature completion sent during pending delivery gap: %q", premature)
	default:
	}

	child.enqueueWithPendingRelease(
		message.NewUserTextMeta(
			"<background_task_completed task_id=\"t-1\" status=\"completed\" exit_code=\"0\">\nok\n"+
				"</background_task_completed>",
			map[string]any{harness.MetaSystemKind: harness.SystemKindTask},
		),
		true,
	)

	select {
	case msg := <-parentNotifications:
		if !strings.Contains(msg, "Final turn after delivery.") {
			t.Fatalf("unexpected final notification: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for single final notification")
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	if got := ToAPISession(child).Status; got != api.StatusIdle {
		t.Fatalf("child final status = %q, want idle", got)
	}
	var lastChildStatus api.SessionStatus
	var completedCount int

	for _, ev := range pub.recorded() {
		switch e := ev.(type) {
		case api.StatusChangedEvent:
			if e.SessionID == child.ID {
				lastChildStatus = e.Status
			}
		case api.CompletedEvent:
			if e.SessionID == child.ID {
				completedCount++
			}
		}
	}

	if lastChildStatus != api.StatusIdle {
		t.Fatalf("last StatusChangedEvent = %q, want idle", lastChildStatus)
	}

	if completedCount != 1 {
		t.Fatalf("CompletedEvent count = %d, want 1", completedCount)
	}
}

type conversationHarness struct {
	stateHarness
	reply    string
	queue    *Session
	observed chan string
	messages []message.Message
}

func (h *conversationHarness) LoadState(context.Context) (harness.State, error) {
	return harness.State{Messages: slices.Clone(h.messages)}, nil
}
func (h *conversationHarness) Stream(_ context.Context, in harness.Input) iter.Seq2[any, error] {
	return func(yield func(any, error) bool) {
		var msgs []message.Message
		if in.Message != nil {
			msgs = append(msgs, in.Message)
		}

		if h.queue != nil {
			msgs = append(msgs, h.queue.PopMessages()...)
		}

		for _, m := range msgs {
			h.messages = append(h.messages, m)
			if h.observed != nil {
				h.observed <- msgText(m)
			}

			if !yield(m, nil) {
				return
			}
		}
		reply := message.NewAssistantText(h.reply)

		h.messages = append(h.messages, reply)
		if yield(reply, nil) {
			yield(harness.Completed{Message: reply}, nil)
		}
	}
}
