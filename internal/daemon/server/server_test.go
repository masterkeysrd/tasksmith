package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/server"
)

func TestWriteErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   api.ErrorCode
		kind   api.ErrorKind
	}{
		{errs.E(errs.Invalid), 400, "bad_request", errs.Invalid},
		{errs.E(errs.Unauthorized), 401, "unauthorized", errs.Unauthorized},
		{errs.E(errs.Permission), 403, "forbidden", errs.Permission},
		{errs.E(errs.NotFound), 404, "not_found", errs.NotFound},
		{errs.E(errs.Conflict), 409, "conflict", errs.Conflict},
		{broker.ErrNeedSync, 409, api.ErrCodeNeedSync, errs.Conflict},
		{errs.E(errs.TooLarge), 413, "payload_too_large", errs.TooLarge},
		{errs.E(errs.Internal), 500, "internal_error", errs.Internal},
		{fmt.Errorf("subscriber not found"), 500, "internal_error", errs.Internal},
		{errs.E(errs.Unavailable), 503, api.ErrCodeUnavailable, errs.Unavailable},
	} {
		rec := httptest.NewRecorder()
		err := fmt.Errorf("context: %w", tc.err)
		server.WriteError(rec, err)

		var body api.Error
		if decodeErr := json.Unmarshal(rec.Body.Bytes(), &body); decodeErr != nil {
			t.Fatal(decodeErr)
		}

		if rec.Code != tc.status || body.Code != tc.code || body.Kind != tc.kind || body.Message != err.Error() {
			t.Errorf("%v: got %d %+v", err, rec.Code, body)
		}
	}
}

func TestWriteJSON(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{[]byte(`{"raw":true}`), `{"raw":true}`},
		{[]byte(nil), ""},
		{json.RawMessage(nil), "null\n"},
		{nil, ""},
		{map[string]int(nil), "null\n"},
	} {
		rec := httptest.NewRecorder()
		server.WriteJSON(rec, 200, tc.value)

		if got := rec.Body.String(); got != tc.want {
			t.Errorf("%T: got %q, want %q", tc.value, got, tc.want)
		}
	}

	rec := httptest.NewRecorder()
	server.WriteListJSON[int](rec, 200, nil)

	if got := rec.Body.String(); got != "[]\n" {
		t.Errorf("WriteListJSON(nil) = %q, want %q", got, "[]\n")
	}

	rec = httptest.NewRecorder()
	server.WriteListJSON(rec, 200, []int{1, 2})

	if got := rec.Body.String(); got != "[1,2]\n" {
		t.Errorf("WriteListJSON([1,2]) = %q, want %q", got, "[1,2]\n")
	}
}

type failedStreamWriter struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *failedStreamWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, io.ErrClosedPipe
}

func TestTaskOutputStops(t *testing.T) {
	for _, tc := range []struct {
		name           string
		initial, chunk string
		writes         int
	}{
		{"shutdown", "", "", 0},
		{"initial write failure", "history", "", 1},
		{"chunk write failure", "", "output", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockBackend{initial: tc.initial, chunks: make(chan string, 1), doneCh: make(chan struct{})}
			if tc.chunk != "" {
				mock.chunks <- tc.chunk
			}

			if tc.writes == 0 {
				close(mock.doneCh)
			}

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, "GET", "/v1/sessions/s/tasks/id/output", nil)
			w := &failedStreamWriter{ResponseRecorder: httptest.NewRecorder()}
			setupTestServer(mock).ServeHTTP(w, req)

			if ctx.Err() != nil || !mock.streamCanceled || w.writes != tc.writes || w.Flushed {
				t.Fatalf("ctx=%v canceled=%v writes=%d flushed=%v", ctx.Err(), mock.streamCanceled, w.writes, w.Flushed)
			}
		})
	}
}

func TestEmptyWrappedLists(t *testing.T) {
	handler := setupTestServer(&mockBackend{})

	for _, tc := range []struct{ method, path, want string }{
		{"POST", "/v1/events/subscribe", `{"topics":[]}`},
		{"POST", "/v1/events/unsubscribe", `{"topics":[]}`},
		{"GET", "/v1/quotas", `{"providers":[]}`},
		{"GET", "/v1/sessions/s/tasks", `{"tasks":[]}`},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}")))

		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != tc.want {
			t.Errorf("%s: got %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestWorkspaceRoutesRejectMalformedJSON(t *testing.T) {
	handler := setupTestServer(&mockBackend{})

	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/v1/workspace/init"},
		{http.MethodPost, "/v1/providers/verify"},
		{http.MethodPost, "/v1/workspace/trust"},
		{http.MethodPost, "/v1/permissions"},
		{http.MethodDelete, "/v1/permissions"},
	} {
		for _, body := range []string{"{", ""} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(route.method, route.path, strings.NewReader(body)))

			var res api.Error
			if err := json.Unmarshal(
				rec.Body.Bytes(),
				&res,
			); err != nil || rec.Code != 400 ||
				res.Code != "bad_request" {
				t.Fatalf("%s %s: %d %s", route.method, route.path, rec.Code, rec.Body)
			}
		}
	}
}

func TestDecodeErrors(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
		code   api.ErrorCode
	}{
		{"", 400, "bad_request"},
		{"{", 400, "bad_request"},
		{"{}" + strings.Repeat(" ", api.MaxExecFrameBytes), 413, "payload_too_large"},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		_, err := server.DecodeJSON[api.InitWorkspaceRequest](r)
		w := httptest.NewRecorder()
		server.WriteError(w, err)

		var body api.Error
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status || body.Code != tc.code {
			t.Fatalf("got %d %+v: %v", w.Code, body, err)
		}
	}
}

func TestWriteCapabilityError(t *testing.T) {
	w := httptest.NewRecorder()
	server.WriteError(w, &api.Error{
		Kind:    api.ErrKindConflict,
		Code:    api.ErrCodeCapabilityMismatch,
		Details: map[string]any{"model": "text", "missing_modalities": []string{"image"}},
	})

	var body api.Error
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil ||
		body.Message != "" ||
		body.DetailString("model") != "text" ||
		!slices.Equal(body.DetailStrings("missing_modalities"), []string{"image"}) {
		t.Fatalf("got %+v: %v", body, err)
	}
}

