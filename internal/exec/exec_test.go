package exec_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/exec"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

type daemon struct {
	socket string
	routes *http.ServeMux
}

func respond(body any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func session(id string) api.Session { return api.Session{ID: id, Status: api.StatusIdle} }

func newDaemon(t *testing.T) *daemon {
	t.Helper()
	d := &daemon{socket: testutil.ShortSocketPath(t, "exec.sock"), routes: http.NewServeMux()}
	defaults := http.NewServeMux()
	defaults.HandleFunc("GET /v1/health", respond(api.HealthResponse{Version: version.Get()}))
	defaults.HandleFunc("POST /v1/sessions", respond(session("fresh-1")))
	defaults.HandleFunc(
		"GET /v1/sessions/{id}",
		func(w http.ResponseWriter, r *http.Request) { respond(session(r.PathValue("id")))(w, r) },
	)
	defaults.HandleFunc("GET /v1/sessions/{id}/usage", respond(api.SessionUsage{}))
	defaults.HandleFunc("GET /v1/sessions/{id}/changes", respond([]api.FileChange{}))
	defaults.HandleFunc("POST /v1/sessions/{id}/cancel", respond(struct{}{}))
	defaults.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})

	ln, err := sys.ListenIPC(t.Context(), d.socket)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := d.routes.Handler(r); pattern != "" {
			d.routes.ServeHTTP(w, r)
			return
		}

		if _, pattern := defaults.Handler(r); pattern == "" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		defaults.ServeHTTP(w, r)
	}))
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
		_ = sys.CleanupIPC(d.socket)
	})

	return d
}

func (d *daemon) run(t *testing.T, opts exec.Options, code int) string {
	t.Helper()

	out, diag := d.runCapture(t, opts, code)
	if code != exec.ExitOK && out == "" {
		return diag
	}

	return out
}

func (d *daemon) runCapture(t *testing.T, opts exec.Options, code int) (stdout, stderr string) {
	t.Helper()
	var out, diag bytes.Buffer

	opts.Socket = d.socket
	if opts.Workspace == "" {
		opts.Workspace = "."
	}
	opts.Stdout = &out

	opts.Stderr = &diag
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	err := exec.Run(ctx, opts)
	if ctx.Err() != nil || exec.ExitCode(err) != code {
		t.Fatalf("Run returned %v, want code %d; stdout=%s stderr=%s", err, code, &out, &diag)
	}

	return out.String(), diag.String()
}

func frames(t *testing.T, output string) []api.ExecOutputFrame {
	t.Helper()
	reader := api.NewExecFrameReader(strings.NewReader(output))
	var got []api.ExecOutputFrame
	for {
		f, err := reader.NextOutputFrame()
		if errors.Is(err, io.EOF) {
			return got
		}

		if err != nil {
			t.Fatal(err)
		}
		got = append(got, f)
	}
}

func completed(id string) api.Event {
	return api.Event{
		Type:    api.EventCompleted,
		Topic:   api.SessionStreamTopic(id),
		Payload: api.CompletedEvent{SessionID: id},
	}
}

func subscription(t *testing.T, id string, observed chan<- struct{}) http.HandlerFunc {
	t.Helper()

	return func(w http.ResponseWriter, r *http.Request) {
		var req api.SubscriptionRequest

		err := json.NewDecoder(r.Body).Decode(&req)
		if err != nil || !slices.Equal(req.Topics, []string{api.SessionStreamTopic(id)}) {
			t.Errorf("%s subscription = %+v, %v", r.URL, req, err)
		}

		select {
		case observed <- struct{}{}:
		default:
			t.Error("duplicate subscription change")
		}
		respond(api.SubscriptionResponse{})(w, r)
	}
}

func stream(w http.ResponseWriter, events ...api.Event) {
	w.Header().Set(api.HeaderSubscriberID, "exec-subscriber")
	w.Header().Set("Content-Type", "text/event-stream")

	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			panic(err)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
	}
	w.(http.Flusher).Flush()
}

func (d *daemon) events(events ...api.Event) {
	d.routes.HandleFunc(
		"GET /v1/events",
		func(w http.ResponseWriter, r *http.Request) { stream(w, events...); <-r.Context().Done() },
	)
}

func (d *daemon) sends(t *testing.T, id string) <-chan api.SendRequest {
	t.Helper()
	got := make(chan api.SendRequest, 16)
	d.routes.HandleFunc("POST /v1/sessions/"+id+"/send", func(w http.ResponseWriter, r *http.Request) {
		var req api.SendRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		got <- req
		respond(struct{}{})(w, r)
	})

	return got
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()

	select {
	case v := <-ch:
		return v
	default:
		t.Fatal("missing expected request")
		var zero T

		return zero
	}
}

func TestParseFormats(t *testing.T) {
	for raw, want := range map[string]exec.InputFormat{
		"":          exec.InputText,
		"text":      exec.InputText,
		"TEXT":      exec.InputText,
		"jsonl":     exec.InputJSONL,
		"  JSONL  ": exec.InputJSONL,
		"json":      "",
	} {
		got, err := exec.ParseInputFormat(raw)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("input %q: got %q, %v; want %q", raw, got, err, want)
		}
	}

	for raw, want := range map[string]exec.OutputFormat{
		"":      exec.OutputText,
		"text":  exec.OutputText,
		"json":  exec.OutputJSON,
		"jsonl": exec.OutputJSONL,
		"yaml":  "",
	} {
		got, err := exec.ParseOutputFormat(raw)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("output %q: got %q, %v; want %q", raw, got, err, want)
		}
	}
}

func bidi() exec.Options {
	return exec.Options{InputFormat: exec.InputJSONL, OutputFormat: exec.OutputJSONL}
}

func TestRejectedControlFrameOnStdout(t *testing.T) {
	opts := bidi()
	opts.Stdin = strings.NewReader("{\"type\":\"config\"}\n{\"type\":\"close\"}\n")

	got := frames(t, newDaemon(t).run(t, opts, exec.ExitOK))
	if len(got) != 3 {
		t.Fatalf("frames: %+v", got)
	}

	cmd := got[1].CommandResult
	if cmd == nil || cmd.OK || cmd.Command != "config" || cmd.Error == "" {
		t.Fatalf("command result: %+v", cmd)
	}
}

