package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func transcriptWarnings(t *testing.T, st *Controller) []string {
	t.Helper()
	var warnings []string

	state := st.Transcript.Get()
	if state.Items == nil {
		return nil
	}

	for _, item := range state.Items {
		if item.Kind != uistate.TranscriptKindNotice {
			continue
		}

		notice, ok := item.Data.(uistate.NoticeData)
		if !ok || notice.Severity != uistate.NoticeSeverityWarning {
			continue
		}
		warnings = append(warnings, notice.Text)
	}

	return warnings
}

func testStore(t testing.TB) *Controller {
	t.Helper()
	st := New()
	t.Cleanup(st.Close)

	return st
}

func TestRestrictedSessionTrustTransitions(t *testing.T) {
	st := testStore(t)

	st.App.Update((*uistate.AppState).CloseOnboarding)

	var restricted atomic.Bool
	restricted.Store(true)
	var lastParentTrustPath atomic.Value
	rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
		body := `{}`

		switch req.URL.Path {
		case "/v1/workspace":
			if restricted.Load() {
				body = `{"is_restricted":true}`
			}
		case "/v1/workspace/status":
			body = `{"path":"/canonical/parent/repo","is_trusted":true,"fingerprint_changed":true}`
		case "/v1/sessions/resumed":
			body = `{"id":"resumed"}`
		case "/v1/workspace/trust":
			if req.Method == http.MethodDelete {
				restricted.Store(true)
			} else {
				var grant api.TrustFolderRequest
				if err := json.NewDecoder(req.Body).Decode(&grant); err != nil {
					return nil, err
				}

				if grant.Scope == api.TrustScopeParent {
					lastParentTrustPath.Store(grant.Path)
				}
				restricted.Store(grant.Scope != api.TrustScopeFolder)
			}
		}

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	}}

	c, err := client.New(
		"daemon.sock",
		client.WithCWD(t.TempDir()+"/"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	st.InitSession(ctx, c, InitSessionOptions{SessionID: "resumed"})
	check := func(restricted, prompt bool) {
		t.Helper()

		active := st.Slot.Get().Active
		if st.Workspace.Get().IsRestricted != restricted ||
			(active != nil && active.Kind == uistate.SlotKindTrust) != prompt {
			t.Fatalf("restricted = %t, slot = %+v", st.Workspace.Get().IsRestricted, active)
		}
	}
	check(true, true)
	st.Slot.Update((*uistate.SlotState).DismissWorkspaceTrust)
	st.resyncDaemonState(ctx, c, st.activeLifecycle)
	check(true, false)
	restricted.Store(false)
	st.resyncDaemonState(ctx, c, st.activeLifecycle)
	check(false, false)
	restricted.Store(true)
	st.resyncDaemonState(ctx, c, st.activeLifecycle)
	check(true, true)

	if err := st.TrustWorkspace(ctx, c, api.TrustScopeFolder, api.WorkspaceStatus{}); err != nil {
		t.Fatal(err)
	}
	check(false, false)

	if err := st.RevokeTrust(ctx); err != nil {
		t.Fatal(err)
	}
	check(true, true)

	reviewed := st.Slot.Get().Active.Data.(api.WorkspaceStatus)
	if err := st.TrustWorkspace(ctx, c, api.TrustScopeParent, reviewed); err != nil {
		t.Fatal(err)
	}

	wantParent := filepath.FromSlash("/canonical/parent")
	if got, _ := lastParentTrustPath.Load().(string); got != wantParent {
		t.Fatalf("parent trust path = %q, want %q", got, wantParent)
	}
	check(false, false)
}

func TestDiagnosticNotices(t *testing.T) {
	st := testStore(t)

	sess := &api.Session{
		ID:          "one",
		Config:      api.SessionConfig{Agent: "agent", Model: "model"},
		Diagnostics: []api.SessionDiagnostic{{Code: "temperature_unsupported", Message: "Temperature omitted"}},
	}
	st.showSessionDiagnostics(sess, true)
	sess.Diagnostics = append(sess.Diagnostics, sess.Diagnostics[0])
	st.showSessionDiagnostics(sess, false)

	items := st.Transcript.Get().Items
	if len(items) != 1 || items[0].Kind != uistate.TranscriptKindNotice ||
		items[0].Data.(uistate.NoticeData) != (uistate.NoticeData{
			Text:     "Warning: Temperature omitted",
			Severity: uistate.NoticeSeverityWarning,
		}) {
		t.Fatalf("notices: %+v", items)
	}
	st.ClearScreen()
	st.showSessionDiagnostics(sess, false)

	if items := st.Transcript.Get().Items; len(items) != 0 {
		t.Fatalf("dismissed notice returned: %+v", items)
	}
	sess.Config.Model = "other"
	st.showSessionDiagnostics(sess, false)

	if items := st.Transcript.Get().Items; len(items) != 1 {
		t.Fatalf("changed model notice missing: %+v", items)
	}
	sess.Diagnostics = nil
	st.showSessionDiagnostics(sess, false)
	sess.Diagnostics = []api.SessionDiagnostic{{Code: "temperature_unsupported", Message: "Temperature omitted"}}
	st.showSessionDiagnostics(sess, false)

	if items := st.Transcript.Get().Items; len(items) != 2 {
		t.Fatalf("reappearing notice missing: %+v", items)
	}
}

func TestSessionStoreBasic(t *testing.T) {
	st := testStore(t)

	s := st.Session.Get()
	if s.Config.Mode != api.ModeDefault {
		t.Fatalf("expected ModeDefault initially, got %q", s.Config.Mode)
	}

	if s.Ready {
		t.Fatal("expected Ready to be false initially")
	}

	st.SetMode(api.ModePlan)

	if st.Session.Get().Config.Mode != api.ModePlan {
		t.Fatalf("expected ModePlan, got %q", st.Session.Get().Config.Mode)
	}

	st.Session.Update(kites.Bind((*uistate.SessionState).SetModelInfo, uistate.ModelInfo{
		Label:    "Claude 3.7",
		Thinking: "high",
	}))

	s = st.Session.Get()
	if s.ModelLabel != "Claude 3.7" || s.Thinking != "high" || !s.Ready {
		t.Fatalf("unexpected model info: %+v", s)
	}

	// SetSession with empty mode should default to ModeDefault
	sess := &api.Session{
		ID: "sess-1",
		Config: api.SessionConfig{
			Agent: "coding",
			Model: "claude-3-7",
		},
	}
	st.SetSession(sess)

	s = st.Session.Get()
	if s.Session != sess || s.Config.Mode != api.ModeDefault {
		t.Fatalf("unexpected session after SetSession: %+v", s)
	}

	// SetSession with explicit mode
	sess.Config.Mode = api.ModeAcceptEdits
	st.SetSession(sess)

	if st.Session.Get().Config.Mode != api.ModeAcceptEdits {
		t.Fatalf("expected ModeAcceptEdits, got %q", st.Session.Get().Config.Mode)
	}

	st.ResetSession()

	s = st.Session.Get()
	if s.Config.Mode != api.ModeDefault || s.Session != nil || s.Ready {
		t.Fatalf("expected clean state after ResetSession, got %+v", s)
	}
}

func TestResolvedSessionModelDisplay(t *testing.T) {
	sess := &api.Session{
		Config: api.SessionConfig{Model: "unavailable-first"},
		Model: &api.Model{
			ID:              "provider/available",
			Label:           "Available model",
			ThinkingDefault: &api.ThinkingSetting{Type: "effort", Effort: "medium"},
		},
	}

	label, thinking := uistate.ModelDisplay(sess.Model, sess.Config.Thinking)
	if label != "Available model" || thinking != "medium" {
		t.Fatalf("resolved model display: %q / %q", label, thinking)
	}
	sess.Config.Thinking = &api.ThinkingSetting{Type: "effort", Effort: "high"}

	_, thinking = uistate.ModelDisplay(sess.Model, sess.Config.Thinking)
	if thinking != "high" {
		t.Fatalf("session override: %q", thinking)
	}
}

func TestModelDisplayThinkingCapabilityFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		thinking []api.ThinkingCapability
		want     string
	}{
		{"none", nil, uistate.ThinkingProviderDefault},
		{"effort default", []api.ThinkingCapability{{Type: "effort", Default: "high"}}, "high"},
		{
			"isDefault budget",
			[]api.ThinkingCapability{{Type: "budget_tokens", Default: "4096", IsDefault: true}},
			"budget 4096 tokens",
		},
		{"isDefault toggle", []api.ThinkingCapability{{Type: "toggle", IsDefault: true}}, "thinking on"},
		{"isDefault adaptive", []api.ThinkingCapability{{Type: "adaptive", IsDefault: true}}, "adaptive"},
		// An isDefault strategy with nothing usable to apply means thinking stays
		// unset, so no other strategy's default is reported in its place.
		{"isDefault budget without range", []api.ThinkingCapability{
			{Type: "budget_tokens", Max: 8000, IsDefault: true},
			{Type: "effort", Default: "low"},
		}, uistate.ThinkingProviderDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, thinking := uistate.ModelDisplay(&api.Model{ID: "provider/model", Thinking: tc.thinking}, nil)
			if thinking != tc.want {
				t.Fatalf("thinking = %q, want %q", thinking, tc.want)
			}
		})
	}
}