type mockBackend struct {
	server.Backend
	chunks         chan string
	initial        string
	streamCanceled bool

	healthResp         *api.HealthResponse
	healthErr          error
	shutdownErr        error
	connectSub         *broker.Subscriber
	connectTopics      []string
	connectErr         error
	subTopics          []string
	subErr             error
	unsubTopics        []string
	unsubErr           error
	doneCh             chan struct{}
	wsResp             *api.Workspace
	wsErr              error
	reloadWsCalled     bool
	reloadWsErr        error
	agentsResp         []api.Agent
	agentsErr          error
	agentResp          *api.Agent
	agentErr           error
	commandsResp       []api.Command
	commandsErr        error
	commandResp        *api.Command
	commandErr         error
	skillsResp         []api.Skill
	skillsErr          error
	skillResp          *api.Skill
	skillErr           error
	rulesResp          []api.Rule
	rulesErr           error
	toolsResp          []api.Tool
	toolsErr           error
	toolsAgent         string
	builtinsResp       []api.BuiltinMCP
	builtinReq         api.EnableBuiltinMCPRequest
	mcpsResp           []api.MCPServer
	mcpsErr            error
	restartMCPServer   api.MCPServer
	restartMCPErr      error
	restartMCPName     string
	authMCPResp        api.MCPAuthResponse
	authMCPErr         error
	authMCPName        string
	authCallbackReq    api.MCPAuthCallbackRequest
	authCallbackErr    error
	authCallbackName   string
	mcpPromptResp      api.MCPPromptResponse
	mcpPromptErr       error
	mcpPromptServer    string
	mcpPromptName      string
	mcpPromptReq       api.MCPPromptRequest
	mcpResourceResp    api.MCPResourceResponse
	mcpResourceErr     error
	mcpResourceServer  string
	mcpResourceReq     api.MCPResourceRequest
	allowPolicyServer  api.MCPServer
	allowPolicyErr     error
	allowPolicyName    string
	allowPolicyReq     api.MCPAllowPolicyRequest
	modelsResp         []api.Model
	modelsErr          error
	modelResp          *api.Model
	modelErr           error
	modelQuotaResp     *api.ModelQuota
	modelQuotaErr      error
	quotaSnapshotsResp *api.QuotaSnapshotResponse
	quotaSnapshotsErr  error
	permsResp          *api.PermissionsResponse
	permsErr           error
	sandboxResp        *api.SandboxResponse
	sandboxErr         error
	updateSandboxErr   error
	updateSandboxReq   api.UpdateSandboxRequest
	updateSandboxWS    string
	getSandboxCalled   int
	settingsResp       *api.SettingsResponse
	settingsErr        error
	updateSettingsErr  error
	updateSettingsReq  api.UpdateSettingsRequest
	updateSettingsWS   string
	getSettingsCalled  int
	createSessResp     *api.Session
	createSessCreated  bool
	createSessErr      error
	previewSessResp    *api.SessionPreview
	previewSessErr     error
	listSessResp       []api.Session
	listSessErr        error
	getSessResp        *api.Session
	getSessErr         error
	updateSessResp     *api.Session
	updateSessErr      error
	latestSessResp     *api.Session
	latestSessErr      error
	forkSessResp       *api.Session
	forkSessErr        error
	deleteSessErr      error
	timelineResp       []api.TimelineEntry
	mediaList          api.MediaList
	mediaListErr       error
	mediaListOpts      api.MediaListOptions
	mediaData          []byte
	mediaItem          api.MediaItem
	mediaErr           error
	mediaSHA           string
	timelineErr        error
	sendErr            error
	cancelErr          error
	popQueueResp       []api.QueueItem
	popQueueErr        error
	changesResp        []api.FileChange
	changesErr         error
	diffResp           *api.DiffResponse
	diffErr            error
	revertErr          error
	filesResp          []api.WorkspaceFile
	filesErr           error
	filesReq           api.ListFilesRequest
}

func (m *mockBackend) Health(ctx context.Context) (*api.HealthResponse, error) {
	return m.healthResp, m.healthErr
}

func (m *mockBackend) Shutdown(ctx context.Context) error {
	return m.shutdownErr
}

func (m *mockBackend) AddSubscriber(
	ctx context.Context,
	subscriberID, since string,
	topics ...string,
) (*broker.Subscriber, []string, error) {
	return m.connectSub, m.connectTopics, m.connectErr
}

func (m *mockBackend) RemoveSubscriber(sub *broker.Subscriber) {}

func (m *mockBackend) FormatEvent(msg broker.Message) (api.Event, error) {
	if payload, ok := msg.Event.(api.EventPayload); ok {
		return api.Event{
			ID:      msg.ID,
			Type:    api.EventType(payload.EventType()),
			Topic:   msg.Topic,
			Payload: payload,
		}, nil
	}

	return api.Event{ID: msg.ID}, nil
}

func (m *mockBackend) Subscribe(ctx context.Context, subscriberID, since string, topics ...string) ([]string, error) {
	return m.subTopics, m.subErr
}

func (m *mockBackend) Unsubscribe(ctx context.Context, subscriberID string, topics ...string) ([]string, error) {
	return m.unsubTopics, m.unsubErr
}

func (m *mockBackend) StreamTaskOutput(context.Context, string, string, string) (<-chan string, string, func(), error) {
	return m.chunks, m.initial, func() { m.streamCanceled = true }, nil
}

func (m *mockBackend) Tasks(context.Context, string, string) ([]api.Task, error) {
	return nil, nil
}

func (m *mockBackend) Done() <-chan struct{} {
	if m.doneCh == nil {
		ch := make(chan struct{})
		return ch
	}

	return m.doneCh
}

func (m *mockBackend) GetWorkspace(ctx context.Context, workspace string) (*api.Workspace, error) {
	return m.wsResp, m.wsErr
}

func (m *mockBackend) PreviewSession(
	ctx context.Context,
	workspace string,
	req api.PreviewSessionRequest,
) (*api.SessionPreview, error) {
	return m.previewSessResp, m.previewSessErr
}

func (m *mockBackend) ReloadWorkspace(ctx context.Context, workspace string) error {
	m.reloadWsCalled = true
	return m.reloadWsErr
}

func (m *mockBackend) ListAgents(ctx context.Context, workspace string) ([]api.Agent, error) {
	return m.agentsResp, m.agentsErr
}

func (m *mockBackend) GetAgent(ctx context.Context, workspace, name string) (*api.Agent, error) {
	return m.agentResp, m.agentErr
}

func (m *mockBackend) ListCommands(ctx context.Context, workspace string) ([]api.Command, error) {
	return m.commandsResp, m.commandsErr
}

func (m *mockBackend) GetCommand(ctx context.Context, workspace, name string) (*api.Command, error) {
	return m.commandResp, m.commandErr
}

func (m *mockBackend) ListSkills(ctx context.Context, workspace string) ([]api.Skill, error) {
	return m.skillsResp, m.skillsErr
}

func (m *mockBackend) GetSkill(ctx context.Context, workspace, name string) (*api.Skill, error) {
	return m.skillResp, m.skillErr
}

func (m *mockBackend) ListRules(ctx context.Context, workspace string) ([]api.Rule, error) {
	return m.rulesResp, m.rulesErr
}

func (m *mockBackend) ListTools(ctx context.Context, workspace, agent string) ([]api.Tool, error) {
	m.toolsAgent = agent
	return m.toolsResp, m.toolsErr
}

func (m *mockBackend) ListBuiltinMCPs(context.Context, string) ([]api.BuiltinMCP, error) {
	return m.builtinsResp, m.mcpsErr
}

func (m *mockBackend) EnableBuiltinMCP(
	_ context.Context,
	_ string,
	req api.EnableBuiltinMCPRequest,
) ([]api.MCPServer, error) {
	m.builtinReq = req
	return m.mcpsResp, m.mcpsErr
}

func (m *mockBackend) ListMCPs(ctx context.Context, workspace string) ([]api.MCPServer, error) {
	return m.mcpsResp, m.mcpsErr
}

func (m *mockBackend) RestartMCP(ctx context.Context, workspace, name string) (api.MCPServer, error) {
	m.restartMCPName = name
	return m.restartMCPServer, m.restartMCPErr
}

func (m *mockBackend) AuthenticateMCP(ctx context.Context, workspace, name string) (api.MCPAuthResponse, error) {
	m.authMCPName = name
	return m.authMCPResp, m.authMCPErr
}

func (m *mockBackend) CompleteMCPAuth(
	ctx context.Context,
	workspace, name string,
	req api.MCPAuthCallbackRequest,
) error {
	m.authCallbackName = name
	m.authCallbackReq = req

	return m.authCallbackErr
}

func (m *mockBackend) GetMCPPrompt(
	ctx context.Context,
	workspace, name, prompt string,
	req api.MCPPromptRequest,
) (api.MCPPromptResponse, error) {
	m.mcpPromptServer = name
	m.mcpPromptName = prompt
	m.mcpPromptReq = req

	return m.mcpPromptResp, m.mcpPromptErr
}

func (m *mockBackend) ReadMCPResource(
	ctx context.Context,
	workspace, name string,
	req api.MCPResourceRequest,
) (api.MCPResourceResponse, error) {
	m.mcpResourceServer = name
	m.mcpResourceReq = req

	return m.mcpResourceResp, m.mcpResourceErr
}

func (m *mockBackend) AllowMCPPolicy(
	ctx context.Context,
	workspace, name string,
	req api.MCPAllowPolicyRequest,
) (api.MCPServer, error) {
	m.allowPolicyName = name
	m.allowPolicyReq = req

	return m.allowPolicyServer, m.allowPolicyErr
}

func (m *mockBackend) ListModels(ctx context.Context, workspace string) ([]api.Model, error) {
	return m.modelsResp, m.modelsErr
}

func (m *mockBackend) GetModel(ctx context.Context, workspace, id string) (*api.Model, error) {
	return m.modelResp, m.modelErr
}

func (m *mockBackend) GetModelQuota(ctx context.Context, workspace, id string) (*api.ModelQuota, error) {
	return m.modelQuotaResp, m.modelQuotaErr
}

