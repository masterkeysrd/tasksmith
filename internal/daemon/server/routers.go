package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	httppprof "net/http/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
	"github.com/masterkeysrd/tasksmith/internal/ui/format"
)

// RequestWorkspace extracts the workspace directory from either the X-TaskSmith-CWD
// header or the "workspace" query parameter.
func RequestWorkspace(r *http.Request) string {
	if cwd := strings.TrimSpace(r.Header.Get(api.HeaderCWD)); cwd != "" {
		return cwd
	}

	return strings.TrimSpace(r.URL.Query().Get("workspace"))
}

type pprofRouter struct{}

func NewPprofRouter() Router {
	return pprofRouter{}
}

func (pprofRouter) Routes() []Route {
	return []Route{
		GetRoute("/debug/pprof/", httppprof.Index),
		GetRoute("/debug/pprof/cmdline", httppprof.Cmdline),
		GetRoute("/debug/pprof/profile", httppprof.Profile),
		GetRoute("/debug/pprof/symbol", httppprof.Symbol),
		GetRoute("/debug/pprof/trace", httppprof.Trace),
	}
}

type systemRouter struct {
	b      SystemBackend
	routes []Route
}

// NewSystemRouter constructs the router exposing system lifecycle and health endpoints.
func NewSystemRouter(b SystemBackend) Router {
	r := &systemRouter{b: b}
	r.initRoutes()

	return r
}

func (s *systemRouter) Routes() []Route {
	return s.routes
}

func (s *systemRouter) initRoutes() {
	s.routes = []Route{
		GetRoute("/v1/health", s.getHealth),
		PostRoute("/v1/shutdown", s.postShutdown),
	}
}

func (s *systemRouter) getHealth(w http.ResponseWriter, r *http.Request) {
	resp, err := s.b.Health(r.Context())
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (s *systemRouter) postShutdown(w http.ResponseWriter, r *http.Request) {
	if err := s.b.Shutdown(r.Context()); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "shutting_down"})
}

type eventRouter struct {
	b      EventBackend
	routes []Route
}

// NewEventRouter constructs the router exposing real-time SSE event streaming
// and subscription management endpoints.
func NewEventRouter(b EventBackend) Router {
	r := &eventRouter{b: b}
	r.initRoutes()

	return r
}

func (e *eventRouter) Routes() []Route {
	return e.routes
}

func (e *eventRouter) initRoutes() {
	e.routes = []Route{
		GetRoute("/v1/events", e.getEvents),
		PostRoute("/v1/events/subscribe", e.postSubscribe),
		PostRoute("/v1/events/unsubscribe", e.postUnsubscribe),
	}
}

func (e *eventRouter) getEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteError(w, errors.New("streaming unsupported"))
		return
	}

	subID := strings.TrimSpace(r.Header.Get(api.HeaderSubscriberID))
	since := strings.TrimSpace(r.URL.Query().Get("since"))
	topics := r.URL.Query()["topic"]

	sub, subscribedTopics, err := e.b.AddSubscriber(r.Context(), subID, since, topics...)
	if err != nil {
		WriteError(w, err)
		return
	}
	defer e.b.RemoveSubscriber(sub)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set(api.HeaderSubscriberID, sub.ID())
	w.WriteHeader(http.StatusOK)

	connEv := api.Event{
		Type: api.EventConnected,
		Payload: api.ConnectedEvent{
			SubscriberID: sub.ID(),
			Topics:       subscribedTopics,
		},
	}

	connData, err := json.Marshal(connEv)
	if err == nil {
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", connEv.Type, connData); err != nil {
			return
		}
		flusher.Flush()
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-e.b.Done():
			return
		case <-sub.Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case msg, open := <-sub.Ch():
			if !open {
				return
			}

			ev, err := e.b.FormatEvent(msg)
			if err != nil {
				continue
			}

			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}

			if ev.ID != "" {
				_, err = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.ID, ev.Type, data)
			} else {
				_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
			}

			if err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func nonNilList[T any](list []T) []T {
	if list == nil {
		return []T{}
	}

	return list
}