func TestModelDisplayWithoutModel(t *testing.T) {
	st := testStore(t)

	label, thinking := uistate.ModelDisplay(nil, nil)
	if label != "default" || thinking != uistate.ThinkingProviderDefault {
		t.Fatalf("expected default/provider default, got %q/%q", label, thinking)
	}

	_, thinking = uistate.ModelDisplay(nil, &api.ThinkingSetting{Type: "effort", Effort: "auto"})
	if thinking != "auto" {
		t.Fatalf("expected explicit auto effort, got %q", thinking)
	}
	st.ApplyThinkingChange(nil)

	if got := st.Session.Get(); got.Thinking != uistate.ThinkingProviderDefault || got.Config.Thinking != nil {
		t.Fatalf("expected provider default after reset, got %+v", got)
	}

	unresolved := uistate.SessionState{
		Config:     api.SessionConfig{Model: "codex/missing"},
		ModelLabel: "default",
	}
	if got := unresolved.ModelLabels(); got != (uistate.ModelLabels{Full: "default", Compact: "default"}) {
		t.Fatalf("unresolved ModelLabels() = %+v, want default/default", got)
	}
}

func TestDraftModelUsesDaemonSelection(t *testing.T) {
	st := testStore(t)

	cfg := api.SessionConfig{Agent: "custom-agent"}
	st.Session.Set(func(s uistate.SessionState) uistate.SessionState { s.Config = cfg; return s })
	rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/sessions/preview" || req.Method != http.MethodPost {
			t.Fatalf("unexpected preview request: %s %s", req.Method, req.URL)
		}
		var payload api.PreviewSessionRequest

		_ = json.NewDecoder(req.Body).Decode(&payload)
		if payload.Config.Agent != "custom-agent" {
			t.Fatalf("unexpected preview payload: %+v", payload)
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Body: io.NopCloser(
				strings.NewReader(`{"model":{"id":"provider/available","label":"Available model"}}`),
			),
			Header: make(http.Header),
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
	st.updateDraftModel(context.Background(), c, cfg)

	if got := st.Session.Get(); got.ModelLabel != "Available model" {
		t.Fatalf("draft model = %q", got.ModelLabel)
	}
}

func TestStaleDraftModelResponseIsIgnored(t *testing.T) {
	st := testStore(t)

	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	cfg := api.SessionConfig{Agent: "old"}
	st.Session.Set(func(s uistate.SessionState) uistate.SessionState { s.Config = cfg; return s })
	rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
		close(started)
		<-release

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"model":{"id":"provider/old"}}`)),
			Header:     make(http.Header),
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

	go func() { st.updateDraftModel(context.Background(), c, cfg); close(done) }()
	<-started
	st.Session.Set(
		func(s uistate.SessionState) uistate.SessionState {
			s.Config.Agent = "new"
			s.ModelLabel = "new model"

			return s
		},
	)
	close(release)
	<-done

	if got := st.Session.Get().ModelLabel; got != "new model" {
		t.Fatalf("stale preview replaced model: %q", got)
	}
}

// TestRefreshDraftModelPreviewRefreshesDraftBadge proves a workspace mutation
// (provider or alias change) before the first turn re-resolves the composer's
// draft model badge, and that the refresh is a no-op once a real session exists.
func TestRefreshDraftModelPreviewRefreshesDraftBadge(t *testing.T) {
	st := testStore(t)

	var previewCalls int
	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPost && req.URL.Path == "/v1/sessions/preview" {
				previewCalls++

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"model":{"id":"prov/fresh","label":"Fresh model"}}`)),
					Header:     make(http.Header),
				}, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	// An empty-workspace init leaves the draft badge on the daemon default
	// without a preview call, so the refresh below is the only preview.
	st.InitSession(context.Background(), c, InitSessionOptions{})

	if previewCalls != 0 {
		t.Fatalf("init issued %d preview requests, want 0", previewCalls)
	}

	st.RefreshDraftModelPreview(context.Background())

	if previewCalls != 1 {
		t.Fatalf("draft refresh issued %d preview requests, want 1", previewCalls)
	}

	if got := st.Session.Get(); got.ModelLabel != "Fresh model" {
		t.Fatalf("draft badge after refresh = %q, want %q", got.ModelLabel, "Fresh model")
	}

	// Once a real session exists its own model wins: the refresh must not
	// re-preview or touch the badge.
	st.SetSession(&api.Session{ID: "s-1", Config: api.SessionConfig{Agent: "agent"}})
	st.RefreshDraftModelPreview(context.Background())

	if previewCalls != 1 {
		t.Fatalf("refresh with live session issued extra preview: %d calls", previewCalls)
	}
}

func TestIndependentCatalogRequestsOverlap(t *testing.T) {
	st := testStore(t)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	var requests atomic.Int32
	ready := make(chan struct{})
	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			body := "{}"

			switch req.URL.Path {
			case "/v1/workspace/mcps",
				"/v1/commands",
				"/v1/skills",
				"/v1/agents":
				if requests.Add(1) == 4 {
					close(ready)
				}

				select {
				case <-ready:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				body = "[]"
			case "/v1/workspace/rules", "/v1/workspace/tools":
				t.Errorf("unexpected eager listing: %s", req.URL.Path)
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New("test.sock", client.WithCWD(t.TempDir()), client.WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}

	st.InitSession(ctx, c, InitSessionOptions{})

	if ctx.Err() != nil || requests.Load() != 4 {
		t.Fatalf("catalog GETs did not overlap: %d requests, context %v", requests.Load(), ctx.Err())
	}
}

func TestInitSessionWithWorkspaceWarnings(t *testing.T) {
	st := testStore(t)

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/workspace" {
				ws := api.Workspace{
					Name:            "test-ws",
					RootDir:         "/workspace",
					Warnings:        []string{"provider warning", "sandbox fallback"},
					SandboxWarnings: []string{"sandbox fallback"},
				}
				data, _ := json.Marshal(ws)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	ctx := context.Background()
	st.InitSession(ctx, c, InitSessionOptions{
		Agent: "test-agent",
		Model: "test-model",
	})

	if got := st.CurrentHeaderData().Warnings; len(got) != 1 || got[0] != "sandbox fallback" {
		t.Fatalf("expected only sandbox warning in header: %v", got)
	}

	state := st.Workspace.Get()
	if warnings := state.CollectWarnings(); len(warnings) != 2 ||
		warnings[0].Message != "provider warning" ||
		warnings[1].Message != "sandbox fallback" {
		t.Fatalf("expected both warnings in warning view: %v", warnings)
	}
	t.Cleanup(func() {
		st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{}))
	})
}

func TestInitSessionDraftSandboxBadge(t *testing.T) {
	st := testStore(t)

	newClient := func(defaultMode api.SandboxMode) *client.Client {
		rt := &mockSessionRoundTripper{
			handler: func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && req.URL.Path == "/v1/workspace" {
					ws := api.Workspace{Name: "test-ws", RootDir: "/workspace", SandboxMode: defaultMode}
					data, _ := json.Marshal(ws)
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(data)),
						Header:     make(http.Header),
					}
					resp.Header.Set("Content-Type", "application/json")

					return resp, nil
				}

				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Header:     make(http.Header),
				}, nil
			},
		}

		c, err := client.New(
			"/tmp/dummy.sock",
			client.WithCWD("/workspace"),
			client.WithHTTPClient(&http.Client{Transport: rt}),
		)
		if err != nil {
			t.Fatalf("client.New: %v", err)
		}

		return c
	}

	st.InitSession(
		context.Background(),
		newClient("native"),
		InitSessionOptions{Agent: "test-agent", Model: "test-model"},
	)

	if got := st.Session.Get().SandboxMode; got != "native" {
		t.Errorf("draft SandboxMode = %q, want workspace default %q", got, "native")
	}

	st.InitSession(
		context.Background(),
		newClient("local"),
		InitSessionOptions{Agent: "test-agent", Model: "test-model"},
	)

	if got := st.Session.Get().SandboxMode; got != "local" {
		t.Errorf("draft SandboxMode = %q, want workspace default %q", got, "local")
	}

	st.InitSession(
		context.Background(),
		newClient("native"),
		InitSessionOptions{Agent: "test-agent", Model: "test-model", Sandbox: "local"},
	)

	if got := st.Session.Get().SandboxMode; got != "local" {
		t.Errorf("draft SandboxMode = %q, want explicit request %q", got, "local")
	}
}