func (m *mockBackend) GetQuotaSnapshots(ctx context.Context, workspace string) (*api.QuotaSnapshotResponse, error) {
	return m.quotaSnapshotsResp, m.quotaSnapshotsErr
}

func (m *mockBackend) GetPermissions(ctx context.Context, workspace string) (*api.PermissionsResponse, error) {
	return m.permsResp, m.permsErr
}

func (m *mockBackend) AddPermissionRule(
	ctx context.Context,
	workspace string,
	req api.PermissionRuleRequest,
) (*api.PermissionsResponse, error) {
	return m.permsResp, m.permsErr
}

func (m *mockBackend) RemovePermissionRule(
	ctx context.Context,
	workspace string,
	req api.PermissionRuleRequest,
) (*api.PermissionsResponse, error) {
	return m.permsResp, m.permsErr
}

func (m *mockBackend) GetSandbox(ctx context.Context, workspace string) (*api.SandboxResponse, error) {
	m.getSandboxCalled++
	return m.sandboxResp, m.sandboxErr
}

func (m *mockBackend) UpdateSandbox(
	ctx context.Context,
	workspace string,
	req api.UpdateSandboxRequest,
) (*api.SandboxResponse, error) {
	m.updateSandboxReq = req

	m.updateSandboxWS = workspace
	if m.updateSandboxErr != nil {
		return nil, m.updateSandboxErr
	}

	return m.sandboxResp, m.sandboxErr
}

func (m *mockBackend) GetSettings(ctx context.Context, workspace string) (*api.SettingsResponse, error) {
	m.getSettingsCalled++
	return m.settingsResp, m.settingsErr
}

func (m *mockBackend) UpdateSettings(
	ctx context.Context,
	workspace string,
	req api.UpdateSettingsRequest,
) (*api.SettingsResponse, error) {
	m.updateSettingsReq = req
	m.updateSettingsWS = workspace

	if m.updateSettingsErr != nil {
		return nil, m.updateSettingsErr
	}

	return m.settingsResp, m.settingsErr
}

func (m *mockBackend) CreateSession(
	ctx context.Context,
	workspace string,
	req api.CreateSessionRequest,
) (*api.Session, bool, error) {
	return m.createSessResp, m.createSessCreated, m.createSessErr
}

func (m *mockBackend) ListSessions(ctx context.Context, workspace string) ([]api.Session, error) {
	return m.listSessResp, m.listSessErr
}

func (m *mockBackend) GetSession(ctx context.Context, workspace, id string) (*api.Session, error) {
	return m.getSessResp, m.getSessErr
}

func (m *mockBackend) UpdateSession(
	ctx context.Context,
	workspace, id string,
	req api.UpdateSessionRequest,
) (*api.Session, error) {
	return m.updateSessResp, m.updateSessErr
}

func (m *mockBackend) LatestSession(ctx context.Context, workspace string) (*api.Session, error) {
	return m.latestSessResp, m.latestSessErr
}

func (m *mockBackend) ForkSession(
	ctx context.Context,
	workspace, id string,
	req api.ForkSessionRequest,
) (*api.Session, error) {
	return m.forkSessResp, m.forkSessErr
}

func (m *mockBackend) DeleteSession(ctx context.Context, workspace, id string) error {
	return m.deleteSessErr
}

func (m *mockBackend) Timeline(ctx context.Context, workspace, id string) ([]api.TimelineEntry, error) {
	return m.timelineResp, m.timelineErr
}

func (m *mockBackend) Send(ctx context.Context, workspace, id string, req api.SendRequest) error {
	return m.sendErr
}

func (m *mockBackend) UploadMedia(
	ctx context.Context,
	workspace, id, mimeType, filename string,
	data []byte,
) (*api.Media, error) {
	return &api.Media{}, nil
}

func (m *mockBackend) ListMedia(
	ctx context.Context,
	workspace, id string,
	opts api.MediaListOptions,
) (api.MediaList, error) {
	m.mediaListOpts = opts

	return m.mediaList, m.mediaListErr
}

func (m *mockBackend) ReadMedia(ctx context.Context, workspace, id, sha256 string) ([]byte, api.MediaItem, error) {
	m.mediaSHA = sha256

	return m.mediaData, m.mediaItem, m.mediaErr
}

func (m *mockBackend) Cancel(ctx context.Context, workspace, id string) error {
	return m.cancelErr
}

func (m *mockBackend) PopQueue(ctx context.Context, workspace, id string) ([]api.QueueItem, error) {
	return m.popQueueResp, m.popQueueErr
}

func (m *mockBackend) Changes(ctx context.Context, workspace, id string) ([]api.FileChange, error) {
	return m.changesResp, m.changesErr
}

func (m *mockBackend) Diff(ctx context.Context, workspace, id, path, entryID string) (*api.DiffResponse, error) {
	return m.diffResp, m.diffErr
}

func (m *mockBackend) Revert(ctx context.Context, workspace, id string, req api.RevertRequest) error {
	return m.revertErr
}

func (m *mockBackend) ListWorkspaceFiles(
	ctx context.Context,
	workspace string,
	req api.ListFilesRequest,
) ([]api.WorkspaceFile, error) {
	m.filesReq = req
	return m.filesResp, m.filesErr
}

func setupTestServer(mock *mockBackend) http.Handler {
	srv := server.NewServer(log.Default())

	return srv.CreateMux(
		context.Background(),
		server.NewSystemRouter(mock),
		server.NewEventRouter(mock),
		server.NewWorkspaceRouter(mock),
		server.NewMCPRouter(mock),
		server.NewSessionRouter(mock),
	)
}

func TestQuotaRoute(t *testing.T) {
	reset := time.Now().Add(time.Hour).UTC().Truncate(time.Second)

	t.Run("reports quota", func(t *testing.T) {
		mock := &mockBackend{modelQuotaResp: &api.ModelQuota{
			Model: "antigravity/gemini-pro",
			Buckets: []api.QuotaBucket{
				{ID: "5h", RemainingFraction: 0.75, ResetAt: &reset},
			},
		}}
		handler := setupTestServer(mock)

		req := httptest.NewRequest(http.MethodGet, "/v1/quotas?model=antigravity/gemini-pro", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("quota status = %d, want 200", rec.Code)
		}

		var quota api.ModelQuota
		if err := json.Unmarshal(rec.Body.Bytes(), &quota); err != nil {
			t.Fatalf("unmarshal quota: %v", err)
		}

		if len(quota.Buckets) != 1 || quota.Buckets[0].RemainingFraction != 0.75 {
			t.Errorf("Buckets = %+v, want RemainingFraction=0.75", quota.Buckets)
		}
	})

	t.Run("reports workspace quota snapshots without model parameter", func(t *testing.T) {
		mock := &mockBackend{quotaSnapshotsResp: &api.QuotaSnapshotResponse{
			Providers: []api.ProviderQuotaSnapshot{{
				Provider: "antigravity",
				Buckets:  map[string]api.QuotaBucket{"5h": {ID: "5h", RemainingFraction: 0.8}},
				Models:   map[string][]string{"antigravity/gemini-pro": {"5h"}},
			}},
		}}
		handler := setupTestServer(mock)

		req := httptest.NewRequest(http.MethodGet, "/v1/quotas", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("snapshot status = %d, want 200", rec.Code)
		}

		var snap api.QuotaSnapshotResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("unmarshal snapshot: %v", err)
		}

		if len(snap.Providers) != 1 || snap.Providers[0].Provider != "antigravity" {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}
	})

	t.Run("no content without quota", func(t *testing.T) {
		handler := setupTestServer(&mockBackend{})

		req := httptest.NewRequest(http.MethodGet, "/v1/quotas?model=openai/gpt-5.5", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("quota status = %d, want 204", rec.Code)
		}
	})

	t.Run("empty model parameter", func(t *testing.T) {
		handler := setupTestServer(&mockBackend{})

		req := httptest.NewRequest(http.MethodGet, "/v1/quotas?model=", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("quota status = %d, want 400", rec.Code)
		}
	})

	t.Run("serializes provider quota errors in snapshot response", func(t *testing.T) {
		mock := &mockBackend{quotaSnapshotsResp: &api.QuotaSnapshotResponse{
			Providers: []api.ProviderQuotaSnapshot{
				{
					Provider: "antigravity",
					Account:  "user@example.com",
					Error: &api.QuotaError{
						Kind:    api.QuotaErrorAuth,
						Message: `Provider "antigravity" requires sign-in.`,
						Action:  api.QuotaActionSignIn,
					},
				},
				{
					Provider: "copilot",
					Buckets:  map[string]api.QuotaBucket{"chat": {ID: "chat", RemainingFraction: 0.6}},
				},
			},
		}}
		handler := setupTestServer(mock)

		req := httptest.NewRequest(http.MethodGet, "/v1/quotas", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("snapshot status = %d, want 200", rec.Code)
		}

		var snap api.QuotaSnapshotResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("unmarshal snapshot: %v", err)
		}

		if len(snap.Providers) != 2 || snap.Providers[0].Error == nil {
			t.Fatalf("unexpected snapshot: %+v", snap)
		}

		if snap.Providers[0].Error.Kind != api.QuotaErrorAuth ||
			snap.Providers[0].Error.Action != api.QuotaActionSignIn {
			t.Fatalf("provider error = %+v", snap.Providers[0].Error)
		}
	})

	t.Run("returns structured error on model quota failure", func(t *testing.T) {
		mock := &mockBackend{
			modelQuotaErr: errs.E(
				errs.Unavailable,
				api.ErrCodeQuotaUnavailable,
				errs.Details{
					"quota_error_kind":   string(api.QuotaErrorNetwork),
					"quota_error_action": string(api.QuotaActionRetry),
				},
				"Quota request timed out.",
			),
		}
		handler := setupTestServer(mock)

		req := httptest.NewRequest(http.MethodGet, "/v1/quotas?model=antigravity/gemini-pro", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("quota status = %d, want 503", rec.Code)
		}

		var apiErr api.Error
		if err := json.Unmarshal(rec.Body.Bytes(), &apiErr); err != nil {
			t.Fatalf("unmarshal api error: %v", err)
		}

		qe, ok := apiErr.QuotaError()
		if !ok || qe.Kind != api.QuotaErrorNetwork || qe.Action != api.QuotaActionRetry {
			t.Fatalf("QuotaError() = %+v, ok=%v (raw=%+v)", qe, ok, apiErr)
		}
	})
}