func (e *eventRouter) postSubscribe(w http.ResponseWriter, r *http.Request) {
	subID := strings.TrimSpace(r.Header.Get(api.HeaderSubscriberID))

	req, err := DecodeJSON[api.SubscriptionRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	topics, err := e.b.Subscribe(r.Context(), subID, req.Since, req.Topics...)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, api.SubscriptionResponse{Topics: nonNilList(topics)})
}

func (e *eventRouter) postUnsubscribe(w http.ResponseWriter, r *http.Request) {
	subID := strings.TrimSpace(r.Header.Get(api.HeaderSubscriberID))

	req, err := DecodeJSON[api.SubscriptionRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	topics, err := e.b.Unsubscribe(r.Context(), subID, req.Topics...)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, api.SubscriptionResponse{Topics: nonNilList(topics)})
}

type workspaceRouter struct {
	b      WorkspaceBackend
	routes []Route
}

// NewWorkspaceRouter constructs the router exposing workspace metadata, agent
// discovery, and provider model queries.
func NewWorkspaceRouter(b WorkspaceBackend) Router {
	r := &workspaceRouter{b: b}
	r.initRoutes()

	return r
}

func (w *workspaceRouter) Routes() []Route {
	return w.routes
}

func (w *workspaceRouter) initRoutes() {
	w.routes = []Route{
		GetRoute("/v1/workspace", w.getWorkspace),
		PostRoute("/v1/workspace/reload", w.postWorkspaceReload),
		GetRoute("/v1/agents", w.getAgentsList),
		GetRoute("/v1/agents/{name}", w.getAgent),
		GetRoute("/v1/commands", w.getCommandsList),
		GetRoute("/v1/commands/{name...}", w.getCommand),
		GetRoute("/v1/skills", w.getSkillsList),
		GetRoute("/v1/skills/{name...}", w.getSkill),
		GetRoute("/v1/workspace/rules", w.listRules),
		GetRoute("/v1/workspace/tools", w.listTools),
		PatchRoute("/v1/workspace/tools/{name}/enabled", w.patchToolEnabled),
		GetRoute("/v1/workspace/files", w.getWorkspaceFiles),
		GetRoute("/v1/models", w.getModelsList),
		GetRoute("/v1/models/{id...}", w.getModel),
		GetRoute("/v1/quotas", w.getModelQuota),
		GetRoute("/v1/permissions", w.getPermissions),
		PostRoute("/v1/permissions", w.postPermissionRule),
		DeleteRoute("/v1/permissions", w.deletePermissionRule),
		GetRoute("/v1/sandbox", w.getSandbox),
		PutRoute("/v1/sandbox", w.putSandbox),
		GetRoute("/v1/settings", w.getSettings),
		PatchRoute("/v1/settings", w.patchSettings),
		GetRoute("/v1/workspace/trust", w.getTrustStatus),
		PostRoute("/v1/workspace/trust", w.postTrustFolder),
		DeleteRoute("/v1/workspace/trust", w.deleteTrustFolder),
		GetRoute("/v1/workspace/status", w.getWorkspaceStatus),
		PostRoute("/v1/workspace/init", w.postWorkspaceInit),
		PostRoute("/v1/providers/verify", w.postVerifyProvider),
		GetRoute("/v1/providers", w.listProviders),
		GetRoute("/v1/workspace/providers", w.listWorkspaceProviders),
		PostRoute("/v1/workspace/providers", w.postCreateProvider),
		GetRoute("/v1/workspace/model-aliases", w.listModelAliases),
		PostRoute("/v1/workspace/model-aliases/assign", w.postAssignModelAliases),
		GetRoute("/v1/workspace/providers/{name}/catalog", w.getProviderCatalog),
		PatchRoute("/v1/workspace/providers/{name}/enabled", w.patchProviderEnabled),
		PatchRoute("/v1/workspace/providers/{name}/models", w.patchProviderModels),
		PostRoute("/v1/providers/{name}/auth", w.postProviderAuth),
		GetRoute("/v1/providers/{name}/auth", w.getProviderAuthStatus),
		PostRoute("/v1/providers/{name}/auth/callback", w.postProviderAuthCallback),
		DeleteRoute("/v1/providers/{name}/auth", w.deleteProviderAuth),
	}
}

