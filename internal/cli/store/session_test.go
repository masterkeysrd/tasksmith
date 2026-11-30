package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
)

func TestRestrictedSessionTrustTransitions(t *testing.T) {
	ResetSession()
	ResetApp()
	CloseOnboarding()
	ClearSlot()
	t.Cleanup(ResetApp)
	t.Cleanup(ClearSlot)
	t.Cleanup(ResetSession)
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
	InitSession(ctx, c, InitSessionOptions{SessionID: "resumed"})
	check := func(restricted, prompt bool) {
		t.Helper()

		active := GetSlot().Active
		if GetApp().IsRestricted != restricted || (active != nil && active.Kind == SlotKindTrust) != prompt {
			t.Fatalf("restricted = %t, slot = %+v", GetApp().IsRestricted, active)
		}
	}
	check(true, true)
	DismissWorkspaceTrust()
	defaultStore.resyncDaemonState(ctx, c, defaultStore.activeLifecycle)
	check(true, false)
	restricted.Store(false)
	defaultStore.resyncDaemonState(ctx, c, defaultStore.activeLifecycle)
	check(false, false)
	restricted.Store(true)
	defaultStore.resyncDaemonState(ctx, c, defaultStore.activeLifecycle)
	check(true, true)

	if err := TrustWorkspace(ctx, c, api.TrustScopeFolder, api.WorkspaceStatus{}); err != nil {
		t.Fatal(err)
	}
	check(false, false)

	if err := RevokeTrust(ctx); err != nil {
		t.Fatal(err)
	}
	check(true, true)

	reviewed := GetSlot().Active.Data.(api.WorkspaceStatus)
	if err := TrustWorkspace(ctx, c, api.TrustScopeParent, reviewed); err != nil {
		t.Fatal(err)
	}

	if got, _ := lastParentTrustPath.Load().(string); got != "/canonical/parent" {
		t.Fatalf("parent trust path = %q, want /canonical/parent", got)
	}
	check(false, false)
}

func TestDiagnosticNotices(t *testing.T) {
	ResetSession()
	ClearTranscript()

	defer ResetSession()
	defer ClearTranscript()
	sess := &api.Session{
		ID:          "one",
		Config:      api.SessionConfig{Agent: "agent", Model: "model"},
		Diagnostics: []api.SessionDiagnostic{{Code: "temperature_unsupported", Message: "Temperature omitted"}},
	}
	defaultStore.showSessionDiagnostics(sess, true)
	sess.Diagnostics = append(sess.Diagnostics, sess.Diagnostics[0])
	defaultStore.showSessionDiagnostics(sess, false)

	items := GetTranscript().Items
	if items == nil || len(*items) != 1 || (*items)[0].Kind != TranscriptKindNotice ||
		(*items)[0].Data.(NoticeData) != (NoticeData{
			Text:     "Warning: Temperature omitted",
			Severity: NoticeSeverityWarning,
		}) {
		t.Fatalf("notices: %+v", items)
	}
	ClearScreen()
	defaultStore.showSessionDiagnostics(sess, false)

	if items := GetTranscript().Items; items != nil && len(*items) != 0 {
		t.Fatalf("dismissed notice returned: %+v", *items)
	}
	sess.Config.Model = "other"
	defaultStore.showSessionDiagnostics(sess, false)

	if items := GetTranscript().Items; items == nil || len(*items) != 1 {
		t.Fatalf("changed model notice missing: %+v", items)
	}
	sess.Diagnostics = nil
	defaultStore.showSessionDiagnostics(sess, false)
	sess.Diagnostics = []api.SessionDiagnostic{{Code: "temperature_unsupported", Message: "Temperature omitted"}}
	defaultStore.showSessionDiagnostics(sess, false)

	if items := GetTranscript().Items; items == nil || len(*items) != 2 {
		t.Fatalf("reappearing notice missing: %+v", items)
	}
}

func TestSessionStoreBasic(t *testing.T) {
	ResetSession()
	defer ResetSession()

	s := GetSession()
	if s.Config.Mode != api.ModeDefault {
		t.Fatalf("expected ModeDefault initially, got %q", s.Config.Mode)
	}

	if s.Ready {
		t.Fatal("expected Ready to be false initially")
	}

	SetMode(api.ModePlan)

	if GetSession().Config.Mode != api.ModePlan {
		t.Fatalf("expected ModePlan, got %q", GetSession().Config.Mode)
	}

	SetModelInfo("Claude 3.7", "high")

	s = GetSession()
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
	SetSession(sess)

	s = GetSession()
	if s.Session != sess || s.Config.Mode != api.ModeDefault {
		t.Fatalf("unexpected session after SetSession: %+v", s)
	}

	// SetSession with explicit mode
	sess.Config.Mode = api.ModeAcceptEdits
	SetSession(sess)

	if GetSession().Config.Mode != api.ModeAcceptEdits {
		t.Fatalf("expected ModeAcceptEdits, got %q", GetSession().Config.Mode)
	}

	ResetSession()

	s = GetSession()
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

	label, thinking := modelDisplay(sess.Model, sess.Config.Thinking)
	if label != "Available model" || thinking != "medium" {
		t.Fatalf("resolved model display: %q / %q", label, thinking)
	}
	sess.Config.Thinking = &api.ThinkingSetting{Type: "effort", Effort: "high"}

	_, thinking = modelDisplay(sess.Model, sess.Config.Thinking)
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
		{"none", nil, ThinkingProviderDefault},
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
		}, ThinkingProviderDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, thinking := modelDisplay(&api.Model{ID: "provider/model", Thinking: tc.thinking}, nil)
			if thinking != tc.want {
				t.Fatalf("thinking = %q, want %q", thinking, tc.want)
			}
		})
	}
}