func TestMuxFallbackRouteNotFound(t *testing.T) {
	mock := &mockBackend{}
	handler := setupTestServer(mock)

	req := httptest.NewRequest(http.MethodGet, "/v1/nonexistent", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	var errResp api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}

	if errResp.Code != "route_not_found" {
		t.Errorf("code = %q, want route_not_found", errResp.Code)
	}
}

func TestSystemRouterHealthAndShutdown(t *testing.T) {
	mock := &mockBackend{
		healthResp: &api.HealthResponse{
			PID:        1234,
			StartedAt:  time.Now().UTC(),
			Workspaces: []string{"/workspace"},
		},
	}
	handler := setupTestServer(mock)

	// Health
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", rec.Code)
	}

	var health api.HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("unmarshal health: %v", err)
	}

	if health.PID != 1234 || len(health.Workspaces) != 1 {
		t.Errorf("health = %+v", health)
	}

	// Shutdown
	req = httptest.NewRequest(http.MethodPost, "/v1/shutdown", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("shutdown status = %d, want 200", rec.Code)
	}
}

func TestWorkspaceRouterEndpoints(t *testing.T) {
	mock := &mockBackend{
		wsResp: &api.Workspace{Name: "ts-ws", RootDir: "/ws"},
		agentsResp: []api.Agent{
			{Name: "main", DisplayName: "Main Agent"},
		},
		agentResp: &api.Agent{Name: "main", DisplayName: "Main Agent"},
		commandsResp: []api.Command{
			{Name: "refactor", DisplayName: "Refactor Code"},
		},
		commandResp: &api.Command{Name: "refactor", DisplayName: "Refactor Code"},
		skillsResp: []api.Skill{
			{Name: "git-release", DisplayName: "Git Release"},
		},
		skillResp: &api.Skill{Name: "git-release", DisplayName: "Git Release"},
		modelsResp: []api.Model{
			{ID: "anthropic/claude-3-5-sonnet", Name: "claude-3-5-sonnet"},
		},
		modelResp: &api.Model{ID: "anthropic/claude-3-5-sonnet", Name: "claude-3-5-sonnet"},
	}
	handler := setupTestServer(mock)

	// Workspace
	req := httptest.NewRequest(http.MethodGet, "/v1/workspace", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get workspace status = %d", rec.Code)
	}

	// Reload Workspace
	req = httptest.NewRequest(http.MethodPost, "/v1/workspace/reload", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !mock.reloadWsCalled {
		t.Fatalf("reload workspace status = %d, called = %v", rec.Code, mock.reloadWsCalled)
	}

	// Agents
	req = httptest.NewRequest(http.MethodGet, "/v1/agents", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("list agents status = %d", rec.Code)
	}

	// Get Agent
	req = httptest.NewRequest(http.MethodGet, "/v1/agents/main", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get agent status = %d", rec.Code)
	}

	// Commands
	req = httptest.NewRequest(http.MethodGet, "/v1/commands", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("list commands status = %d", rec.Code)
	}

	// Get Command
	req = httptest.NewRequest(http.MethodGet, "/v1/commands/refactor", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get command status = %d", rec.Code)
	}

	// Skills
	req = httptest.NewRequest(http.MethodGet, "/v1/skills", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("list skills status = %d", rec.Code)
	}

	// Get Skill
	req = httptest.NewRequest(http.MethodGet, "/v1/skills/git-release", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get skill status = %d", rec.Code)
	}

	// Models
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("list models status = %d", rec.Code)
	}

	// Get Model wildcard {id...}
	req = httptest.NewRequest(http.MethodGet, "/v1/models/anthropic/claude-3-5-sonnet", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get model status = %d", rec.Code)
	}

	// Permissions
	mock.permsResp = &api.PermissionsResponse{
		Project: api.Permissions{Allow: []string{"bash(go *)"}},
		Global:  api.Permissions{Deny: []string{"bash(rm *)"}},
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/permissions", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get permissions status = %d", rec.Code)
	}

	// Add Permission Rule
	req = httptest.NewRequest(
		http.MethodPost,
		"/v1/permissions",
		strings.NewReader(`{"scope":"project","effect":"allow","rule":"bash(ls *)"}`),
	)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("post permission rule status = %d", rec.Code)
	}

	// Remove Permission Rule
	req = httptest.NewRequest(
		http.MethodDelete,
		"/v1/permissions",
		strings.NewReader(`{"scope":"project","effect":"allow","rule":"bash(ls *)"}`),
	)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("delete permission rule status = %d", rec.Code)
	}
}

