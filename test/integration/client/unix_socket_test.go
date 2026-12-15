package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestClientAllMethodsOverUnixSocket(t *testing.T) {
	sockPath := testutil.ShortSocketPath(t, "test.sock")

	ln, err := sys.ListenIPC(t.Context(), sockPath)
	if err != nil {
		t.Fatalf("ListenIPC: %v", err)
	}

	t.Cleanup(func() {
		_ = ln.Close()
		_ = sys.CleanupIPC(sockPath)
	})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.HealthResponse{PID: 42, Workspaces: []string{"/ws"}})
	})
	mux.HandleFunc("POST /v1/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /v1/workspace", func(w http.ResponseWriter, r *http.Request) {
		cwd := r.Header.Get(api.HeaderCWD)
		if cwd != "/ws" {
			http.Error(w, "missing or bad HeaderCWD", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.Workspace{
			Name:         "test-ws",
			RootDir:      "/ws",
			CWD:          cwd,
			DefaultAgent: "developer",
			DefaultModel: &api.Model{ID: "ollama/qwen3.8"},
		})
	})
	mux.HandleFunc("POST /v1/workspace/reload", func(w http.ResponseWriter, r *http.Request) {
		cwd := r.Header.Get(api.HeaderCWD)
		if cwd != "/ws" {
			http.Error(w, "missing or bad HeaderCWD", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).
			Encode([]api.Agent{{Name: "developer", Thinking: &api.ThinkingSetting{Type: "effort", Effort: "high"}}})
	})
	mux.HandleFunc("GET /v1/agents/{name}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}

		if r.PathValue("name") == "missing" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Error{Code: "not_found", Message: "agent not found"})

			return
		}
		_ = json.NewEncoder(w).
			Encode(api.Agent{Name: r.PathValue("name"), Thinking: &api.ThinkingSetting{Type: "effort", Effort: "high"}})
	})
	mux.HandleFunc("GET /v1/workspace/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		q := r.URL.Query().Get("q")
		_ = json.NewEncoder(w).Encode([]api.WorkspaceFile{
			{Path: "main.go", Name: "main.go", IsDir: false, Allowed: true, Recent: q == "recent"},
		})
	})
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]api.Model{{ID: "ollama/qwen3.8", Name: "qwen3.8"}})
	})
	mux.HandleFunc("GET /v1/models/{id...}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}

		id := r.PathValue("id")
		if id == "missing" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Error{Code: "not_found", Message: "model not found"})

			return
		}
		_ = json.NewEncoder(w).Encode(api.Model{ID: id, Name: id, Label: "Test Model"})
	})

	mux.HandleFunc("GET /v1/permissions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PermissionsResponse{
			Project: api.Permissions{Allow: []string{"bash(go *)"}},
			Global:  api.Permissions{Deny: []string{"bash(rm *)"}},
		})
	})
	mux.HandleFunc("POST /v1/permissions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		var req api.PermissionRuleRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(api.PermissionsResponse{
			Project: api.Permissions{Allow: []string{req.Rule}},
		})
	})
	mux.HandleFunc("DELETE /v1/permissions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		var req api.PermissionRuleRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(api.PermissionsResponse{
			Project: api.Permissions{},
		})
	})
	mux.HandleFunc("GET /v1/sandbox", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxResponse{
			Global:    api.SandboxSettings{Mode: api.SandboxNative},
			Project:   api.SandboxSettings{},
			Effective: api.SandboxSettings{Mode: api.SandboxNative},
			Availability: api.SandboxAvailability{
				Available: true,
				Backend:   "seatbelt",
			},
			ResolvedPaths: api.SandboxResolvedPaths{WorkDir: "/ws"},
		})
	})
	mux.HandleFunc("PUT /v1/sandbox", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}

		var req api.UpdateSandboxRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}

		if req.Scope != api.ScopeProject && req.Scope != api.ScopeGlobal {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.Error{Code: "bad_request", Message: "unsupported scope"})

			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxResponse{
			Project:      req.Settings,
			Effective:    req.Settings,
			Availability: api.SandboxAvailability{Available: true, Backend: "seatbelt"},
		})
	})

	mux.HandleFunc("POST /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(api.Session{ID: "s1", Title: "Test", Status: api.StatusIdle})
	})
	mux.HandleFunc("GET /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]api.Session{{ID: "s1", Title: "Test", Status: api.StatusIdle}})
	})
	mux.HandleFunc("GET /v1/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}

		if r.PathValue("id") == "missing" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Error{Code: "not_found", Message: "missing session"})

			return
		}

		if r.PathValue("id") == "plain-err" {
			http.Error(w, "raw error text", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(api.Session{ID: r.PathValue("id"), Status: api.StatusIdle})
	})
	mux.HandleFunc("PATCH /v1/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != "/ws" {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		var req api.UpdateSessionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(api.Session{
			ID:     r.PathValue("id"),
			Title:  req.Title,
			Config: req.Config,
			Status: api.StatusIdle,
		})
	})
	mux.HandleFunc("DELETE /v1/sessions/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/sessions/{id}/timeline", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.TimelineEntry{{ID: "t1", Kind: api.TimelineKindMessage}})
	})
	mux.HandleFunc("POST /v1/sessions/{id}/send", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /v1/sessions/{id}/cancel", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v1/sessions/{id}/changes", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]api.FileChange{{ID: "c1", Path: "a.go"}})
	})
	mux.HandleFunc("GET /v1/sessions/{id}/diff", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.DiffResponse{Path: "a.go", EntryID: "c1", Diff: "--- a/a.go\n+++ b/a.go\n"})
	})
	mux.HandleFunc("POST /v1/sessions/{id}/revert", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v1/sessions/{id}/tasks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.TasksResponse{Tasks: []api.Task{{ID: "t-1", Command: "sleep 1"}}})
	})
	mux.HandleFunc("POST /v1/sessions/{id}/tasks/{task_id}/kill", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v1/sessions/{id}/tasks/{task_id}/output", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprint(w, "chunk1\nchunk2\n")
	})
	mux.HandleFunc("POST /v1/events/subscribe", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderSubscriberID) == "" {
			http.Error(w, "missing subscriber", http.StatusBadRequest)
			return
		}
		var req api.SubscriptionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(api.SubscriptionResponse{Topics: req.Topics})
	})
	mux.HandleFunc("POST /v1/events/unsubscribe", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderSubscriberID) == "" {
			http.Error(w, "missing subscriber", http.StatusBadRequest)
			return
		}
		var req api.SubscriptionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(api.SubscriptionResponse{Topics: req.Topics})
	})
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) == "bad" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.Error{Code: "bad_request", Message: "bad workspace"})

			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set(api.HeaderSubscriberID, "sub-1")
		_, _ = fmt.Fprint(
			w,
			": connected\n\ndata: {\"type\":\"completed\",\"topic\":\"sessions.s1.stream\","+
				"\"payload\":{\"session_id\":\"s1\"}}\n\n",
		)
	})

	srv := &http.Server{Handler: mux}
	go func() {
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
	})

	c, err := client.New(sockPath, client.WithCWD("/ws"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	if h, err := c.Health(ctx); err != nil || h.PID != 42 {
		t.Errorf("Health = (%+v, %v)", h, err)
	}

	if err := c.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown: %v", err)
	}

	ws, err := c.GetWorkspace(ctx)
	if err != nil || ws.Name != "test-ws" || ws.CWD != "/ws" {
		t.Errorf("GetWorkspace = (%+v, %v)", ws, err)
	}

	if err := c.ReloadWorkspace(ctx); err != nil {
		t.Errorf("ReloadWorkspace: %v", err)
	}

	agents, err := c.ListAgents(ctx)
	if err != nil || len(agents) != 1 || agents[0].Name != "developer" {
		t.Errorf("ListAgents = (%+v, %v)", agents, err)
	}

	ag, err := c.GetAgent(ctx, "developer")
	if err != nil || ag.Name != "developer" {
		t.Errorf("GetAgent = (%+v, %v)", ag, err)
	}

	models, err := c.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ID != "ollama/qwen3.8" {
		t.Errorf("ListModels = (%+v, %v)", models, err)
	}

	// Test GetModel with slash ID
	mdl, err := c.GetModel(ctx, "ollama/qwen3.8")
	if err != nil || mdl.ID != "ollama/qwen3.8" {
		t.Errorf("GetModel qualified = (%+v, %v)", mdl, err)
	}

	// Test GetModel with bare ID
	mdlBare, err := c.GetModel(ctx, "qwen3.8")
	if err != nil || mdlBare.ID != "qwen3.8" {
		t.Errorf("GetModel bare = (%+v, %v)", mdlBare, err)
	}

	perms, err := c.Permissions(ctx)
	if err != nil || len(perms.Project.Allow) != 1 || perms.Project.Allow[0] != "bash(go *)" {
		t.Errorf("Permissions = (%+v, %v)", perms, err)
	}

	files, err := c.ListWorkspaceFiles(ctx, api.ListFilesRequest{Query: "recent", Limit: 10})
	if err != nil || len(files) != 1 || files[0].Path != "main.go" || !files[0].Recent {
		t.Errorf("ListWorkspaceFiles = (%+v, %v)", files, err)
	}

	addResp, err := c.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeProject,
		Effect: api.EffectAllow,
		Rule:   "bash(git *)",
	})
	if err != nil || len(addResp.Project.Allow) != 1 || addResp.Project.Allow[0] != "bash(git *)" {
		t.Errorf("AddPermissionRule = (%+v, %v)", addResp, err)
	}

	delResp, err := c.RemovePermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeProject,
		Effect: api.EffectAllow,
		Rule:   "bash(git *)",
	})
	if err != nil || len(delResp.Project.Allow) != 0 {
		t.Errorf("RemovePermissionRule = (%+v, %v)", delResp, err)
	}

	sbx, err := c.GetSandbox(ctx)
	if err != nil || sbx.Effective.Mode != api.SandboxNative || !sbx.Availability.Available ||
		sbx.Availability.Backend != "seatbelt" {
		t.Errorf("GetSandbox = (%+v, %v)", sbx, err)
	}

	updResp, err := c.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeProject,
		Settings: api.SandboxSettings{Mode: api.SandboxLocal},
	})
	if err != nil || updResp.Project.Mode != api.SandboxLocal || updResp.Effective.Mode != api.SandboxLocal {
		t.Errorf("UpdateSandbox = (%+v, %v)", updResp, err)
	}

	if _, err := c.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope: "unknown-scope",
	}); err == nil {
		t.Errorf("UpdateSandbox invalid scope expected error, got nil")
	} else {
		var sbxAPIErr *api.Error
		if !errors.As(err, &sbxAPIErr) || sbxAPIErr.Kind != api.ErrKindInvalid {
			t.Errorf("UpdateSandbox invalid scope error = %v, want 400 APIError", err)
		}
	}

	if s, err := c.CreateSession(ctx, api.CreateSessionRequest{Title: "Test"}); err != nil || s.ID != "s1" {
		t.Errorf("CreateSession = (%+v, %v)", s, err)
	}

	if list, err := c.ListSessions(ctx); err != nil || len(list) != 1 {
		t.Errorf("ListSessions = (%+v, %v)", list, err)
	}

	if s, err := c.GetSession(ctx, "s1"); err != nil || s.ID != "s1" {
		t.Errorf("GetSession = (%+v, %v)", s, err)
	}

	if up, err := c.UpdateSession(
		ctx,
		"s1",
		api.UpdateSessionRequest{Title: "Updated", Config: api.SessionConfig{Model: "gpt-5"}},
	); err != nil || up.Title != "Updated" ||
		up.Config.Model != "gpt-5" {
		t.Errorf("UpdateSession = (%+v, %v)", up, err)
	}

	var apiErr *api.Error
	if _, err := c.GetSession(
		ctx,
		"missing",
	); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindNotFound ||
		apiErr.Code != "not_found" {
		t.Errorf("GetSession missing error = %v", err)
	}

	if _, err := c.GetSession(
		ctx,
		"plain-err",
	); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindUnavailable ||
		apiErr.Message != "raw error text" {
		t.Errorf("GetSession plain-err error = %v", err)
	}

	if err := c.DeleteSession(ctx, "s1"); err != nil {
		t.Errorf("DeleteSession: %v", err)
	}

	if entries, err := c.Timeline(ctx, "s1"); err != nil || len(entries) != 1 {
		t.Errorf("Timeline = (%+v, %v)", entries, err)
	}

	if err := c.Send(ctx, "s1", api.SendRequest{Content: "hi"}); err != nil {
		t.Errorf("Send: %v", err)
	}

	if err := c.Cancel(ctx, "s1"); err != nil {
		t.Errorf("Cancel: %v", err)
	}

	if ch, err := c.Changes(ctx, "s1"); err != nil || len(ch) != 1 {
		t.Errorf("Changes = (%+v, %v)", ch, err)
	}

	if diff, err := c.DiffChange(ctx, "s1", "a.go", "c1"); err != nil || !strings.Contains(diff, "+++ b/a.go") {
		t.Errorf("DiffChange = (%q, %v)", diff, err)
	}

	if err := c.Revert(ctx, "s1", api.RevertRequest{Path: "a.go"}); err != nil {
		t.Errorf("Revert: %v", err)
	}

	if tasks, err := c.Tasks(ctx, "s1"); err != nil || len(tasks) != 1 || tasks[0].ID != "t-1" {
		t.Errorf("Tasks = (%+v, %v)", tasks, err)
	}

	if err := c.KillTask(ctx, "s1", "t-1"); err != nil {
		t.Errorf("KillTask: %v", err)
	}
	var outputChunks []string

	for chunk, err := range c.StreamTaskOutput(ctx, "s1", "t-1") {
		if err != nil {
			t.Fatalf("StreamTaskOutput err: %v", err)
		}
		outputChunks = append(outputChunks, chunk)
	}

	if strings.Join(outputChunks, "") != "chunk1\nchunk2\n" {
		t.Errorf("StreamTaskOutput got %q, want 'chunk1\nchunk2\n'", strings.Join(outputChunks, ""))
	}

	if subResp, err := c.Subscribe(ctx, "sub-1", "", "topic1", "topic2"); err != nil || len(subResp.Topics) != 2 {
		t.Errorf("Subscribe = (%+v, %v)", subResp, err)
	}

	if unsubResp, err := c.Unsubscribe(ctx, "sub-1", "topic1"); err != nil || len(unsubResp.Topics) != 1 {
		t.Errorf("Unsubscribe = (%+v, %v)", unsubResp, err)
	}

	var count int

	for ev, err := range c.Events(ctx, "", "", "sessions.s1.stream") {
		if err != nil {
			t.Fatalf("Events error: %v", err)
		}

		if ev.Type == api.EventCompleted {
			count++
		}
	}

	if count != 1 {
		t.Errorf("Events received %d events, want 1", count)
	}

	readyCalls := 0
	var receivedSubID string

	for _, err := range c.EventsWithReady(ctx, "", "", func(subID string) {
		readyCalls++
		receivedSubID = subID
	}, "sessions.s1.stream") {
		if err != nil || readyCalls != 1 {
			t.Fatalf("EventsWithReady: err=%v, ready calls=%d; want nil, 1", err, readyCalls)
		}
	}

	if readyCalls != 1 || receivedSubID != "sub-1" {
		t.Errorf("ready calls = %d, receivedSubID = %q, want 1, sub-1", readyCalls, receivedSubID)
	}

	badC := c.WithCWD("bad")

	var subErr error
	for _, err := range badC.EventsWithReady(ctx, "", "", func(string) {
		t.Error("ready called for unsuccessful subscription")
	}, "sessions.s1.stream") {
		subErr = err
	}

	if !errors.As(subErr, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("Events bad workspace error = %v, want 400 APIError", subErr)
	}
}

