package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

func TestQualifiedResourcePaths(t *testing.T) {
	var paths []string
	hc := &http.Client{Transport: streamTransport(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.EscapedPath())
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}

	c, err := client.New("daemon.sock", client.WithCWD(t.TempDir()), client.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}

	if _, err = c.GetSkill(t.Context(), "ns/a b"); err != nil {
		t.Fatal(err)
	}

	if _, err = c.GetCommand(t.Context(), "ns/cmd"); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(paths, []string{"/v1/skills/ns/a%20b", "/v1/commands/ns/cmd"}) {
		t.Fatal(paths)
	}
}

func TestNewAndValidation(t *testing.T) {
	if _, err := client.New("   "); !errors.Is(err, client.ErrInvalidSocketPath) {
		t.Fatalf("New empty socketPath error = %v, want %v", err, client.ErrInvalidSocketPath)
	}

	transportErr := errors.New("custom transport")
	customHC := &http.Client{Transport: streamTransport(func(*http.Request) (*http.Response, error) {
		return nil, transportErr
	})}

	c, err := client.New("/tmp/brain.sock", client.WithHTTPClient(customHC), client.WithCWD("/tmp/init-ws"))
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	if c.SocketPath() != "/tmp/brain.sock" {
		t.Errorf("SocketPath() = %q, want \"/tmp/brain.sock\"", c.SocketPath())
	}

	if c.CWD() != "/tmp/init-ws" {
		t.Errorf("CWD() = %q, want \"/tmp/init-ws\"", c.CWD())
	}

	if _, err := c.Health(t.Context()); !errors.Is(err, transportErr) {
		t.Errorf("Health error = %v, want %v", err, transportErr)
	}

	switched := c.WithCWD("/tmp/switched-ws")
	if switched.CWD() != "/tmp/switched-ws" {
		t.Errorf("switched.CWD() = %q, want \"/tmp/switched-ws\"", switched.CWD())
	}

	if c.CWD() != "/tmp/init-ws" {
		t.Errorf("c.CWD() should remain \"/tmp/init-ws\", got %q", c.CWD())
	}

	// Empty CWD client validation
	emptyCWDClient, err := client.New("/tmp/brain.sock")
	if err != nil {
		t.Fatalf("New emptyCWDClient error: %v", err)
	}
	ctx := context.Background()

	if _, err := emptyCWDClient.GetWorkspace(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("GetWorkspace empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.ListAgents(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("ListAgents empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.GetAgent(ctx, "dev"); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("GetAgent empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.ListModels(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("ListModels empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.ListMCPs(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("ListMCPs empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.RestartMCP(ctx, "github"); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("RestartMCP empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.AuthenticateMCP(ctx, "github"); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("AuthenticateMCP empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if err := emptyCWDClient.CompleteMCPAuth(
		ctx,
		"github",
		api.MCPAuthCallbackRequest{CallbackURL: "code=abc"},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("CompleteMCPAuth empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.ReadMCPResource(
		ctx,
		"github",
		api.MCPResourceRequest{URI: "file://a"},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("ReadMCPResource empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.AllowMCPPolicy(
		ctx,
		"github",
		api.MCPAllowPolicyRequest{},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("AllowMCPPolicy empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.GetModel(ctx, "m1"); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("GetModel empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.Permissions(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("Permissions empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.AddPermissionRule(
		ctx,
		api.PermissionRuleRequest{},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("AddPermissionRule empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.RemovePermissionRule(
		ctx,
		api.PermissionRuleRequest{},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("RemovePermissionRule empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.GetSandbox(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("GetSandbox empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.UpdateSandbox(
		ctx,
		api.UpdateSandboxRequest{},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("UpdateSandbox empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.GetSettings(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("GetSettings empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.UpdateSettings(
		ctx,
		api.UpdateSettingsRequest{},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("UpdateSettings empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.CreateSession(
		ctx,
		api.CreateSessionRequest{},
	); !errors.Is(
		err,
		client.ErrEmptyWorkspace,
	) {
		t.Errorf("CreateSession empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	if _, err := emptyCWDClient.ListSessions(ctx); !errors.Is(err, client.ErrEmptyWorkspace) {
		t.Errorf("ListSessions empty CWD error = %v, want %v", err, client.ErrEmptyWorkspace)
	}

	// With CWD configured, test empty parameter checks
	withCWD := emptyCWDClient.WithCWD("/tmp/ws")
	if _, err := withCWD.GetAgent(ctx, ""); err == nil {
		t.Errorf("GetAgent empty name expected error, got nil")
	}

	if _, err := withCWD.GetModel(ctx, ""); err == nil {
		t.Errorf("GetModel empty ID expected error, got nil")
	}

	if _, err := withCWD.RestartMCP(ctx, "  "); err == nil {
		t.Errorf("RestartMCP empty server name expected error, got nil")
	}

	if _, err := withCWD.GetMCPPrompt(ctx, "github", "", api.MCPPromptRequest{}); err == nil {
		t.Errorf("GetMCPPrompt empty prompt name expected error, got nil")
	}

	if _, err := withCWD.GetSession(ctx, ""); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("GetSession empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if err := withCWD.DeleteSession(ctx, ""); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("DeleteSession empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if _, err := withCWD.Timeline(ctx, ""); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("Timeline empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if _, err := withCWD.Subscribe(ctx, "", ""); !errors.Is(err, client.ErrEmptySubscriberID) {
		t.Errorf("Subscribe empty subscriberID error = %v, want %v", err, client.ErrEmptySubscriberID)
	}

	if _, err := withCWD.Unsubscribe(ctx, ""); !errors.Is(err, client.ErrEmptySubscriberID) {
		t.Errorf("Unsubscribe empty subscriberID error = %v, want %v", err, client.ErrEmptySubscriberID)
	}

	if err := withCWD.Send(ctx, "", api.SendRequest{}); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("Send empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if err := withCWD.Cancel(ctx, ""); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("Cancel empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if _, err := withCWD.Changes(ctx, ""); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("Changes empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if _, err := withCWD.DiffChange(ctx, "", "a.go", "e1"); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("DiffChange empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}

	if err := withCWD.Revert(ctx, "", api.RevertRequest{}); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("Revert empty sessionID error = %v, want %v", err, client.ErrEmptySessionID)
	}
}

func TestStreamSSEParsing(t *testing.T) {
	sseInput := strings.Join([]string{
		": connected",
		"",
		": ping",
		`data: {"type":"chunk","topic":"sessions.s1.stream",` +
			`"payload":{"session_id":"s1","chunk":{"id":"c1","content":[{"type":"text","text":"hi"}]}}}`,
		"",
		`data: {"type":"completed","topic":"sessions.s1.stream","payload":{"session_id":"s1"}}`,
		"",
		"",
	}, "\n")

	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, sseInput)
	}))

	c, err := client.New("daemon.sock", client.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}

	var events []api.Event

	for ev, err := range c.Events(t.Context(), "", "") {
		if err != nil {
			t.Fatalf("unexpected streamSSE error: %v", err)
		}
		events = append(events, ev)
	}

	if len(events) != 2 {
		t.Fatalf("expected 2 SSE events, got %d: %+v", len(events), events)
	}

	cp, ok := events[0].Payload.(api.ChunkEvent)
	if !ok || events[0].Type != api.EventChunk || len(cp.Chunk.Content) != 1 || cp.Chunk.Content[0].Text != "hi" {
		t.Errorf("unexpected events[0]: %+v", events[0])
	}

	comp, ok := events[1].Payload.(api.CompletedEvent)
	if !ok || events[1].Type != api.EventCompleted || comp.SessionID != "s1" {
		t.Errorf("unexpected events[1]: %+v", events[1])
	}
}

type streamTransport func(*http.Request) (*http.Response, error)

func (f streamTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestWatchConcurrentTransitions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		gate := make(chan struct{})

		live, feed := io.Pipe()
		defer func() { _ = feed.Close() }()
		connections, subscriptions := 0, 0
		rt := streamTransport(func(req *http.Request) (*http.Response, error) {
			resp := &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}

			switch req.URL.Path {
			case "/v1/events":
				connections++
				resp.Header.Set(api.HeaderSubscriberID, fmt.Sprint(connections))

				switch connections {
				case 1:
					<-req.Context().Done()
					return nil, req.Context().Err()
				case 2:
					resp.Body = live
				default:
					if req.URL.Query().Get("since") != "earlier" {
						t.Errorf("unexpected replay query: %v", req.URL.Query())
					}
					resp.Body = io.NopCloser(
						strings.NewReader(
							`data: {"id":"past","topic":"shared","type":"future","payload":{"ok":true}}` + "\n\n",
						),
					)
				}
			case "/v1/events/subscribe":
				subscriptions++
			case "/v1/events/unsubscribe":
				<-gate
			}

			return resp, nil
		})

		c, err := client.New("dummy.sock", client.WithHTTPClient(&http.Client{Transport: rt}))
		if err != nil {
			t.Fatal(err)
		}
		watch := func(wctx context.Context, since, topic string) chan api.Event {
			out := make(chan api.Event, 4)
			go func() {
				defer close(out)

				for ev, err := range c.Watch(wctx, since, topic) {
					if err != nil {
						return
					}
					out <- ev
				}
			}()

			return out
		}
		first, stopFirst := context.WithCancel(ctx)
		watch(first, "", "shared")
		synctest.Wait()
		active := watch(ctx, "", "shared")
		synctest.Wait()
		stopFirst()
		synctest.Wait()

		if connections != 2 {
			t.Fatalf("waiting watcher did not reconnect: %d streams", connections)
		}

		replay := watch(ctx, "earlier", "shared")
		if ev := <-replay; ev.ID != "past" {
			t.Fatal(ev)
		}

		_, err = fmt.Fprint(feed, `data: {"id":"next","topic":"shared","type":"completed"}`+"\n\n")
		if err != nil {
			t.Fatal(err)
		}

		if ev := <-active; ev.ID != "next" {
			t.Fatalf("duplicate replay: %+v", ev)
		}
		temporary, stop := context.WithCancel(ctx)
		watch(temporary, "", "other")
		synctest.Wait()
		stop()
		synctest.Wait()
		replacement := watch(ctx, "", "other")
		close(gate)
		synctest.Wait()

		if subscriptions != 2 {
			t.Fatalf("subscription not restored: %d", subscriptions)
		}

		for _, id := range []string{"future", "known"} {
			kind := id
			if id == "known" {
				kind = "completed"
			}

			_, err := fmt.Fprintf(
				feed,
				"data: {\"id\":%q,\"topic\":\"other\",\"type\":%q,\"payload\":{}}\n\n",
				id,
				kind,
			)
			if err != nil {
				t.Fatal(err)
			}

			if ev := <-replacement; ev.ID != id {
				t.Fatalf("lost cursor %q: %+v", id, ev)
			}
		}
	})
}

func TestNeedSyncAndCursorHelpers(t *testing.T) {
	cur := client.NewCursor()
	if cur == "" {
		t.Fatal("NewCursor returned empty")
	}

	if !uuid.Validate(cur) {
		t.Fatalf("NewCursor invalid UUIDv7: %q", cur)
	}

	if client.IsNeedSync(nil) {
		t.Error("IsNeedSync(nil) = true, want false")
	}

	if !client.IsNeedSync(client.ErrNeedSync) {
		t.Error("IsNeedSync(ErrNeedSync) = false, want true")
	}

	wrapped := fmt.Errorf("outer: %w", client.ErrNeedSync)
	if !client.IsNeedSync(wrapped) {
		t.Error("IsNeedSync(wrapped) = false, want true")
	}

	apiErr := &api.Error{Kind: api.ErrKindConflict, Code: api.ErrCodeNeedSync}
	if !client.IsNeedSync(apiErr) {
		t.Error("IsNeedSync(apiErr) = false, want true")
	}
}

func newWatchTestServer(t *testing.T, eventCh <-chan string) *httptest.Server {
	t.Helper()

	return httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/events" {
			http.NotFound(w, r)
			return
		}
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set(api.HeaderSubscriberID, "sub-test")
		w.WriteHeader(http.StatusOK)
		connEv := api.Event{Type: api.EventConnected, Payload: api.ConnectedEvent{SubscriberID: "sub-test"}}
		data, _ := json.Marshal(connEv)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", connEv.Type, data)
		flusher.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-eventCh:
				_, _ = fmt.Fprint(w, msg)
				flusher.Flush()
			}
		}
	}))
}

// TestSlowWatcherBackpressureNoDrop verifies a watcher whose consumer stalls
// never silently loses events: the mux blocks the shared connection until the
// consumer catches up, so the status event behind a chunk burst still arrives.
func TestSlowWatcherBackpressureNoDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		eventCh := make(chan string, 512)

		srv := newWatchTestServer(t, eventCh)
		defer srv.Close()

		c, err := client.New("dummy.sock", client.WithHTTPClient(srv.Client()), client.WithCWD("/test"))
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		wCtx, wCancel := context.WithCancel(ctx)
		defer wCancel()

		got := make(chan struct{})

		go func() {
			// Consumer reads one event, stalls so the small watcher buffer fills
			// while the burst is published, then drains until it sees the status
			// event queued behind the burst.
			first := true

			for ev, err := range c.Watch(wCtx, "", "topic.bp") {
				if err != nil {
					return
				}

				if first {
					first = false
					synctest.Sleep(300 * time.Millisecond)
				}

				if ev.Type == api.EventStatusChanged {
					close(got)
					return
				}
			}
		}()

		for i := range 512 {
			eventCh <- fmt.Sprintf(`data: {"id":"%d","type":"chunk","topic":"topic.bp",`+
				`"payload":{"session_id":"s1","chunk":{"id":"c1","content":[{"type":"text","text":"x"}]}}}`+"\n\n", i)
		}
		eventCh <- `data: {"id":"99999999-9999-7000-8000-000000000000","type":"status_changed","topic":"topic.bp",` +
			`"payload":{"session_id":"s1","status":"executing"}}` + "\n\n"

		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("status event lost behind a chunk burst: slow consumer caused a silent drop")
		}
	})
}

// TestSSEIdleWatchdogReconnects verifies a half-open connection that stops
// delivering bytes (no events, no heartbeats) is torn down after the read-idle
// timeout with ErrSSEIdle so callers can reconnect, instead of blocking forever.
func TestSSEIdleWatchdogReconnects(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		srv := newWatchTestServer(t, nil)
		defer srv.Close()

		c, err := client.New(
			"dummy.sock",
			client.WithHTTPClient(srv.Client()),
			client.WithSSEIdleTimeout(200*time.Millisecond),
		)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		var streamErr error

		watchCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
		defer wCancel()

		for ev, err := range c.Watch(watchCtx, "", "topic.idle") {
			if err != nil {
				streamErr = err
				break
			}
			_ = ev
		}

		if streamErr == nil {
			t.Fatal("expected idle stream to fail with ErrSSEIdle, got clean exit")
		}

		if !errors.Is(streamErr, client.ErrSSEIdle) {
			t.Fatalf("idle stream error = %v, want ErrSSEIdle", streamErr)
		}
	})
}

