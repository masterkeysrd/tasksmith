package controller_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func TestFailFastWhenOffline(t *testing.T) {
	for _, action := range []string{"Send", "SendCommand", "SendCompact"} {
		t.Run(action, func(t *testing.T) {
			st := testStore(t)
			st.App.Update(kites.Bind((*uistate.AppState).SetDaemonStatus, uistate.DaemonDisconnected))

			switch action {
			case "Send":
				st.Send("hello world")
			case "SendCommand":
				st.SendCommand("ls -la")
			case "SendCompact":
				st.SendCompact("focus instructions")
			}

			if action != "SendCompact" && !st.Stream.Get().TurnFailed {
				t.Fatal("offline turn was not marked failed")
			}

			items := st.Transcript.Get().Items
			if len(items) == 0 {
				t.Fatal("missing offline error in transcript")
			}

			last := items[len(items)-1]
			if last.Kind != uistate.TranscriptKindError {
				t.Fatalf("expected TranscriptKindError, got %v", last.Kind)
			}

			data, ok := last.Data.(uistate.ErrorData)
			if !ok || !strings.Contains(data.Message, "daemon is not running") {
				t.Fatalf("expected 'daemon is not running' error, got %+v", last.Data)
			}
		})
	}
}

func TestSubmitQuestionSendsStructuredResponse(t *testing.T) {
	st := testStore(t)

	q := api.QuestionRequest{
		ID:         "req",
		ToolCallID: "call",
		Questions:  []api.Question{{Type: "text", Question: "Why?"}},
	}

	snapshot, err := json.Marshal(api.Session{
		ID:               "session",
		Status:           api.StatusWaitingQuestion,
		PendingQuestions: []api.QuestionRequest{q},
	})
	if err != nil {
		t.Fatal(err)
	}

	payload := make(chan api.SendRequest, 1)
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := []byte(`{}`)

		switch req.Method + " " + req.URL.Path {
		case "GET /v1/events":
			<-req.Context().Done()

			return nil, req.Context().Err()
		case "GET /v1/sessions/session":
			body = snapshot
		case "POST /v1/sessions/session/send":
			var send api.SendRequest
			if err := json.NewDecoder(req.Body).Decode(&send); err != nil {
				return nil, err
			}

			payload <- send
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st.InitSession(t.Context(), c, controller.InitSessionOptions{SessionID: "session"})

	if active := st.Slot.Get().Active; active == nil || active.Kind != uistate.SlotKindQuestion {
		t.Fatalf("pending question not active after resume: %+v", active)
	}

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

	var got api.SendRequest
	select {
	case got = <-payload:
	default:
		t.Fatal("submission completed without sending a request")
	}

	if got.Question == nil ||
		got.Question.RequestID != "req" ||
		got.Question.ToolCallID != "call" ||
		len(got.Question.Answers) != 1 ||
		got.Question.Answers[0].Text != "Reason" {
		t.Fatalf("unexpected payload: %+v", got.Question)
	}

	if st.Slot.Get().Active != nil {
		t.Fatal("successful submission did not remove slot")
	}
}

func TestRecallQueuedItems(t *testing.T) {
	st := testStore(t)

	poppedPaths := make(chan string, 4)

	var respBody string

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		poppedPaths <- req.Method + " " + req.URL.Path

		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st.SetClient(c)
	st.SetSession(&api.Session{ID: "sess-1"})

	// 1. Single command response enters bash mode with "!" prefix.
	st.SeedQueue([]api.QueueItem{
		{ID: "q-msg", Kind: api.QueueKindMessage, Prompt: "first"},
		{ID: "q-cmd", Kind: api.QueueKindCommand, Command: "git status"},
	})
	respBody = `{"items":[{"id":"q-cmd","kind":"command","command":"git status"}]}`

	st.RecallQueuedItems()

	select {
	case got := <-poppedPaths:
		if got != "POST /v1/sessions/sess-1/queue/pop" {
			t.Fatalf("unexpected request: %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for RecallQueuedItems")
	}

	deadline := time.Now().Add(time.Second)
	for st.App.Get().RecalledDraft == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	draft := st.App.Get().RecalledDraft
	if draft == nil || draft.Text != "!git status" || len(draft.Attachments) != 0 {
		t.Fatalf("expected RecalledDraft '!git status', got %+v", draft)
	}

	if q := st.Stream.Get().Queue; len(q) != 1 || q[0].ID != "q-msg" {
		t.Fatalf("expected optimistic removal of popped command, got %+v", q)
	}

	// 2. Multiple queued messages merge in FIFO order with combined attachments.
	st.App.Update(kites.Bind((*uistate.AppState).ClearRecalledDraft, uint64(0)))
	st.SeedQueue([]api.QueueItem{
		{ID: "q-1", Kind: api.QueueKindMessage, Prompt: "first @a.go"},
		{ID: "q-2", Kind: api.QueueKindMessage, Prompt: "second [Image #1]"},
	})
	respBody = `{"items":[` +
		`{"id":"q-1","kind":"message","prompt":"first @a.go",` +
		`"attachments":[{"kind":"file","ref":"@a.go","target":"a.go"}]},` +
		`{"id":"q-2","kind":"message","prompt":"second [Image #1]",` +
		`"attachments":[{"kind":"media","ref":"[Image #1]","target":"sha-1"}]}` +
		`]}`

	st.RecallQueuedItems()

	select {
	case <-poppedPaths:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for RecallQueuedItems (merge)")
	}

	deadline = time.Now().Add(time.Second)
	for st.App.Get().RecalledDraft == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	draft = st.App.Get().RecalledDraft
	if draft == nil || draft.Text != "first @a.go\nsecond [Image #1]" || len(draft.Attachments) != 2 ||
		draft.Attachments[0].Target != "a.go" || draft.Attachments[1].Target != "sha-1" {
		t.Fatalf("unexpected merged RecalledDraft: %+v", draft)
	}

	// 3. Empty/already-drained queue response is a clean no-op.
	st.App.Update(kites.Bind((*uistate.AppState).ClearRecalledDraft, uint64(0)))
	respBody = `{}`

	st.RecallQueuedItems()

	select {
	case <-poppedPaths:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for empty RecallQueuedItems")
	}

	time.Sleep(50 * time.Millisecond)

	if st.App.Get().RecalledDraft != nil {
		t.Fatalf("empty pop must not populate RecalledDraft: %+v", st.App.Get().RecalledDraft)
	}

	for _, item := range st.Transcript.Get().Items {
		if item.Kind == uistate.TranscriptKindError {
			t.Fatalf("empty pop must not append transcript error: %+v", item)
		}
	}
}