func TestSharedSSEMultiplexer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sockPath := testutil.ShortSocketPath(t, "test.sock")

	ln, err := sys.ListenIPC(ctx, sockPath)
	if err != nil {
		t.Fatalf("ListenIPC: %v", err)
	}

	var (
		mu           sync.Mutex
		subCalls     []string
		unsubCalls   []string
		eventsConns  int
		eventCh      = make(chan string, 10)
		streamClosed = make(chan struct{})
	)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		eventsConns++
		mu.Unlock()

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", 500)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set(api.HeaderSubscriberID, "sub-multiplex")
		w.WriteHeader(http.StatusOK)

		connEv := api.Event{
			Type: api.EventConnected,
			Payload: api.ConnectedEvent{
				SubscriberID: "sub-multiplex",
				Topics:       r.URL.Query()["topic"],
			},
		}

		defer close(streamClosed)

		data, err := json.Marshal(connEv)
		if err != nil {
			t.Errorf("marshal connected event: %v", err)
			return
		}

		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", connEv.Type, data); err != nil {
			t.Errorf("write connected event: %v", err)
			return
		}
		flusher.Flush()

		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-eventCh:
				if _, err := fmt.Fprint(w, msg); err != nil {
					t.Errorf("write event: %v", err)
					return
				}
				flusher.Flush()
			}
		}
	})

	mux.HandleFunc("POST /v1/events/subscribe", func(w http.ResponseWriter, r *http.Request) {
		var req api.SubscriptionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		subCalls = append(subCalls, req.Topics...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(api.SubscriptionResponse{Topics: req.Topics})
	})

	mux.HandleFunc("POST /v1/events/unsubscribe", func(w http.ResponseWriter, r *http.Request) {
		var req api.SubscriptionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		unsubCalls = append(unsubCalls, req.Topics...)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(api.SubscriptionResponse{Topics: req.Topics})
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close SSE server: %v", err)
		}

		_ = sys.CleanupIPC(sockPath)
	})

	cli, err := client.New(sockPath, client.WithCWD("/test"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	w1Ctx, w1Cancel := context.WithCancel(ctx)
	defer w1Cancel()

	w1Events := make(chan api.Event, 10)

	go func() {
		for ev, err := range cli.Watch(w1Ctx, "", "topic.one") {
			if err != nil {
				return
			}
			w1Events <- ev
		}
	}()

	for range 100 {
		mu.Lock()
		conns := eventsConns
		mu.Unlock()

		if conns == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	if eventsConns != 1 {
		t.Errorf("eventsConns = %d, want 1", eventsConns)
	}
	mu.Unlock()

	// Now start watcher 2 on derived client (WithCWD) for topic.two
	derivedCli := cli.WithCWD("/derived")
	w2Ctx, w2Cancel := context.WithCancel(ctx)

	w2Events := make(chan api.Event, 10)

	go func() {
		for ev, err := range derivedCli.Watch(w2Ctx, "", "topic.two") {
			if err != nil {
				return
			}
			w2Events <- ev
		}
	}()

	for range 100 {
		mu.Lock()
		hasTopic2 := slices.Contains(subCalls, "topic.two")
		mu.Unlock()

		if hasTopic2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Should still be only 1 underlying connection!
	mu.Lock()
	if eventsConns != 1 {
		t.Errorf("eventsConns after w2 = %d, want 1", eventsConns)
	}

	if !slices.Contains(subCalls, "topic.two") {
		t.Errorf("subCalls = %v, want to contain topic.two", subCalls)
	}
	mu.Unlock()

	// Emit an event for topic.one
	ev1Data := `data: {"type":"chunk","topic":"topic.one",` +
		`"payload":{"session_id":"s1","chunk":{"id":"c1","content":[{"type":"text","text":"msg1"}]}}}` + "\n\n"
	eventCh <- ev1Data

	// Emit an event for topic.two
	ev2Data := `data: {"type":"chunk","topic":"topic.two",` +
		`"payload":{"session_id":"s2","chunk":{"id":"c2","content":[{"type":"text","text":"msg2"}]}}}` + "\n\n"
	eventCh <- ev2Data

	select {
	case ev := <-w1Events:
		if ev.Topic != "topic.one" {
			t.Errorf("w1 received unexpected event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for w1 event")
	}

	select {
	case ev := <-w2Events:
		if ev.Topic != "topic.two" {
			t.Errorf("w2 received unexpected event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for w2 event")
	}

	// Cancel w2 -> should trigger unsubscribe for topic.two
	w2Cancel()
	unsubDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(unsubDeadline) {
		mu.Lock()
		hasUnsub := slices.Contains(unsubCalls, "topic.two")
		mu.Unlock()

		if hasUnsub {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	if !slices.Contains(unsubCalls, "topic.two") {
		t.Errorf("unsubCalls = %v, want to contain topic.two", unsubCalls)
	}
	mu.Unlock()

	// Cancel w1 -> last watcher, should close stream
	w1Cancel()

	select {
	case <-streamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream to close after all watchers exited")
	}
}

func TestClientMCPOperationsOverUnixSocket(t *testing.T) {
	sockPath := testutil.ShortSocketPath(t, "test.sock")

	ln, err := sys.ListenIPC(t.Context(), sockPath)
	if err != nil {
		t.Fatalf("ListenIPC: %v", err)
	}

	t.Cleanup(func() {
		_ = ln.Close()
		_ = sys.CleanupIPC(sockPath)
	})

	var lastBody map[string]any
	mux := http.NewServeMux()
	requireWS := func(r *http.Request) bool { return r.Header.Get(api.HeaderCWD) == "/ws" }
	decode := func(r *http.Request) {
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
	}

	mux.HandleFunc("GET /v1/workspace/mcps", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode([]api.MCPServer{
			{
				Name:      "github",
				Scope:     "Project",
				Path:      ".agents/github.mcp.yaml",
				Transport: "stdio",
				AuthType:  "oauth2",
				Status:    api.MCPStatusAuthRequired,
				AuthURL:   "https://example.com/authorize",
				Tools: []api.MCPToolSummary{
					{Name: "github__create_issue", RawName: "create_issue", Allowed: true},
					{Name: "github__delete_repo", RawName: "delete_repo"},
				},
			},
		})
	})
	mux.HandleFunc("POST /v1/workspace/mcps/{name}/restart", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.MCPServer{
			Name:      r.PathValue("name"),
			Transport: "stdio",
			Status:    api.MCPStatusConnected,
		})
	})
	mux.HandleFunc("POST /v1/workspace/mcps/{name}/auth", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}

		if r.PathValue("name") == "local" {
			_ = json.NewEncoder(w).Encode(api.MCPAuthResponse{Status: api.MCPStatusConnected})
			return
		}
		_ = json.NewEncoder(w).Encode(api.MCPAuthResponse{
			AuthURL: "https://example.com/authorize",
			Status:  api.MCPStatusAuthRequired,
		})
	})
	mux.HandleFunc("POST /v1/workspace/mcps/{name}/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		decode(r)

		callbackURL, _ := lastBody["callbackUrl"].(string)
		if callbackURL == "" || r.PathValue("name") == "expired" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.Error{
				Code:    "bad_request",
				Message: "no authorization is in progress for " + r.PathValue("name"),
			})

			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/workspace/mcps/{name}/prompts/{prompt}", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		decode(r)

		if r.PathValue("prompt") == "danger" {
			allowed, _ := lastBody["allowProhibited"].(bool)
			if !allowed {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(api.Error{
					Code:    "mcp_policy_prohibited",
					Message: `MCP prompt "danger" is prohibited by spec.policies.prompts in .agents/github.mcp.yaml`,
				})

				return
			}
		}
		_ = json.NewEncoder(w).Encode(api.MCPPromptResponse{
			Description: "Review a pull request",
			Messages: []api.MCPPromptMessage{
				{Role: api.RoleUser, Text: "Review PR " + fmt.Sprint(argValue(lastBody, "pr"))},
			},
		})
	})
	mux.HandleFunc("POST /v1/workspace/mcps/{name}/resources", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		decode(r)

		uri, _ := lastBody["uri"].(string)
		if strings.HasPrefix(uri, "file://.env") {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(api.Error{
				Code:    "mcp_policy_prohibited",
				Message: "MCP resource is prohibited by spec.policies.resources in .agents/github.mcp.yaml",
			})

			return
		}
		_ = json.NewEncoder(w).
			Encode(api.MCPResourceResponse{URI: uri, MIMEType: "text/markdown", Text: "# Contributing"})
	})
	mux.HandleFunc("POST /v1/workspace/mcps/{name}/policies/allow", func(w http.ResponseWriter, r *http.Request) {
		if !requireWS(r) {
			http.Error(w, "bad header", http.StatusBadRequest)
			return
		}
		decode(r)
		kind, _ := lastBody["kind"].(string)
		value, _ := lastBody["value"].(string)

		if kind != api.MCPAllowPolicyKindResource {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.Error{Code: "bad_request", Message: "unsupported policy kind"})

			return
		}
		_ = json.NewEncoder(w).Encode(api.MCPServer{
			Name:      r.PathValue("name"),
			Transport: "stdio",
			Status:    api.MCPStatusConnected,
			Resources: []api.MCPResourceSummary{{URI: value, Allowed: true}},
		})
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	c, err := client.New(sockPath, client.WithCWD("/ws"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	mcps, err := c.ListMCPs(ctx)
	if err != nil {
		t.Fatalf("ListMCPs: %v", err)
	}

	if len(mcps) != 1 || mcps[0].Name != "github" || mcps[0].Status != api.MCPStatusAuthRequired {
		t.Fatalf("ListMCPs = %+v", mcps)
	}

	if len(mcps[0].Tools) != 2 || !mcps[0].Tools[0].Allowed || mcps[0].Tools[1].Allowed {
		t.Errorf("ListMCPs tools = %+v", mcps[0].Tools)
	}

	restarted, err := c.RestartMCP(ctx, "github")
	if err != nil {
		t.Fatalf("RestartMCP: %v", err)
	}

	if restarted.Name != "github" || restarted.Status != api.MCPStatusConnected {
		t.Errorf("RestartMCP = %+v", restarted)
	}

	auth, err := c.AuthenticateMCP(ctx, "github")
	if err != nil {
		t.Fatalf("AuthenticateMCP: %v", err)
	}

	if auth.AuthURL != "https://example.com/authorize" || auth.Status != api.MCPStatusAuthRequired {
		t.Errorf("AuthenticateMCP = %+v", auth)
	}

	localAuth, err := c.AuthenticateMCP(ctx, "local")
	if err != nil {
		t.Fatalf("AuthenticateMCP(local): %v", err)
	}

	if localAuth.AuthURL != "" || localAuth.Status != api.MCPStatusConnected {
		t.Errorf("AuthenticateMCP(local) = %+v", localAuth)
	}

	// A pasted redirect reaches the daemon as callbackUrl and answers with no body.
	pasted := "http://localhost:56014/callback?code=abc123&state=xyz"
	if err := c.CompleteMCPAuth(ctx, "github", api.MCPAuthCallbackRequest{CallbackURL: pasted}); err != nil {
		t.Fatalf("CompleteMCPAuth: %v", err)
	}

	if got, _ := lastBody["callbackUrl"].(string); got != pasted {
		t.Errorf("CompleteMCPAuth body callbackUrl = %q, want %q", got, pasted)
	}

	// The daemon's rejection of a paste that reached no waiting flow is returned.
	if err := c.CompleteMCPAuth(ctx, "expired", api.MCPAuthCallbackRequest{CallbackURL: "code=abc"}); err == nil {
		t.Error("expected CompleteMCPAuth with no flow in progress to fail")
	} else {
		var callbackErr *api.Error
		if !errors.As(err, &callbackErr) || callbackErr.Kind != api.ErrKindInvalid {
			t.Errorf("CompleteMCPAuth rejection = %v, want a 400 APIError", err)
		}
	}

	// An empty paste is rejected before a request is made.
	if err := c.CompleteMCPAuth(ctx, "github", api.MCPAuthCallbackRequest{CallbackURL: "  "}); err == nil {
		t.Error("expected CompleteMCPAuth with an empty callback URL to fail")
	}

	prompt, err := c.GetMCPPrompt(ctx, "github", "review-pr", api.MCPPromptRequest{Args: map[string]string{"pr": "42"}})
	if err != nil {
		t.Fatalf("GetMCPPrompt: %v", err)
	}

	if len(prompt.Messages) != 1 || prompt.Messages[0].Text != "Review PR 42" {
		t.Errorf("GetMCPPrompt = %+v", prompt)
	}

	// A prohibited prompt surfaces the daemon's structured 403.
	_, err = c.GetMCPPrompt(ctx, "github", "danger", api.MCPPromptRequest{})

	var apiErr *api.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError for prohibited prompt, got %v", err)
	}

	if apiErr.Kind != api.ErrKindPermission || apiErr.Code != "mcp_policy_prohibited" {
		t.Errorf("prohibited prompt error = %+v", apiErr)
	}

	// The user may authorize a single prohibited use.
	if _, err := c.GetMCPPrompt(ctx, "github", "danger", api.MCPPromptRequest{AllowProhibited: true}); err != nil {
		t.Errorf("GetMCPPrompt(allowProhibited) = %v", err)
	}

	resource, err := c.ReadMCPResource(ctx, "github", api.MCPResourceRequest{URI: "file://CONTRIBUTING.md"})
	if err != nil {
		t.Fatalf("ReadMCPResource: %v", err)
	}

	if resource.Text != "# Contributing" || resource.MIMEType != "text/markdown" {
		t.Errorf("ReadMCPResource = %+v", resource)
	}

	if _, err := c.ReadMCPResource(ctx, "github", api.MCPResourceRequest{URI: "file://.env.local"}); err == nil {
		t.Errorf("expected prohibited resource read to fail")
	} else if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindPermission {
		t.Errorf("prohibited resource error = %v", err)
	}

	allowed, err := c.AllowMCPPolicy(ctx, "github", api.MCPAllowPolicyRequest{
		Kind:  api.MCPAllowPolicyKindResource,
		Value: "file://.env.local",
	})
	if err != nil {
		t.Fatalf("AllowMCPPolicy: %v", err)
	}

	if len(allowed.Resources) != 1 || !allowed.Resources[0].Allowed {
		t.Errorf("AllowMCPPolicy = %+v", allowed)
	}

	if _, err := c.AllowMCPPolicy(ctx, "github", api.MCPAllowPolicyRequest{Kind: "widget", Value: "x"}); err == nil {
		t.Errorf("expected unsupported policy kind to fail")
	}
}

// argValue reads a value from the decoded "args" object of a recorded request body.
func argValue(body map[string]any, key string) any {
	args, ok := body["args"].(map[string]any)
	if !ok {
		return nil
	}

	return args[key]
}