func TestJSONCommandText(t *testing.T) {
	d := newDaemon(t)
	got := d.run(t, exec.Options{Prompt: "/mode", OutputFormat: exec.OutputJSON}, exec.ExitOK)

	var res api.ExecResult
	if err := json.Unmarshal([]byte(got), &res); err != nil || res.Text != "mode: default" {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestRelativeWorkspace(t *testing.T) {
	opts := bidi()
	opts.Workspace = "./dir/../child"

	want, err := filepath.Abs("child")
	if err != nil {
		t.Fatal(err)
	}

	h := frames(t, newDaemon(t).run(t, opts, exec.ExitOK))[0].Session
	if h.Workspace != want {
		t.Fatalf("workspace = %q, want %q", h.Workspace, want)
	}
}

func TestResolveSessionContinueResumesLatest(t *testing.T) {
	d := newDaemon(t)
	d.routes.HandleFunc("GET /v1/sessions/latest", respond(session("latest-1")))
	opts := bidi()

	opts.Continue = true
	if h := frames(t, d.run(t, opts, exec.ExitOK))[0].Session; h.SessionID != "latest-1" {
		t.Fatal(h)
	}
}

func TestResolveSessionContinueWithoutSessionsCreatesFresh(t *testing.T) {
	d := newDaemon(t)
	d.routes.HandleFunc("GET /v1/sessions/latest", http.NotFound)
	opts := bidi()

	opts.Continue = true
	if h := frames(t, d.run(t, opts, exec.ExitOK))[0].Session; h.SessionID != "fresh-1" {
		t.Fatal(h)
	}
}

func TestResolveSessionExplicitSessionBeatsContinue(t *testing.T) {
	d := newDaemon(t)
	d.routes.HandleFunc(
		"GET /v1/sessions/latest",
		func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected latest lookup"); http.NotFound(w, r) },
	)
	opts := bidi()
	opts.Continue = true

	opts.SessionID = "explicit"
	if h := frames(t, d.run(t, opts, exec.ExitOK))[0].Session; h.SessionID != "explicit" {
		t.Fatal(h)
	}
}

func TestResolveSessionForkBranchesResumedSession(t *testing.T) {
	d := newDaemon(t)
	d.routes.HandleFunc("GET /v1/sessions/latest", respond(session("latest-1")))
	d.routes.HandleFunc("POST /v1/sessions/latest-1/fork", func(w http.ResponseWriter, r *http.Request) {
		var req api.ForkSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Title != "my branch" {
			t.Errorf("fork: %+v, %v", req, err)
		}
		respond(session("fork-1"))(w, r)
	})
	d.routes.HandleFunc("PATCH /v1/sessions/fork-1", func(w http.ResponseWriter, r *http.Request) {
		var req api.UpdateSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Config.Mode != api.ModeAuto {
			t.Errorf("patch: %+v, %v", req, err)
		}
		s := session("fork-1")
		s.Config = req.Config
		respond(s)(w, r)
	})
	opts := bidi()
	opts.Continue = true
	opts.Fork = true
	opts.Title = "my branch"

	opts.Config.Mode = api.ModeAuto
	if h := frames(t, d.run(t, opts, exec.ExitOK))[0].Session; h.SessionID != "fork-1" ||
		h.Config.Mode != api.ModeAuto {
		t.Fatal(h)
	}
}

func TestResolveSessionForkWithoutSessionIsUsageError(t *testing.T) {
	got := newDaemon(t).run(t, exec.Options{Fork: true}, exec.ExitUsage)
	if !strings.Contains(got, "--fork needs a session") {
		t.Fatal(got)
	}
}

func TestCmdForkRebindsRunSession(t *testing.T) {
	d := newDaemon(t)
	fork := session("fork-1")
	fork.Title = "Source (fork)"
	d.routes.HandleFunc("POST /v1/sessions/fresh-1/fork", respond(fork))
	sent := d.sends(t, "fork-1")
	d.routes.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(r.URL.Query()["topic"], api.SessionStreamTopic("fork-1")) {
			if r.URL.Query().Get("since") == "" {
				t.Error("missing fork cursor")
			}

			select {
			case req := <-sent:
				if req.Content != "hi" {
					t.Errorf("fork send: %+v", req)
				}
				stream(w, completed("fork-1"))
			case <-r.Context().Done():
				return
			}
		}
		<-r.Context().Done()
	})
	opts := bidi()
	opts.Prompt = "/fork my branch"
	opts.Stdin = strings.NewReader(`{"type":"send","content":"hi"}`)

	got := frames(t, d.run(t, opts, exec.ExitOK))
	if cmd := got[1].CommandResult; cmd == nil || !cmd.OK ||
		!strings.Contains(cmd.Output, `forked session fork-1 as "Source (fork)"`) {
		t.Fatal(cmd)
	}

	if res := got[len(got)-1].Result; res.SessionID != "fork-1" {
		t.Fatal(res)
	}
}