func (w *workspaceRouter) listProviders(rw http.ResponseWriter, r *http.Request) {
	providers, err := w.b.ListProviders(r.Context())
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, providers)
}

func (w *workspaceRouter) postProviderAuth(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	resp, err := w.b.StartProviderAuth(r.Context(), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) getProviderAuthStatus(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	resp, err := w.b.GetProviderAuthStatus(r.Context(), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) postProviderAuthCallback(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.ProviderAuthCallbackRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := w.b.CompleteProviderAuth(r.Context(), name, req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) deleteProviderAuth(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	resp, err := w.b.LogoutProviderAuth(r.Context(), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) listWorkspaceProviders(rw http.ResponseWriter, r *http.Request) {
	providers, err := w.b.ListWorkspaceProviders(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, providers)
}

func (w *workspaceRouter) postCreateProvider(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.CreateProviderRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	provider, err := w.b.CreateProvider(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusCreated, provider)
}

func (w *workspaceRouter) patchProviderEnabled(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.SetProviderEnabledRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	providers, err := w.b.SetProviderEnabled(r.Context(), RequestWorkspace(r), name, req.Enabled)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, providers)
}

func (w *workspaceRouter) patchProviderModels(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.UpdateProviderModelsRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	providers, err := w.b.UpdateProviderModels(r.Context(), RequestWorkspace(r), name, req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, providers)
}

func (w *workspaceRouter) getProviderCatalog(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	entries, err := w.b.ListProviderCatalog(r.Context(), RequestWorkspace(r), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, entries)
}

func (w *workspaceRouter) listModelAliases(rw http.ResponseWriter, r *http.Request) {
	aliases, err := w.b.ListAliasAssignments(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, aliases)
}

func (w *workspaceRouter) postAssignModelAliases(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.AssignModelAliasesRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := w.b.AssignModelAliases(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) getWorkspaceStatus(rw http.ResponseWriter, r *http.Request) {
	wsDir := RequestWorkspace(r)

	status, err := w.b.GetWorkspaceStatus(r.Context(), wsDir)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, status)
}

func (w *workspaceRouter) postWorkspaceInit(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.InitWorkspaceRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	if strings.TrimSpace(req.CWD) == "" {
		req.CWD = RequestWorkspace(r)
	} else if cwd, ok := cleanWorkspacePath(req.CWD); ok {
		req.CWD = cwd
	} else {
		WriteBadRequest(rw, "invalid workspace directory")
		return
	}

	resp, err := w.b.InitWorkspace(r.Context(), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) postVerifyProvider(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.VerifyProviderRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := w.b.VerifyProvider(r.Context(), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) getTrustStatus(rw http.ResponseWriter, r *http.Request) {
	wsDir := RequestWorkspace(r)

	status, err := w.b.GetTrustStatus(r.Context(), wsDir)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, status)
}

func (w *workspaceRouter) postTrustFolder(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.TrustFolderRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	if strings.TrimSpace(req.Path) == "" {
		req.Path = RequestWorkspace(r)
	} else if path, ok := cleanWorkspacePath(req.Path); ok {
		req.Path = path
	} else {
		WriteBadRequest(rw, "invalid workspace directory")
		return
	}

	if err := w.b.TrustWorkspace(r.Context(), req); err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, map[string]string{"status": "ok"})
}

func (w *workspaceRouter) deleteTrustFolder(rw http.ResponseWriter, r *http.Request) {
	wsDir := RequestWorkspace(r)
	if err := w.b.RevokeTrust(r.Context(), wsDir); err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, map[string]string{"status": "ok"})
}

func (w *workspaceRouter) getWorkspace(rw http.ResponseWriter, r *http.Request) {
	ws, err := w.b.GetWorkspace(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, ws)
}

func (w *workspaceRouter) postWorkspaceReload(rw http.ResponseWriter, r *http.Request) {
	if err := w.b.ReloadWorkspace(r.Context(), RequestWorkspace(r)); err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, map[string]string{"status": "ok"})
}

func (w *workspaceRouter) getAgentsList(rw http.ResponseWriter, r *http.Request) {
	agents, err := w.b.ListAgents(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, agents)
}

func (w *workspaceRouter) getAgent(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	agent, err := w.b.GetAgent(r.Context(), RequestWorkspace(r), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, agent)
}

func (w *workspaceRouter) getCommandsList(rw http.ResponseWriter, r *http.Request) {
	commands, err := w.b.ListCommands(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, commands)
}

func (w *workspaceRouter) getCommand(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	cmd, err := w.b.GetCommand(r.Context(), RequestWorkspace(r), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, cmd)
}

func (w *workspaceRouter) getSkillsList(rw http.ResponseWriter, r *http.Request) {
	skills, err := w.b.ListSkills(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, skills)
}

func (w *workspaceRouter) getSkill(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	sk, err := w.b.GetSkill(r.Context(), RequestWorkspace(r), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, sk)
}

func (w *workspaceRouter) listRules(rw http.ResponseWriter, r *http.Request) {
	rules, err := w.b.ListRules(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, rules)
}

func (w *workspaceRouter) listTools(rw http.ResponseWriter, r *http.Request) {
	tools, err := w.b.ListTools(r.Context(), RequestWorkspace(r), strings.TrimSpace(r.URL.Query().Get("agent")))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, tools)
}

