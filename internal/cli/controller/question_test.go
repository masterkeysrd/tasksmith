package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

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

func TestSubmitQuestionSendsStructuredResponse(t *testing.T) {
	st := testStore(t)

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
	q := api.QuestionRequest{ID: "req", ToolCallID: "call", Questions: []api.Question{{Type: "text", Question: "Why?"}}}
	st.conversation.SeedQuestions([]api.QuestionRequest{q})
	done := make(chan error, 1)
	st.SubmitQuestion(
		q,
		api.QuestionResponse{Answers: []api.QuestionAnswer{{Question: "Why?", Text: "Reason"}}},
		func(err error) { done <- err },
	)

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("submission timed out")
	}

	got := <-payload
	if got.Question == nil || got.Question.RequestID != "req" || got.Question.ToolCallID != "call" ||
		got.Question.Answers[0].Text != "Reason" {
		t.Fatalf("unexpected payload: %+v", got.Question)
	}

	if st.Slot.Get().Active != nil {
		t.Fatal("successful submission did not remove slot")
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