func TestSandboxRoutes(t *testing.T) {
	ws := t.TempDir()
	wsAgents := filepath.Join(ws, ".agents")
	enabled := true
	mock := &mockBackend{
		sandboxResp: &api.SandboxResponse{
			Global:    api.SandboxSettings{Mode: api.SandboxNative},
			Project:   api.SandboxSettings{AllowUnsandboxed: &enabled},
			Effective: api.SandboxSettings{Mode: api.SandboxNative, AllowUnsandboxed: &enabled},
			Availability: api.SandboxAvailability{
				Available: true,
				Backend:   "seatbelt",
			},
			ResolvedPaths: api.SandboxResolvedPaths{
				WorkDir:   ws,
				DenyWrite: []string{wsAgents},
			},
		},
	}
	handler := setupTestServer(mock)

	// GET returns the full posture.
	req := httptest.NewRequest(http.MethodGet, "/v1/sandbox", nil)
	req.Header.Set(api.HeaderCWD, ws)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get sandbox status = %d", rec.Code)
	}

	var getResp api.SandboxResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("decode get sandbox body: %v", err)
	}

	if getResp.Effective.Mode != api.SandboxNative || getResp.Effective.AllowUnsandboxed == nil ||
		!*getResp.Effective.AllowUnsandboxed {
		t.Errorf("effective settings = %+v, want native with allowUnsandboxed true", getResp.Effective)
	}

	if !getResp.Availability.Available || getResp.Availability.Backend != "seatbelt" {
		t.Errorf("availability = %+v, want available seatbelt", getResp.Availability)
	}

	if len(getResp.ResolvedPaths.DenyWrite) != 1 || getResp.ResolvedPaths.DenyWrite[0] != wsAgents {
		t.Errorf("resolved denyWrite = %v", getResp.ResolvedPaths.DenyWrite)
	}

	// PUT persists one scope and echoes the refreshed posture.
	mock.updateSandboxErr = nil
	req = httptest.NewRequest(http.MethodPut, "/v1/sandbox",
		strings.NewReader(`{"scope":"project","settings":{"mode":"local","excludedCommands":["git commit *"]}}`))
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("put sandbox status = %d body=%s", rec.Code, rec.Body.String())
	}

	if mock.updateSandboxWS != ws {
		t.Errorf("update workspace = %q, want %q", mock.updateSandboxWS, ws)
	}

	if mock.updateSandboxReq.Scope != api.ScopeProject || mock.updateSandboxReq.Settings.Mode != api.SandboxLocal {
		t.Errorf("update request = %+v", mock.updateSandboxReq)
	}

	if len(mock.updateSandboxReq.Settings.ExcludedCommands) != 1 ||
		mock.updateSandboxReq.Settings.ExcludedCommands[0] != "git commit *" {
		t.Errorf("excludedCommands = %v", mock.updateSandboxReq.Settings.ExcludedCommands)
	}

	// PUT with an invalid JSON body maps to 400.
	req = httptest.NewRequest(http.MethodPut, "/v1/sandbox", strings.NewReader(`{invalid`))
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("put sandbox invalid body status = %d, want 400", rec.Code)
	}

	// Backend validation failures (invalid scope/path/pattern) map to 400.
	mock.updateSandboxErr = fmt.Errorf("%w: %q", sandboxcfg.ErrInvalidScope, "session")
	req = httptest.NewRequest(http.MethodPut, "/v1/sandbox", strings.NewReader(`{"scope":"session","settings":{}}`))
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("put sandbox invalid scope status = %d, want 400", rec.Code)
	}

	var errResp api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("decode error body: %v", err)
	}

	if errResp.Code != "bad_request" {
		t.Errorf("error code = %q, want bad_request", errResp.Code)
	}

	mock.updateSandboxErr = fmt.Errorf("%w: unsupported sandbox mode %q", sandboxcfg.ErrInvalidValue, "docker")
	req = httptest.NewRequest(
		http.MethodPut,
		"/v1/sandbox",
		strings.NewReader(`{"scope":"project","settings":{"mode":"docker"}}`),
	)
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("put sandbox invalid mode status = %d, want 400", rec.Code)
	}

	// GET backend errors keep their envelope status.
	mock.sandboxErr = &api.Error{
		Kind:    api.ErrKindInternal,
		Code:    "internal_error",
		Message: "sandbox manager unavailable",
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/sandbox", nil)
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("get sandbox error status = %d, want 500", rec.Code)
	}
}

func TestWorkspaceRouterSettingsEndpoints(t *testing.T) {
	commit := api.DefaultCommitAttribution
	pr := ""
	tips := true
	icons := api.DefaultIconsMode

	mock := &mockBackend{
		settingsResp: &api.SettingsResponse{
			Global: api.Settings{
				Attribution: &api.AttributionSettings{Commit: &commit},
				CLI:         &api.CLISettings{Tips: &tips, Icons: &icons},
			},
			Effective: api.Settings{
				Attribution: &api.AttributionSettings{Commit: &commit, PR: &pr},
				Prompts: &api.PromptSettings{
					Features: map[string]bool{"mermaid": true, "math": true},
					Append:   []string{},
				},
				CLI:   &api.CLISettings{Tips: &tips, Icons: &icons},
				Shell: &api.ShellSettings{Program: new(api.DefaultShell)},
			},
			Defaults: api.SettingsDefaults{
				CommitAttribution: api.DefaultCommitAttribution,
				PRAttribution:     api.DefaultPRAttribution,
				TipsDefault:       true,
				IconsDefault:      api.DefaultIconsMode,
				ShellDefault:      api.DefaultShell,
			},
			Paths: api.SettingsPaths{
				Global:  "~/.config/tasksmith/settings.json",
				Project: "~/.local/share/tasksmith/workspaces/hash/settings.json",
			},
		},
	}
	ws := t.TempDir()
	handler := setupTestServer(mock)

	// GET /v1/settings
	req := httptest.NewRequest(http.MethodGet, "/v1/settings", nil)
	req.Header.Set(api.HeaderCWD, ws)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get settings status = %d", rec.Code)
	}

	var getResp api.SettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("decode settings body: %v", err)
	}

	if !getResp.Effective.CLI.TipsEnabled() || getResp.Paths.Global == "" {
		t.Fatalf("unexpected settings response: %+v", getResp)
	}

	// PATCH /v1/settings with explicit set and null reset
	patchBody := `{"scope":"project","attribution":{"commit":null,"pr":"Custom PR"},` +
		`"prompts":{"features":{"mermaid":false},"append":["Keep concise."]},"shell":{"program":"pwsh"}}`
	req = httptest.NewRequest(http.MethodPatch, "/v1/settings", strings.NewReader(patchBody))
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("patch settings status = %d body=%s", rec.Code, rec.Body.String())
	}

	if mock.updateSettingsWS != ws || mock.updateSettingsReq.Scope != api.ScopeProject {
		t.Fatalf("unexpected updateSettings target: ws=%q req=%+v", mock.updateSettingsWS, mock.updateSettingsReq)
	}

	if !mock.updateSettingsReq.Attribution.Commit.Set || mock.updateSettingsReq.Attribution.Commit.Value != nil {
		t.Fatalf("expected commit reset, got %+v", mock.updateSettingsReq.Attribution.Commit)
	}

	if !mock.updateSettingsReq.Attribution.PR.Set ||
		mock.updateSettingsReq.Attribution.PR.Value == nil ||
		*mock.updateSettingsReq.Attribution.PR.Value != "Custom PR" {
		t.Fatalf("expected pr set, got %+v", mock.updateSettingsReq.Attribution.PR)
	}

	if mock.updateSettingsReq.Shell == nil ||
		!mock.updateSettingsReq.Shell.Program.Set ||
		mock.updateSettingsReq.Shell.Program.Value == nil ||
		*mock.updateSettingsReq.Shell.Program.Value != "pwsh" {
		t.Fatalf("expected shell.program set to pwsh, got %+v", mock.updateSettingsReq.Shell)
	}

	// PATCH with invalid JSON maps to 400.
	req = httptest.NewRequest(http.MethodPatch, "/v1/settings", strings.NewReader(`{bad`))
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch invalid JSON status = %d, want 400", rec.Code)
	}

	// Backend validation error maps to 400.
	mock.updateSettingsErr = &api.Error{
		Kind:    api.ErrKindInvalid,
		Code:    api.ErrCodeBadRequest,
		Message: "invalid settings scope",
	}
	req = httptest.NewRequest(http.MethodPatch, "/v1/settings", strings.NewReader(`{"scope":"session"}`))
	req.Header.Set(api.HeaderCWD, ws)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch invalid scope status = %d, want 400", rec.Code)
	}
}