func (w *workspaceRouter) patchToolEnabled(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.SetToolEnabledRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	tools, err := w.b.SetToolEnabled(r.Context(), RequestWorkspace(r), name, req.Enabled)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, tools)
}

func (w *workspaceRouter) getWorkspaceFiles(rw http.ResponseWriter, r *http.Request) {
	wsDir := RequestWorkspace(r)
	q := r.URL.Query().Get("q")
	sessionID := r.URL.Query().Get("session_id")
	limitStr := r.URL.Query().Get("limit")
	hiddenStr := r.URL.Query().Get("hidden")

	var limit int

	if limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	var includeHidden *bool

	if hiddenStr != "" {
		if parsed, err := strconv.ParseBool(hiddenStr); err == nil {
			includeHidden = &parsed
		}
	}

	files, err := w.b.ListWorkspaceFiles(r.Context(), wsDir, api.ListFilesRequest{
		Query:         q,
		SessionID:     sessionID,
		Limit:         limit,
		IncludeHidden: includeHidden,
	})
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, files)
}

func (w *workspaceRouter) getModelsList(rw http.ResponseWriter, r *http.Request) {
	models, err := w.b.ListModels(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, models)
}

func (w *workspaceRouter) getModel(rw http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	model, err := w.b.GetModel(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, model)
}

func (w *workspaceRouter) getModelQuota(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !q.Has("model") {
		snap, err := w.b.GetQuotaSnapshots(r.Context(), RequestWorkspace(r))
		if err != nil {
			WriteError(rw, err)
			return
		}

		var providers []api.ProviderQuotaSnapshot
		if snap != nil {
			providers = snap.Providers
		}
		WriteJSON(rw, http.StatusOK, api.QuotaSnapshotResponse{Providers: nonNilList(providers)})

		return
	}

	id := strings.TrimSpace(q.Get("model"))
	if id == "" {
		WriteBadRequest(rw, "model query parameter must not be empty")
		return
	}

	quota, err := w.b.GetModelQuota(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(rw, err)
		return
	}

	if quota == nil {
		rw.WriteHeader(http.StatusNoContent)
		return
	}
	WriteJSON(rw, http.StatusOK, quota)
}

func (w *workspaceRouter) getPermissions(rw http.ResponseWriter, r *http.Request) {
	perms, err := w.b.GetPermissions(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, perms)
}

func (w *workspaceRouter) postPermissionRule(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.PermissionRuleRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	perms, err := w.b.AddPermissionRule(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, perms)
}

func (w *workspaceRouter) deletePermissionRule(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.PermissionRuleRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	perms, err := w.b.RemovePermissionRule(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, perms)
}