func TestModelDisplayWithoutModel(t *testing.T) {
	label, thinking := modelDisplay(nil, nil)
	if label != "default" || thinking != ThinkingProviderDefault {
		t.Fatalf("expected default/provider default, got %q/%q", label, thinking)
	}

	_, thinking = modelDisplay(nil, &api.ThinkingSetting{Type: "effort", Effort: "auto"})
	if thinking != "auto" {
		t.Fatalf("expected explicit auto effort, got %q", thinking)
	}
	ApplyThinkingChange(nil)

	if got := GetSession(); got.Thinking != ThinkingProviderDefault || got.Config.Thinking != nil {
		t.Fatalf("expected provider default after reset, got %+v", got)
	}

	unresolved := SessionState{
		Config:     api.SessionConfig{Model: "codex/missing"},
		ModelLabel: "default",
	}
	if got := unresolved.ModelLabels(); got != (ModelLabels{Full: "default", Compact: "default"}) {
		t.Fatalf("unresolved ModelLabels() = %+v, want default/default", got)
	}
	ResetSession()
}

func TestDraftModelUsesDaemonSelection(t *testing.T) {
	ResetSession()
	defer ResetSession()
	cfg := api.SessionConfig{Agent: "custom-agent"}
	defaultStore.session.Set(func(s SessionState) SessionState { s.Config = cfg; return s })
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
	defaultStore.updateDraftModel(context.Background(), c, cfg)

	if got := GetSession(); got.ModelLabel != "Available model" {
		t.Fatalf("draft model = %q", got.ModelLabel)
	}
}

func TestStaleDraftModelResponseIsIgnored(t *testing.T) {
	ResetSession()
	defer ResetSession()
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	cfg := api.SessionConfig{Agent: "old"}
	defaultStore.session.Set(func(s SessionState) SessionState { s.Config = cfg; return s })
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

	go func() { defaultStore.updateDraftModel(context.Background(), c, cfg); close(done) }()
	<-started
	defaultStore.session.Set(
		func(s SessionState) SessionState { s.Config.Agent = "new"; s.ModelLabel = "new model"; return s },
	)
	close(release)
	<-done

	if got := GetSession().ModelLabel; got != "new model" {
		t.Fatalf("stale preview replaced model: %q", got)
	}
}

// TestRefreshDraftModelPreviewRefreshesDraftBadge proves a workspace mutation
// (provider or alias change) before the first turn re-resolves the composer's
// draft model badge, and that the refresh is a no-op once a real session exists.
func TestRefreshDraftModelPreviewRefreshesDraftBadge(t *testing.T) {
	ResetApp()
	defer ResetApp()

	ResetSession()
	defer ResetSession()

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
	InitSession(context.Background(), c, InitSessionOptions{})

	if previewCalls != 0 {
		t.Fatalf("init issued %d preview requests, want 0", previewCalls)
	}

	RefreshDraftModelPreview(context.Background())

	if previewCalls != 1 {
		t.Fatalf("draft refresh issued %d preview requests, want 1", previewCalls)
	}

	if got := GetSession(); got.ModelLabel != "Fresh model" {
		t.Fatalf("draft badge after refresh = %q, want %q", got.ModelLabel, "Fresh model")
	}

	// Once a real session exists its own model wins: the refresh must not
	// re-preview or touch the badge.
	SetSession(&api.Session{ID: "s-1", Config: api.SessionConfig{Agent: "agent"}})
	RefreshDraftModelPreview(context.Background())

	if previewCalls != 1 {
		t.Fatalf("refresh with live session issued extra preview: %d calls", previewCalls)
	}
}