func TestCmdForkRunningSessionSurfacesConflict(t *testing.T) {
	d := newDaemon(t)
	d.routes.HandleFunc("POST /v1/sessions/fresh-1/fork", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"code":"conflict","message":"session is running"}`, http.StatusConflict)
	})

	got := d.run(t, exec.Options{Prompt: "/fork"}, exec.ExitError)
	if !strings.Contains(got, "session is running") {
		t.Fatal(got)
	}
}

func TestCmdLoginPointsToAuthSubcommand(t *testing.T) {
	d := newDaemon(t)
	for cmd, want := range map[string]string{
		"/login":             "tasksmith auth login",
		"/login antigravity": "tasksmith auth login antigravity",
		"/auth antigravity":  "tasksmith auth login antigravity",
		"/signin":            "tasksmith auth login",
	} {
		got := d.run(t, exec.Options{Prompt: cmd}, exec.ExitError)
		if !strings.Contains(got, want) {
			t.Errorf("%s: %s", cmd, got)
		}
	}
}

func TestCmdInteractiveViewsForwardToDaemon(t *testing.T) {
	for _, cmd := range []string{"/settings", "/config", "/sandbox", "/permissions"} {
		t.Run(cmd, func(t *testing.T) {
			d := newDaemon(t)
			var sent string

			d.routes.HandleFunc("POST /v1/sessions/fresh-1/send", func(w http.ResponseWriter, r *http.Request) {
				var req api.SendRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatalf("decode send: %v", err)
				}

				sent = req.Content
				w.WriteHeader(http.StatusBadRequest)
				respond(api.Error{
					Kind:    api.ErrKindInvalid,
					Code:    api.ErrCodeUnknownCommand,
					Message: "session: unknown slash command",
				})(w, r)
			})

			got := d.run(t, exec.Options{Prompt: cmd}, exec.ExitError)
			if sent != cmd {
				t.Fatalf("sent = %q, want %q", sent, cmd)
			}

			if !strings.Contains(got, "unknown slash command") {
				t.Fatalf("expected unknown slash command failure, got: %s", got)
			}
		})
	}
}

func modelDaemon(t *testing.T) (*daemon, <-chan bool) {
	t.Helper()
	d := newDaemon(t)
	flags := make(chan bool, 2)
	d.routes.HandleFunc("GET /v1/sessions/latest", respond(session("s1")))
	d.routes.HandleFunc("PATCH /v1/sessions/s1", func(w http.ResponseWriter, r *http.Request) {
		var req api.UpdateSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Config.Model != "local/text" {
			t.Errorf("patch: %+v, %v", req, err)
		}
		flags <- req.Force

		if !req.Force {
			w.WriteHeader(http.StatusConflict)
			respond(api.Error{Code: api.ErrCodeCapabilityMismatch, Message: "image unsupported"})(w, r)

			return
		}
		s := session("s1")
		s.Config = req.Config
		respond(s)(w, r)
	})

	return d, flags
}

func TestCmdModelCapabilityMismatchRequiresForce(t *testing.T) {
	d, flags := modelDaemon(t)

	opts := exec.Options{SessionID: "s1", Prompt: "/model local/text"}
	if got := d.run(t, opts, exec.ExitError); !strings.Contains(got, "/model --force local/text") {
		t.Fatal(got)
	}
	opts.Prompt = "/model --force local/text"
	d.run(t, opts, exec.ExitOK)

	if receive(t, flags) || !receive(t, flags) {
		t.Fatal("want false then true force flags")
	}
}

func TestResolveSessionModelCapabilityMismatchHintAndForce(t *testing.T) {
	d, flags := modelDaemon(t)
	opts := bidi()
	opts.Continue = true

	opts.Config.Model = "local/text"
	if got := d.run(t, opts, exec.ExitError); !strings.Contains(got, "pass --force") {
		t.Fatal(got)
	}
	opts.Force = true
	d.run(t, opts, exec.ExitOK)

	if receive(t, flags) || !receive(t, flags) {
		t.Fatal("want false then true force flags")
	}
}

func TestLocalCommandRequiresLeadingSlash(t *testing.T) {
	d := newDaemon(t)
	sent := d.sends(t, "fresh-1")
	d.events(completed("fresh-1"))

	for _, prompt := range []string{
		"help me fix this bug",
		"model the database schema",
		"models should be immutable",
		"mode switching edge case",
		"agent orchestration design",
		"agents in parallel",
		"usage of context.WithCancel",
		"compact this slice in place",
		"exit early when nil",
		"quit the loop on EOF",
		"/",
	} {
		d.run(t, exec.Options{Prompt: prompt}, exec.ExitOK)

		if req := receive(t, sent); req.Content != prompt {
			t.Fatalf("sent %q, want %q", req.Content, prompt)
		}
	}

	if got := d.run(
		t,
		exec.Options{Prompt: "/help"},
		exec.ExitOK,
	); !strings.Contains(got, "exec local commands:") ||
		len(sent) != 0 {
		t.Fatal(got)
	}
}

func TestCmdPlanSwitchesModeAndSubmitsPrompt(t *testing.T) {
	d := newDaemon(t)
	sent := d.sends(t, "fresh-1")
	d.events(completed("fresh-1"))
	modes := make(chan api.PermissionMode, 2)
	d.routes.HandleFunc("PATCH /v1/sessions/fresh-1", func(w http.ResponseWriter, r *http.Request) {
		var req api.UpdateSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		modes <- req.Config.Mode
		s := session("fresh-1")
		s.Config = req.Config
		respond(s)(w, r)
	})
	d.run(t, exec.Options{Prompt: "/plan"}, exec.ExitOK)

	if receive(t, modes) != api.ModePlan || len(sent) != 0 {
		t.Fatal("/plan should only switch mode")
	}
	d.run(t, exec.Options{Prompt: "/plan refactor auth"}, exec.ExitOK)

	if receive(t, modes) != api.ModePlan || receive(t, sent).Content != "refactor auth" || len(sent) != 0 {
		t.Fatal("/plan should switch mode and send one prompt")
	}
}

func TestExecUsageIncludesPermissionReview(t *testing.T) {
	d := newDaemon(t)
	usage := api.SessionUsage{
		SessionID: "fresh-1",
		Totals: api.UsageGroup{
			Calls:    4,
			CostNano: 50_000_000,
			Tokens:   api.UsageTokens{Input: 2000, Output: 200},
		},
		Purposes: []api.UsageGroup{{
			Key:      "permission_review",
			Calls:    2,
			CostNano: 10_000_000,
			Tokens:   api.UsageTokens{Input: 800, Output: 50},
		}},
		Review: &api.UsagePermissionReview{
			Reviews:  3,
			Approved: 2,
			Deferred: 1,
		},
	}
	d.routes.HandleFunc("GET /v1/sessions/fresh-1/usage", respond(usage))

	got := d.run(t, exec.Options{Prompt: "/usage"}, exec.ExitOK)
	for _, want := range []string{
		"permission reviews: 3 (2 approved, 1 deferred)",
		"review inference: 2 calls, 850 tokens, $0.01",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func chunk(id, text string) api.Event {
	return api.Event{
		Type:  api.EventChunk,
		Topic: api.SessionStreamTopic("fresh-1"),
		Payload: api.ChunkEvent{
			SessionID: "fresh-1",
			Chunk:     api.Chunk{ID: id, Content: []api.Block{{Type: api.BlockText, Text: text}}},
		},
	}
}

type conversation struct {
	input  *io.PipeWriter
	output *api.ExecFrameReader
	done   <-chan error
}

func (d *daemon) open(t *testing.T, prompt string) conversation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	in, send := io.Pipe()
	out, write := io.Pipe()
	done := make(chan error, 1)
	opts := exec.Options{
		Socket:       d.socket,
		Workspace:    ".",
		Prompt:       prompt,
		InputFormat:  exec.InputJSONL,
		OutputFormat: exec.OutputJSONL,
		Stdin:        in,
		Stdout:       write,
		Stderr:       io.Discard,
	}
	stop := context.AfterFunc(ctx, func() {
		_ = send.CloseWithError(ctx.Err())
		_ = out.CloseWithError(ctx.Err())
	})

	exited := make(chan struct{})
	go func() {
		defer close(exited)

		err := exec.Run(ctx, opts)
		_ = write.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		_ = send.Close()
		_ = out.Close()
		<-exited
		stop()
	})

	c := conversation{
		input:  send,
		output: api.NewExecFrameReader(out),
		done:   done,
	}
	c.next(t, api.ExecHeaderType)

	return c
}

func (c conversation) next(t *testing.T, kind string) api.ExecOutputFrame {
	t.Helper()

	f, err := c.output.NextOutputFrame()
	if err != nil || f.Type != kind {
		t.Fatalf("frame = %+v, %v; want %q", f, err, kind)
	}

	return f
}

func (c conversation) finish(t *testing.T, code int, status string) {
	t.Helper()

	if err := c.input.Close(); err != nil {
		t.Fatal(err)
	}

	f := c.next(t, api.ExecResultType)
	if f.Result.Status != status {
		t.Fatal(f.Result)
	}

	if err := <-c.done; exec.ExitCode(err) != code {
		t.Fatalf("Run: %v", err)
	}
}

func updated(s api.Session) api.Event {
	return api.Event{
		Type:    api.EventSessionUpdated,
		Topic:   api.TopicSessions,
		Payload: api.SessionUpdatedEvent{Session: s},
	}
}

func deleted(id string) api.Event {
	return api.Event{
		Type:    api.EventSessionDeleted,
		Topic:   api.TopicSessions,
		Payload: api.SessionDeletedEvent{SessionID: id},
	}
}

func childWatcher(t *testing.T, replay bool) {
	t.Helper()
	d := newDaemon(t)
	joined := make(chan struct{}, 1)
	left := make(chan struct{}, 1)
	d.routes.HandleFunc("POST /v1/events/subscribe", subscription(t, "child", joined))
	d.routes.HandleFunc("POST /v1/events/unsubscribe", subscription(t, "child", left))
	idle := session("idle-child")
	idle.ParentID = "fresh-1"
	active := session("child")
	active.ParentID = "fresh-1"
	active.Status = api.StatusExecuting
	d.routes.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		stream(w, updated(idle), deleted(idle.ID), updated(active))

		select {
		case <-joined:
		case <-r.Context().Done():
			return
		}
		first := completed("child")
		first.ID = "1"

		if replay {
			last := completed("child")
			last.ID = "3"
			stream(
				w,
				first,
				api.Event{
					ID:      "2",
					Type:    api.EventStatusChanged,
					Topic:   first.Topic,
					Payload: api.StatusChangedEvent{SessionID: "child", Status: api.StatusThinking},
				},
				last,
			)
		} else {
			stream(w, first)
		}

		select {
		case <-left:
			stream(w, deleted(active.ID))
		case <-r.Context().Done():
			return
		}
		<-r.Context().Done()
	})
	c := d.open(t, "")
	c.next(t, string(api.EventSessionUpdated))
	c.next(t, string(api.EventSessionDeleted))
	c.next(t, string(api.EventSessionUpdated))
	c.next(t, string(api.EventCompleted))

	if replay {
		c.next(t, string(api.EventStatusChanged))
		c.next(t, string(api.EventCompleted))
	}

	f := c.next(t, string(api.EventSessionDeleted))
	if f.Event.Payload.(api.SessionDeletedEvent).SessionID != "child" {
		t.Fatal(f.Event)
	}
	c.finish(t, exec.ExitOK, api.ExecResultCompleted)
}

func TestChildWatcherLifecycle(t *testing.T)                         { childWatcher(t, false) }
func TestChildWatcherSurvivesReplayedCompletedAndRearm(t *testing.T) { childWatcher(t, true) }

func evicted(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(api.Error{Code: "need_sync", Message: "evicted"})
}

func TestNeedSyncSnapshot(t *testing.T) {
	for _, name := range []string{"completed", "permission", "queued"} {
		t.Run(name, func(t *testing.T) {
			d := newDaemon(t)
			d.sends(t, "fresh-1")
			var snapshots atomic.Int32
			d.routes.HandleFunc("GET /v1/events", evicted)
			d.routes.HandleFunc("GET /v1/sessions/fresh-1", func(w http.ResponseWriter, r *http.Request) {
				s := session("fresh-1")
				n := snapshots.Add(1)

				if name == "permission" {
					s.Status = api.StatusWaitingPermission
					s.PendingPermissions = []api.PermissionRequest{{ID: "p", ToolName: "write"}}
				}

				if name == "queued" && n == 1 {
					s.Queue = []api.QueueItem{{ID: "queued"}}
				}
				respond(s)(w, r)
			})
			d.routes.HandleFunc("GET /v1/sessions/fresh-1/timeline", func(w http.ResponseWriter, r *http.Request) {
				respond(
					[]api.TimelineEntry{
						{
							ID:        "entry",
							Kind:      api.TimelineKindMessage,
							CreatedAt: time.Now(),
							Message: &api.Message{
								ID:      "answer",
								Role:    api.RoleAssistant,
								Content: []api.Block{{Type: api.BlockText, Text: "restored"}},
							},
						},
					},
				)(
					w,
					r,
				)
			})

			code := exec.ExitOK
			if name == "permission" {
				code = exec.ExitNeedsInput
			}
			got := d.run(t, exec.Options{Prompt: "go", OutputFormat: exec.OutputJSON}, code)

			var result api.ExecResult
			if err := json.Unmarshal([]byte(got), &result); err != nil || result.Text != "restored" {
				t.Fatalf("snapshot: %s, %v", got, err)
			}

			if name == "queued" && snapshots.Load() != 2 {
				t.Fatalf("queued session settled after %d snapshots", snapshots.Load())
			}
		})
	}
}

func review(id, path string) api.Event {
	return api.Event{
		Topic: api.SessionStreamTopic(id),
		Type:  api.EventPlanReviewRequested,
		Payload: api.PlanReviewRequestedEvent{
			SessionID:   id,
			PlanReviews: []api.PlanReviewRequest{{ID: "pr", Path: path}},
		},
	}
}

func TestExecPlanReviewRoutingAndNonInteractiveGuard(t *testing.T) {
	t.Run("child decision", func(t *testing.T) {
		d := newDaemon(t)
		s := session("fresh-1")
		child := session("child")
		child.ParentID = s.ID
		child.Status = api.StatusThinking
		joined := make(chan struct{}, 1)
		d.routes.HandleFunc("POST /v1/events/subscribe", subscription(t, child.ID, joined))
		d.routes.HandleFunc("POST /v1/events/unsubscribe", respond(api.SubscriptionResponse{}))
		sent := d.sends(t, "child")
		d.routes.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
			stream(w, updated(child))

			select {
			case <-joined:
				stream(w, review("child", "plans/sub.md"))
			case <-r.Context().Done():
				return
			}
			<-r.Context().Done()
		})
		c := d.open(t, "")
		c.next(t, string(api.EventSessionUpdated))
		c.next(t, string(api.EventPlanReviewRequested))

		err := json.NewEncoder(c.input).Encode(api.ExecInputFrame{
			Type: api.ExecInputPlanReview,
			PlanReview: &api.PlanReviewDecision{
				RequestID: "pr",
				Approved:  true,
				Mode:      api.ModeAcceptEdits,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		c.finish(t, exec.ExitOK, api.ExecResultCompleted)

		req := receive(t, sent)
		if req.PlanReview == nil || req.PlanReview.RequestID != "pr" || !req.PlanReview.Approved ||
			req.PlanReview.Mode != api.ModeAcceptEdits {
			t.Fatal(req)
		}
	})

	for _, path := range []string{"plans/root.md", "plans/auth.md"} {
		t.Run(path, func(t *testing.T) {
			d := newDaemon(t)
			d.sends(t, "fresh-1")
			d.events(review("fresh-1", path))
			got := d.run(t, exec.Options{Prompt: "go", OutputFormat: exec.OutputJSON}, exec.ExitNeedsInput)

			var res api.ExecResult
			if err := json.Unmarshal(
				[]byte(got),
				&res,
			); err != nil || res.Status != api.ExecResultNeedsInput ||
				!strings.Contains(res.Error, "Review plan: "+path) {
				t.Fatal(got)
			}
		})
	}
}

func TestExecForwardsRepeatPermissionHint(t *testing.T) {
	d := newDaemon(t)
	sent := d.sends(t, "fresh-1")
	d.events(api.Event{
		Topic: api.SessionStreamTopic("fresh-1"),
		Type:  api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{
			SessionID: "fresh-1",
			Permissions: []api.PermissionRequest{
				{
					ID:              "perm-repeat",
					ToolCallID:      "call",
					ToolName:        "bash",
					Target:          "go test ./...",
					GrantPatterns:   []string{"bash(go test *)", "bash(go *)"},
					RepeatInSession: 3,
					SuggestedScope:  api.ScopeSession,
				},
			},
		},
	})
	c := d.open(t, "")

	got := c.next(t, string(api.EventPermissionRequested)).Event.Payload.(api.PermissionRequestedEvent)

	req := got.Permissions[0]
	if req.RepeatInSession != 3 || req.SuggestedScope != api.ScopeSession {
		t.Fatalf("hint not forwarded byte-identically: %+v", req)
	}

	err := json.NewEncoder(c.input).Encode(api.ExecInputFrame{
		Type: api.ExecInputPermission,
		Permission: &api.PermissionDecision{
			RequestID: "perm-repeat",
			Kind:      api.DecisionAllowOnce,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.finish(t, exec.ExitOK, api.ExecResultCompleted)

	decision := receive(t, sent).Decision
	if decision == nil || decision.Kind != api.DecisionAllowOnce || decision.GrantPattern != "" {
		t.Fatalf("exec must forward only the explicit choice, got %+v", decision)
	}
}

func TestExecForwardsPerPartPermissionRequestAndDecision(t *testing.T) {
	d := newDaemon(t)
	sent := d.sends(t, "fresh-1")
	want := api.PermissionRequest{
		ID:         "perm-parts",
		ToolCallID: "call",
		ToolName:   "bash",
		Target:     "go test ./... && git push origin main",
		PerPart:    true,
		Parts: []api.PermissionPart{
			{ID: "p1", Command: "go test ./...", Covered: true},
			{ID: "p2", Command: "git push origin main", GrantPatterns: []string{"bash(git push *)"}},
		},
		GrantPatterns: []string{"bash(git push *)"},
	}
	d.events(api.Event{
		Topic: api.SessionStreamTopic("fresh-1"),
		Type:  api.EventPermissionRequested,
		Payload: api.PermissionRequestedEvent{
			SessionID:   "fresh-1",
			Permissions: []api.PermissionRequest{want},
		},
	})
	c := d.open(t, "")

	got := c.next(t, string(api.EventPermissionRequested)).Event.Payload.(api.PermissionRequestedEvent)
	if len(got.Permissions) != 1 || !reflect.DeepEqual(got.Permissions[0], want) {
		t.Fatalf("parts not forwarded byte-identically: %+v", got.Permissions)
	}

	decision := api.PermissionDecision{
		RequestID: "perm-parts",
		Kind:      api.DecisionAllowOnce,
		Parts: []api.PermissionPartDecision{
			{PartID: "p2", Kind: api.DecisionAllowSession, GrantPattern: "bash(git push *)", Scope: api.ScopeProject},
		},
	}

	err := json.NewEncoder(c.input).Encode(api.ExecInputFrame{
		Type:       api.ExecInputPermission,
		Permission: &decision,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.finish(t, exec.ExitOK, api.ExecResultCompleted)

	forwarded := receive(t, sent).Decision
	if forwarded == nil || !reflect.DeepEqual(*forwarded, decision) {
		t.Fatalf("exec must forward the per-part choices unchanged, got %+v", forwarded)
	}
}

func TestReconcileInteractiveEmitsMissedElicitationsAndSettlement(t *testing.T) {
	t.Run("elicitations", func(t *testing.T) {
		d := newDaemon(t)
		var snapshots, evictions atomic.Int32

		d.routes.HandleFunc("POST /v1/events/subscribe", func(w http.ResponseWriter, r *http.Request) {
			if evictions.Add(1) <= 2 {
				evicted(w, r)
				return
			}

			respond(api.SubscriptionResponse{})(w, r)
		})
		d.routes.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("topic") == api.SessionStreamTopic("fresh-1") && evictions.Add(1) <= 2 {
				evicted(w, r)
				return
			}
			stream(w)
			<-r.Context().Done()
		})
		s := session("fresh-1")
		s.Status = api.StatusWaitingPermission
		s.PendingPermissions = []api.PermissionRequest{{ID: "perm-missed", ToolName: "bash"}}
		child := session("sub-1")
		child.ParentID = s.ID
		child.Status = api.StatusWaitingPlanReview
		child.PendingPlanReviews = []api.PlanReviewRequest{{ID: "pr-missed", Path: "plans/sub.md"}}
		s.Subagents = []api.Session{child}
		d.routes.HandleFunc(
			"GET /v1/sessions/fresh-1",
			func(w http.ResponseWriter, r *http.Request) { snapshots.Add(1); respond(s)(w, r) },
		)
		d.routes.HandleFunc("GET /v1/sessions/fresh-1/timeline", respond([]api.TimelineEntry{}))
		c := d.open(t, "")

		p := c.next(t, string(api.EventPermissionRequested)).Event.Payload.(api.PermissionRequestedEvent)
		if p.SessionID != s.ID || p.Permissions[0].ID != "perm-missed" {
			t.Fatal(p)
		}

		pr := c.next(t, string(api.EventPlanReviewRequested)).Event.Payload.(api.PlanReviewRequestedEvent)
		if pr.SessionID != child.ID || pr.PlanReviews[0].ID != "pr-missed" {
			t.Fatal(pr)
		}
		c.next(t, string(api.EventSessionUpdated))
		c.next(t, string(api.EventSessionUpdated))

		if snapshots.Load() != 2 {
			t.Fatal("expected two snapshots")
		}
		c.finish(t, exec.ExitOK, api.ExecResultCompleted)
	})

	for _, name := range []string{"already seen failure", "unseen interruption"} {
		t.Run(name, func(t *testing.T) {
			d := newDaemon(t)
			d.sends(t, "fresh-1")
			var calls atomic.Int32

			entry := api.TimelineEntry{
				ID:        "terminal",
				Kind:      api.TimelineKindInterrupted,
				CreatedAt: time.Now().Add(time.Hour),
			}

			evictOn := int32(1)
			if name == "already seen failure" {
				evictOn = 2
				entry.Kind = api.TimelineKindTurnCompleted
				entry.TurnCompleted = &api.TurnCompletedRecord{Status: api.TurnStatusFailed}
			}

			d.routes.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n < evictOn {
					stream(
						w,
						api.Event{
							Topic:   api.SessionStreamTopic("fresh-1"),
							Type:    api.EventEntryAdded,
							Payload: api.EntryAddedEvent{SessionID: "fresh-1", Entry: entry},
						},
					)

					return
				}

				if n == evictOn {
					evicted(w, r)
					return
				}

				stream(w)
				<-r.Context().Done()
			})
			d.routes.HandleFunc("GET /v1/sessions/fresh-1/timeline", respond([]api.TimelineEntry{entry}))
			c := d.open(t, "go")
			c.next(t, string(api.EventEntryAdded))
			c.next(t, string(api.EventSessionUpdated))

			if name == "already seen failure" {
				c.next(t, string(api.EventCompleted))
				c.finish(t, exec.ExitOK, api.ExecResultCompleted)
			} else {
				ev := c.next(t, string(api.EventStatusChanged)).Event
				if ev.Payload.(api.StatusChangedEvent).Status != api.StatusIdle {
					t.Fatal(ev)
				}
				c.finish(t, exec.ExitCanceled, api.ExecResultCanceled)
			}
		})
	}
}

func TestTextWriterSeparatesDistinctAssistantMessages(t *testing.T) {
	d := newDaemon(t)
	d.sends(t, "fresh-1")
	d.events(
		chunk("msg-1", "Let me inspect the file."),
		chunk("msg-1", " Reading now."),
		chunk("msg-2", "Found the root cause."),
		completed("fresh-1"),
	)

	got := d.run(t, exec.Options{Prompt: "inspect"}, exec.ExitOK)
	if got != "Let me inspect the file. Reading now.\n\nFound the root cause.\n" {
		t.Fatalf("text: %q", got)
	}
}

func TestJSONLWriterStampsResultFrameType(t *testing.T) {
	d := newDaemon(t)
	d.sends(t, "fresh-1")
	d.events(chunk("msg", "done"), completed("fresh-1"))
	got := frames(t, d.run(t, exec.Options{Prompt: "go", OutputFormat: exec.OutputJSONL}, exec.ExitOK))

	last := got[len(got)-1]
	if last.Type != api.ExecResultType || last.Result.Text != "done" || last.Result.Status != api.ExecResultCompleted {
		t.Fatal(last)
	}
}

func chunkBlocks(id string, blocks ...api.Block) api.Event {
	return api.Event{
		Type:  api.EventChunk,
		Topic: api.SessionStreamTopic("fresh-1"),
		Payload: api.ChunkEvent{
			SessionID: "fresh-1",
			Chunk: api.Chunk{
				ID:      id,
				Content: blocks,
			},
		},
	}
}

func assistantEntry(entryID, msgID string, blocks ...api.Block) api.Event {
	return api.Event{
		Type:  api.EventEntryAdded,
		Topic: api.SessionStreamTopic("fresh-1"),
		Payload: api.EntryAddedEvent{
			SessionID: "fresh-1",
			Entry: api.TimelineEntry{
				ID:        entryID,
				Kind:      api.TimelineKindMessage,
				CreatedAt: time.Now(),
				Message: &api.Message{
					ID:      msgID,
					Role:    api.RoleAssistant,
					Content: blocks,
				},
			},
		},
	}
}

func TestAssistantAudioTranscript(t *testing.T) {
	d := newDaemon(t)
	d.sends(t, "fresh-1")
	audio := func(text string) api.Block {
		return api.Block{
			Type:  api.BlockAudio,
			Media: &api.Media{ID: "voice", Transcript: text},
		}
	}

	d.events(
		chunkBlocks("a", audio("he")),
		chunkBlocks("a", audio("llo")),
		chunk("a", "hello"),
		assistantEntry("1", "a", audio("hello world")),
		assistantEntry("2", "b", audio("again"), api.Block{Type: api.BlockText, Text: "again"}),
		chunkBlocks("c", api.Block{Type: api.BlockText, Text: "end"}, audio("end")),
		assistantEntry("3", "c", audio("end")),
		completed("fresh-1"),
	)

	got := d.run(t, exec.Options{Prompt: "talk", OutputFormat: exec.OutputText}, exec.ExitOK)
	if got != "hello world\n\nagain\n\nend\n" {
		t.Fatalf("unexpected transcript: %q", got)
	}
}

func TestGeneratedImagesAreAnnouncedOnStderr(t *testing.T) {
	generated := api.Block{
		Type: api.BlockImage,
		Media: &api.Media{
			SHA256:      "3f9a",
			MIMEType:    "image/png",
			ByteSize:    2048,
			DisplayName: "logo.png",
			Source:      api.MediaSourceGenerated,
			Path:        "/store/media/3f9a",
		},
	}
	viewed := api.Block{
		Type:  api.BlockImage,
		Media: &api.Media{SHA256: "b7d2", MIMEType: "image/png", DisplayName: "ui.png"},
	}
	text := api.Block{Type: api.BlockText, Text: "done"}
	want := "tasksmith exec: Image generated (2 KB, PNG) · Saved to /store/media/3f9a\n"

	t.Run("text announces each saved image once", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(
			chunkBlocks("a", generated, viewed),
			assistantEntry("1", "a", generated, viewed, text),
			completed("fresh-1"),
		)

		stdout, stderr := d.runCapture(t, exec.Options{Prompt: "draw", OutputFormat: exec.OutputText}, exec.ExitOK)
		if stderr != want {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}

		if strings.Contains(stdout, "Image generated") {
			t.Errorf("stdout carries the announcement: %q", stdout)
		}
	})

	t.Run("json leaves stderr alone", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(chunkBlocks("a", generated), assistantEntry("1", "a", generated, text), completed("fresh-1"))

		stdout, stderr := d.runCapture(t, exec.Options{Prompt: "draw", OutputFormat: exec.OutputJSON}, exec.ExitOK)
		if stderr != "" {
			t.Errorf("stderr = %q, want none", stderr)
		}

		hasSource := strings.Contains(stdout, `"source":"generated"`)

		hasPath := strings.Contains(stdout, `"path":"/store/media/3f9a"`)
		if !hasSource || !hasPath {
			t.Errorf("result lacks the saved image descriptor: %s", stdout)
		}
	})
}

func TestAssistantMediaOutput(t *testing.T) {
	blocks := []api.Block{
		{
			Type:  api.BlockAudio,
			Media: &api.Media{ID: "voice", Transcript: "hello"},
		},
		{
			Type: api.BlockVideo,
			Media: &api.Media{
				MIMEType: "video/mp4",
				Thought:  true,
				FileID:   "clip",
				URL:      "https://example.org/first",
			},
		},
	}

	for _, format := range []exec.OutputFormat{exec.OutputJSON, exec.OutputJSONL} {
		t.Run(string(format), func(t *testing.T) {
			d := newDaemon(t)
			d.sends(t, "fresh-1")
			event := chunkBlocks("a", blocks...)
			d.events(event, assistantEntry("1", "a", blocks...), completed("fresh-1"))

			got := d.run(t, exec.Options{Prompt: "talk", OutputFormat: format}, exec.ExitOK)
			if format == exec.OutputJSONL {
				var want bytes.Buffer
				if err := api.WriteEvent(&want, event); err != nil {
					t.Fatal(err)
				}

				if !strings.Contains(got, want.String()) {
					t.Fatalf("missing unchanged event %s in %s", want.String(), got)
				}
			}

			lines := strings.Split(strings.TrimSpace(got), "\n")

			var res api.ExecResult
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &res); err != nil {
				t.Fatal(err)
			}

			if res.Text != "hello" || !reflect.DeepEqual(res.Media, blocks) {
				t.Fatalf("unexpected media: %s", got)
			}
		})
	}
}

func TestTextWriterCitationsFooter(t *testing.T) {
	t.Run("live streaming with deduplicated citations", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(
			chunk("msg-1", "See the docs."),
			chunkBlocks("msg-1", api.Block{
				Type: api.BlockText,
				Annotations: []api.Annotation{
					{Type: api.AnnotationCitation, URL: "https://go.dev"},
				},
			}),
			assistantEntry("e-1", "msg-1", api.Block{
				Type: api.BlockText,
				Text: "See the docs.",
				Annotations: []api.Annotation{
					{Type: api.AnnotationCitation, URL: "https://go.dev"},
					{Type: api.AnnotationCitation, URL: "https://go.dev", Title: "Go"},
				},
			}),
			chunk("msg-2", "And packages."),
			chunkBlocks("msg-2", api.Block{
				Type: api.BlockText,
				Annotations: []api.Annotation{
					{Type: api.AnnotationCitation, URL: "https://pkg.go.dev", Title: "https://pkg.go.dev"},
				},
			}),
			assistantEntry("e-2", "msg-2", api.Block{
				Type: api.BlockText,
				Text: "And packages.",
				Annotations: []api.Annotation{
					{Type: api.AnnotationCitation, URL: "https://pkg.go.dev", Title: "https://pkg.go.dev"},
				},
			}),
			completed("fresh-1"),
		)

		got := d.run(t, exec.Options{Prompt: "docs", OutputFormat: exec.OutputText}, exec.ExitOK)
		want := "See the docs.\n\nAnd packages.\n\nSources:\n[1] Go - https://go.dev\n[2] https://pkg.go.dev\n"

		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("buffered entry without chunks prints citations footer", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(
			assistantEntry("e-1", "msg-1", api.Block{
				Type: api.BlockText,
				Text: "Buffered answer.",
				Annotations: []api.Annotation{
					{Type: api.AnnotationCitation, URL: "https://example.com/spec", Title: "Spec"},
					{Type: api.AnnotationCitation, URL: "https://example.org"},
				},
			}),
			completed("fresh-1"),
		)

		got := d.run(t, exec.Options{Prompt: "spec", OutputFormat: exec.OutputText}, exec.ExitOK)
		want := "Buffered answer.\n\nSources:\n[1] Spec - https://example.com/spec\n[2] https://example.org\n"

		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("citations without text omit leading blank line", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(
			chunkBlocks("msg-1", api.Block{
				Type: api.BlockText,
				Annotations: []api.Annotation{
					{Type: api.AnnotationCitation, URL: "https://go.dev", Title: "Go"},
				},
			}),
			completed("fresh-1"),
		)

		got := d.run(t, exec.Options{Prompt: "cite", OutputFormat: exec.OutputText}, exec.ExitOK)
		want := "Sources:\n[1] Go - https://go.dev\n"

		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("no citations prints no sources footer", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(
			chunk("msg-1", "Plain reply."),
			assistantEntry("e-1", "msg-1", api.Block{Type: api.BlockText, Text: "Plain reply."}),
			completed("fresh-1"),
		)

		got := d.run(t, exec.Options{Prompt: "plain", OutputFormat: exec.OutputText}, exec.ExitOK)
		if got != "Plain reply.\n" {
			t.Fatalf("got %q, want %q", got, "Plain reply.\n")
		}
	})
}

func TestJSONOutputAnnotations(t *testing.T) {
	t.Run("carries citations with span and title", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")

		wantAnns := []api.Annotation{
			{
				Type:  api.AnnotationCitation,
				URL:   "https://go.dev/doc",
				Title: "Go Documentation",
				Span:  &api.CitationSpan{StartByte: 4, EndByte: 12},
			},
		}

		d.events(
			chunk("msg-1", "See Go docs."),
			assistantEntry("e-1", "msg-1", api.Block{
				Type:        api.BlockText,
				Text:        "See Go docs.",
				Annotations: wantAnns,
			}),
			completed("fresh-1"),
		)

		got := d.run(t, exec.Options{Prompt: "docs", OutputFormat: exec.OutputJSON}, exec.ExitOK)

		var res api.ExecResult
		if err := json.Unmarshal([]byte(got), &res); err != nil {
			t.Fatalf("unmarshal result: %v (%s)", err, got)
		}

		if res.Text != "See Go docs." || !reflect.DeepEqual(res.Annotations, wantAnns) {
			t.Fatalf("result = %+v, want annotations %+v", res, wantAnns)
		}
	})

	t.Run("canceled unconfirmed turn preserves text annotation chunks", func(t *testing.T) {
		d := newDaemon(t)
		sent := d.sends(t, "fresh-1")
		canceled := make(chan struct{}, 1)
		d.routes.HandleFunc("POST /v1/sessions/fresh-1/cancel", func(w http.ResponseWriter, r *http.Request) {
			select {
			case canceled <- struct{}{}:
			default:
			}
			respond(struct{}{})(w, r)
		})

		wantAnns := []api.Annotation{
			{
				Type:  api.AnnotationCitation,
				URL:   "https://go.dev",
				Title: "Go",
				Span:  &api.CitationSpan{StartByte: 0, EndByte: 7},
			},
		}

		d.routes.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
			stream(
				w,
				chunk("msg-1", "Partial"),
				chunkBlocks("msg-1", api.Block{
					Type:        api.BlockText,
					Annotations: wantAnns,
				}),
			)

			select {
			case <-canceled:
				stream(w, api.Event{
					Type:    api.EventStatusChanged,
					Topic:   api.SessionStreamTopic("fresh-1"),
					Payload: api.StatusChangedEvent{SessionID: "fresh-1", Status: api.StatusIdle},
				})
			case <-r.Context().Done():
				return
			}
			<-r.Context().Done()
		})

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		in, inWriter := io.Pipe()
		var out, diag bytes.Buffer
		done := make(chan error, 1)

		go func() {
			done <- exec.Run(ctx, exec.Options{
				Socket:       d.socket,
				Workspace:    ".",
				InputFormat:  exec.InputJSONL,
				OutputFormat: exec.OutputJSON,
				Stdin:        in,
				Stdout:       &out,
				Stderr:       &diag,
			})
		}()

		if err := json.NewEncoder(inWriter).Encode(api.ExecInputFrame{
			Type:    api.ExecInputSend,
			Content: "go",
		}); err != nil {
			t.Fatal(err)
		}

		select {
		case <-sent:
		case <-ctx.Done():
			t.Fatal("timed out waiting for send")
		}

		if err := json.NewEncoder(inWriter).Encode(api.ExecInputFrame{Type: api.ExecInputCancel}); err != nil {
			t.Fatal(err)
		}

		if err := json.NewEncoder(inWriter).Encode(api.ExecInputFrame{Type: api.ExecInputClose}); err != nil {
			t.Fatal(err)
		}
		_ = inWriter.Close()

		err := <-done
		if exec.ExitCode(err) != exec.ExitCanceled {
			t.Fatalf("Run returned %v, want ExitCanceled; stdout=%s stderr=%s", err, &out, &diag)
		}

		var res api.ExecResult
		if err := json.Unmarshal(out.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal result: %v (%s)", err, out.String())
		}

		if res.Status != api.ExecResultCanceled ||
			res.Text != "Partial" ||
			!reflect.DeepEqual(res.Annotations, wantAnns) {
			t.Fatalf("result = %+v, want text=%q annotations=%+v", res, "Partial", wantAnns)
		}
	})

	t.Run("omits annotations field when none exist", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		d.events(
			chunk("msg-1", "No citations."),
			assistantEntry("e-1", "msg-1", api.Block{Type: api.BlockText, Text: "No citations."}),
			completed("fresh-1"),
		)

		got := d.run(t, exec.Options{Prompt: "plain", OutputFormat: exec.OutputJSON}, exec.ExitOK)

		var raw map[string]any
		if err := json.Unmarshal([]byte(got), &raw); err != nil {
			t.Fatalf("unmarshal raw json: %v (%s)", err, got)
		}

		if _, exists := raw["annotations"]; exists {
			t.Fatalf("expected annotations to be omitted, got %s", got)
		}
	})
}

func TestJSONLOutputPreservesBlockAnnotations(t *testing.T) {
	d := newDaemon(t)
	d.sends(t, "fresh-1")

	chunkAnns := []api.Annotation{
		{
			Type:  api.AnnotationCitation,
			URL:   "https://go.dev",
			Title: "Go",
			Span:  &api.CitationSpan{StartByte: 0, EndByte: 4},
		},
	}
	entryAnns := []api.Annotation{
		{
			Type:  api.AnnotationCitation,
			URL:   "https://go.dev",
			Title: "Go",
			Span:  &api.CitationSpan{StartByte: 0, EndByte: 4},
		},
		{
			Type:  api.AnnotationCitation,
			URL:   "https://pkg.go.dev",
			Title: "Go Packages",
		},
	}

	chunkEv := chunkBlocks("msg-1", api.Block{
		Type:        api.BlockText,
		Text:        "Docs",
		Annotations: chunkAnns,
	})
	entryEv := assistantEntry("e-1", "msg-1", api.Block{
		Type:        api.BlockText,
		Text:        "Docs and packages.",
		Annotations: entryAnns,
	})

	d.events(chunkEv, entryEv, completed("fresh-1"))

	got := d.run(t, exec.Options{Prompt: "docs", OutputFormat: exec.OutputJSONL}, exec.ExitOK)

	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 5 {
		t.Fatalf("lines (%d): %s", len(lines), got)
	}

	wantChunkJSON, err := json.Marshal(chunkEv)
	if err != nil {
		t.Fatal(err)
	}

	wantEntryJSON, err := json.Marshal(entryEv)
	if err != nil {
		t.Fatal(err)
	}

	if lines[1] != string(wantChunkJSON) {
		t.Fatalf("chunk frame mismatch:\n got: %s\nwant: %s", lines[1], wantChunkJSON)
	}

	if lines[2] != string(wantEntryJSON) {
		t.Fatalf("entry_added frame mismatch:\n got: %s\nwant: %s", lines[2], wantEntryJSON)
	}

	parsed := frames(t, got)
	res := parsed[len(parsed)-1].Result

	if res == nil || !reflect.DeepEqual(res.Annotations, entryAnns) {
		t.Fatalf("result annotations = %+v, want %+v", res, entryAnns)
	}
}

func TestExecUsageQuotasAndErrors(t *testing.T) {
	t.Run("/usage quotas prints healthy and failed providers", func(t *testing.T) {
		d := newDaemon(t)
		d.routes.HandleFunc("GET /v1/quotas", respond(api.QuotaSnapshotResponse{
			Providers: []api.ProviderQuotaSnapshot{
				{
					Provider: "antigravity",
					Account:  "dev@example.com",
					Error: &api.QuotaError{
						Kind:    api.QuotaErrorAuth,
						Message: `Provider "antigravity" requires sign-in.`,
						Action:  api.QuotaActionSignIn,
					},
				},
				{
					Provider: "copilot",
					Buckets: map[string]api.QuotaBucket{
						"chat": {ID: "chat", RemainingFraction: 0.72},
					},
				},
			},
		}))

		got := d.run(t, exec.Options{Prompt: "/usage quotas"}, exec.ExitOK)
		wantAuth := `antigravity (dev@example.com): quota unavailable ` +
			`(Provider "antigravity" requires sign-in — Run ` + "`tasksmith auth login antigravity`" + `)`

		for _, want := range []string{
			wantAuth,
			"copilot: chat 72%",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in:\n%s", want, got)
			}
		}

		if strings.Contains(got, "/login") {
			t.Errorf("headless exec /usage quotas must never suggest /login:\n%s", got)
		}
	})

	t.Run("/usage on quota-billed session includes quota error diagnostic", func(t *testing.T) {
		d := newDaemon(t)
		d.routes.HandleFunc("POST /v1/sessions", respond(api.Session{
			ID:     "fresh-1",
			Status: api.StatusIdle,
			Model: &api.Model{
				ID:          "antigravity/gemini-pro",
				Provider:    "antigravity",
				QuotaBilled: true,
			},
		}))
		d.routes.HandleFunc("GET /v1/quotas", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(api.Error{
				Kind:    api.ErrKindUnavailable,
				Code:    api.ErrCodeQuotaUnavailable,
				Message: "Quota request timed out.",
				Details: map[string]any{
					"quota_error_kind":   string(api.QuotaErrorNetwork),
					"quota_error_action": string(api.QuotaActionRetry),
				},
			})
		})

		got := d.run(t, exec.Options{Prompt: "/usage"}, exec.ExitOK)
		want := "quota unavailable (Quota request timed out — Check your network connection and retry)"

		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	})

	t.Run("quota_updated error warns in text mode and streams in jsonl mode", func(t *testing.T) {
		d := newDaemon(t)
		d.sends(t, "fresh-1")
		qErrEv := api.Event{
			Type:  api.EventQuotaUpdated,
			Topic: api.SessionStreamTopic("fresh-1"),
			Payload: api.QuotaUpdatedEvent{
				SessionID: "fresh-1",
				Quota:     api.ModelQuota{Model: "pool/a", Provider: "pool"},
				Error: &api.QuotaError{
					Kind:    api.QuotaErrorAuth,
					Message: `Authentication for provider "pool" has expired.`,
					Action:  api.QuotaActionSignIn,
				},
			},
		}
		d.events(qErrEv, completed("fresh-1"))

		var out, diag bytes.Buffer

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		err := exec.Run(ctx, exec.Options{
			Socket:       d.socket,
			Workspace:    ".",
			Prompt:       "hi",
			OutputFormat: exec.OutputText,
			Stdout:       &out,
			Stderr:       &diag,
			Stdin:        strings.NewReader(""),
		})
		if err != nil {
			t.Fatalf("Run text: %v", err)
		}

		wantDiag := `quota unavailable for pool/a: Authentication for provider "pool" has expired — ` +
			"Run `tasksmith auth login pool`"
		if !strings.Contains(diag.String(), wantDiag) {
			t.Fatalf("expected stderr quota diagnostic in text mode, got: %q", diag.String())
		}

		if strings.Contains(diag.String(), "/login") {
			t.Fatalf("headless exec stderr must never suggest /login, got: %q", diag.String())
		}

		d2 := newDaemon(t)
		d2.sends(t, "fresh-1")
		d2.events(qErrEv, completed("fresh-1"))
		jsonlOut := d2.run(t, exec.Options{Prompt: "hi", OutputFormat: exec.OutputJSONL}, exec.ExitOK)

		if !strings.Contains(jsonlOut, `"type":"quota_updated"`) ||
			!strings.Contains(jsonlOut, `"kind":"auth"`) ||
			!strings.Contains(jsonlOut, `"action":"sign_in"`) {
			t.Fatalf("expected quota_updated error payload in jsonl output:\n%s", jsonlOut)
		}
	})
}