func TestWorkspaceRouterToolsEndpoint(t *testing.T) {
	mock := &mockBackend{
		toolsResp: []api.Tool{
			{
				Name:        "view",
				DisplayName: "View File",
				Namespace:   "system",
				Scope:       "Builtin",
				Annotations: api.ToolAnnotation{IsReadOnly: true, IsIdempotent: true},
				Tokens:      180,
			},
			{
				Name:        "linter",
				Description: "Lint the workspace",
				Namespace:   "workspace",
				Scope:       "Workspace",
				Command:     []string{"golangci-lint", "run"},
				Annotations: api.ToolAnnotation{IsDangerous: true, UserHint: "Lint workspace"},
				Status:      api.ToolStatusDeferred,
			},
		},
	}
	handler := setupTestServer(mock)

	req := httptest.NewRequest(http.MethodGet, "/v1/workspace/tools?agent=main", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("list tools status = %d, want 200", rec.Code)
	}

	if mock.toolsAgent != "main" {
		t.Errorf("agent query param = %q, want main", mock.toolsAgent)
	}

	var tools []api.Tool
	if err := json.Unmarshal(rec.Body.Bytes(), &tools); err != nil {
		t.Fatalf("unmarshal tools: %v", err)
	}

	if len(tools) != 2 || tools[0].Name != "view" || tools[1].Name != "linter" {
		t.Fatalf("tools = %+v", tools)
	}

	if tools[0].Scope != "Builtin" || !tools[0].Annotations.IsReadOnly || tools[0].Tokens != 180 {
		t.Errorf("tools[0] = %+v", tools[0])
	}

	if !slices.Equal(tools[1].Command, []string{"golangci-lint", "run"}) || !tools[1].Annotations.IsDangerous {
		t.Errorf("tools[1] = %+v", tools[1])
	}

	if tools[1].Status != api.ToolStatusDeferred {
		t.Errorf("tools[1].Status = %q, want %q", tools[1].Status, api.ToolStatusDeferred)
	}

	// Backend failures surface as an API error envelope.
	mock.toolsErr = &api.Error{Kind: api.ErrKindInternal, Code: "internal", Message: "workspace unavailable"}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/workspace/tools", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("list tools error status = %d, want 500", rec.Code)
	}

	var errResp api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}

	if errResp.Code != "internal" {
		t.Errorf("error code = %q, want internal", errResp.Code)
	}
}