func TestIndependentCatalogRequestsOverlap(t *testing.T) {
	ResetSession()
	ResetApp()
	t.Cleanup(ResetApp)
	t.Cleanup(ResetSession)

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
				"/v1/workspace/rules",
				"/v1/agents",
				"/v1/workspace/tools":
				if requests.Add(1) == 6 {
					close(ready)
				}

				select {
				case <-ready:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				body = "[]"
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

	InitSession(ctx, c, InitSessionOptions{})

	if ctx.Err() != nil || requests.Load() != 6 {
		t.Fatalf("catalog GETs did not overlap: %d requests, context %v", requests.Load(), ctx.Err())
	}
}

func TestInitSessionWithWorkspaceWarnings(t *testing.T) {
	ResetApp()
	defer ResetApp()

	ResetSession()
	defer ResetSession()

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
	InitSession(ctx, c, InitSessionOptions{
		Agent: "test-agent",
		Model: "test-model",
	})

	if got := CurrentHeaderData().Warnings; len(got) != 1 || got[0] != "sandbox fallback" {
		t.Fatalf("expected only sandbox warning in header: %v", got)
	}

	state := GetApp()
	if warnings := (warningSources{workspace: state.Warnings}).warnings(); len(warnings) != 2 ||
		warnings[0].Message != "provider warning" ||
		warnings[1].Message != "sandbox fallback" {
		t.Fatalf("expected both warnings in warning view: %v", warnings)
	}
	t.Cleanup(func() { SetWorkspaceWarnings(nil) })
}

func TestInitSessionDraftSandboxBadge(t *testing.T) {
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

	ResetApp()
	defer ResetApp()

	ResetSession()
	defer ResetSession()

	InitSession(context.Background(), newClient("native"), InitSessionOptions{Agent: "test-agent", Model: "test-model"})

	if got := GetSession().SandboxMode; got != "native" {
		t.Errorf("draft SandboxMode = %q, want workspace default %q", got, "native")
	}

	InitSession(context.Background(), newClient("local"), InitSessionOptions{Agent: "test-agent", Model: "test-model"})

	if got := GetSession().SandboxMode; got != "local" {
		t.Errorf("draft SandboxMode = %q, want workspace default %q", got, "local")
	}

	InitSession(
		context.Background(),
		newClient("native"),
		InitSessionOptions{Agent: "test-agent", Model: "test-model", Sandbox: "local"},
	)

	if got := GetSession().SandboxMode; got != "local" {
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
		if got := NextPermissionMode(tt.current); got != tt.want {
			t.Errorf("NextPermissionMode(%q) = %q, want %q", tt.current, got, tt.want)
		}
	}
}

func TestCycleMode(t *testing.T) {
	ResetSession()
	defer ResetSession()

	if GetSession().Config.Mode != api.ModeDefault {
		t.Fatalf("expected initial ModeDefault, got %q", GetSession().Config.Mode)
	}

	expectedSequence := []api.PermissionMode{
		api.ModeAcceptEdits,
		api.ModePlan,
		api.ModeAsk,
		api.ModeAuto,
		api.ModeDefault,
	}

	for _, want := range expectedSequence {
		got := CycleMode()
		if got != want {
			t.Fatalf("CycleMode() = %q, want %q", got, want)
		}

		if GetSession().Config.Mode != want {
			t.Fatalf("GetSession().Config.Mode = %q, want %q", GetSession().Config.Mode, want)
		}
	}
}

func TestSetSessionMode(t *testing.T) {
	ResetSession()
	defer ResetSession()

	sess := &api.Session{
		ID:     "sess-1",
		Config: api.SessionConfig{Mode: api.ModeDefault},
	}
	SetSession(sess)

	SetSessionMode(api.ModePlan)

	if got := GetSession().Config.Mode; got != api.ModePlan {
		t.Fatalf("expected ModePlan, got %q", got)
	}

	if got := GetSession().Session.Config.Mode; got != api.ModePlan {
		t.Fatalf("expected session.Config.Mode ModePlan, got %q", got)
	}
}

func TestTasksStore(t *testing.T) {
	ResetSession()
	defer ResetSession()

	if tasks := GetTasks(); len(tasks) != 0 {
		t.Fatalf("expected 0 initial tasks, got %d", len(tasks))
	}

	if running := GetRunningTasks(); len(running) != 0 {
		t.Fatalf("expected 0 running tasks, got %d", len(running))
	}

	task1 := api.Task{
		ID:      "t-1",
		Command: "sleep 10",
		Status:  api.TaskStatusRunning,
	}
	UpsertTask(task1)

	tasks := GetTasks()
	if len(tasks) != 1 || tasks[0].ID != "t-1" || tasks[0].Status != api.TaskStatusRunning {
		t.Fatalf("unexpected tasks after UpsertTask: %+v", tasks)
	}

	running := GetRunningTasks()
	if len(running) != 1 || running[0].ID != "t-1" {
		t.Fatalf("unexpected running tasks: %+v", running)
	}

	// Update task1 to completed
	task1.Status = api.TaskStatusCompleted
	UpsertTask(task1)

	tasks = GetTasks()
	if len(tasks) != 1 || tasks[0].Status != api.TaskStatusCompleted {
		t.Fatalf("unexpected tasks after completion update: %+v", tasks)
	}

	running = GetRunningTasks()
	if len(running) != 0 {
		t.Fatalf("expected 0 running tasks after completion, got %d", len(running))
	}

	// Upsert second task
	task2 := api.Task{
		ID:      "t-2",
		Command: "npm run dev",
		Status:  api.TaskStatusPending,
	}
	UpsertTask(task2)

	tasks = GetTasks()
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(tasks))
	}

	running = GetRunningTasks()
	if len(running) != 1 || running[0].ID != "t-2" {
		t.Fatalf("expected 1 running task (t-2), got %+v", running)
	}

	// Verify NewDraftSession clears tasks
	NewDraftSession("")

	if tasks = GetTasks(); len(tasks) != 0 {
		t.Fatalf("expected 0 tasks after NewDraftSession, got %d", len(tasks))
	}

	if running = GetRunningTasks(); len(running) != 0 {
		t.Fatalf("expected 0 running tasks after NewDraftSession, got %d", len(running))
	}
}

func TestNewDraftSessionClearsUsage(t *testing.T) {
	ResetSession()
	defer ResetSession()

	SetSession(&api.Session{ID: "s-1", Config: api.SessionConfig{Mode: api.ModeDefault}})
	SetUsage(api.SessionUsage{
		SessionID: "s-1",
		Totals:    api.UsageGroup{Calls: 3, Tokens: api.UsageTokens{Input: 1000, Output: 250}},
	})

	if u := GetUsage(); u.Totals.Calls != 3 || u.Totals.Tokens.Input != 1000 {
		t.Fatalf("expected seeded usage, got %+v", u.Totals)
	}

	NewDraftSession("")

	if u := GetUsage(); u.Totals.Calls != 0 || u.Totals.Tokens.Input != 0 || u.Totals.Tokens.Output != 0 {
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
			ClearSlot()
			ResetStream()
			ClearTranscript()
			t.Cleanup(ClearSlot)
			t.Cleanup(ResetStream)
			t.Cleanup(ClearTranscript)

			acc := defaultStore.newConversationAccumulator()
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
						*send.Decision != want {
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

			defaultStore.approvePermissionAndAcceptEdits(t.Context(), c, "session", selected.ID)

			if patches != 1 || sends > 1 || (sends == 1) != tt.wantSend {
				t.Errorf("PATCH called %d times, POST called %d times (want POST=%t)", patches, sends, tt.wantSend)
			}

			items := GetTranscript().Items
			if tt.wantError == "" {
				if items != nil && len(*items) != 0 {
					t.Errorf("unexpected transcript output: %+v", *items)
				}
			} else if items == nil || len(*items) != 1 {
				t.Errorf("expected one error transcript item, got %+v", items)
			} else if got, ok := (*items)[0].Data.(ErrorData); !ok || got.Title != tt.wantError {
				t.Errorf("transcript error = %+v, want %q", (*items)[0].Data, tt.wantError)
			}

			if active := GetSlot().Active; active == nil || active.ID != permSlotID(selected.ID) {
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

				if active := GetSlot().Active; active == nil || active.ID != permSlotID(other.ID) {
					t.Errorf("selected slot not dismissed independently: %+v", active)
				}
			}
		})
	}
}