func TestNextPermissionMode(t *testing.T) {
	tests := []struct {
		current api.PermissionMode
		want    api.PermissionMode
	}{
		{"", api.ModeAcceptEdits},
		{api.ModeDefault, api.ModeAcceptEdits},
		{api.ModeAcceptEdits, api.ModePlan},
		{api.ModePlan, api.ModeAsk},
		{api.ModeAsk, api.ModeAuto},
		{api.ModeAuto, api.ModeDefault},
		{api.PermissionMode("other"), api.ModeDefault},
	}

	for _, tt := range tests {
		if got := uistate.NextPermissionMode(tt.current); got != tt.want {
			t.Errorf("uistate.NextPermissionMode(%q) = %q, want %q", tt.current, got, tt.want)
		}
	}
}

func TestCycleMode(t *testing.T) {
	st := testStore(t)

	if st.Session.Get().Config.Mode != api.ModeDefault {
		t.Fatalf("expected initial ModeDefault, got %q", st.Session.Get().Config.Mode)
	}

	expectedSequence := []api.PermissionMode{
		api.ModeAcceptEdits,
		api.ModePlan,
		api.ModeAsk,
		api.ModeAuto,
		api.ModeDefault,
	}

	for _, want := range expectedSequence {
		got := st.CycleMode()
		if got != want {
			t.Fatalf("CycleMode() = %q, want %q", got, want)
		}

		if st.Session.Get().Config.Mode != want {
			t.Fatalf("GetSession().Config.Mode = %q, want %q", st.Session.Get().Config.Mode, want)
		}
	}
}

func TestSetSessionMode(t *testing.T) {
	st := testStore(t)

	sess := &api.Session{
		ID:     "sess-1",
		Config: api.SessionConfig{Mode: api.ModeDefault},
	}
	st.SetSession(sess)

	st.Session.Update(kites.Bind((*uistate.SessionState).SetMode, api.ModePlan))

	if got := st.Session.Get().Config.Mode; got != api.ModePlan {
		t.Fatalf("expected ModePlan, got %q", got)
	}

	if got := st.Session.Get().Session.Config.Mode; got != api.ModePlan {
		t.Fatalf("expected session.Config.Mode ModePlan, got %q", got)
	}
}

func TestTasksStore(t *testing.T) {
	st := testStore(t)

	if tasks := st.Session.Get().Tasks; len(tasks) != 0 {
		t.Fatalf("expected 0 initial tasks, got %d", len(tasks))
	}

	if running := st.Session.Get().RunningTasks(); len(running) != 0 {
		t.Fatalf("expected 0 running tasks, got %d", len(running))
	}

	task1 := api.Task{
		ID:      "t-1",
		Command: "sleep 10",
		Status:  api.TaskStatusRunning,
	}
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, task1))

	tasks := st.Session.Get().Tasks
	if len(tasks) != 1 || tasks[0].ID != "t-1" || tasks[0].Status != api.TaskStatusRunning {
		t.Fatalf("unexpected tasks after UpsertTask: %+v", tasks)
	}

	running := st.Session.Get().RunningTasks()
	if len(running) != 1 || running[0].ID != "t-1" {
		t.Fatalf("unexpected running tasks: %+v", running)
	}

	// Update task1 to completed
	task1.Status = api.TaskStatusCompleted
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, task1))

	tasks = st.Session.Get().Tasks
	if len(tasks) != 1 || tasks[0].Status != api.TaskStatusCompleted {
		t.Fatalf("unexpected tasks after completion update: %+v", tasks)
	}

	running = st.Session.Get().RunningTasks()
	if len(running) != 0 {
		t.Fatalf("expected 0 running tasks after completion, got %d", len(running))
	}

	// Upsert second task
	task2 := api.Task{
		ID:      "t-2",
		Command: "npm run dev",
		Status:  api.TaskStatusPending,
	}
	st.Session.Update(kites.Bind((*uistate.SessionState).UpsertTask, task2))

	tasks = st.Session.Get().Tasks
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(tasks))
	}

	running = st.Session.Get().RunningTasks()
	if len(running) != 1 || running[0].ID != "t-2" {
		t.Fatalf("expected 1 running task (t-2), got %+v", running)
	}

	// Verify NewDraftSession clears tasks
	st.NewDraftSession("")

	if tasks = st.Session.Get().Tasks; len(tasks) != 0 {
		t.Fatalf("expected 0 tasks after NewDraftSession, got %d", len(tasks))
	}

	if running = st.Session.Get().RunningTasks(); len(running) != 0 {
		t.Fatalf("expected 0 running tasks after NewDraftSession, got %d", len(running))
	}
}

func TestNewDraftSessionClearsUsage(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "s-1", Config: api.SessionConfig{Mode: api.ModeDefault}})
	st.Session.Update(kites.Bind((*uistate.SessionState).SetUsage, api.SessionUsage{
		SessionID: "s-1",
		Totals:    api.UsageGroup{Calls: 3, Tokens: api.UsageTokens{Input: 1000, Output: 250}},
	}))

	if u := st.Session.Get().Usage; u.Totals.Calls != 3 || u.Totals.Tokens.Input != 1000 {
		t.Fatalf("expected seeded usage, got %+v", u.Totals)
	}

	st.NewDraftSession("")

	if u := st.Session.Get().Usage; u.Totals.Calls != 0 || u.Totals.Tokens.Input != 0 ||
		u.Totals.Tokens.Output != 0 {
		t.Fatalf("expected usage cleared after NewDraftSession, got %+v", u.Totals)
	}
}

type mockSessionRoundTripper struct {
	handler func(req *http.Request) (*http.Response, error)
}

func (m *mockSessionRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m.handler(req)
}

func TestApprovePermissionAndAcceptEdits(t *testing.T) {
	selected := api.PermissionRequest{
		ID:         "selected",
		ToolCallID: "selected-tool",
		Action:     api.ActionWrite,
		Safety:     api.SafetySafe,
	}

	other := api.PermissionRequest{
		ID:         "other",
		ToolCallID: "other-tool",
		Action:     api.ActionWrite,
		Safety:     api.SafetySafe,
	}
	for _, tt := range []struct {
		name       string
		pending    []api.PermissionRequest
		patchFails bool
		sendFails  bool
		wantSend   bool
		wantError  string
	}{
		{name: "resolved by mode change", pending: []api.PermissionRequest{other}},
		{name: "selected request remains", pending: []api.PermissionRequest{other, selected}, wantSend: true},
		{name: "mode update fails", patchFails: true, wantError: "Could not switch to accept_edits"},
		{
			name:      "approval fails",
			pending:   []api.PermissionRequest{selected},
			sendFails: true,
			wantSend:  true,
			wantError: "Could not approve permission",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := testStore(t)

			acc := st.newConversationAccumulator()
			acc.setSessionID("session")
			acc.SeedPermissions([]api.PermissionRequest{selected, other})
			var patches, sends int
			rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "PATCH /v1/sessions/session":
					patches++

					var update api.UpdateSessionRequest
					if err := json.NewDecoder(req.Body).
						Decode(&update); err != nil ||
						update.Config.Mode != api.ModeAcceptEdits {
						t.Errorf("update = %+v, err = %v", update, err)
					}

					if tt.patchFails {
						return nil, errors.New("mode update failed")
					}

					body, err := json.Marshal(
						api.Session{ID: "session", Config: update.Config, PendingPermissions: tt.pending},
					)
					if err != nil {
						t.Fatal(err)
					}

					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
				case "POST /v1/sessions/session/send":
					sends++

					if patches != 1 {
						t.Errorf("approval sent after %d mode updates, want 1", patches)
					}
					var send api.SendRequest

					want := api.PermissionDecision{
						RequestID:  selected.ID,
						ToolCallID: selected.ToolCallID,
						Kind:       api.DecisionAllowOnce,
					}
					if err := json.NewDecoder(req.Body).
						Decode(&send); err != nil || send.Decision == nil ||
						!reflect.DeepEqual(*send.Decision, want) {
						t.Errorf("decision = %+v, err = %v; want %+v", send.Decision, err, want)
					}

					if tt.sendFails {
						return nil, errors.New("approval failed")
					}

					return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
				default:
					t.Fatalf("unexpected request: %s %s", req.Method, req.URL.Path)
					return nil, nil
				}
			}}

			c, err := client.New(
				"daemon.sock",
				client.WithCWD(t.TempDir()),
				client.WithHTTPClient(&http.Client{Transport: rt}),
			)
			if err != nil {
				t.Fatal(err)
			}

			st.approvePermissionAndAcceptEdits(t.Context(), c, "session", selected.ID)

			if patches != 1 || sends > 1 || (sends == 1) != tt.wantSend {
				t.Errorf("PATCH called %d times, POST called %d times (want POST=%t)", patches, sends, tt.wantSend)
			}

			items := st.Transcript.Get().Items
			if tt.wantError == "" {
				if len(items) != 0 {
					t.Errorf("unexpected transcript output: %+v", items)
				}
			} else if len(items) != 1 {
				t.Errorf("expected one error transcript item, got %+v", items)
			} else if got, ok := items[0].Data.(uistate.ErrorData); !ok || got.Title != tt.wantError {
				t.Errorf("transcript error = %+v, want %q", items[0].Data, tt.wantError)
			}

			if active := st.Slot.Get().Active; active == nil || active.ID != permSlotID(selected.ID) {
				t.Fatalf("selected slot dismissed before timeline event: %+v", active)
			}

			if tt.wantError == "" {
				acc.applyEvent(api.Event{Type: api.EventEntryAdded, Payload: api.EntryAddedEvent{
					SessionID: "session",
					Entry: api.TimelineEntry{
						ID:   "approval",
						Kind: api.TimelineKindPermission,
						Permission: &api.PermissionRecord{
							Request: selected,
							Decision: api.PermissionDecision{
								RequestID:  selected.ID,
								ToolCallID: selected.ToolCallID,
								Kind:       api.DecisionAllowOnce,
							},
						},
					},
				}})

				if active := st.Slot.Get().Active; active == nil || active.ID != permSlotID(other.ID) {
					t.Errorf("selected slot not dismissed independently: %+v", active)
				}
			}
		})
	}
}

func TestAcceptEditsPermissionCancelsModeDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := testStore(t)
		var modes []api.PermissionMode

		rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/events":
				<-req.Context().Done()

				return nil, req.Context().Err()
			case "/v1/sessions/session":
				sess := api.Session{
					ID:     "session",
					Config: api.SessionConfig{Mode: api.ModeAcceptEdits},
				}

				if req.Method == http.MethodPatch {
					var update api.UpdateSessionRequest
					if err := json.NewDecoder(req.Body).Decode(&update); err != nil {
						return nil, err
					}

					modes = append(modes, update.Config.Mode)
					sess.Config.Mode = update.Config.Mode
				}

				return sessionJSONResponse(sess)
			default:
				return sessionJSONResponse(nil)
			}
		}}

		c, err := client.New(
			"daemon.sock",
			client.WithCWD(t.TempDir()),
			client.WithHTTPClient(&http.Client{Transport: rt}),
		)
		if err != nil {
			t.Fatal(err)
		}

		st.InitSession(t.Context(), c, InitSessionOptions{SessionID: "session"})

		if mode := st.CycleMode(); mode != api.ModePlan {
			t.Fatalf("cycled mode = %q, want plan", mode)
		}

		st.ApprovePermissionAndAcceptEdits(api.PermissionRequest{
			ID:     "selected",
			Action: api.ActionWrite,
			Safety: api.SafetySafe,
		})
		synctest.Wait()

		if len(modes) != 1 || modes[0] != api.ModeAcceptEdits {
			t.Fatalf("immediate mode updates = %v, want [accept_edits]", modes)
		}

		time.Sleep(time.Second)
		synctest.Wait()

		if len(modes) != 1 {
			t.Fatalf("unexpected delayed mode updates: %v", modes[1:])
		}
	})
}

func TestCycleModeDebounce(t *testing.T) {
	synctest.Test(t, testCycleModeDebounce)
}

func testCycleModeDebounce(t *testing.T) {
	st := testStore(t)

	updateRequests := make(chan api.UpdateSessionRequest, 2)

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPatch && strings.Contains(req.URL.Path, "/sessions/") {
				var upReq api.UpdateSessionRequest
				_ = json.NewDecoder(req.Body).Decode(&upReq)
				updateRequests <- upReq
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":"sess-1","config":{"mode":"plan"}}`)),
					Header:     make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.sessMu.Lock()
	st.activeClient = c
	st.activeCtx = context.Background()
	st.sessMu.Unlock()

	st.SetSession(&api.Session{
		ID:     "sess-1",
		Config: api.SessionConfig{Mode: api.ModeDefault},
	})

	// 1. Rapidly cycle modes: Default -> AcceptEdits -> Plan
	m1 := st.CycleMode()
	if m1 != api.ModeAcceptEdits || st.Session.Get().Config.Mode != api.ModeAcceptEdits {
		t.Fatalf("expected immediate mode AcceptEdits, got %q", st.Session.Get().Config.Mode)
	}

	// Immediate next cycle (within debounce window)
	m2 := st.CycleMode()
	if m2 != api.ModePlan || st.Session.Get().Config.Mode != api.ModePlan {
		t.Fatalf("expected immediate mode Plan, got %q", st.Session.Get().Config.Mode)
	}

	// Wait before debounce window elapses: no request should have been sent yet
	synctest.Sleep(st.modeDebounceDelay - time.Nanosecond)

	if len(updateRequests) != 0 {
		t.Fatalf("expected 0 requests before debounce expires, got %d", len(updateRequests))
	}

	synctest.Sleep(time.Nanosecond)

	if len(updateRequests) != 1 {
		t.Fatalf("expected exactly 1 UpdateSession request after debounce, got %d", len(updateRequests))
	}

	if got := (<-updateRequests).Config.Mode; got != api.ModePlan {
		t.Fatalf("expected persisted mode to be Plan, got %q", got)
	}

	// 2. Cycle full-circle back to the persisted mode: Plan -> Ask -> Auto -> Default -> AcceptEdits -> Plan
	for range 5 {
		st.CycleMode()
		synctest.Sleep(time.Millisecond) // rapid cycling
	}

	if st.Session.Get().Config.Mode != api.ModePlan {
		t.Fatalf("expected cycled back to Plan, got %q", st.Session.Get().Config.Mode)
	}

	// Wait past debounce window
	synctest.Sleep(st.modeDebounceDelay)

	if len(updateRequests) != 0 {
		t.Fatalf("expected 0 requests when cycled full-circle back to persisted mode, got %d", len(updateRequests))
	}

	// 3. Test with a brand-new session whose Session.Config.Mode is "" (empty string)
	st.SetSession(&api.Session{
		ID:     "sess-2",
		Config: api.SessionConfig{Mode: ""},
	})
	st.Session.Set(func(s uistate.SessionState) uistate.SessionState {
		s.Session.Config.Mode = ""
		return s
	})

	// Cycle full-circle back to ModeDefault: Default -> AcceptEdits -> Plan -> Ask -> Auto -> Default
	for range 5 {
		st.CycleMode()
		synctest.Sleep(time.Millisecond)
	}

	if st.Session.Get().Config.Mode != api.ModeDefault {
		t.Fatalf("expected cycled back to Default, got %q", st.Session.Get().Config.Mode)
	}

	synctest.Sleep(st.modeDebounceDelay)

	if len(updateRequests) != 0 {
		t.Fatalf(
			"expected 0 requests when cycling back to default with empty persisted mode, got %d",
			len(updateRequests),
		)
	}
}

func TestRejectedResumeConfigWarns(t *testing.T) {
	st := testStore(t)

	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		status, body := 200, `{}`

		if r.URL.Path == "/v1/sessions/resumed" {
			if r.Method == http.MethodPatch {
				status, body = 409, `{"message":"not supported"}`
			} else {
				body = `{"id":"resumed","config":{"model":"original"}}`
			}
		}

		if strings.HasSuffix(r.URL.Path, "/timeline") {
			body = `[]`
		}

		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	st.InitSession(t.Context(), st.Client(), InitSessionOptions{
		SessionID: "resumed",
		Model:     "unavailable",
	})

	if st.Session.Get().Config.Model != "original" {
		t.Fatal(st.Session.Get().Config)
	}

	if items := st.Transcript.Get().Items; items != nil {
		for _, item := range items {
			if notice, ok := item.Data.(uistate.NoticeData); ok && strings.Contains(notice.Text, "not supported") {
				return
			}
		}
	}
	t.Fatal("missing rejected configuration notice")
}

func TestStagedMediaBudgetAndRelease(t *testing.T) {
	st := testStore(t)

	data := make([]byte, maxStagedMediaBytes)

	first, err := st.StageClipboardMedia("first", data, "image/png", "a.png")
	if err != nil {
		t.Fatal(err)
	}

	second, err := st.StageClipboardMedia("second", data, "image/png", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	st.ReleaseClipboardMedia(first.Target)

	if _, ok := st.readStagedMedia(second.Target); !ok {
		t.Fatal("released bytes with a live reference")
	}

	if _, err := st.StageClipboardMedia("third", []byte{1}, "image/png", "b.png"); err == nil {
		t.Fatal("accepted image beyond total budget")
	}
	st.ReleaseClipboardMedia(second.Target)

	if _, ok := st.readStagedMedia(first.Target); ok {
		t.Fatal("retained bytes without a reference")
	}

	if _, err := st.StageClipboardMedia("third", []byte{1}, "image/png", "b.png"); err != nil {
		t.Fatal(err)
	}
}

func TestUploadRetryRetainsStagedMedia(t *testing.T) {
	st := testStore(t)

	failed := make(chan struct{})
	sent := make(chan struct{}, 1)
	var attempts atomic.Int32

	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		body, status := `{}`, 200

		switch r.URL.Path {
		case "/v1/sessions/s/media":
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != "image" {
				return nil, errors.New("unexpected media bytes")
			}

			if attempts.Add(1) == 1 {
				close(failed)
				status = 503
			} else {
				body = `{"sha256":"uploaded"}`
			}
		case "/v1/sessions/s/send":
			sent <- struct{}{}
		}

		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	st.SetSession(&api.Session{ID: "s"})

	att, err := st.StageClipboardMedia("[Image #1]", []byte("image"), "image/png", "image.png")
	if err != nil {
		t.Fatal(err)
	}

	st.Send(att.Ref, att)
	st.ReleaseClipboardMedia(att.Target)

	select {
	case <-failed:
	case <-time.After(time.Second):
		t.Fatal("upload did not start")
	}

	st.Send(att.Ref, att)

	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("retry did not send")
	}

	if _, ok := st.readStagedMedia(att.Target); ok || attempts.Load() != 2 {
		t.Fatal("upload not retried and consumed")
	}
}

func TestSendStagedVideo(t *testing.T) {
	st := testStore(t)
	sent := make(chan api.SendRequest, 1)
	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		body := `{}`

		switch r.URL.Path {
		case "/v1/sessions/s/media":
			data, err := io.ReadAll(r.Body)
			if err != nil ||
				string(data) != "clip" ||
				r.Header.Get("Content-Type") != "video/mp4" ||
				r.URL.Query().Get("filename") != "video.mp4" {
				t.Errorf("unexpected upload: %s %v %q: %v", r.URL, r.Header, data, err)
			}

			body = `{"sha256":"uploaded","mime_type":"video/mp4"}`
		case "/v1/sessions/s/send":
			var req api.SendRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return nil, err
			}

			sent <- req
		}

		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	st.SetSession(&api.Session{ID: "s"})

	att, err := st.StageClipboardMedia("@video.mp4", []byte("clip"), "video/mp4", "video.mp4")
	if err != nil {
		t.Fatal(err)
	}

	st.Send(att.Ref, att)

	select {
	case req := <-sent:
		if len(req.Attachments) != 1 ||
			req.Attachments[0].Target != "uploaded" ||
			req.Attachments[0].Media.MIMEType != "video/mp4" {
			t.Fatalf("unexpected media: %+v", req.Attachments)
		}
	case <-time.After(time.Second):
		t.Fatal("video not sent")
	}
}