func TestSessionRouterEndpoints(t *testing.T) {
	mock := &mockBackend{
		createSessResp:    &api.Session{ID: "sess-1", Title: "Test"},
		createSessCreated: true,
		getSessResp:       &api.Session{ID: "sess-1", Title: "Test"},
		timelineResp: []api.TimelineEntry{
			{ID: "entry-1", SessionID: "sess-1", Kind: api.TimelineKindMessage},
		},
	}
	handler := setupTestServer(mock)

	// Create Session
	req := httptest.NewRequest(http.MethodPost, "/v1/sessions", strings.NewReader(`{"title":"Test"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("create session status = %d, want 201", rec.Code)
	}

	// Preview Session
	req = httptest.NewRequest(http.MethodPost, "/v1/sessions/preview", strings.NewReader(`{"config":{"agent":"main"}}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("preview session status = %d, want 200", rec.Code)
	}

	// Get Session
	req = httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("get session status = %d", rec.Code)
	}

	// Timeline
	req = httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/timeline", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("timeline status = %d", rec.Code)
	}

	// Send
	req = httptest.NewRequest(http.MethodPost, "/v1/sessions/sess-1/send", strings.NewReader(`{"content":"hello"}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("send status = %d, want 202", rec.Code)
	}

	// Latest Session
	mock.latestSessResp = &api.Session{ID: "sess-1", Title: "Test"}
	req = httptest.NewRequest(http.MethodGet, "/v1/sessions/latest", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("latest session status = %d, want 200", rec.Code)
	}

	// Fork Session
	mock.forkSessResp = &api.Session{ID: "sess-2", Title: "Test (fork)", ForkedFrom: "sess-1"}
	req = httptest.NewRequest(http.MethodPost, "/v1/sessions/sess-1/fork", strings.NewReader(`{"title":"My fork"}`))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("fork session status = %d, want 201", rec.Code)
	}

	var forked api.Session
	if err := json.Unmarshal(rec.Body.Bytes(), &forked); err != nil {
		t.Fatalf("unmarshal forked session: %v", err)
	}

	if forked.ID != "sess-2" || forked.ForkedFrom != "sess-1" {
		t.Errorf("forked session = %+v, want id sess-2 forked_from sess-1", forked)
	}
}

func TestLatestSessionEndpointNotFoundWhenEmpty(t *testing.T) {
	mock := &mockBackend{}
	handler := setupTestServer(mock)

	req := httptest.NewRequest(http.MethodGet, "/v1/sessions/latest", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("latest session status = %d, want 404", rec.Code)
	}

	var errResp api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal error response: %v", err)
	}

	if errResp.Code != "not_found" {
		t.Errorf("error code = %q, want not_found", errResp.Code)
	}
}

func TestWriteErrorFormatting(t *testing.T) {
	rec := httptest.NewRecorder()
	server.WriteError(rec, &api.Error{
		Kind:    api.ErrKindNotFound,
		Code:    "session_not_found",
		Message: "Session was not found",
	})

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	var errResp api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if errResp.Code != "session_not_found" || errResp.Message != "Session was not found" {
		t.Errorf("errResp = %+v", errResp)
	}
}

func TestMCPRouterBuiltins(t *testing.T) {
	const path = "/v1/workspace/mcps/builtins"

	mock := &mockBackend{
		builtinsResp: []api.BuiltinMCP{
			{Name: "browser"},
		},
		mcpsResp: []api.MCPServer{
			{Name: "browser", Enabled: true},
		},
	}
	handler := setupTestServer(mock)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

	var list []api.BuiltinMCP
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}

	if rec.Code != http.StatusOK ||
		len(list) != 1 ||
		list[0].Name != "browser" {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body)
	}

	body := strings.NewReader(`{"name":"browser","scope":"global","flags":["headless"]}`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, body))

	req := mock.builtinReq
	if req.Name != "browser" ||
		req.Scope != "global" ||
		len(req.Flags) != 1 ||
		req.Flags[0] != "headless" {
		t.Fatalf("unexpected request: %+v", req)
	}

	var servers []api.MCPServer
	if err := json.Unmarshal(rec.Body.Bytes(), &servers); err != nil {
		t.Fatal(err)
	}

	if rec.Code != http.StatusOK ||
		len(servers) != 1 ||
		servers[0].Name != "browser" ||
		!servers[0].Enabled {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
}

func TestMCPRouterListAndMutations(t *testing.T) {
	mock := &mockBackend{
		mcpsResp: []api.MCPServer{
			{
				Name:      "github",
				Namespace: "workspace",
				Scope:     "Workspace",
				Path:      ".agents/github.mcp.yaml",
				Transport: "stdio",
				Command:   []string{"npx", "-y", "@modelcontextprotocol/server-github"},
				Status:    api.MCPStatusConnected,
				Tools: []api.MCPToolSummary{
					{Name: "github__create_issue", RawName: "create_issue", Allowed: true},
					{Name: "github__delete_repo", RawName: "delete_repo"},
				},
			},
		},
		restartMCPServer: api.MCPServer{Name: "github", Transport: "stdio", Status: api.MCPStatusConnected},
		authMCPResp: api.MCPAuthResponse{
			AuthURL: "https://example.com/authorize",
			Status:  api.MCPStatusAuthRequired,
		},
	}
	handler := setupTestServer(mock)

	// List
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/workspace/mcps", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("list mcps status = %d, want 200", rec.Code)
	}

	var listed []api.MCPServer
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("unmarshal mcps: %v", err)
	}

	if len(listed) != 1 || listed[0].Name != "github" || listed[0].Status != api.MCPStatusConnected {
		t.Fatalf("listed mcps = %+v", listed)
	}

	if len(listed[0].Tools) != 2 || listed[0].Tools[1].Allowed {
		t.Errorf("prohibited tool should be listed with allowed=false: %+v", listed[0].Tools)
	}

	// Restart
	mock.restartMCPServer.Status = api.MCPStatusError
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/github/restart", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("restart status = %d, want 200", rec.Code)
	}

	if mock.restartMCPName != "github" {
		t.Errorf("restart name = %q, want github", mock.restartMCPName)
	}

	var restarted api.MCPServer
	if err := json.Unmarshal(rec.Body.Bytes(), &restarted); err != nil {
		t.Fatalf("unmarshal restarted server: %v", err)
	}

	if restarted.Status != api.MCPStatusError {
		t.Errorf("restarted status = %q, want %q", restarted.Status, api.MCPStatusError)
	}

	// Auth
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/github/auth", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("auth status = %d, want 200", rec.Code)
	}

	if mock.authMCPName != "github" {
		t.Errorf("auth name = %q, want github", mock.authMCPName)
	}

	var auth api.MCPAuthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &auth); err != nil {
		t.Fatalf("unmarshal auth response: %v", err)
	}

	if auth.AuthURL != "https://example.com/authorize" || auth.Status != api.MCPStatusAuthRequired {
		t.Errorf("auth response = %+v", auth)
	}

	// Unknown server surfaces the backend's 404.
	mock.restartMCPErr = &api.Error{
		Kind:    api.ErrKindNotFound,
		Code:    "not_found",
		Message: `MCP server "nope" not found in workspace`,
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/nope/restart", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("restart unknown server status = %d, want 404", rec.Code)
	}
}

// TestMCPRouterAuthCallbackEndpoint covers the endpoint the REPL posts a pasted
// redirect URL to when the browser could not reach the daemon's loopback listener.
// A paste that reaches an in-flight flow answers 204 with no body, since there is
// nothing left to report; everything the flow rejects surfaces as an error.
func TestMCPRouterAuthCallbackEndpoint(t *testing.T) {
	const pasted = "http://localhost:56014/callback?code=abc123&state=xyz"
	mock := &mockBackend{}
	handler := setupTestServer(mock)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/github/auth/callback",
		strings.NewReader(`{"callbackUrl":"`+pasted+`"}`))
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("callback status = %d, want 204", rec.Code)
	}

	if rec.Body.Len() != 0 {
		t.Errorf("callback body = %q, want an empty body", rec.Body.String())
	}

	if mock.authCallbackName != "github" {
		t.Errorf("callback name = %q, want github", mock.authCallbackName)
	}

	if mock.authCallbackReq.CallbackURL != pasted {
		t.Errorf("callback URL = %q, want %q", mock.authCallbackReq.CallbackURL, pasted)
	}

	// A backend rejection keeps its status and message.
	mock.authCallbackErr = &api.Error{
		Kind:    api.ErrKindNotFound,
		Code:    "not_found",
		Message: `MCP server "nope" not found in workspace`,
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/nope/auth/callback",
		strings.NewReader(`{"callbackUrl":"code=abc"}`)))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("callback status for an unknown server = %d, want 404", rec.Code)
	}

	var failed api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &failed); err != nil {
		t.Fatalf("unmarshal callback error: %v", err)
	}

	if failed.Code != "not_found" || !strings.Contains(failed.Message, "nope") {
		t.Errorf("callback error = %+v, want the backend's not-found response", failed)
	}

	// A malformed body never reaches the backend.
	mock.authCallbackErr = nil
	mock.authCallbackName = ""
	rec = httptest.NewRecorder()
	handler.ServeHTTP(
		rec,
		httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/github/auth/callback", strings.NewReader("{")),
	)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("callback status for a malformed body = %d, want 400", rec.Code)
	}

	if mock.authCallbackName != "" {
		t.Errorf("callback name = %q, want the backend untouched for a malformed body", mock.authCallbackName)
	}
}

func TestMCPRouterPromptResourceAndPolicyEndpoints(t *testing.T) {
	mock := &mockBackend{
		mcpPromptResp: api.MCPPromptResponse{
			Description: "Review a pull request",
			Messages:    []api.MCPPromptMessage{{Role: api.RoleUser, Text: "Review PR 42"}},
		},
		mcpResourceResp: api.MCPResourceResponse{
			URI:      "file://CONTRIBUTING.md",
			MIMEType: "text/markdown",
			Text:     "# Contributing",
		},
		allowPolicyServer: api.MCPServer{
			Name:      "github",
			Transport: "stdio",
			Status:    api.MCPStatusConnected,
			Resources: []api.MCPResourceSummary{{Name: "contributing", URI: "file://CONTRIBUTING.md", Allowed: true}},
		},
	}
	handler := setupTestServer(mock)

	// Render an allowed prompt.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/v1/workspace/mcps/github/prompts/review-pr",
		strings.NewReader(`{"args":{"pr":"42"}}`),
	))

	if rec.Code != http.StatusOK {
		t.Fatalf("prompt status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if mock.mcpPromptServer != "github" || mock.mcpPromptName != "review-pr" {
		t.Errorf("prompt target = %q/%q", mock.mcpPromptServer, mock.mcpPromptName)
	}

	if mock.mcpPromptReq.Args["pr"] != "42" || mock.mcpPromptReq.AllowProhibited {
		t.Errorf("prompt request = %+v", mock.mcpPromptReq)
	}

	var promptResp api.MCPPromptResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &promptResp); err != nil {
		t.Fatalf("unmarshal prompt response: %v", err)
	}

	if len(promptResp.Messages) != 1 || promptResp.Messages[0].Text != "Review PR 42" {
		t.Errorf("prompt response = %+v", promptResp)
	}

	// A prompt prohibited by spec.policies is rejected with 403 unless the user
	// authorizes a single use.
	mock.mcpPromptErr = &api.Error{
		Kind:    api.ErrKindPermission,
		Code:    "mcp_policy_prohibited",
		Message: `MCP prompt "danger" is prohibited by spec.policies.prompts in .agents/github.mcp.yaml`,
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(
		rec,
		httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/github/prompts/danger", strings.NewReader(`{}`)),
	)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("prohibited prompt status = %d, want 403", rec.Code)
	}

	var policyErr api.Error
	if err := json.Unmarshal(rec.Body.Bytes(), &policyErr); err != nil {
		t.Fatalf("unmarshal policy error: %v", err)
	}

	if policyErr.Code != "mcp_policy_prohibited" || !strings.Contains(policyErr.Message, "spec.policies.prompts") {
		t.Errorf("policy error = %+v", policyErr)
	}

	mock.mcpPromptErr = nil
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/v1/workspace/mcps/github/prompts/danger",
		strings.NewReader(`{"allowProhibited":true}`),
	))

	if rec.Code != http.StatusOK {
		t.Fatalf("authorized one-off prompt status = %d, want 200", rec.Code)
	}

	if !mock.mcpPromptReq.AllowProhibited {
		t.Errorf("expected allowProhibited to reach the backend")
	}

	// Read a resource.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/v1/workspace/mcps/github/resources",
		strings.NewReader(`{"uri":"file://CONTRIBUTING.md"}`),
	))

	if rec.Code != http.StatusOK {
		t.Fatalf("resource status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if mock.mcpResourceServer != "github" || mock.mcpResourceReq.URI != "file://CONTRIBUTING.md" {
		t.Errorf("resource target = %q %+v", mock.mcpResourceServer, mock.mcpResourceReq)
	}

	var resourceResp api.MCPResourceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resourceResp); err != nil {
		t.Fatalf("unmarshal resource response: %v", err)
	}

	if resourceResp.Text != "# Contributing" || resourceResp.MIMEType != "text/markdown" {
		t.Errorf("resource response = %+v", resourceResp)
	}

	// A missing body on the resource endpoint is a client error.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/workspace/mcps/github/resources", nil))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("resource without body status = %d, want 400", rec.Code)
	}

	// Permit a prohibited item in the manifest.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/v1/workspace/mcps/github/policies/allow",
		strings.NewReader(`{"kind":"resource","value":"file://CONTRIBUTING.md"}`),
	))

	if rec.Code != http.StatusOK {
		t.Fatalf("policies/allow status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if mock.allowPolicyName != "github" ||
		mock.allowPolicyReq.Kind != api.MCPAllowPolicyKindResource ||
		mock.allowPolicyReq.Value != "file://CONTRIBUTING.md" {
		t.Errorf("allow policy request = %q %+v", mock.allowPolicyName, mock.allowPolicyReq)
	}

	var updated api.MCPServer
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal updated server: %v", err)
	}

	if len(updated.Resources) != 1 || !updated.Resources[0].Allowed {
		t.Errorf("updated server = %+v", updated)
	}
}

func TestMCPRouterEmptyListSerializesAsArray(t *testing.T) {
	handler := setupTestServer(&mockBackend{})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/workspace/mcps", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("list mcps status = %d, want 200", rec.Code)
	}

	if body := strings.TrimSpace(rec.Body.String()); body != "[]" {
		t.Errorf("empty MCP list body = %q, want []", body)
	}
}

func TestWorkspaceFilesEndpoint(t *testing.T) {
	mock := &mockBackend{
		filesResp: []api.WorkspaceFile{
			{Path: "app.go", Name: "app.go", IsDir: false, Allowed: true},
		},
	}
	handler := setupTestServer(mock)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/v1/workspace/files?q=app&session_id=sess-123&limit=10&hidden=false",
		nil,
	)
	req.Header.Set("X-TaskSmith-CWD", t.TempDir())
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	if mock.filesReq.Query != "app" {
		t.Errorf("filesReq.Query = %q, want 'app'", mock.filesReq.Query)
	}

	if mock.filesReq.SessionID != "sess-123" {
		t.Errorf("filesReq.SessionID = %q, want 'sess-123'", mock.filesReq.SessionID)
	}

	if mock.filesReq.Limit != 10 {
		t.Errorf("filesReq.Limit = %d, want 10", mock.filesReq.Limit)
	}

	if mock.filesReq.IncludeHidden == nil || *mock.filesReq.IncludeHidden != false {
		t.Errorf("filesReq.IncludeHidden = %v, want false", mock.filesReq.IncludeHidden)
	}

	var files []api.WorkspaceFile
	if err := json.Unmarshal(rec.Body.Bytes(), &files); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	if len(files) != 1 || files[0].Path != "app.go" {
		t.Errorf("files = %+v", files)
	}
}

func TestBodyWorkspaceMustBeAbsolute(t *testing.T) {
	handler := setupTestServer(&mockBackend{})

	for _, tc := range []struct {
		body string
		path string
	}{
		{`{"cwd":"relative"}`, "/v1/workspace/init"},
		{`{"path":"/a\u0000b"}`, "/v1/workspace/trust"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)))

		if w.Code != http.StatusBadRequest {
			t.Errorf("body %s: status %d", tc.body, w.Code)
		}
	}
}

func TestWorkspaceBoundary(t *testing.T) {
	handler := setupTestServer(&mockBackend{})
	root := t.TempDir()
	unclean := root + string(filepath.Separator) + "a" + string(filepath.Separator) + ".." +
		string(filepath.Separator) + "b"
	wantCleaned := filepath.Join(root, "b")
	nulPath := filepath.Join(root, "a\x00b")

	for _, header := range []bool{false, true} {
		for cwd, status := range map[string]int{unclean: 200, "rel/path": 400, nulPath: 400} {
			r := httptest.NewRequest(http.MethodGet, "/v1/workspace", nil)
			if header {
				r.Header.Set(api.HeaderCWD, cwd)
			} else {
				r.URL.RawQuery = "workspace=" + url.QueryEscape(cwd)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)

			if w.Code == http.StatusOK && server.RequestWorkspace(r) != wantCleaned {
				t.Errorf("workspace not cleaned: %q, want %q", server.RequestWorkspace(r), wantCleaned)
			}

			if w.Code != status {
				t.Errorf("workspace %q: status %d, want %d", cwd, w.Code, status)
			}
		}
	}
}

func TestSessionQueueRoutes(t *testing.T) {
	t.Run("pop queue returns 200 with popped items", func(t *testing.T) {
		mock := &mockBackend{
			popQueueResp: []api.QueueItem{
				{
					ID:     "item-1",
					Kind:   api.QueueKindMessage,
					Prompt: "first recalled",
				},
				{
					ID:     "item-2",
					Kind:   api.QueueKindMessage,
					Prompt: "second recalled",
				},
			},
		}
		handler := setupTestServer(mock)

		req := httptest.NewRequest(http.MethodPost, "/v1/sessions/sess-1/queue/pop", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("POST status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}

		var got api.PopQueueResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}

		if len(got.Items) != 2 || got.Items[0].ID != "item-1" || got.Items[1].ID != "item-2" {
			t.Fatalf("unexpected response: %+v", got)
		}
	})

	t.Run("pop queue returns 200 with empty list when queue is empty", func(t *testing.T) {
		handler := setupTestServer(&mockBackend{})

		req := httptest.NewRequest(http.MethodPost, "/v1/sessions/sess-1/queue/pop", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("POST status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}

		var got api.PopQueueResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}

		if len(got.Items) != 0 {
			t.Fatalf("expected empty items, got %+v", got.Items)
		}
	})

	t.Run("pop queue returns 404 when session is missing", func(t *testing.T) {
		mock := &mockBackend{
			popQueueErr: errs.E(errs.NotFound, "session not found"),
		}
		handler := setupTestServer(mock)

		req := httptest.NewRequest(http.MethodPost, "/v1/sessions/missing/queue/pop", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("POST status = %d, want 404", rec.Code)
		}
	})
}

func TestSessionMediaListEndpoint(t *testing.T) {
	created := time.Date(2026, 12, 19, 22, 32, 8, 0, time.UTC)
	mock := &mockBackend{
		mediaList: api.MediaList{
			Items: []api.MediaItem{
				{
					SHA256:    strings.Repeat("a", 64),
					Name:      "image-20261219-183208-aaaaaaaa.png",
					MIMEType:  "image/png",
					ByteSize:  12,
					Type:      api.BlockImage,
					Source:    api.MediaSourceGenerated,
					Path:      "/media/image-20261219-183208-aaaaaaaa.png",
					CreatedAt: created,
				},
			},
			NextCursor: "next",
		},
	}
	handler := setupTestServer(mock)

	req := httptest.NewRequest(
		http.MethodGet,
		"/v1/sessions/sess-1/media?source=generated&type=image&limit=5&cursor=abc",
		nil,
	)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}

	want := api.MediaListOptions{Source: "generated", Type: api.BlockImage, Limit: 5, Cursor: "abc"}
	if mock.mediaListOpts != want {
		t.Errorf("options = %+v, want %+v", mock.mediaListOpts, want)
	}

	var got api.MediaList
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	if len(got.Items) != 1 || got.Items[0].Name != mock.mediaList.Items[0].Name || got.NextCursor != "next" {
		t.Errorf("list = %+v", got)
	}

	for _, bad := range []string{"limit=0", "limit=-3", "limit=many"} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/media?"+bad, nil))

		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", bad, rec.Code)
		}
	}

	mock.mediaListErr = errs.E(errs.NotFound, api.ErrCodeNotFound, "no such session")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/media", nil))

	if rec.Code != http.StatusNotFound {
		t.Errorf("backend not-found status = %d, want 404", rec.Code)
	}
}

func TestSessionMediaFileEndpoint(t *testing.T) {
	sha := strings.Repeat("b", 64)
	created := time.Date(2026, 12, 19, 22, 32, 8, 0, time.UTC)
	data := []byte("\x89PNG\r\n\x1a\nbody")
	mock := &mockBackend{
		mediaData: data,
		mediaItem: api.MediaItem{
			SHA256:    sha,
			Name:      "image-20261219-183208-bbbbbbbb.png",
			MIMEType:  "image/png",
			CreatedAt: created,
		},
	}
	handler := setupTestServer(mock)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/media/"+sha, nil))

	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), data) {
		t.Fatalf("status = %d, body %q", rec.Code, rec.Body)
	}

	if mock.mediaSHA != sha {
		t.Errorf("backend asked for %q, want %q", mock.mediaSHA, sha)
	}

	header := rec.Header()
	for name, want := range map[string]string{
		"Content-Type":           "image/png",
		"Content-Disposition":    `inline; filename=image-20261219-183208-bbbbbbbb.png`,
		"Etag":                   `"` + sha + `"`,
		"X-Content-Type-Options": "nosniff",
	} {
		if got := header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/media/"+sha, nil)
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), data[:4]) {
		t.Errorf("range status = %d, body %q", rec.Code, rec.Body)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/media/"+sha, nil)
	req.Header.Set("If-None-Match", `"`+sha+`"`)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotModified {
		t.Errorf("conditional status = %d, want 304", rec.Code)
	}

	mock.mediaErr = errs.E(errs.NotFound, api.ErrCodeNotFound, "media not found")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/sessions/sess-1/media/"+sha, nil))

	if rec.Code != http.StatusNotFound {
		t.Errorf("missing media status = %d, want 404", rec.Code)
	}
}