func TestAcceptEditsPermissionCancelsModeDebounce(t *testing.T) {
	ResetSession()
	t.Cleanup(ResetSession)
	called := make(chan api.PermissionMode, 1)
	rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
		var update api.UpdateSessionRequest
		if err := json.NewDecoder(req.Body).Decode(&update); err != nil {
			return nil, err
		}
		called <- update.Config.Mode

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"session","config":{"mode":"accept_edits"}}`)),
		}, nil
	}}

	c, err := client.New("daemon.sock", client.WithCWD(t.TempDir()), client.WithHTTPClient(&http.Client{Transport: rt}))
	if err != nil {
		t.Fatal(err)
	}
	SetSession(&api.Session{ID: "session", Config: api.SessionConfig{Mode: api.ModeDefault}})
	defaultStore.sessMu.Lock()
	defaultStore.activeClient, defaultStore.activeCtx = c, t.Context()
	defaultStore.modeDebounceTimer = time.NewTimer(time.Hour)
	defaultStore.sessMu.Unlock()

	ApprovePermissionAndAcceptEdits(
		api.PermissionRequest{ID: "selected", Action: api.ActionWrite, Safety: api.SafetySafe},
	)

	defaultStore.sessMu.Lock()
	debounced := defaultStore.modeDebounceTimer != nil
	defaultStore.sessMu.Unlock()

	if debounced {
		t.Fatal("pending debounce not canceled synchronously")
	}

	select {
	case mode := <-called:
		if mode != api.ModeAcceptEdits {
			t.Errorf("requested mode %q, want accept_edits", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no immediate mode update")
	}
}

func TestCycleModeDebounce(t *testing.T) {
	ResetSession()
	defer ResetSession()

	origDelay := defaultStore.modeDebounceDelay

	defaultStore.modeDebounceDelay = 40 * time.Millisecond
	defer func() { defaultStore.modeDebounceDelay = origDelay }()

	var updateRequests []api.UpdateSessionRequest
	var mu sync.Mutex

	rt := &mockSessionRoundTripper{
		handler: func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPatch && strings.Contains(req.URL.Path, "/sessions/") {
				var upReq api.UpdateSessionRequest
				_ = json.NewDecoder(req.Body).Decode(&upReq)
				mu.Lock()
				updateRequests = append(updateRequests, upReq)
				mu.Unlock()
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

	defaultStore.sessMu.Lock()
	defaultStore.activeClient = c
	defaultStore.activeCtx = context.Background()
	defaultStore.sessMu.Unlock()

	SetSession(&api.Session{
		ID:     "sess-1",
		Config: api.SessionConfig{Mode: api.ModeDefault},
	})

	// 1. Rapidly cycle modes: Default -> AcceptEdits -> Plan
	m1 := CycleMode()
	if m1 != api.ModeAcceptEdits || GetSession().Config.Mode != api.ModeAcceptEdits {
		t.Fatalf("expected immediate mode AcceptEdits, got %q", GetSession().Config.Mode)
	}

	// Immediate next cycle (within debounce window)
	m2 := CycleMode()
	if m2 != api.ModePlan || GetSession().Config.Mode != api.ModePlan {
		t.Fatalf("expected immediate mode Plan, got %q", GetSession().Config.Mode)
	}

	// Wait before debounce window elapses: no request should have been sent yet
	time.Sleep(15 * time.Millisecond)
	mu.Lock()
	if len(updateRequests) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 requests before debounce expires, got %d", len(updateRequests))
	}
	mu.Unlock()

	// Wait for debounce timer to fire (delay is 40ms, total elapsed > 40ms)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		count := len(updateRequests)
		mu.Unlock()

		if count > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	mu.Lock()
	if len(updateRequests) != 1 {
		mu.Unlock()
		t.Fatalf("expected exactly 1 UpdateSession request after debounce, got %d", len(updateRequests))
	}

	if updateRequests[0].Config.Mode != api.ModePlan {
		mu.Unlock()
		t.Fatalf("expected persisted mode to be Plan, got %q", updateRequests[0].Config.Mode)
	}
	updateRequests = nil
	mu.Unlock()

	// 2. Cycle full-circle back to the persisted mode: Plan -> Ask -> Auto -> Default -> AcceptEdits -> Plan
	for range 5 {
		CycleMode()
		time.Sleep(2 * time.Millisecond) // rapid cycling
	}

	if GetSession().Config.Mode != api.ModePlan {
		t.Fatalf("expected cycled back to Plan, got %q", GetSession().Config.Mode)
	}

	// Wait past debounce window
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	if len(updateRequests) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 requests when cycled full-circle back to persisted mode, got %d", len(updateRequests))
	}
	mu.Unlock()

	// 3. Test with a brand-new session whose Session.Config.Mode is "" (empty string)
	SetSession(&api.Session{
		ID:     "sess-2",
		Config: api.SessionConfig{Mode: ""},
	})
	defaultStore.session.Set(func(s SessionState) SessionState {
		s.Session.Config.Mode = ""
		return s
	})

	// Cycle full-circle back to ModeDefault: Default -> AcceptEdits -> Plan -> Ask -> Auto -> Default
	for range 5 {
		CycleMode()
		time.Sleep(2 * time.Millisecond)
	}

	if GetSession().Config.Mode != api.ModeDefault {
		t.Fatalf("expected cycled back to Default, got %q", GetSession().Config.Mode)
	}

	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	if len(updateRequests) != 0 {
		mu.Unlock()
		t.Fatalf(
			"expected 0 requests when cycling back to default with empty persisted mode, got %d",
			len(updateRequests),
		)
	}
	mu.Unlock()
}

func TestRejectedResumeConfigWarns(t *testing.T) {
	ClearTranscript()
	t.Cleanup(ClearTranscript)

	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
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

	InitSession(t.Context(), Client(), InitSessionOptions{
		SessionID: "resumed",
		Model:     "unavailable",
	})

	if GetSession().Config.Model != "original" {
		t.Fatal(GetSession().Config)
	}

	if items := GetTranscript().Items; items != nil {
		for _, item := range *items {
			if notice, ok := item.Data.(NoticeData); ok && strings.Contains(notice.Text, "not supported") {
				return
			}
		}
	}
	t.Fatal("missing rejected configuration notice")
}

func TestStagedMediaBudgetAndRelease(t *testing.T) {
	ResetSession()
	t.Cleanup(ResetSession)
	data := make([]byte, maxStagedMediaBytes)

	first, err := StageClipboardMedia("first", data, "image/png", "a.png")
	if err != nil {
		t.Fatal(err)
	}

	second, err := StageClipboardMedia("second", data, "image/png", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	ReleaseClipboardMedia(first.Target)

	if _, ok := defaultStore.readStagedMedia(second.Target); !ok {
		t.Fatal("released bytes with a live reference")
	}

	if _, err := StageClipboardMedia("third", []byte{1}, "image/png", "b.png"); err == nil {
		t.Fatal("accepted image beyond total budget")
	}
	ReleaseClipboardMedia(second.Target)

	if _, ok := defaultStore.readStagedMedia(first.Target); ok {
		t.Fatal("retained bytes without a reference")
	}

	if _, err := StageClipboardMedia("third", []byte{1}, "image/png", "b.png"); err != nil {
		t.Fatal(err)
	}
}

func TestUploadRetryRetainsStagedMedia(t *testing.T) {
	failed := make(chan struct{})
	sent := make(chan struct{}, 1)
	var attempts atomic.Int32

	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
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

	SetSession(&api.Session{ID: "s"})

	att, err := StageClipboardMedia("[Image #1]", []byte("image"), "image/png", "image.png")
	if err != nil {
		t.Fatal(err)
	}

	Send(att.Ref, att)
	ReleaseClipboardMedia(att.Target)

	select {
	case <-failed:
	case <-time.After(time.Second):
		t.Fatal("upload did not start")
	}

	Send(att.Ref, att)

	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("retry did not send")
	}

	if _, ok := defaultStore.readStagedMedia(att.Target); ok || attempts.Load() != 2 {
		t.Fatal("upload not retried and consumed")
	}
}

func TestNewDraftCancelsPendingCreation(t *testing.T) {
	entered := make(chan struct{})
	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/sessions" {
			close(entered)
			<-r.Context().Done()

			return nil, r.Context().Err()
		}

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})

	defaultStore.sessMu.Lock()
	lc := defaultStore.ensureLifecycleLocked()
	defaultStore.sessMu.Unlock()

	gen := defaultStore.navigationGeneration()
	done := make(chan error, 1)

	go func() {
		_, err := defaultStore.getOrCreateSession(lc.ctx, lc, gen)
		done <- err
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("creation did not start")
	}

	NewDraftSession("")

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || GetSession().Session != nil {
			t.Fatalf("stale creation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("creation did not observe navigation")
	}
}

func TestStaleDraftCreationDeletesOrphan(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	deleted := make(chan string, 1)

	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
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

	defaultStore.sessMu.Lock()
	lc := defaultStore.ensureLifecycleLocked()
	defaultStore.sessMu.Unlock()

	gen := defaultStore.navigationGeneration()
	done := make(chan error, 1)

	go func() {
		_, err := defaultStore.getOrCreateSession(lc.ctx, lc, gen)
		done <- err
	}()

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("creation did not start")
	}

	NewDraftSession("")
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
	createEntered := make(chan struct{})
	createRelease := make(chan struct{})
	sent := make(chan string, 1)

	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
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

	Send("keep going")

	select {
	case <-createEntered:
	case <-time.After(time.Second):
		t.Fatal("draft creation did not start")
	}

	// A failing switch must not cancel or wedge the in-flight draft send.
	SwitchSession("missing")
	time.Sleep(20 * time.Millisecond)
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
	entered := make(chan struct{})
	release := make(chan struct{})
	sent := make(chan string, 2)
	var creates atomic.Int32

	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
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

	Send("first")

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("creation did not start")
	}

	Send("second")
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
	entered := make(chan struct{})
	canceled := make(chan struct{})

	setupNavigationClient(t, func(r *http.Request) (*http.Response, error) {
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

	SwitchSession("first")

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first timeline not requested")
	}

	if GetSession().Session != nil {
		t.Fatal("session installed before snapshot")
	}

	SwitchSession("second")

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("previous switch still running")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s := GetSession().Session; s != nil && s.ID == "second" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("second session not installed")
}

func setupNavigationClient(t *testing.T, handler func(*http.Request) (*http.Response, error)) {
	t.Helper()

	ResetSession()
	ResetStream()
	ResetApp()
	t.Cleanup(ResetStream)
	t.Cleanup(ResetSession)

	c, err := client.New("daemon.sock", client.WithCWD(t.TempDir()), client.WithHTTPClient(&http.Client{
		Transport: &mockSessionRoundTripper{handler: handler},
	}))
	if err != nil {
		t.Fatal(err)
	}

	defaultStore.sessMu.Lock()
	defaultStore.activeClient = c
	defaultStore.activeCtx = t.Context()
	defaultStore.sessMu.Unlock()
}

func TestSwitchSessionSameIDReloadsTranscript(t *testing.T) {
	ResetSession()
	ResetStream()
	ClearTranscript()
	FreezeTranscript()

	defer ClearTranscript()
	defer ResetStream()
	defer ResetSession()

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

	defaultStore.sessMu.Lock()
	defaultStore.activeClient = c
	defaultStore.activeCtx = context.Background()
	defaultStore.sessMu.Unlock()

	// Initial SwitchSession to sess-same-id
	SwitchSession("sess-same-id")

	// Wait for timeline to load
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		tr := GetTranscript()
		if tr.Items != nil && len(*tr.Items) >= 3 { // Header + 2 messages
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	tr := GetTranscript()
	if tr.Items == nil || len(*tr.Items) < 3 {
		t.Fatalf("expected at least 3 transcript items after first switch, got %+v", tr.Items)
	}

	// Verify the active session ID is now sess-same-id
	if GetSession().Session == nil || GetSession().Session.ID != "sess-same-id" {
		t.Fatalf("expected active session sess-same-id, got %+v", GetSession().Session)
	}

	// Now call SwitchSession again with the EXACT SAME session ID (e.g. user re-selects active session in /sessions)
	SwitchSession("sess-same-id")

	// Wait for reload
	deadline = time.Now().Add(time.Second)
	var reloadedItems []TranscriptItem
	for time.Now().Before(deadline) {
		tr = GetTranscript()
		if tr.Items != nil {
			var msgs []TranscriptItem

			for _, it := range *tr.Items {
				if it.Kind == TranscriptKindMessage {
					msgs = append(msgs, it)
				}
			}

			if len(msgs) == 2 {
				reloadedItems = msgs
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
	}

	if len(reloadedItems) != 2 {
		t.Fatalf(
			"expected 2 reloaded messages after switching to same session ID, got %d (transcript items: %+v)",
			len(reloadedItems),
			GetTranscript().Items,
		)
	}

	if reloadedItems[0].Data.(Message).ID != "msg-1" || reloadedItems[1].Data.(Message).ID != "msg-2" {
		t.Fatalf("unexpected reloaded message IDs: %+v", reloadedItems)
	}
}

func TestSessionContextStateAndHelpers(t *testing.T) {
	ResetSession()
	defer ResetSession()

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
	SetSession(sess)

	if GetContext().UsedTokens != 15000 {
		t.Errorf("expected GetContext().UsedTokens = 15000, got %d", GetContext().UsedTokens)
	}

	if GetContext().MaxTokens != 200000 {
		t.Errorf("expected GetContext().MaxTokens = 200000, got %d", GetContext().MaxTokens)
	}

	// SendCompact in draft mode (no session) appends "Nothing to compact" notice
	ResetSession()
	SendCompact("")

	tr := GetTranscript()
	if tr.Items == nil || len(*tr.Items) == 0 {
		t.Fatalf("expected transcript item for SendCompact in draft mode")
	}

	lastItem := (*tr.Items)[len(*tr.Items)-1]
	if lastItem.Kind != TranscriptKindNotice {
		t.Errorf("expected Notice transcript item, got %v", lastItem.Kind)
	}

	if d, ok := lastItem.Data.(NoticeData); !ok || d.Text != "Nothing to compact" {
		t.Errorf("expected 'Nothing to compact' notice, got %+v", lastItem.Data)
	}
}

// The tool cache is keyed on the agent the statuses were classified for, and an
// agent-scoped listing that the daemon cannot serve must still leave the browser
// usable instead of retry-looping.
func TestRefreshWorkspaceToolsCachingAndFallback(t *testing.T) {
	ResetApp()
	t.Cleanup(ResetApp)

	var requests []string
	newClient := func(t *testing.T, scopedOK bool) *client.Client {
		t.Helper()
		rt := &mockSessionRoundTripper{handler: func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/v1/workspace/tools" {
				t.Fatalf("unexpected request path: %s", req.URL.Path)
			}
			agent := req.URL.Query().Get("agent")

			requests = append(requests, agent)
			if agent != "" && !scopedOK {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body: io.NopCloser(
						strings.NewReader(`{"error":{"code":"not_found","message":"agent not found"}}`),
					),
					Header: make(http.Header),
				}, nil
			}
			payload, _ := json.Marshal([]api.Tool{{Name: "view", Status: api.ToolStatusEager}})

			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Header:     make(http.Header),
			}, nil
		}}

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

	// A fresh cache for the requested agent skips the fetch entirely.
	SetWorkspaceTools([]api.Tool{{Name: "cached"}}, "main")

	if count, err := defaultStore.refreshWorkspaceToolsForce(
		context.Background(),
		newClient(t, true),
		"main",
		false,
	); err != nil ||
		count != 0 {
		t.Fatalf("fresh cache refresh = (%d, %v), want (0, nil)", count, err)
	}

	if len(requests) != 0 {
		t.Fatalf("fresh cache triggered %d requests, want none", len(requests))
	}

	// A different agent triggers a scoped fetch that replaces the cache.
	count, err := defaultStore.refreshWorkspaceToolsForce(context.Background(), newClient(t, true), "reviewer", false)
	if err != nil || count != 1 {
		t.Fatalf("agent refresh = (%d, %v), want (1, nil)", count, err)
	}

	app := GetApp()
	if app.ToolsAgent != "reviewer" || app.Tools == nil || len(*app.Tools) != 1 {
		t.Fatalf("unexpected cache after scoped fetch: agent=%q tools=%v", app.ToolsAgent, app.Tools)
	}

	// An unresolvable agent falls back to the unscoped catalog but keeps the
	// requested agent as the cache label so the browser stops retrying.
	ResetApp()

	count, err = defaultStore.refreshWorkspaceToolsForce(context.Background(), newClient(t, false), "ghost", false)
	if err != nil {
		t.Fatalf("fallback refresh: %v", err)
	}

	if count != 1 {
		t.Fatalf("fallback refresh count = %d, want 1", count)
	}

	app = GetApp()
	if app.ToolsAgent != "ghost" || app.Tools == nil || len(*app.Tools) != 1 {
		t.Fatalf("unexpected cache after fallback: agent=%q tools=%v", app.ToolsAgent, app.Tools)
	}

	if !app.ToolsFetched {
		t.Fatal("expected fallback to mark the tools as fetched")
	}

	// Forcing a refresh bypasses the fresh-cache check.
	before := len(requests)

	if _, err := defaultStore.refreshWorkspaceToolsForce(
		context.Background(),
		newClient(t, true),
		"ghost",
		true,
	); err != nil {
		t.Fatalf("forced refresh: %v", err)
	}

	if len(requests) <= before {
		t.Fatal("forced refresh did not hit the daemon")
	}

	// Without a client the refresh reports the missing connection.
	if _, err := defaultStore.refreshWorkspaceToolsForce(context.Background(), nil, "main", true); err == nil {
		t.Fatal("expected error when no daemon connection is available")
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
	ResetApp()
	defer ResetApp()

	ResetSession()
	defer ResetSession()

	ClearTranscript()
	defer ClearTranscript()
	defer SetWorkspaceWarnings(nil)
	defer SetWorkspaceMCPServers(nil)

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

	InitSession(context.Background(), c, InitSessionOptions{Agent: "test-agent", Model: "test-model"})

	if warnings := CurrentHeaderData().Warnings; len(warnings) != 0 {
		t.Fatalf("routine warnings must not reach the header: %v", warnings)
	}

	if warnings := transcriptWarnings(t); len(warnings) != 0 {
		t.Fatalf("passive health must not reach the transcript: %v", warnings)
	}
	state := GetApp()

	warnings := (warningSources{workspace: state.Warnings, mcp: state.MCPServers}).warnings()
	if len(warnings) != 3 || warnings[0].Message != "provider warning" ||
		!strings.Contains(warnings[1].Message, "github") ||
		!strings.Contains(warnings[2].Message, "search") {
		t.Fatalf("expected workspace and MCP warnings in the view, got %v", warnings)
	}
}

func TestInitSessionCollectsWarningsAfterMCPServersSettle(t *testing.T) {
	ResetApp()
	defer ResetApp()

	ResetSession()
	defer ResetSession()

	ClearTranscript()
	defer ClearTranscript()
	defer SetWorkspaceWarnings(nil)
	defer SetWorkspaceMCPServers(nil)

	origInterval, origTimeout := defaultStore.mcpSettleInterval, defaultStore.mcpSettleTimeout
	defaultStore.mcpSettleInterval = 50 * time.Millisecond
	defaultStore.mcpSettleTimeout = 2 * time.Second
	t.Cleanup(func() {
		defaultStore.mcpSettleInterval = origInterval
		defaultStore.mcpSettleTimeout = origTimeout
	})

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

	InitSession(t.Context(), c, InitSessionOptions{Agent: "test-agent", Model: "test-model"})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if warnings := (warningSources{mcp: GetApp().MCPServers}).warnings(); len(warnings) == 1 {
			if !strings.Contains(warnings[0].Message, "linear") ||
				!strings.Contains(warnings[0].Message, "requires authentication") {
				t.Fatalf("unexpected warning after settling: %v", warnings)
			}

			if header := CurrentHeaderData().Warnings; len(header) != 0 {
				t.Fatalf("MCP health must never reach the header, got %v", header)
			}

			if notices := transcriptWarnings(t); len(notices) != 0 {
				t.Fatalf("passive MCP health must not reach the transcript: %v", notices)
			}

			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("warning never became available after the server settled")
}

func TestActiveModelIDPrefersResolvedModel(t *testing.T) {
	ResetSession()
	defer ResetSession()

	if got := GetSession().ActiveModelID(); got != "" {
		t.Fatalf("unknown active model = %q, want empty", got)
	}

	defaultStore.session.Set(func(s SessionState) SessionState {
		s.Config = api.SessionConfig{Model: "@fast"}
		return s
	})

	if got := GetSession().ActiveModelID(); got != "@fast" {
		t.Fatalf("draft active model = %q, want the draft setting", got)
	}

	SetSession(&api.Session{Config: api.SessionConfig{Model: "@fast"}})

	if got := GetSession().ActiveModelID(); got != "@fast" {
		t.Fatalf("session active model = %q, want the configured identifier", got)
	}

	SetSession(&api.Session{
		Config: api.SessionConfig{Model: "@fast"},
		Model:  &api.Model{ID: "openai/gpt-5.5"},
	})

	if got := GetSession().ActiveModelID(); got != "openai/gpt-5.5" {
		t.Fatalf("session active model = %q, want the resolved model id", got)
	}

	SetSessionModelInfo(&api.Model{ID: "anthropic/claude"}, nil)

	if got := GetSession().ActiveModelID(); got != "anthropic/claude" {
		t.Fatalf("previewed active model = %q, want the previewed model id", got)
	}

	if got := GetSession().ModelLabel; got != "anthropic/claude" {
		t.Fatalf("model label = %q, want the previewed model label", got)
	}

	SetSessionModelInfo(nil, nil)

	if got := GetSession().ActiveModelID(); got != "openai/gpt-5.5" {
		t.Fatalf("active model after an empty preview = %q, want the session model kept", got)
	}
}

func TestActiveModelIDFollowsResolvedModelChanges(t *testing.T) {
	ResetSession()
	defer ResetSession()

	SetSession(&api.Session{Config: api.SessionConfig{Model: "openai/gpt-5.5"}})
	SetActiveModelID("anthropic/claude")

	if got := GetSession().ActiveModelID(); got != "anthropic/claude" {
		t.Fatalf("active model = %q, want the model the session last switched to", got)
	}
}

func TestQuotaFollowsModel(t *testing.T) {
	ResetSession()
	defer ResetSession()

	SetSession(&api.Session{ID: "s1"})
	SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)

	if !GetSession().ModelQuotaBilled {
		t.Fatal("quota-billed model should flag the session")
	}

	if GetQuota() != nil {
		t.Fatalf("no reading expected yet, got %+v", GetQuota())
	}

	// A reading for another model must not leak into this session's badge.
	SetQuota(api.ModelQuota{Model: "pool/other", Buckets: []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.5}}})

	if GetQuota() != nil {
		t.Fatal("foreign-model reading was accepted")
	}

	reset := time.Now().Add(time.Hour)
	SetQuota(api.ModelQuota{
		Model:    "pool/a",
		Provider: "pool",
		Account:  "dev@example.com",
		Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.94, ResetAt: &reset}},
	})
	q := GetQuota()

	b, ok := q.Bottleneck()
	if q == nil || !ok || q.Provider != "pool" || quotaPercent(b.RemainingFraction) != 94 || b.ResetAt == nil ||
		!b.ResetAt.Equal(reset) ||
		q.Account != "dev@example.com" {
		t.Fatalf("quota reading = %+v", q)
	}

	// Switching to a per-token model clears the window entirely.
	SetSessionModelInfo(&api.Model{ID: "openai/gpt", Name: "GPT"}, nil)

	if GetSession().ModelQuotaBilled || GetQuota() != nil {
		t.Fatalf("stale quota after switching to a priced model: %+v", GetSession().Quota)
	}
}

func TestQuotaClearedOnActiveSessionModelSwitch(t *testing.T) {
	ResetSession()
	defer ResetSession()

	SetSession(&api.Session{ID: "s1"})
	SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)
	SetQuota(
		api.ModelQuota{
			Model:    "pool/a",
			Provider: "pool",
			Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.9}},
		},
	)

	// An update for the same session carrying a different quota-billed model
	// (as /model or SwitchSession delivers via UpdateSession) must drop the
	// previous model's window so the new model's prefetch can run.
	SetSession(&api.Session{ID: "s1", Model: &api.Model{ID: "pool/b", Name: "B", QuotaBilled: true}})

	if GetQuota() != nil {
		t.Fatalf("stale pool/a window survived switch to pool/b: %+v", GetQuota())
	}

	if !GetSession().ModelQuotaBilled {
		t.Fatal("new model should stay flagged quota-billed")
	}

	// Re-applying the same model keeps a settled reading.
	SetQuota(
		api.ModelQuota{
			Model:    "pool/b",
			Provider: "pool",
			Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.5}},
		},
	)
	SetSession(&api.Session{ID: "s1", Model: &api.Model{ID: "pool/b", Name: "B", QuotaBilled: true}})

	if GetQuota() == nil {
		t.Fatal("re-applying the same model dropped its reading")
	}
}

func TestDraftSessionClearsQuota(t *testing.T) {
	ResetSession()
	defer ResetSession()

	SetSession(&api.Session{ID: "s1"})
	SetSessionModelInfo(&api.Model{ID: "pool/a", Name: "A", QuotaBilled: true}, nil)
	SetQuota(
		api.ModelQuota{
			Model:    "pool/a",
			Provider: "pool",
			Buckets:  []api.QuotaBucket{{ID: "5h", RemainingFraction: 0.9}},
		},
	)

	NewDraftSession("")

	if GetSession().ModelQuotaBilled || GetQuota() != nil {
		t.Fatalf("draft session kept quota state: billed=%v quota=%+v", GetSession().ModelQuotaBilled, GetQuota())
	}
}

// TestSwitchSessionRunningSessionSeedsSpinnerImmediately verifies resuming or
// switching to a session the daemon reports as running publishes the running
// spinner and status on the first frame, without waiting for a live SSE event.
func TestSwitchSessionRunningSessionSeedsSpinnerImmediately(t *testing.T) {
	ResetSession()
	ResetStream()
	ClearTranscript()
	FreezeTranscript()

	defer ClearTranscript()
	defer ResetStream()
	defer ResetSession()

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

	defaultStore.sessMu.Lock()
	defaultStore.activeClient = c
	defaultStore.activeCtx = context.Background()

	defaultStore.sessMu.Unlock()
	defer func() {
		defaultStore.sessMu.Lock()
		if defaultStore.streamCancel != nil {
			defaultStore.streamCancel()
			defaultStore.streamCancel = nil
		}
		defaultStore.sessMu.Unlock()
	}()

	SwitchSession("sess-run")

	deadline := time.Now().Add(2 * time.Second)
	var st StreamState
	for time.Now().Before(deadline) {
		st = GetStream()
		if st.Streaming {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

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
	ResetSession()
	ResetStream()
	ClearTranscript()
	FreezeTranscript()

	defer ClearTranscript()
	defer ResetStream()
	defer ResetSession()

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

	defaultStore.sessMu.Lock()
	defaultStore.activeClient = c
	defaultStore.activeCtx = context.Background()

	defaultStore.sessMu.Unlock()
	defer func() {
		defaultStore.sessMu.Lock()
		if defaultStore.streamCancel != nil {
			defaultStore.streamCancel()
			defaultStore.streamCancel = nil
		}
		defaultStore.sessMu.Unlock()
	}()

	SwitchSession("sess-cmd")

	deadline := time.Now().Add(2 * time.Second)
	var st StreamState
	for time.Now().Before(deadline) {
		st = GetStream()
		if st.Streaming {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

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
	UpsertSubagent(api.Session{
		ID:       "sub-commit",
		ParentID: "sess-cmd",
		Title:    "/commit",
		Status:   api.StatusIdle,
		Config:   api.SessionConfig{Agent: "main"},
	})
	defaultStore.refreshSubagentState()

	if st := GetStream(); st.Delegated || !st.Streaming {
		t.Fatalf("expected Delegated to clear while parent turn stays in flight, got %+v", st)
	}

	ApplyEvent(api.Event{
		Type:    api.EventCompleted,
		Payload: api.CompletedEvent{SessionID: "sess-cmd"},
	})

	if st := GetStream(); st.Streaming || st.Delegated {
		t.Fatalf("expected stream to settle after parent completion, got %+v", st)
	}
}

// TestForkSessionSwitchesToFork verifies forking the active session posts the
// fork request against the active session, then switches to the new session.
func TestForkSessionSwitchesToFork(t *testing.T) {
	ResetSession()
	ResetStream()

	ClearTranscript()
	defer ClearTranscript()
	defer ResetStream()
	defer ResetSession()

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

	SetSession(&api.Session{ID: "s1", Title: "Source"})

	defaultStore.sessMu.Lock()
	defaultStore.activeClient = c
	defaultStore.activeCtx = context.Background()

	defaultStore.sessMu.Unlock()
	defer func() {
		defaultStore.sessMu.Lock()
		if defaultStore.streamCancel != nil {
			defaultStore.streamCancel()
			defaultStore.streamCancel = nil
		}
		defaultStore.sessMu.Unlock()
	}()

	ForkSession("", "")

	deadline := time.Now().Add(2 * time.Second)
	var loaded *api.Session
	for time.Now().Before(deadline) {
		if st := GetSession(); st.Session != nil && st.Session.ID == "s2" {
			loaded = st.Session
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	if loaded == nil {
		t.Fatalf("expected switch to forked session s2, got %+v", GetSession().Session)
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
	ResetSession()
	ClearTranscript()

	defer ResetSession()
	defer ClearTranscript()

	defaultStore.sessMu.Lock()
	previousClient := defaultStore.activeClient
	defaultStore.activeClient = nil

	defaultStore.sessMu.Unlock()
	defer func() {
		defaultStore.sessMu.Lock()
		defaultStore.activeClient = previousClient
		defaultStore.sessMu.Unlock()
	}()

	ForkSession("", "")

	st := GetTranscript()
	if st.Items == nil {
		t.Fatal("expected transcript warning items, got none")
	}
	found := false

	for _, it := range *st.Items {
		if nd, ok := it.Data.(NoticeData); ok && nd.Severity == NoticeSeverityWarning &&
			strings.Contains(nd.Text, "no active session to fork") {
			found = true
		}
	}

	if !found {
		t.Errorf("expected warning about forking without an active session, got %+v", *st.Items)
	}
}