func TestNewDraftCancelsPendingCreation(t *testing.T) {
	st := testStore(t)

	entered := make(chan struct{})
	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/sessions" {
			close(entered)
			<-r.Context().Done()

			return nil, r.Context().Err()
		}

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	st.sessMu.Lock()
	lc := st.ensureLifecycleLocked()
	st.sessMu.Unlock()

	gen := st.navigationGeneration()
	done := make(chan error, 1)

	go func() {
		_, err := st.getOrCreateSession(lc.ctx, lc, gen)
		done <- err
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("creation did not start")
	}

	st.NewDraftSession("")

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || st.Session.Get().Session != nil {
			t.Fatalf("stale creation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("creation did not observe navigation")
	}
}

func TestStaleDraftCreationDeletesOrphan(t *testing.T) {
	st := testStore(t)

	entered := make(chan struct{})
	release := make(chan struct{})
	deleted := make(chan string, 1)

	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			close(entered)
			<-release

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"orphan-1"}`)),
			}, nil
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sessions/"):
			deleted <- strings.TrimPrefix(r.URL.Path, "/v1/sessions/")

			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}
	})

	st.sessMu.Lock()
	lc := st.ensureLifecycleLocked()
	st.sessMu.Unlock()

	gen := st.navigationGeneration()
	done := make(chan error, 1)

	go func() {
		_, err := st.getOrCreateSession(lc.ctx, lc, gen)
		done <- err
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("creation did not start")
	}

	st.NewDraftSession("")
	close(release)

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("creation did not return")
	}

	select {
	case id := <-deleted:
		if id != "orphan-1" {
			t.Fatalf("deleted %q, want orphan-1", id)
		}
	case <-time.After(time.Second):
		t.Fatal("orphan session was not deleted")
	}
}

func TestFailedSwitchPreservesPendingSend(t *testing.T) {
	synctest.Test(t, testFailedSwitchPreservesPendingSend)
}

func testFailedSwitchPreservesPendingSend(t *testing.T) {
	st := testStore(t)

	createEntered := make(chan struct{})
	createRelease := make(chan struct{})
	sent := make(chan string, 1)

	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			close(createEntered)
			<-createRelease

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"draft-ok"}`)),
			}, nil
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sessions/missing":
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader(`{"message":"not found"}`)),
			}, nil
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions/draft-ok/send":
			sent <- r.URL.Path

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}
	})

	st.Send("keep going")

	select {
	case <-createEntered:
	case <-time.After(time.Second):
		t.Fatal("draft creation did not start")
	}

	// A failing switch must not cancel or wedge the in-flight draft send.
	st.SwitchSession("missing")
	synctest.Wait()
	close(createRelease)

	select {
	case path := <-sent:
		if path != "/v1/sessions/draft-ok/send" {
			t.Fatalf("unexpected send path %q", path)
		}
	case <-time.After(time.Second):
		t.Fatal("pending draft send did not complete after failed switch")
	}
}

func TestConcurrentDraftSends(t *testing.T) {
	st := testStore(t)

	entered := make(chan struct{})
	release := make(chan struct{})
	sent := make(chan string, 2)
	var creates atomic.Int32

	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		body := `{}`

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			if creates.Add(1) == 1 {
				close(entered)
			}

			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			body = `{"id":"created"}`
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/send"):
			sent <- r.URL.Path
		}

		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	st.Send("first")

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("creation did not start")
	}

	st.Send("second")
	close(release)

	for range 2 {
		select {
		case path := <-sent:
			if path != "/v1/sessions/created/send" {
				t.Fatal(path)
			}
		case <-time.After(time.Second):
			t.Fatal("send did not complete")
		}
	}

	if creates.Load() != 1 {
		t.Fatalf("created %d sessions", creates.Load())
	}
}

func TestSupersededSwitch(t *testing.T) {
	synctest.Test(t, testSupersededSwitch)
}

func testSupersededSwitch(t *testing.T) {
	st := testStore(t)

	entered := make(chan struct{})
	canceled := make(chan struct{})

	setupNavigationClient(t, st, func(r *http.Request) (*http.Response, error) {
		body := `{}`

		switch r.URL.Path {
		case "/v1/sessions/first":
			body = `{"id":"first"}`
		case "/v1/sessions/second":
			body = `{"id":"second"}`
		case "/v1/sessions/first/timeline":
			close(entered)
			<-r.Context().Done()
			close(canceled)

			return nil, r.Context().Err()
		case "/v1/sessions/second/timeline":
			body = `[]`
		}

		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	st.SwitchSession("first")

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first timeline not requested")
	}

	if st.Session.Get().Session != nil {
		t.Fatal("session installed before snapshot")
	}

	st.SwitchSession("second")

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("previous switch still running")
	}

	synctest.Wait()

	if s := st.Session.Get().Session; s == nil || s.ID != "second" {
		t.Fatal("second session not installed")
	}
}

func setupNavigationClient(t *testing.T, st *Controller, handler func(*http.Request) (*http.Response, error)) {
	t.Helper()

	c, err := client.New("daemon.sock", client.WithCWD(t.TempDir()), client.WithHTTPClient(&http.Client{
		Transport: &mockSessionRoundTripper{handler: handler},
	}))
	if err != nil {
		t.Fatal(err)
	}

	st.sessMu.Lock()
	st.activeClient = c
	st.activeCtx = t.Context()
	st.sessMu.Unlock()
}

func TestSwitchSessionSameIDReloadsTranscript(t *testing.T) {
	synctest.Test(t, testSwitchSessionSameIDReloadsTranscript)
}