// TestWedgedWatcherReapDeliversNeedSync verifies a watcher whose consumer never
// catches up is reaped with ErrNeedSync surfaced: after the mux closes the
// channel, the consumer's drain must end with ErrNeedSync rather than a clean
// end-of-stream, so the caller reconnects with a snapshot resync instead of
// silently skipping the events published after its watermark.
func TestWedgedWatcherReapDeliversNeedSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		eventCh := make(chan string, 512)

		srv := newWatchTestServer(t, eventCh)
		defer srv.Close()

		c, err := client.New("dummy.sock", client.WithHTTPClient(srv.Client()), client.WithCWD("/test"))
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		wCtx, wCancel := context.WithCancel(ctx)
		defer wCancel()

		type watchOutcome struct {
			err    error
			events int
		}
		outcome := make(chan watchOutcome, 1)

		go func() {
			// The consumer attaches, takes the first event, then parks inside the
			// loop body past the stall timeout so the small buffer fills and the
			// mux reaps the watcher while it is away. On wake-up it drains the
			// buffer and must observe ErrNeedSync at the close instead of a clean
			// end of stream.
			var n int
			var lastErr error

			first := true
			for _, err := range c.Watch(wCtx, "", "topic.wedge") {
				if first {
					first = false
					synctest.Sleep(45 * time.Second)
				}

				if err != nil {
					lastErr = err
					break
				}
				n++
			}
			outcome <- watchOutcome{err: lastErr, events: n}
		}()

		synctest.Wait()

		for i := range 512 {
			eventCh <- fmt.Sprintf(`data: {"id":"%d","type":"chunk","topic":"topic.wedge",`+
				`"payload":{"session_id":"s1","chunk":{"id":"c1","content":[{"type":"text","text":"x"}]}}}`+"\n\n", i)
		}

		select {
		case res := <-outcome:
			if res.err == nil {
				t.Fatalf(
					"wedged watcher ended cleanly after %d events; want ErrNeedSync",
					res.events,
				)
			}

			if !errors.Is(res.err, client.ErrNeedSync) {
				t.Fatalf("wedged watcher error = %v, want ErrNeedSync", res.err)
			}
		case <-time.After(time.Minute):
			t.Fatal("wedged watcher never finished draining after reap")
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPopQueue(t *testing.T) {
	call := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("unexpected method %s %s", r.Method, r.URL.Path)
		}

		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/v1/sessions/sess-1/queue/pop":
			call++
			if call == 1 {
				_, _ = w.Write([]byte(
					`{"items":[{"id":"item-1","kind":"message","prompt":"hello",` +
						`"attachments":[{"kind":"file","ref":"@main.go","target":"main.go"}]},` +
						`{"id":"item-2","kind":"message","prompt":"world"}]}`,
				))

				return
			}

			_, _ = w.Write([]byte(`{}`))
		case "/v1/sessions/missing/queue/pop":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"not_found","code":"not_found","message":"session not found"}`))
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := *req.URL
		u.Scheme = "http"
		u.Host = strings.TrimPrefix(srv.URL, "http://")

		cloned := req.Clone(req.Context())
		cloned.URL = &u

		return srv.Client().Do(cloned)
	})

	c, err := client.New(
		"dummy.sock",
		client.WithHTTPClient(&http.Client{Transport: rt}),
		client.WithCWD("/workspace"),
	)
	if err != nil {
		t.Fatalf("client.New with transport: %v", err)
	}

	items, err := c.PopQueue(t.Context(), "sess-1")
	if err != nil {
		t.Fatalf("PopQueue: %v", err)
	}

	if len(items) != 2 ||
		items[0].ID != "item-1" ||
		items[0].Prompt != "hello" ||
		len(items[0].Attachments) != 1 ||
		items[1].ID != "item-2" ||
		items[1].Prompt != "world" {
		t.Fatalf("unexpected popped items: %+v", items)
	}

	empty, err := c.PopQueue(t.Context(), "sess-1")
	if err != nil {
		t.Fatalf("PopQueue (empty): %v", err)
	}

	if len(empty) != 0 {
		t.Fatalf("expected empty slice when drained, got %+v", empty)
	}

	if _, err := c.PopQueue(t.Context(), "missing"); err == nil {
		t.Fatal("expected error for missing session")
	} else {
		var apiErr *api.Error
		if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindNotFound {
			t.Fatalf("expected not_found error, got %v", err)
		}
	}
}

func mediaClient(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := *req.URL
		u.Scheme = "http"
		u.Host = strings.TrimPrefix(srv.URL, "http://")

		cloned := req.Clone(req.Context())
		cloned.URL = &u

		return srv.Client().Do(cloned)
	})

	c, err := client.New(
		"dummy.sock",
		client.WithHTTPClient(&http.Client{Transport: rt}),
		client.WithCWD("/workspace"),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	return c
}

func TestListMedia(t *testing.T) {
	var query map[string][]string

	c := mediaClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sessions/sess-1/media" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}

		query = r.URL.Query()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(
			`{"items":[{"sha256":"` + strings.Repeat("a", 64) + `","name":"image-20261219-183208-aaaaaaaa.png",` +
				`"mime_type":"image/png","byte_size":12,"type":"image","source":"generated",` +
				`"path":"/media/x.png","created_at":"2026-12-19T22:32:08Z"}],"next_cursor":"next"}`,
		))
	})

	list, err := c.ListMedia(t.Context(), "sess-1", api.MediaListOptions{
		Source: api.MediaSourceGenerated,
		Type:   api.BlockImage,
		Limit:  5,
		Cursor: "abc",
	})
	if err != nil {
		t.Fatalf("ListMedia: %v", err)
	}

	for key, want := range map[string]string{"source": "generated", "type": "image", "limit": "5", "cursor": "abc"} {
		if got := query[key]; len(got) != 1 || got[0] != want {
			t.Errorf("query %s = %v, want %q", key, got, want)
		}
	}

	if len(list.Items) != 1 || list.Items[0].Name != "image-20261219-183208-aaaaaaaa.png" ||
		list.Items[0].Source != api.MediaSourceGenerated || list.NextCursor != "next" {
		t.Errorf("list = %+v", list)
	}

	if _, err := c.ListMedia(t.Context(), " ", api.MediaListOptions{}); !errors.Is(err, client.ErrEmptySessionID) {
		t.Errorf("empty session error = %v, want %v", err, client.ErrEmptySessionID)
	}
}

func TestDownloadMedia(t *testing.T) {
	sha := strings.Repeat("b", 64)
	body := []byte("\x89PNG\r\n\x1a\nbody")

	c := mediaClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions/sess-1/media/" + sha:
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Disposition", `inline; filename=image-20261219-183208-bbbbbbbb.png`)
			_, _ = w.Write(body)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"not_found","code":"not_found","message":"media not found"}`))
		}
	})

	file, err := c.DownloadMedia(t.Context(), "sess-1", sha)
	if err != nil {
		t.Fatalf("DownloadMedia: %v", err)
	}

	if file.Name != "image-20261219-183208-bbbbbbbb.png" || file.MIMEType != "image/png" ||
		string(file.Data) != string(body) {
		t.Errorf("file = %+v", file)
	}

	if _, err := c.DownloadMedia(t.Context(), "sess-1", strings.Repeat("c", 64)); err == nil ||
		!strings.Contains(err.Error(), "media not found") {
		t.Errorf("missing media error = %v, want the daemon's message", err)
	}
}