func (w *workspaceRouter) getSandbox(rw http.ResponseWriter, r *http.Request) {
	resp, err := w.b.GetSandbox(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) putSandbox(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.UpdateSandboxRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := w.b.UpdateSandbox(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) getSettings(rw http.ResponseWriter, r *http.Request) {
	resp, err := w.b.GetSettings(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (w *workspaceRouter) patchSettings(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.UpdateSettingsRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := w.b.UpdateSettings(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

type mcpRouter struct {
	b      MCPBackend
	routes []Route
}

// NewMCPRouter constructs the router exposing the workspace's configured MCP
// servers: discovery listings, restart, interactive authorization, prompt
// rendering, resource reads, and manifest policy updates.
func NewMCPRouter(b MCPBackend) Router {
	r := &mcpRouter{b: b}
	r.initRoutes()

	return r
}

func (m *mcpRouter) Routes() []Route {
	return m.routes
}

func (m *mcpRouter) initRoutes() {
	m.routes = []Route{
		GetRoute("/v1/workspace/mcps", m.listMCPs),
		GetRoute("/v1/workspace/mcps/builtins", m.listBuiltinMCPs),
		PostRoute("/v1/workspace/mcps/builtins", m.enableBuiltinMCP),
		PatchRoute("/v1/workspace/mcps/{name}/enabled", m.patchMCPEnabled),
		PostRoute("/v1/workspace/mcps/{name}/restart", m.postRestart),
		PostRoute("/v1/workspace/mcps/{name}/auth", m.postAuth),
		PostRoute("/v1/workspace/mcps/{name}/auth/callback", m.postAuthCallback),
		PostRoute("/v1/workspace/mcps/{name}/prompts/{prompt}", m.postPrompt),
		PostRoute("/v1/workspace/mcps/{name}/resources", m.postResource),
		PostRoute("/v1/workspace/mcps/{name}/policies/allow", m.postPolicyAllow),
	}
}

func (m *mcpRouter) listMCPs(rw http.ResponseWriter, r *http.Request) {
	mcps, err := m.b.ListMCPs(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, mcps)
}

func (m *mcpRouter) listBuiltinMCPs(rw http.ResponseWriter, r *http.Request) {
	builtins, err := m.b.ListBuiltinMCPs(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(rw, err)
		return
	}

	WriteListJSON(rw, http.StatusOK, builtins)
}

func (m *mcpRouter) enableBuiltinMCP(rw http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSON[api.EnableBuiltinMCPRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	mcps, err := m.b.EnableBuiltinMCP(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(rw, err)
		return
	}

	WriteListJSON(rw, http.StatusOK, mcps)
}

func (m *mcpRouter) patchMCPEnabled(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.SetMCPEnabledRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	mcps, err := m.b.SetMCPEnabled(r.Context(), RequestWorkspace(r), name, req.Enabled)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteListJSON(rw, http.StatusOK, mcps)
}

func (m *mcpRouter) postRestart(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	server, err := m.b.RestartMCP(r.Context(), RequestWorkspace(r), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, server)
}

func (m *mcpRouter) postAuth(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	resp, err := m.b.AuthenticateMCP(r.Context(), RequestWorkspace(r), name)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

// postAuthCallback completes an in-flight authorization with a redirect URL the
// user copied out of their browser, which is the only option when the browser
// cannot reach the daemon's loopback callback listener.
func (m *mcpRouter) postAuthCallback(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.MCPAuthCallbackRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	if err := m.b.CompleteMCPAuth(r.Context(), RequestWorkspace(r), name, req); err != nil {
		WriteError(rw, err)
		return
	}
	rw.WriteHeader(http.StatusNoContent)
}

func (m *mcpRouter) postPrompt(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	prompt := r.PathValue("prompt")

	req, err := DecodeOptionalJSON[api.MCPPromptRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := m.b.GetMCPPrompt(r.Context(), RequestWorkspace(r), name, prompt, req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (m *mcpRouter) postResource(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.MCPResourceRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	resp, err := m.b.ReadMCPResource(r.Context(), RequestWorkspace(r), name, req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, resp)
}

func (m *mcpRouter) postPolicyAllow(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	req, err := DecodeJSON[api.MCPAllowPolicyRequest](r)
	if err != nil {
		WriteError(rw, err)
		return
	}

	server, err := m.b.AllowMCPPolicy(r.Context(), RequestWorkspace(r), name, req)
	if err != nil {
		WriteError(rw, err)
		return
	}
	WriteJSON(rw, http.StatusOK, server)
}

type sessionRouter struct {
	b      SessionBackend
	routes []Route
}

// NewSessionRouter constructs the router exposing session lifecycle, chronological
// timeline events, turn execution, permissions, and file changes.
func NewSessionRouter(b SessionBackend) Router {
	r := &sessionRouter{b: b}
	r.initRoutes()

	return r
}

func (s *sessionRouter) Routes() []Route {
	return s.routes
}

func (s *sessionRouter) initRoutes() {
	s.routes = []Route{
		PostRoute("/v1/sessions", s.postSessionCreate),
		PostRoute("/v1/sessions/preview", s.postSessionPreview),
		GetRoute("/v1/sessions", s.getSessionsList),
		GetRoute("/v1/sessions/latest", s.getLatestSession),
		GetRoute("/v1/sessions/{id}", s.getSession),
		PatchRoute("/v1/sessions/{id}", s.patchSession),
		PostRoute("/v1/sessions/{id}/fork", s.postFork),
		DeleteRoute("/v1/sessions/{id}", s.deleteSession),
		GetRoute("/v1/sessions/{id}/timeline", s.getTimeline),
		PostRoute("/v1/sessions/{id}/send", s.postSend),
		PostRoute("/v1/sessions/{id}/media", s.postMedia),
		GetRoute("/v1/sessions/{id}/media", s.getMediaList),
		GetRoute("/v1/sessions/{id}/media/{sha256}", s.getMediaFile),
		PostRoute("/v1/sessions/{id}/cancel", s.postCancel),
		PostRoute("/v1/sessions/{id}/queue/pop", s.postPopQueue),
		GetRoute("/v1/sessions/{id}/changes", s.getChanges),
		GetRoute("/v1/sessions/{id}/diff", s.getDiff),
		PostRoute("/v1/sessions/{id}/revert", s.postRevert),
		GetRoute("/v1/sessions/{id}/tasks", s.getTasks),
		PostRoute("/v1/sessions/{id}/tasks/{task_id}/kill", s.postKillTask),
		GetRoute("/v1/sessions/{id}/tasks/{task_id}/output", s.getTaskOutput),
	}
}

func (s *sessionRouter) postSessionCreate(w http.ResponseWriter, r *http.Request) {
	req, err := DecodeOptionalJSON[api.CreateSessionRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	sess, created, err := s.b.CreateSession(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	WriteJSON(w, status, sess)
}

func (s *sessionRouter) postSessionPreview(w http.ResponseWriter, r *http.Request) {
	req, err := DecodeOptionalJSON[api.PreviewSessionRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	preview, err := s.b.PreviewSession(r.Context(), RequestWorkspace(r), req)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, preview)
}

func (s *sessionRouter) getSessionsList(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.b.ListSessions(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteListJSON(w, http.StatusOK, sessions)
}

func (s *sessionRouter) getLatestSession(w http.ResponseWriter, r *http.Request) {
	sess, err := s.b.LatestSession(r.Context(), RequestWorkspace(r))
	if err != nil {
		WriteError(w, err)
		return
	}

	if sess == nil {
		WriteError(w, errs.E(errs.NotFound, api.ErrCodeNotFound, "session: no sessions in this workspace"))
		return
	}
	WriteJSON(w, http.StatusOK, sess)
}

func (s *sessionRouter) getSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	sess, err := s.b.GetSession(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, sess)
}

func (s *sessionRouter) patchSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, err := DecodeJSON[api.UpdateSessionRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	sess, err := s.b.UpdateSession(r.Context(), RequestWorkspace(r), id, req)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, sess)
}

func (s *sessionRouter) postFork(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, err := DecodeOptionalJSON[api.ForkSessionRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	sess, err := s.b.ForkSession(r.Context(), RequestWorkspace(r), id, req)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, sess)
}

func (s *sessionRouter) deleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.b.DeleteSession(r.Context(), RequestWorkspace(r), id); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *sessionRouter) getTimeline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	entries, err := s.b.Timeline(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteListJSON(w, http.StatusOK, entries)
}

func (s *sessionRouter) postSend(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, err := DecodeJSON[api.SendRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	if err := s.b.Send(r.Context(), RequestWorkspace(r), id, req); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *sessionRouter) postMedia(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.Body == nil {
		WriteBadRequest(w, "empty request body")
		return
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, media.MaxUploadBytes+1))
	if err != nil {
		WriteBadRequest(w, err.Error())
		return
	}

	if int64(len(data)) > media.MaxUploadBytes {
		WriteError(
			w,
			errs.E(
				errs.TooLarge,
				api.ErrCodePayloadTooLarge,
				fmt.Sprintf("media payload exceeds maximum %s upload limit", format.Bytes(media.MaxUploadBytes)),
			),
		)

		return
	}
	mimeType := strings.TrimSpace(r.Header.Get("Content-Type"))
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))

	desc, err := s.b.UploadMedia(r.Context(), RequestWorkspace(r), id, mimeType, filename, data)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, desc)
}

func (s *sessionRouter) getMediaList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	query := r.URL.Query()
	opts := api.MediaListOptions{
		Source: strings.TrimSpace(query.Get("source")),
		Type:   api.BlockType(strings.TrimSpace(query.Get("type"))),
		Cursor: strings.TrimSpace(query.Get("cursor")),
	}

	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 {
			WriteBadRequest(w, "limit must be a positive integer")
			return
		}

		opts.Limit = limit
	}

	list, err := s.b.ListMedia(r.Context(), RequestWorkspace(r), id, opts)
	if err != nil {
		WriteError(w, err)
		return
	}

	WriteJSON(w, http.StatusOK, list)
}

func (s *sessionRouter) getMediaFile(w http.ResponseWriter, r *http.Request) {
	data, item, err := s.b.ReadMedia(r.Context(), RequestWorkspace(r), r.PathValue("id"), r.PathValue("sha256"))
	if err != nil {
		WriteError(w, err)
		return
	}

	contentType := item.MIMEType
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	header := w.Header()
	header.Set("Content-Type", contentType)
	header.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": item.Name}))
	header.Set("ETag", `"`+item.SHA256+`"`)
	header.Set("X-Content-Type-Options", "nosniff")

	http.ServeContent(w, r, item.Name, item.CreatedAt, bytes.NewReader(data))
}

func (s *sessionRouter) postCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.b.Cancel(r.Context(), RequestWorkspace(r), id); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *sessionRouter) postPopQueue(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	items, err := s.b.PopQueue(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(w, err)
		return
	}

	WriteJSON(w, http.StatusOK, api.PopQueueResponse{Items: items})
}

func (s *sessionRouter) getChanges(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	changes, err := s.b.Changes(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteListJSON(w, http.StatusOK, changes)
}

func (s *sessionRouter) getDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := r.URL.Query().Get("path")
	entryID := r.URL.Query().Get("entry_id")

	diff, err := s.b.Diff(r.Context(), RequestWorkspace(r), id, path, entryID)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, diff)
}

func (s *sessionRouter) postRevert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	req, err := DecodeOptionalJSON[api.RevertRequest](r)
	if err != nil {
		WriteError(w, err)
		return
	}

	if err := s.b.Revert(r.Context(), RequestWorkspace(r), id, req); err != nil {
		WriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *sessionRouter) getTasks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	list, err := s.b.Tasks(r.Context(), RequestWorkspace(r), id)
	if err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, api.TasksResponse{Tasks: nonNilList(list)})
}

func (s *sessionRouter) postKillTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	taskID := r.PathValue("task_id")
	if err := s.b.KillTask(r.Context(), RequestWorkspace(r), id, taskID); err != nil {
		WriteError(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"status": "killed"})
}

func (s *sessionRouter) getTaskOutput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	taskID := r.PathValue("task_id")

	ch, initial, cancel, err := s.b.StreamTaskOutput(r.Context(), RequestWorkspace(r), id, taskID)
	if err != nil {
		WriteError(w, err)
		return
	}
	defer cancel()

	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteError(w, fmt.Errorf("streaming unsupported"))
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if initial != "" {
		if _, err := w.Write([]byte(initial)); err != nil {
			return
		}
		flusher.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.b.Done():
			return
		case chunk, open := <-ch:
			if !open {
				return
			}

			if chunk != "" {
				if _, err := w.Write([]byte(chunk)); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}