func testSwitchSessionSameIDReloadsTranscript(t *testing.T) {
	st := testStore(t)

	st.FreezeTranscript()

	now := time.Now()
	timelineEntries := []api.TimelineEntry{
		{
			ID:   "e-msg-1",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        "msg-1",
				Role:      api.RoleUser,
				CreatedAt: now,
				Content: []api.Block{
					{Type: api.BlockText, Text: "Message 1"},
				},
			},
		},
		{
			ID:   "e-msg-2",
			Kind: api.TimelineKindMessage,
			Message: &api.Message{
				ID:        "msg-2",
				Role:      api.RoleAssistant,
				CreatedAt: now.Add(time.Second),
				Content: []api.Block{
					{Type: api.BlockText, Text: "Message 2"},
				},
			},
		},
	}

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/v1/sessions/sess-same-id") {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"id": "sess-same-id",
						"config": {"mode": "default", "agent": "coding", "model": "claude-3-7"}
					}`)),
					Header: make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/v1/sessions/sess-same-id/timeline") {
				data, _ := json.Marshal(timelineEntries)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.sessMu.Lock()
	st.activeClient = c
	st.activeCtx = context.Background()
	st.sessMu.Unlock()

	// Initial SwitchSession to sess-same-id
	st.SwitchSession("sess-same-id")

	// Wait for timeline to load
	synctest.Wait()

	tr := st.Transcript.Get()
	if len(tr.Items) < 3 {
		t.Fatalf("expected at least 3 transcript items after first switch, got %+v", tr.Items)
	}

	// Verify the active session ID is now sess-same-id
	if st.Session.Get().Session == nil || st.Session.Get().Session.ID != "sess-same-id" {
		t.Fatalf("expected active session sess-same-id, got %+v", st.Session.Get().Session)
	}

	// Now call SwitchSession again with the EXACT SAME session ID (e.g. user re-selects active session in /sessions)
	st.SwitchSession("sess-same-id")

	// Wait for reload
	synctest.Wait()
	var reloadedItems []uistate.TranscriptItem

	for _, it := range st.Transcript.Get().Items {
		if it.Kind == uistate.TranscriptKindMessage {
			reloadedItems = append(reloadedItems, it)
		}
	}

	if len(reloadedItems) != 2 {
		t.Fatalf(
			"expected 2 reloaded messages after switching to same session ID, got %d (transcript items: %+v)",
			len(reloadedItems),
			st.Transcript.Get().Items,
		)
	}

	if reloadedItems[0].Data.(uistate.Message).ID != "msg-1" ||
		reloadedItems[1].Data.(uistate.Message).ID != "msg-2" {
		t.Fatalf("unexpected reloaded message IDs: %+v", reloadedItems)
	}
}

func TestSessionContextStateAndHelpers(t *testing.T) {
	st := testStore(t)

	ctxState := api.ContextState{
		UsedTokens:    15000,
		MaxTokens:     200000,
		OutputLimit:   32000,
		ReserveTokens: 40000,
		TriggerTokens: 160000,
		FreeTokens:    145000,
		Breakdown: api.ContextBreakdown{
			SystemPrompt: 5000,
			SystemTools:  10000,
		},
	}

	sess := &api.Session{
		ID:      "sess-ctx",
		Context: ctxState,
	}
	st.SetSession(sess)

	if st.Session.Get().Context.UsedTokens != 15000 {
		t.Errorf("expected GetContext().UsedTokens = 15000, got %d", st.Session.Get().Context.UsedTokens)
	}

	if st.Session.Get().Context.MaxTokens != 200000 {
		t.Errorf("expected GetContext().MaxTokens = 200000, got %d", st.Session.Get().Context.MaxTokens)
	}

	// SendCompact in draft mode (no session) appends "Nothing to compact" notice
	st.ResetSession()
	st.SendCompact("")

	tr := st.Transcript.Get()
	if len(tr.Items) == 0 {
		t.Fatalf("expected transcript item for SendCompact in draft mode")
	}

	lastItem := tr.Items[len(tr.Items)-1]
	if lastItem.Kind != uistate.TranscriptKindNotice {
		t.Errorf("expected Notice transcript item, got %v", lastItem.Kind)
	}

	if d, ok := lastItem.Data.(uistate.NoticeData); !ok || d.Text != "Nothing to compact" {
		t.Errorf("expected 'Nothing to compact' notice, got %+v", lastItem.Data)
	}
}

// mcpInitHandler serves a workspace listing plus an MCP listing whose status can
// change between calls, so a test can watch servers settle while a session
// initializes.
type mcpInitHandler struct {
	mu       sync.Mutex
	servers  []api.MCPServer
	warnings []string
	lists    int
	// startConnecting reports every server as connecting on the first listing,
	// mirroring the background connect a workspace starts when it opens.
	startConnecting bool
}

func (h *mcpInitHandler) RoundTrip(req *http.Request) (*http.Response, error) {
	switch {
	case req.Method == http.MethodGet && req.URL.Path == "/v1/workspace":
		return sessionJSONResponse(api.Workspace{Name: "test-ws", RootDir: "/workspace", Warnings: h.currentWarnings()})
	case req.Method == http.MethodGet && req.URL.Path == "/v1/workspace/mcps":
		return sessionJSONResponse(h.nextServers())
	default:
		return sessionJSONResponse(map[string]any{})
	}
}

func (h *mcpInitHandler) currentWarnings() []string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.warnings
}

// nextServers returns the current listing and advances it, reporting servers as
// still connecting on the first look when startConnecting is set.
func (h *mcpInitHandler) nextServers() []api.MCPServer {
	h.mu.Lock()
	defer h.mu.Unlock()
	current := h.servers

	h.lists++
	if h.startConnecting && h.lists == 1 && len(h.servers) > 0 {
		connecting := make([]api.MCPServer, len(h.servers))
		copy(connecting, h.servers)

		for i := range connecting {
			connecting[i].Status = api.MCPStatusConnecting
		}
		current = connecting
	}

	return current
}

func sessionJSONResponse(payload any) (*http.Response, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(data)),
		Header:     make(http.Header),
	}
	resp.Header.Set("Content-Type", "application/json")

	return resp, nil
}

func TestInitSessionCollectsMCPServerWarnings(t *testing.T) {
	st := testStore(t)

	defer st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{}))
	defer st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetMCPServers, nil))

	handler := &mcpInitHandler{
		warnings: []string{"provider warning"},
		servers: []api.MCPServer{
			{Name: "healthy", Status: api.MCPStatusConnected},
			{Name: "github", Status: api.MCPStatusAuthRequired},
			{Name: "search", Status: api.MCPStatusError, Error: "connection refused"},
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: handler}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.InitSession(context.Background(), c, InitSessionOptions{Agent: "test-agent", Model: "test-model"})

	if warnings := st.CurrentHeaderData().Warnings; len(warnings) != 0 {
		t.Fatalf("routine warnings must not reach the header: %v", warnings)
	}

	if warnings := transcriptWarnings(t, st); len(warnings) != 0 {
		t.Fatalf("passive health must not reach the transcript: %v", warnings)
	}
	state := st.Workspace.Get()

	warnings := state.CollectWarnings()
	if len(warnings) != 3 || warnings[0].Message != "provider warning" ||
		!strings.Contains(warnings[1].Message, "github") ||
		!strings.Contains(warnings[2].Message, "search") {
		t.Fatalf("expected workspace and MCP warnings in the view, got %v", warnings)
	}
}

func TestInitSessionCollectsWarningsAfterMCPServersSettle(t *testing.T) {
	synctest.Test(t, testInitSessionCollectsWarningsAfterMCPServersSettle)
}

func testInitSessionCollectsWarningsAfterMCPServersSettle(t *testing.T) {
	st := testStore(t)

	defer st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetWarnings, uistate.WorkspaceWarnings{}))
	defer st.Workspace.Update(kites.Bind((*uistate.WorkspaceState).SetMCPServers, nil))

	handler := &mcpInitHandler{
		startConnecting: true,
		servers: []api.MCPServer{
			{Name: "linear", Status: api.MCPStatusAuthRequired, AuthType: "oauth2"},
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: handler}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	st.InitSession(t.Context(), c, InitSessionOptions{Agent: "test-agent", Model: "test-model"})

	synctest.Wait()
	synctest.Sleep(st.mcpSettleInterval)

	warnings := st.Workspace.Get().CollectWarnings()
	if len(warnings) != 1 {
		t.Fatalf("expected one warning after settling, got %v", warnings)
	}

	if !strings.Contains(warnings[0].Message, "linear") ||
		!strings.Contains(warnings[0].Message, "requires authentication") {
		t.Fatalf("unexpected warning after settling: %v", warnings)
	}

	if header := st.CurrentHeaderData().Warnings; len(header) != 0 {
		t.Fatalf("MCP health must never reach the header, got %v", header)
	}

	if notices := transcriptWarnings(t, st); len(notices) != 0 {
		t.Fatalf("passive MCP health must not reach the transcript: %v", notices)
	}
}

func TestActiveModelIDPrefersResolvedModel(t *testing.T) {
	st := testStore(t)

	if got := st.Session.Get().ActiveModelID(); got != "" {
		t.Fatalf("unknown active model = %q, want empty", got)
	}

	st.Session.Set(func(s uistate.SessionState) uistate.SessionState {
		s.Config = api.SessionConfig{Model: "@fast"}
		return s
	})

	if got := st.Session.Get().ActiveModelID(); got != "@fast" {
		t.Fatalf("draft active model = %q, want the draft setting", got)
	}

	st.SetSession(&api.Session{Config: api.SessionConfig{Model: "@fast"}})

	if got := st.Session.Get().ActiveModelID(); got != "@fast" {
		t.Fatalf("session active model = %q, want the configured identifier", got)
	}

	st.SetSession(&api.Session{
		Config: api.SessionConfig{Model: "@fast"},
		Model:  &api.Model{ID: "openai/gpt-5.5"},
	})

	if got := st.Session.Get().ActiveModelID(); got != "openai/gpt-5.5" {
		t.Fatalf("session active model = %q, want the resolved model id", got)
	}

	st.SetSessionModelInfo(&api.Model{ID: "anthropic/claude"}, nil)

	if got := st.Session.Get().ActiveModelID(); got != "anthropic/claude" {
		t.Fatalf("previewed active model = %q, want the previewed model id", got)
	}

	if got := st.Session.Get().ModelLabel; got != "anthropic/claude" {
		t.Fatalf("model label = %q, want the previewed model label", got)
	}

	st.SetSessionModelInfo(nil, nil)

	if got := st.Session.Get().ActiveModelID(); got != "openai/gpt-5.5" {
		t.Fatalf("active model after an empty preview = %q, want the session model kept", got)
	}
}

func TestActiveModelIDFollowsResolvedModelChanges(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{Config: api.SessionConfig{Model: "openai/gpt-5.5"}})
	st.Session.Update(kites.Bind((*uistate.SessionState).SetActiveModelID, "anthropic/claude"))

	if got := st.Session.Get().ActiveModelID(); got != "anthropic/claude" {
		t.Fatalf("active model = %q, want the model the session last switched to", got)
	}
}

func TestQuotaFollowsModel(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "s1"})
	st.SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)

	if !st.Session.Get().ModelQuotaBilled {
		t.Fatal("quota-billed model should flag the session")
	}

	if st.Session.Get().Quota != nil {
		t.Fatalf("no reading expected yet, got %+v", st.Session.Get().Quota)
	}

	// A reading for another model must not leak into this session's badge.
	st.Session.Update(
		kites.Bind(
			(*uistate.SessionState).SetQuota,
			api.ModelQuota{Model: "pool/other", Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.5}}},
		),
	)

	if st.Session.Get().Quota != nil {
		t.Fatal("foreign-model reading was accepted")
	}

	reset := time.Now().Add(time.Hour)
	st.Session.Update(kites.Bind((*uistate.SessionState).SetQuota, api.ModelQuota{
		Model:    "pool/a",
		Provider: "pool",
		Account:  "dev@example.com",
		Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.94, ResetAt: &reset}},
	}))
	q := st.Session.Get().Quota

	b, ok := q.Bottleneck()
	if q == nil || !ok || q.Provider != "pool" || b.RemainingFraction != 0.94 || b.ResetAt == nil ||
		!b.ResetAt.Equal(reset) ||
		q.Account != "dev@example.com" {
		t.Fatalf("quota reading = %+v", q)
	}

	// Switching to a per-token model clears the window entirely.
	st.SetSessionModelInfo(&api.Model{ID: "openai/gpt", Name: "GPT"}, nil)

	if st.Session.Get().ModelQuotaBilled || st.Session.Get().Quota != nil {
		t.Fatalf("stale quota after switching to a priced model: %+v", st.Session.Get().Quota)
	}
}

func TestQuotaClearedOnActiveSessionModelSwitch(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "s1"})
	st.SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)
	st.Session.Update(kites.Bind((*uistate.SessionState).SetQuota,
		api.ModelQuota{
			Model:    "pool/a",
			Provider: "pool",
			Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.9}},
		},
	))

	// An update for the same session carrying a different quota-billed model
	// (as /model or SwitchSession delivers via UpdateSession) must drop the
	// previous model's window so the new model's prefetch can run.
	st.SetSession(&api.Session{ID: "s1", Model: &api.Model{ID: "pool/b", Name: "B", QuotaBilled: true}})

	if st.Session.Get().Quota != nil {
		t.Fatalf("stale pool/a window survived switch to pool/b: %+v", st.Session.Get().Quota)
	}

	if !st.Session.Get().ModelQuotaBilled {
		t.Fatal("new model should stay flagged quota-billed")
	}

	// Re-applying the same model keeps a settled reading.
	st.Session.Update(kites.Bind((*uistate.SessionState).SetQuota,
		api.ModelQuota{
			Model:    "pool/b",
			Provider: "pool",
			Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.5}},
		},
	))
	st.SetSession(&api.Session{ID: "s1", Model: &api.Model{ID: "pool/b", Name: "B", QuotaBilled: true}})

	if st.Session.Get().Quota == nil {
		t.Fatal("re-applying the same model dropped its reading")
	}
}

func TestDraftSessionClearsQuota(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "s1"})
	st.SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)
	st.Session.Update(kites.Bind((*uistate.SessionState).SetQuota,
		api.ModelQuota{
			Model:    "pool/a",
			Provider: "pool",
			Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.9}},
		},
	))

	st.NewDraftSession("")

	if st.Session.Get().ModelQuotaBilled || st.Session.Get().Quota != nil || st.Session.Get().QuotaError != nil {
		t.Fatalf(
			"draft session kept quota state: billed=%v quota=%+v err=%+v",
			st.Session.Get().ModelQuotaBilled,
			st.Session.Get().Quota,
			st.Session.Get().QuotaError,
		)
	}
}

func TestQuotaErrorStateAndModelSwitchClearing(t *testing.T) {
	st := testStore(t)

	st.SetSession(&api.Session{ID: "s1"})
	st.SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)

	// Foreign-model errors are ignored.
	st.Session.Update(func(s *uistate.SessionState) {
		s.SetQuotaError("pool/other", api.QuotaError{Kind: api.QuotaErrorNetwork, Message: "timeout"})
	})

	if st.Session.Get().QuotaError != nil {
		t.Fatal("foreign-model quota error should be ignored")
	}

	st.Session.Update(func(s *uistate.SessionState) {
		s.SetQuotaError("pool/a", api.QuotaError{
			Kind:    api.QuotaErrorAuth,
			Message: "Sign-in required.",
			Action:  api.QuotaActionSignIn,
		})
	})

	if st.Session.Get().QuotaError == nil || st.Session.Get().QuotaError.Kind != api.QuotaErrorAuth {
		t.Fatalf("expected QuotaError recorded, got %+v", st.Session.Get().QuotaError)
	}

	// Valid reading clears QuotaError.
	st.Session.Update(kites.Bind((*uistate.SessionState).SetQuota, api.ModelQuota{
		Model:   "pool/a",
		Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.75}},
	}))

	if st.Session.Get().QuotaError != nil {
		t.Fatalf("SetQuota should clear QuotaError, got %+v", st.Session.Get().QuotaError)
	}

	// Auth error clears stale reading and switching models drops QuotaError.
	st.Session.Update(func(s *uistate.SessionState) {
		s.SetQuotaError("pool/a", api.QuotaError{Kind: api.QuotaErrorAuth, Message: "Expired"})
	})

	if st.Session.Get().Quota != nil {
		t.Fatalf("auth quota error should clear stale Quota reading, got %+v", st.Session.Get().Quota)
	}

	st.SetSession(&api.Session{ID: "s1", Model: &api.Model{ID: "pool/b", Name: "B", QuotaBilled: true}})

	if st.Session.Get().QuotaError != nil {
		t.Fatalf("switching models should clear prior QuotaError, got %+v", st.Session.Get().QuotaError)
	}
}

// TestSwitchSessionRunningSessionSeedsSpinnerImmediately verifies resuming or
// switching to a session the daemon reports as running publishes the running
// spinner and status on the first frame, without waiting for a live SSE event.
func TestSwitchSessionRunningSessionSeedsSpinnerImmediately(t *testing.T) {
	synctest.Test(t, testSwitchSessionRunningSessionSeedsSpinnerImmediately)
}

func testSwitchSessionRunningSessionSeedsSpinnerImmediately(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/v1/sessions/sess-run") {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"id": "sess-run",
						"status": "executing",
						"config": {"mode": "default"}
					}`)),
					Header: make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/v1/sessions/sess-run/timeline") {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[]`)),
					Header:     make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	uiStore.sessMu.Lock()
	uiStore.activeClient = c
	uiStore.activeCtx = context.Background()

	uiStore.sessMu.Unlock()
	defer func() {
		uiStore.sessMu.Lock()
		if uiStore.streamCancel != nil {
			uiStore.streamCancel()
			uiStore.streamCancel = nil
		}
		uiStore.sessMu.Unlock()
	}()

	uiStore.SwitchSession("sess-run")

	synctest.Wait()
	st := uiStore.FlushStreamSnapshot()

	if !st.Streaming {
		t.Fatalf("expected Streaming immediately after switching to a running session, got %+v", st)
	}

	if st.Status != api.StatusExecuting {
		t.Fatalf("published Status = %s, want %s", st.Status, api.StatusExecuting)
	}
}

// TestSwitchSessionDelegatedSlashCommandSeedsSpinnerAndSettles verifies
// re-entering a session started with a delegated slash command (parent status
// is idle while its child subagent runs) immediately surfaces the delegated
// in-progress spinner and clears it once the subagent goes idle.
func TestSwitchSessionDelegatedSlashCommandSeedsSpinnerAndSettles(t *testing.T) {
	synctest.Test(t, testSwitchSessionDelegatedSlashCommandSeedsSpinnerAndSettles)
}

func testSwitchSessionDelegatedSlashCommandSeedsSpinnerAndSettles(t *testing.T) {
	uiStore := testStore(t)

	uiStore.FreezeTranscript()

	subStart := time.Now().UTC().Add(-25 * time.Second).Truncate(time.Second)
	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/v1/sessions/sess-cmd") {
				data, _ := json.Marshal(api.Session{
					ID:     "sess-cmd",
					Status: api.StatusIdle,
					Config: api.SessionConfig{Mode: api.ModeDefault},
					Subagents: []api.Session{
						{
							ID:        "sub-commit",
							ParentID:  "sess-cmd",
							Title:     "/commit",
							Status:    api.StatusThinking,
							Activity:  "Staging changes",
							CreatedAt: subStart,
							Config:    api.SessionConfig{Agent: "main"},
						},
					},
				})
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(data)),
					Header:     make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/v1/sessions/sess-cmd/timeline") {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`[
						{
							"id": "entry-cmd",
							"kind": "message",
							"message": {"id": "msg-cmd", "role": "user", ` +
						`"content": [{"type": "text", "text": "/commit"}]}
						}
					]`)),
					Header: make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	uiStore.sessMu.Lock()
	uiStore.activeClient = c
	uiStore.activeCtx = context.Background()

	uiStore.sessMu.Unlock()
	defer func() {
		uiStore.sessMu.Lock()
		if uiStore.streamCancel != nil {
			uiStore.streamCancel()
			uiStore.streamCancel = nil
		}
		uiStore.sessMu.Unlock()
	}()

	uiStore.SwitchSession("sess-cmd")

	synctest.Wait()
	st := uiStore.FlushStreamSnapshot()

	if !st.Streaming || !st.Delegated {
		t.Fatalf(
			"expected Streaming and Delegated immediately on re-entering delegated slash command session, got %+v",
			st,
		)
	}

	if !st.TurnStartedAt.Equal(subStart) {
		t.Fatalf("TurnStartedAt = %v, want delegated subagent start %v", st.TurnStartedAt, subStart)
	}

	// Once the child subagent finishes, Delegated clears while the stream
	// stays in flight for the parent's <subagent_completed> turn, then settles
	// when EventCompleted arrives on the parent.
	uiStore.Session.Update(kites.Bind((*uistate.SessionState).UpsertSubagent, api.Session{
		ID:       "sub-commit",
		ParentID: "sess-cmd",
		Title:    "/commit",
		Status:   api.StatusIdle,
		Config:   api.SessionConfig{Agent: "main"},
	}))
	uiStore.refreshSubagentState()

	if st := uiStore.FlushStreamSnapshot(); st.Delegated || !st.Streaming {
		t.Fatalf("expected Delegated to clear while parent turn stays in flight, got %+v", st)
	}

	uiStore.ApplyEvent(api.Event{
		Type:    api.EventCompleted,
		Payload: api.CompletedEvent{SessionID: "sess-cmd"},
	})

	if st := uiStore.FlushStreamSnapshot(); st.Streaming || st.Delegated {
		t.Fatalf("expected stream to settle after parent completion, got %+v", st)
	}
}

// TestForkSessionSwitchesToFork verifies forking the active session posts the
// fork request against the active session, then switches to the new session.
func TestForkSessionSwitchesToFork(t *testing.T) {
	synctest.Test(t, testForkSessionSwitchesToFork)
}

func testForkSessionSwitchesToFork(t *testing.T) {
	uiStore := testStore(t)

	var forked atomic.Bool

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/v1/sessions/s1/fork") {
				forked.Store(true)
				resp := &http.Response{
					StatusCode: http.StatusCreated,
					Body: io.NopCloser(strings.NewReader(`{
						"id": "s2",
						"title": "Source (fork)",
						"forked_from": "s1",
						"status": "idle",
						"config": {"mode": "default"}
					}`)),
					Header: make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/v1/sessions/s2") {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"id": "s2",
						"title": "Source (fork)",
						"forked_from": "s1",
						"status": "idle",
						"config": {"mode": "default"}
					}`)),
					Header: make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/v1/sessions/s2/timeline") {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[]`)),
					Header:     make(http.Header),
				}
				resp.Header.Set("Content-Type", "application/json")

				return resp, nil
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		},
	}

	c, err := client.New(
		"/tmp/dummy.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}

	uiStore.SetSession(&api.Session{ID: "s1", Title: "Source"})

	uiStore.sessMu.Lock()
	uiStore.activeClient = c
	uiStore.activeCtx = context.Background()

	uiStore.sessMu.Unlock()
	defer func() {
		uiStore.sessMu.Lock()
		if uiStore.streamCancel != nil {
			uiStore.streamCancel()
			uiStore.streamCancel = nil
		}
		uiStore.sessMu.Unlock()
	}()

	uiStore.ForkSession("", "")

	synctest.Wait()

	loaded := uiStore.Session.Get().Session
	if loaded == nil || loaded.ID != "s2" {
		t.Fatalf("expected switch to forked session s2, got %+v", uiStore.Session.Get().Session)
	}

	if loaded.ForkedFrom != "s1" {
		t.Errorf("forked session provenance = %q, want s1", loaded.ForkedFrom)
	}

	if !forked.Load() {
		t.Error("expected the fork request to target the active session s1")
	}
}

// TestForkSessionWithoutActiveSessionWarns verifies forking with no session in
// play surfaces a warning instead of issuing a request.
func TestForkSessionWithoutActiveSessionWarns(t *testing.T) {
	uiStore := testStore(t)

	uiStore.sessMu.Lock()
	previousClient := uiStore.activeClient
	uiStore.activeClient = nil

	uiStore.sessMu.Unlock()
	defer func() {
		uiStore.sessMu.Lock()
		uiStore.activeClient = previousClient
		uiStore.sessMu.Unlock()
	}()

	uiStore.ForkSession("", "")

	st := uiStore.Transcript.Get()
	if st.Items == nil {
		t.Fatal("expected transcript warning items, got none")
	}
	found := false

	for _, it := range st.Items {
		if nd, ok := it.Data.(uistate.NoticeData); ok && nd.Severity == uistate.NoticeSeverityWarning &&
			strings.Contains(nd.Text, "no active session to fork") {
			found = true
		}
	}

	if !found {
		t.Errorf("expected warning about forking without an active session, got %+v", st.Items)
	}
}

func TestSetSessionDoesNotResetLastActivityAtOnSameSessionMetadataUpdate(t *testing.T) {
	st := testStore(t)
	past := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	newer := past.Add(45 * time.Minute)

	st.SetSession(&api.Session{
		ID:        "sess-meta",
		Title:     "Original",
		UpdatedAt: past,
	})

	if got := st.Session.Get().LastActivityAt; !got.Equal(past) {
		t.Fatalf("initial LastActivityAt = %v, want %v", got, past)
	}

	st.SetSession(&api.Session{
		ID:        "sess-meta",
		Title:     "Renamed",
		UpdatedAt: newer,
		Config: api.SessionConfig{
			Mode:  api.ModePlan,
			Model: "anthropic/claude",
		},
	})

	if got := st.Session.Get().LastActivityAt; !got.Equal(past) {
		t.Fatalf("LastActivityAt after same-session metadata update = %v, want preserved %v", got, past)
	}

	// Switching to another session seeds LastActivityAt from the new session.
	otherTime := past.Add(10 * time.Minute)
	st.SetSession(&api.Session{
		ID:        "sess-other",
		UpdatedAt: otherTime,
	})

	if got := st.Session.Get().LastActivityAt; !got.Equal(otherTime) {
		t.Fatalf("LastActivityAt after session switch = %v, want %v", got, otherTime)
	}
}

func TestInitSessionResumeWithMetadataPreservesPreUpdateLastActivityAt(t *testing.T) {
	st := testStore(t)
	past := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	updatedNow := past.Add(2 * time.Hour)

	var updateCalled atomic.Bool

	rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
		body := `{}`

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/sessions/resumed-idle":
			raw, err := json.Marshal(api.Session{
				ID:        "resumed-idle",
				Title:     "Old Title",
				CreatedAt: past.Add(-30 * time.Minute),
				UpdatedAt: past,
			})
			if err != nil {
				return nil, err
			}

			body = string(raw)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/sessions/resumed-idle":
			updateCalled.Store(true)

			raw, err := json.Marshal(api.Session{
				ID:        "resumed-idle",
				Title:     "New Title",
				CreatedAt: past.Add(-30 * time.Minute),
				UpdatedAt: updatedNow,
				Config: api.SessionConfig{
					Model: "openai/gpt-5",
				},
			})
			if err != nil {
				return nil, err
			}

			body = string(raw)
		case req.URL.Path == "/v1/sessions/resumed-idle/timeline":
			body = `[]`
		}

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}}

	c, err := client.New(
		"daemon.sock",
		client.WithCWD(t.TempDir()),
		client.WithHTTPClient(&http.Client{Transport: rt}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st.InitSession(t.Context(), c, InitSessionOptions{
		SessionID: "resumed-idle",
		Title:     "New Title",
		Model:     "openai/gpt-5",
	})

	if !updateCalled.Load() {
		t.Fatal("expected InitSession to call UpdateSession when resume flags are set")
	}

	got := st.Session.Get()
	if got.Session == nil || got.Session.Title != "New Title" {
		t.Fatalf("expected updated session metadata, got %+v", got.Session)
	}

	if !got.LastActivityAt.Equal(past) {
		t.Fatalf("LastActivityAt after resumed metadata update = %v, want pre-update %v", got.LastActivityAt, past)
	}
}
