package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/mentions"
)

const baseURL = "http://unix"

// defaultSSEIdleTimeout bounds how long an SSE connection may deliver no
// bytes at all before the client tears it down so the caller reconnects. The
// daemon writes a heartbeat comment every 15 seconds, so four missed
// intervals mean the connection is half-open and would otherwise leave the
// session frozen mid-turn forever.
const defaultSSEIdleTimeout = 60 * time.Second

// Sentinel errors returned by the client package.
var (
	ErrInvalidSocketPath = errors.New("client: socket path must not be empty")
	ErrEmptyWorkspace    = errors.New("client: workspace path must not be empty")
	ErrEmptyCWD          = ErrEmptyWorkspace
	ErrEmptySessionID    = errors.New("client: session ID must not be empty")
	ErrEmptySubscriberID = errors.New("client: subscriber ID must not be empty")
	ErrNeedSync          = errors.New("client: stream out of sync")
	ErrSSEIdle           = errors.New("client: sse stream idle")
)

// IsNeedSync reports whether err represents a stream cursor desync requiring a full snapshot reload.
func IsNeedSync(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNeedSync) {
		return true
	}
	var apiErr *api.Error
	return errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == api.ErrCodeNeedSync
}

// IsCapabilityMismatch reports whether err is a structured capability-mismatch
// error returned when switching models drops active session modalities.
func IsCapabilityMismatch(err error) (*api.Error, bool) {
	var apiErr *api.Error
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == api.ErrCodeCapabilityMismatch {
		return apiErr, true
	}
	return nil, false
}

// NewCursor returns a fresh canonical UUIDv7 string cursor for event streaming.
func NewCursor() string {
	return uuid.Must(uuid.NewV7()).String()
}

// Option configures a [Client].
type Option func(*Client)

// WithHTTPClient overrides the underlying [*http.Client] used by the client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithCWD configures the default client working directory sent via [api.HeaderCWD].
func WithCWD(cwd string) Option {
	return func(c *Client) {
		c.cwd = strings.TrimSpace(cwd)
	}
}

// WithSSEIdleTimeout overrides how long an SSE stream may stay silent before
// the client treats the connection as dead and fails the stream so callers
// reconnect. The daemon emits heartbeat comments every 15 seconds, so the
// default (4x that interval) only trips on genuinely half-open connections.
func WithSSEIdleTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d > 0 {
			c.sseIdleTimeout = d
		}
	}
}

// Client communicates with the TaskSmith Brain Daemon over a Unix domain socket.
type Client struct {
	socketPath string
	cwd        string
	httpClient *http.Client
	mux        *eventMux

	// sseIdleTimeout bounds how long an SSE connection may deliver no bytes
	// before it is torn down for reconnect.
	sseIdleTimeout time.Duration
}

// New constructs a new [Client] connected to socketPath.
func New(socketPath string, opts ...Option) (*Client, error) {
	socketPath = strings.TrimSpace(socketPath)
	if socketPath == "" {
		return nil, ErrInvalidSocketPath
	}

	var dialer net.Dialer
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
	}

	c := &Client{
		socketPath:     socketPath,
		httpClient:     &http.Client{Transport: transport},
		mux:            newEventMux(),
		sseIdleTimeout: defaultSSEIdleTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c, nil
}

// SocketPath returns the Unix domain socket path configured on the client.
func (c *Client) SocketPath() string {
	return c.socketPath
}

// CWD returns the configured client working directory.
func (c *Client) CWD() string {
	return c.cwd
}

// WithCWD returns a shallow copy of [Client] with its working directory set to cwd.
func (c *Client) WithCWD(cwd string) *Client {
	cp := *c
	cp.cwd = strings.TrimSpace(cwd)
	return &cp
}

func (c *Client) requireCWD() error {
	if strings.TrimSpace(c.cwd) == "" {
		return ErrEmptyWorkspace
	}
	return nil
}

// Health queries the daemon's `/v1/health` endpoint.
func (c *Client) Health(ctx context.Context) (*api.HealthResponse, error) {
	var out api.HealthResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/health", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Shutdown requests a graceful daemon shutdown via `POST /v1/shutdown`.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/shutdown", nil, nil, nil)
}

// GetWorkspace retrieves the resolved configuration metadata for the workspace.
func (c *Client) GetWorkspace(ctx context.Context) (*api.Workspace, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.Workspace
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTrustStatus checks the trust and executable configuration status for the workspace.
func (c *Client) GetTrustStatus(ctx context.Context) (*api.TrustStatus, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.TrustStatus
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/trust", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TrustWorkspace records a trust decision for the workspace.
func (c *Client) TrustWorkspace(ctx context.Context, scope api.TrustScope) error {
	if err := c.requireCWD(); err != nil {
		return err
	}
	req := api.TrustFolderRequest{Path: c.CWD(), Scope: scope}
	return c.doJSON(ctx, http.MethodPost, "/v1/workspace/trust", nil, req, nil)
}

// RevokeTrust removes the workspace from the trust store.
func (c *Client) RevokeTrust(ctx context.Context) error {
	if err := c.requireCWD(); err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodDelete, "/v1/workspace/trust", nil, nil, nil)
}

// GetWorkspaceStatus returns the onboarding, trust, and configuration status of the workspace.
func (c *Client) GetWorkspaceStatus(ctx context.Context) (*api.WorkspaceStatus, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.WorkspaceStatus
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/status", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// InitWorkspace initializes a workspace according to req.
func (c *Client) InitWorkspace(ctx context.Context, req api.InitWorkspaceRequest) error {
	_, err := c.InitWorkspaceWithResult(ctx, req)
	return err
}

func (c *Client) InitWorkspaceWithResult(ctx context.Context, req api.InitWorkspaceRequest) (api.InitWorkspaceResponse, error) {
	var out api.InitWorkspaceResponse
	if err := c.requireCWD(); err != nil {
		return out, err
	}
	if req.CWD == "" {
		req.CWD = c.CWD()
	}
	err := c.doJSON(ctx, http.MethodPost, "/v1/workspace/init", nil, req, &out)
	return out, err
}

// VerifyProvider tests credentials or endpoint reachability for a provider.
func (c *Client) VerifyProvider(ctx context.Context, req api.VerifyProviderRequest) (*api.VerifyProviderResponse, error) {
	var out api.VerifyProviderResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/providers/verify", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// StartProviderAuth initiates interactive OAuth for a provider.
func (c *Client) StartProviderAuth(ctx context.Context, provider string) (*api.ProviderAuthResponse, error) {
	var out api.ProviderAuthResponse
	path := fmt.Sprintf("/v1/providers/%s/auth", url.PathEscape(provider))
	if err := c.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetProviderAuthStatus checks the status of an ongoing or completed interactive OAuth flow.
func (c *Client) GetProviderAuthStatus(ctx context.Context, provider string) (*api.ProviderAuthResponse, error) {
	var out api.ProviderAuthResponse
	path := fmt.Sprintf("/v1/providers/%s/auth", url.PathEscape(provider))
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CompleteProviderAuth finishes an in-flight provider OAuth flow with a
// callback URL the user copied from their browser.
func (c *Client) CompleteProviderAuth(ctx context.Context, provider string, req api.ProviderAuthCallbackRequest) (*api.ProviderAuthResponse, error) {
	var out api.ProviderAuthResponse
	path := fmt.Sprintf("/v1/providers/%s/auth/callback", url.PathEscape(provider))
	if err := c.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LogoutProviderAuth cancels any in-flight OAuth flow for provider and removes
// its persisted credentials.
func (c *Client) LogoutProviderAuth(ctx context.Context, provider string) (*api.ProviderAuthResponse, error) {
	var out api.ProviderAuthResponse
	path := fmt.Sprintf("/v1/providers/%s/auth", url.PathEscape(provider))
	if err := c.doJSON(ctx, http.MethodDelete, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListProviders returns the built-in provider presets with their current
// credential availability.
func (c *Client) ListProviders(ctx context.Context) ([]api.ProviderSummary, error) {
	var out []api.ProviderSummary
	if err := c.doJSON(ctx, http.MethodGet, "/v1/providers", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListWorkspaceProviders returns every configured model provider across the
// user and workspace scopes, with each provider's manifest path, enablement,
// auth availability, and declared models.
func (c *Client) ListWorkspaceProviders(ctx context.Context) ([]api.WorkspaceProvider, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.WorkspaceProvider
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/providers", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetProviderEnabled patches the named provider manifest's spec.enabled flag,
// reloads the workspace, and returns the updated provider listing.
func (c *Client) SetProviderEnabled(ctx context.Context, name string, enabled bool) ([]api.WorkspaceProvider, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	path := "/v1/workspace/providers/" + url.PathEscape(name) + "/enabled"
	var out []api.WorkspaceProvider
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, api.SetProviderEnabledRequest{Enabled: enabled}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetToolEnabled patches availability for the named tool (its manifest's
// spec.enabled or a WORKSPACE.md tools policy exclusion), reloads the
// workspace, and returns the updated tool listing.
func (c *Client) SetToolEnabled(ctx context.Context, name string, enabled bool) ([]api.Tool, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	path := "/v1/workspace/tools/" + url.PathEscape(name) + "/enabled"
	var out []api.Tool
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, api.SetToolEnabledRequest{Enabled: enabled}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetMCPEnabled patches availability for the named MCP server (its manifest's
// spec.enabled or a WORKSPACE.md MCPs policy exclusion), reloads the
// workspace, and returns the updated MCP listing.
func (c *Client) SetMCPEnabled(ctx context.Context, name string, enabled bool) ([]api.MCPServer, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	path := "/v1/workspace/mcps/" + url.PathEscape(name) + "/enabled"
	var out []api.MCPServer
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, api.SetMCPEnabledRequest{Enabled: enabled}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateProviderModels rewrites the named provider manifest's declared models
// and optional default completion model, reloads the workspace, and returns
// the updated provider listing.
func (c *Client) UpdateProviderModels(ctx context.Context, name string, req api.UpdateProviderModelsRequest) ([]api.WorkspaceProvider, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	path := "/v1/workspace/providers/" + url.PathEscape(name) + "/models"
	var out []api.WorkspaceProvider
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateProvider writes a new provider manifest to the requested scope, stores
// any API key in the scope's .env file, reloads the workspace, and returns the
// created provider.
func (c *Client) CreateProvider(ctx context.Context, req api.CreateProviderRequest) (api.WorkspaceProvider, error) {
	if err := c.requireCWD(); err != nil {
		return api.WorkspaceProvider{}, err
	}
	var out api.WorkspaceProvider
	if err := c.doJSON(ctx, http.MethodPost, "/v1/workspace/providers", nil, req, &out); err != nil {
		return api.WorkspaceProvider{}, err
	}
	return out, nil
}

// ListAliasAssignments returns the current standard and custom model alias
// assignments across all configured providers, flagging duplicates.
func (c *Client) ListAliasAssignments(ctx context.Context) ([]api.AliasAssignment, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.AliasAssignment
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/model-aliases", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// AssignModelAliases binds req.Aliases to the named provider model. Aliases
// currently held by other models are moved atomically before the assignment
// is saved.
func (c *Client) AssignModelAliases(ctx context.Context, req api.AssignModelAliasesRequest) (api.AssignModelAliasesResponse, error) {
	if err := c.requireCWD(); err != nil {
		return api.AssignModelAliasesResponse{}, err
	}
	var out api.AssignModelAliasesResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/workspace/model-aliases/assign", nil, req, &out); err != nil {
		return api.AssignModelAliasesResponse{}, err
	}
	return out, nil
}

// ListProviderCatalog returns the models the named configured provider can
// offer, sourced from its static or live catalog when available.
func (c *Client) ListProviderCatalog(ctx context.Context, name string) ([]api.ProviderCatalogEntry, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	path := "/v1/workspace/providers/" + url.PathEscape(name) + "/catalog"
	var out []api.ProviderCatalogEntry
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// PreviewSession resolves a proposed draft session configuration without creating it.
func (c *Client) PreviewSession(ctx context.Context, req api.PreviewSessionRequest) (*api.SessionPreview, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.SessionPreview
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions/preview", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReloadWorkspace requests the daemon to reload workspace resources from disk.
func (c *Client) ReloadWorkspace(ctx context.Context) error {
	if err := c.requireCWD(); err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, "/v1/workspace/reload", nil, nil, nil)
}

// ListAgents returns all effective agents in the workspace scope.
func (c *Client) ListAgents(ctx context.Context) ([]api.Agent, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.Agent
	if err := c.doJSON(ctx, http.MethodGet, "/v1/agents", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetAgent retrieves an effective agent configuration by name.
func (c *Client) GetAgent(ctx context.Context, name string) (*api.Agent, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("client: agent name must not be empty")
	}
	path := "/v1/agents/" + url.PathEscape(name)
	var out api.Agent
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListCommands returns all effective command resources in the workspace.
func (c *Client) ListCommands(ctx context.Context) ([]api.Command, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.Command
	if err := c.doJSON(ctx, http.MethodGet, "/v1/commands", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetCommand retrieves a command resource by name.
func (c *Client) GetCommand(ctx context.Context, name string) (*api.Command, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("client: command name must not be empty")
	}
	path := "/v1/commands/" + escapeSegments(name)
	var out api.Command
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetModelQuota reports the remaining quota for a quota-billed model. It
// returns (nil, nil) when the model's provider does not report quotas.
func (c *Client) GetModelQuota(ctx context.Context, model string) (*api.ModelQuota, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return nil, errors.New("client: model ID must not be empty")
	}
	query := url.Values{"model": []string{model}}
	var out api.ModelQuota
	if err := c.doJSON(ctx, http.MethodGet, "/v1/quotas", query, nil, &out); err != nil {
		return nil, err
	}
	if out.Model == "" {
		return nil, nil
	}
	return &out, nil
}

// GetQuotaSnapshots returns the multi-bucket quota snapshots across all
// quota-capable providers in the workspace.
func (c *Client) GetQuotaSnapshots(ctx context.Context) (*api.QuotaSnapshotResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.QuotaSnapshotResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/quotas", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSkills returns all effective skill resources in the workspace.
func (c *Client) ListSkills(ctx context.Context) ([]api.Skill, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.Skill
	if err := c.doJSON(ctx, http.MethodGet, "/v1/skills", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSkill retrieves a skill resource by name.
func (c *Client) GetSkill(ctx context.Context, name string) (*api.Skill, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("client: skill name must not be empty")
	}
	path := "/v1/skills/" + escapeSegments(name)
	var out api.Skill
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListRules returns all effective rule resources in the workspace.
func (c *Client) ListRules(ctx context.Context) ([]api.Rule, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.Rule
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/rules", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListWorkspaceFiles lists and searches files and directories in the workspace.
func (c *Client) ListWorkspaceFiles(ctx context.Context, req api.ListFilesRequest) ([]api.WorkspaceFile, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	query := make(url.Values)
	if req.Query != "" {
		query.Set("q", req.Query)
	}
	if req.SessionID != "" {
		query.Set("session_id", req.SessionID)
	}
	if req.Limit > 0 {
		query.Set("limit", strconv.Itoa(req.Limit))
	}
	if req.IncludeHidden != nil {
		query.Set("hidden", strconv.FormatBool(*req.IncludeHidden))
	}
	var out []api.WorkspaceFile
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/files", query, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ResolveMentions parses inline @file:, @rule:, @skill:, @mcp:, and bare
// @<path> tokens in text, resolving bare workspace file candidates through
// ListWorkspaceFiles when the client is non-nil.
func (c *Client) ResolveMentions(ctx context.Context, sessionID, text string, tracked []api.Attachment) []api.Attachment {
	if c == nil {
		return mentions.Resolve(text, tracked, nil)
	}
	return mentions.Resolve(text, tracked, func(candidate string) (string, bool) {
		query := strings.TrimSuffix(candidate, "/")
		files, err := c.ListWorkspaceFiles(ctx, api.ListFilesRequest{
			Query:     query,
			SessionID: sessionID,
			Limit:     50,
		})
		if err != nil {
			return "", false
		}

		var target string
		for _, file := range files {
			if file.ShortPath != candidate && file.Path != query {
				continue
			}
			if target != "" {
				return "", false
			}
			target = file.Path
			if file.IsDir {
				target = strings.TrimSuffix(target, "/") + "/"
			}
		}
		return target, target != ""
	})
}

// ListTools returns all effective built-in and custom tool resources in the
// workspace. When agent is not empty, each tool's Status is classified for that
// agent (eager, deferred, denied, or inactive).
func (c *Client) ListTools(ctx context.Context, agent string) ([]api.Tool, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	path := "/v1/workspace/tools"
	if agent = strings.TrimSpace(agent); agent != "" {
		path += "?agent=" + url.QueryEscape(agent)
	}
	var out []api.Tool
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListMCPs returns every MCP server configured in the workspace sorted by name,
// including each server's live connection status and the tools, prompts, and
// resources discovered on it. Items blocked by a server manifest's policies are
// included with Allowed set to false.
func (c *Client) ListMCPs(ctx context.Context) ([]api.MCPServer, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.MCPServer
	if err := c.doJSON(ctx, http.MethodGet, "/v1/workspace/mcps", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RestartMCP reconnects the named MCP server and re-discovers its tools,
// prompts, and resources, returning the updated server state.
func (c *Client) RestartMCP(ctx context.Context, name string) (api.MCPServer, error) {
	path, err := c.mcpEndpoint(name, "/restart")
	if err != nil {
		return api.MCPServer{}, err
	}
	var out api.MCPServer
	if err := c.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return api.MCPServer{}, err
	}
	return out, nil
}

// AuthenticateMCP starts or resumes the interactive authorization flow for the
// named MCP server and returns the URL the user should open in a browser.
func (c *Client) AuthenticateMCP(ctx context.Context, name string) (api.MCPAuthResponse, error) {
	path, err := c.mcpEndpoint(name, "/auth")
	if err != nil {
		return api.MCPAuthResponse{}, err
	}
	var out api.MCPAuthResponse
	if err := c.doJSON(ctx, http.MethodPost, path, nil, nil, &out); err != nil {
		return api.MCPAuthResponse{}, err
	}
	return out, nil
}

// CompleteMCPAuth hands a redirect URL copied from the user's browser to the
// authorization flow in progress for the named MCP server. It is the fallback for
// browsers that cannot reach the daemon's loopback callback listener.
func (c *Client) CompleteMCPAuth(ctx context.Context, name string, req api.MCPAuthCallbackRequest) error {
	if strings.TrimSpace(req.CallbackURL) == "" {
		return errors.New("client: MCP callback URL must not be empty")
	}
	path, err := c.mcpEndpoint(name, "/auth/callback")
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, req, nil)
}

// GetMCPPrompt renders a prompt discovered on an MCP server. Prohibited prompts
// are rejected by the daemon unless req.AllowProhibited is set.
func (c *Client) GetMCPPrompt(ctx context.Context, server, prompt string, req api.MCPPromptRequest) (api.MCPPromptResponse, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return api.MCPPromptResponse{}, errors.New("client: MCP prompt name must not be empty")
	}
	path, err := c.mcpEndpoint(server, "/prompts/"+url.PathEscape(prompt))
	if err != nil {
		return api.MCPPromptResponse{}, err
	}
	var out api.MCPPromptResponse
	if err := c.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return api.MCPPromptResponse{}, err
	}
	return out, nil
}

// ReadMCPResource reads a resource URI from an MCP server. Prohibited resources
// are rejected by the daemon unless req.AllowProhibited is set.
func (c *Client) ReadMCPResource(ctx context.Context, server string, req api.MCPResourceRequest) (api.MCPResourceResponse, error) {
	path, err := c.mcpEndpoint(server, "/resources")
	if err != nil {
		return api.MCPResourceResponse{}, err
	}
	var out api.MCPResourceResponse
	if err := c.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return api.MCPResourceResponse{}, err
	}
	return out, nil
}

// AllowMCPPolicy updates the named server's manifest on disk so req.Value is
// permitted, reloads the server, and returns the updated state.
func (c *Client) AllowMCPPolicy(ctx context.Context, server string, req api.MCPAllowPolicyRequest) (api.MCPServer, error) {
	path, err := c.mcpEndpoint(server, "/policies/allow")
	if err != nil {
		return api.MCPServer{}, err
	}
	var out api.MCPServer
	if err := c.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return api.MCPServer{}, err
	}
	return out, nil
}

func (c *Client) mcpEndpoint(name, suffix string) (string, error) {
	if err := c.requireCWD(); err != nil {
		return "", err
	}
	server := strings.TrimSpace(name)
	if server == "" {
		return "", errors.New("client: MCP server name must not be empty")
	}
	return "/v1/workspace/mcps/" + url.PathEscape(server) + suffix, nil
}

// ListModels returns all resolved models across providers in the workspace.
func (c *Client) ListModels(ctx context.Context) ([]api.Model, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.Model
	if err := c.doJSON(ctx, http.MethodGet, "/v1/models", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func escapeSegments(id string) string {
	parts := strings.Split(id, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// GetModel retrieves a model by ID or qualified identifier (e.g. "ollama/qwen3.8").
func (c *Client) GetModel(ctx context.Context, id string) (*api.Model, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("client: model ID must not be empty")
	}
	path := "/v1/models/" + escapeSegments(id)
	var out api.Model
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Permissions retrieves configured project and global permission rules.
func (c *Client) Permissions(ctx context.Context) (*api.PermissionsResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.PermissionsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/permissions", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddPermissionRule appends an allow or deny rule to project or global permissions.
func (c *Client) AddPermissionRule(ctx context.Context, req api.PermissionRuleRequest) (*api.PermissionsResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.PermissionsResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/permissions", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RemovePermissionRule deletes a rule from project or global permissions.
func (c *Client) RemovePermissionRule(ctx context.Context, req api.PermissionRuleRequest) (*api.PermissionsResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.PermissionsResponse
	if err := c.doJSON(ctx, http.MethodDelete, "/v1/permissions", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSandbox retrieves the workspace's sandbox posture: stored sandbox.json
// scopes, their effective merge, host kernel backend diagnostics, and the
// resolved path rules.
func (c *Client) GetSandbox(ctx context.Context) (*api.SandboxResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.SandboxResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sandbox", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateSandbox overwrites one scope's sandbox settings (global or project)
// and returns the refreshed sandbox posture.
func (c *Client) UpdateSandbox(ctx context.Context, req api.UpdateSandboxRequest) (*api.SandboxResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.SandboxResponse
	if err := c.doJSON(ctx, http.MethodPut, "/v1/sandbox", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateSession creates a new session in workspace.
func (c *Client) CreateSession(ctx context.Context, req api.CreateSessionRequest) (*api.Session, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.Session
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sessions", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSessions lists all sessions in workspace ordered by most recently updated.
func (c *Client) ListSessions(ctx context.Context) ([]api.Session, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out []api.Session
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions", nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSession retrieves session metadata and live status by ID.
func (c *Client) GetSession(ctx context.Context, sessionID string) (*api.Session, error) {
	path, err := c.sessionEndpoint(sessionID, "")
	if err != nil {
		return nil, err
	}
	var out api.Session
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateSession modifies session metadata (title, agent, model) on an existing session.
func (c *Client) UpdateSession(ctx context.Context, sessionID string, req api.UpdateSessionRequest) (*api.Session, error) {
	path, err := c.sessionEndpoint(sessionID, "")
	if err != nil {
		return nil, err
	}
	var out api.Session
	if err := c.doJSON(ctx, http.MethodPatch, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSession deletes a session and its associated history and change journals.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	path, err := c.sessionEndpoint(sessionID, "")
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil, nil)
}

// ForkSession branches an existing session into a new top-level session that
// starts from the source's full conversation. An empty title derives one from
// the source session's title.
func (c *Client) ForkSession(ctx context.Context, sessionID string, req api.ForkSessionRequest) (*api.Session, error) {
	path, err := c.sessionEndpoint(sessionID, "/fork")
	if err != nil {
		return nil, err
	}
	var out api.Session
	if err := c.doJSON(ctx, http.MethodPost, path, nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LatestSession returns the workspace's most recently updated top-level
// session without hydrating any session runtime, backing quick resume
// (`-c` / `--continue`). It returns (nil, nil) when the workspace has no
// sessions.
func (c *Client) LatestSession(ctx context.Context) (*api.Session, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}
	var out api.Session
	if err := c.doJSON(ctx, http.MethodGet, "/v1/sessions/latest", nil, nil, &out); err != nil {
		var apiErr *api.Error
		if errors.As(err, &apiErr) && apiErr.Kind == api.ErrKindNotFound {
			return nil, nil
		}
		return nil, err
	}
	if strings.TrimSpace(out.ID) == "" {
		return nil, nil
	}
	return &out, nil
}

// Timeline returns the chronological session timeline for a session.
func (c *Client) Timeline(ctx context.Context, sessionID string) ([]api.TimelineEntry, error) {
	path, err := c.sessionEndpoint(sessionID, "/timeline")
	if err != nil {
		return nil, err
	}
	var out []api.TimelineEntry
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Send submits a user message to a session and triggers a conversational turn
// in the daemon's background runtime.
func (c *Client) Send(ctx context.Context, sessionID string, req api.SendRequest) error {
	path, err := c.sessionEndpoint(sessionID, "/send")
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, req, nil)
}

// UploadMedia stores raw media bytes in the session's content-addressed
// <session-dir>/media/<sha256> store and returns a lightweight descriptor.
func (c *Client) UploadMedia(ctx context.Context, sessionID string, data []byte, mimeType, filename string) (*api.Media, error) {
	path, err := c.sessionEndpoint(sessionID, "/media")
	if err != nil {
		return nil, err
	}
	u := baseURL + path
	q := url.Values{}
	if strings.TrimSpace(filename) != "" {
		q.Set("filename", strings.TrimSpace(filename))
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("client: build request POST %s: %w", path, err)
	}
	req.Header.Set("Accept", "application/json")
	if c.cwd != "" {
		req.Header.Set(api.HeaderCWD, c.cwd)
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", mimeType)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, decodeErrorResponse(resp)
	}

	var out api.Media
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("client: decode response POST %s: %w", path, err)
	}
	return &out, nil
}

// Cancel aborts an in-progress conversational turn on a session.
func (c *Client) Cancel(ctx context.Context, sessionID string) error {
	path, err := c.sessionEndpoint(sessionID, "/cancel")
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}

// Changes returns all recorded file mutation entries for a session.
func (c *Client) Changes(ctx context.Context, sessionID string) ([]api.FileChange, error) {
	path, err := c.sessionEndpoint(sessionID, "/changes")
	if err != nil {
		return nil, err
	}
	var out []api.FileChange
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DiffChange computes the unified diff for a specific journal entry on a path.
func (c *Client) DiffChange(ctx context.Context, sessionID, filePath, entryID string) (string, error) {
	path, err := c.sessionEndpoint(sessionID, "/diff")
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("path", filePath)
	q.Set("entry_id", entryID)
	var out api.DiffResponse
	if err := c.doJSON(ctx, http.MethodGet, path, q, nil, &out); err != nil {
		return "", err
	}
	return out.Diff, nil
}

// Revert reverts a single journal entry, a single file to baseline, or all
// tracked files in the session.
func (c *Client) Revert(ctx context.Context, sessionID string, req api.RevertRequest) error {
	path, err := c.sessionEndpoint(sessionID, "/revert")
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, req, nil)
}

// Tasks returns all background tasks for a session.
func (c *Client) Tasks(ctx context.Context, sessionID string) ([]api.Task, error) {
	path, err := c.sessionEndpoint(sessionID, "/tasks")
	if err != nil {
		return nil, err
	}
	var out api.TasksResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Tasks, nil
}

// KillTask requests termination of an active background task.
func (c *Client) KillTask(ctx context.Context, sessionID, taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return errors.New("client: task ID must not be empty")
	}
	path, err := c.sessionEndpoint(sessionID, "/tasks/"+url.PathEscape(taskID)+"/kill")
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, path, nil, nil, nil)
}

// StreamTaskOutput streams live task output (both backlog and live updates) for a task.
func (c *Client) StreamTaskOutput(ctx context.Context, sessionID, taskID string) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		taskID = strings.TrimSpace(taskID)
		if taskID == "" {
			yield("", errors.New("client: task ID must not be empty"))
			return
		}
		path, err := c.sessionEndpoint(sessionID, "/tasks/"+url.PathEscape(taskID)+"/output")
		if err != nil {
			yield("", err)
			return
		}

		u := baseURL + path
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			yield("", fmt.Errorf("client: build request: %w", err))
			return
		}
		req.Header.Set("Accept", "text/plain")
		if c.cwd != "" {
			req.Header.Set(api.HeaderCWD, c.cwd)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			yield("", err)
			return
		}
		defer func() {
			_ = resp.Body.Close()
		}()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			yield("", decodeErrorResponse(resp))
			return
		}

		buf := make([]byte, 4096)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if !yield(string(buf[:n]), nil) {
					return
				}
			}
			if readErr != nil {
				if errors.Is(readErr, io.EOF) {
					return
				}
				if ctx.Err() != nil {
					return
				}
				yield("", readErr)
				return
			}
		}
	}
}

// Subscribe subscribes an active SSE stream (identified by subscriberID) to additional topics.
func (c *Client) Subscribe(ctx context.Context, subscriberID, since string, topics ...string) (*api.SubscriptionResponse, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		return nil, ErrEmptySubscriberID
	}
	headers := http.Header{
		api.HeaderSubscriberID: []string{subID},
	}
	var out api.SubscriptionResponse
	if err := c.doJSONWithHeaders(ctx, http.MethodPost, "/v1/events/subscribe", nil, headers, api.SubscriptionRequest{
		Topics: topics,
		Since:  strings.TrimSpace(since),
	}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Unsubscribe unsubscribes an active SSE stream (identified by subscriberID) from topics.
func (c *Client) Unsubscribe(ctx context.Context, subscriberID string, topics ...string) (*api.SubscriptionResponse, error) {
	subID := strings.TrimSpace(subscriberID)
	if subID == "" {
		return nil, ErrEmptySubscriberID
	}
	headers := http.Header{
		api.HeaderSubscriberID: []string{subID},
	}
	var out api.SubscriptionResponse
	if err := c.doJSONWithHeaders(ctx, http.MethodPost, "/v1/events/unsubscribe", nil, headers, api.SubscriptionRequest{Topics: topics}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Events opens a real-time Server-Sent Events (SSE) stream with optional subscriberID, since cursor, and initial topics.
func (c *Client) Events(ctx context.Context, subscriberID, since string, topics ...string) iter.Seq2[api.Event, error] {
	return c.EventsWithReady(ctx, subscriberID, since, nil, topics...)
}

// EventsWithReady opens an SSE stream and invokes ready with the server-assigned (or echoed) subscriber ID once connected.
func (c *Client) EventsWithReady(ctx context.Context, subscriberID, since string, ready func(subscriberID string), topics ...string) iter.Seq2[api.Event, error] {
	return func(yield func(api.Event, error) bool) {
		q := url.Values{}
		for _, t := range topics {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				q.Add("topic", trimmed)
			}
		}
		if trimmedSince := strings.TrimSpace(since); trimmedSince != "" {
			q.Set("since", trimmedSince)
		}

		u := baseURL + "/v1/events"
		if encoded := q.Encode(); encoded != "" {
			u += "?" + encoded
		}

		reqCtx, watchdog, stop := newSSEIdleWatchdog(ctx, c.sseIdleTimeout)
		defer stop()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
		if err != nil {
			yield(api.Event{}, fmt.Errorf("client: build events request: %w", err))
			return
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Cache-Control", "no-cache")
		if subID := strings.TrimSpace(subscriberID); subID != "" {
			req.Header.Set(api.HeaderSubscriberID, subID)
		}
		if c.cwd != "" {
			req.Header.Set(api.HeaderCWD, c.cwd)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			if watchdog.fired.Load() && ctx.Err() == nil {
				yield(api.Event{}, fmt.Errorf("client: sse stream silent for %s: %w", c.sseIdleTimeout, ErrSSEIdle))
				return
			}
			yield(api.Event{}, err)
			return
		}
		defer func() {
			_ = resp.Body.Close()
		}()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errResp := decodeErrorResponse(resp)
			if IsNeedSync(errResp) {
				errResp = fmt.Errorf("%w: %w", ErrNeedSync, errResp)
			}
			yield(api.Event{}, errResp)
			return
		}

		if ready != nil {
			ready(strings.TrimSpace(resp.Header.Get(api.HeaderSubscriberID)))
		}

		streamSSE(reqCtx, &sseTouchedReader{Reader: resp.Body, watchdog: watchdog}, yield)
		if watchdog.fired.Load() && ctx.Err() == nil {
			yield(api.Event{}, fmt.Errorf("client: sse stream silent for %s: %w", c.sseIdleTimeout, ErrSSEIdle))
		}
	}
}

// sseIdleWatchdog cancels its context once the stream has delivered no bytes
// for the configured idle interval. The daemon's heartbeat comments reset the
// timer on healthy connections, so firing means the connection is half-open.
type sseIdleWatchdog struct {
	idle  time.Duration
	last  atomic.Int64
	fired atomic.Bool
}

func newSSEIdleWatchdog(ctx context.Context, idle time.Duration) (context.Context, *sseIdleWatchdog, context.CancelFunc) {
	streamCtx, cancel := context.WithCancel(ctx)
	w := &sseIdleWatchdog{idle: idle}
	w.last.Store(time.Now().UnixNano())
	stop := sync.OnceFunc(cancel)
	go func() {
		ticker := time.NewTicker(max(idle/4, 10*time.Millisecond))
		defer ticker.Stop()
		for {
			select {
			case <-streamCtx.Done():
				return
			case <-ticker.C:
				if time.Since(time.Unix(0, w.last.Load())) >= w.idle {
					w.fired.Store(true)
					stop()
					return
				}
			}
		}
	}()
	return streamCtx, w, stop
}

// sseTouchedReader records every successful read as stream activity.
type sseTouchedReader struct {
	io.Reader
	watchdog *sseIdleWatchdog
}

func (r *sseTouchedReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.watchdog.last.Store(time.Now().UnixNano())
	}
	return n, err
}

func streamSSE(ctx context.Context, body io.Reader, yield func(api.Event, error) bool) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), api.MaxExecFrameBytes)

	var dataBuf bytes.Buffer

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.HasPrefix(line, ":") {
			continue
		}
		if line == "" {
			if dataBuf.Len() == 0 {
				continue
			}
			var ev api.Event
			if err := json.Unmarshal(dataBuf.Bytes(), &ev); err != nil {
				dataBuf.Reset()
				if !yield(api.Event{}, fmt.Errorf("client: decode sse event: %w", err)) {
					return
				}
				continue
			}
			dataBuf.Reset()
			if !yield(ev, nil) {
				return
			}
			continue
		}
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			val := strings.TrimPrefix(after, " ")
			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.WriteString(val)
		}
	}

	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		yield(api.Event{}, err)
	}
}

func (c *Client) sessionEndpoint(sessionID, suffix string) (string, error) {
	if err := c.requireCWD(); err != nil {
		return "", err
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", ErrEmptySessionID
	}
	path := "/v1/sessions/" + url.PathEscape(sid) + suffix
	return path, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, reqBody any, respBody any) error {
	return c.doJSONWithHeaders(ctx, method, path, query, nil, reqBody, respBody)
}

func (c *Client) doJSONWithHeaders(ctx context.Context, method, path string, query url.Values, headers http.Header, reqBody any, respBody any) error {
	u := baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("client: marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, bodyReader)
	if err != nil {
		return fmt.Errorf("client: build request %s %s: %w", method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if c.cwd != "" {
		req.Header.Set(api.HeaderCWD, c.cwd)
	}
	for k, vs := range headers {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeErrorResponse(resp)
	}

	if respBody == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	if err := json.NewDecoder(resp.Body).Decode(respBody); err != nil {
		return fmt.Errorf("client: decode response %s %s: %w", method, path, err)
	}
	return nil
}

func decodeErrorResponse(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var apiErr api.Error
	if json.Unmarshal(raw, &apiErr) == nil && (apiErr.Code != "" || apiErr.Message != "" || apiErr.Kind != "") {
		if apiErr.Kind == "" {
			apiErr.Kind = kindFromHTTPStatus(resp.StatusCode)
		}
		return &apiErr
	}
	msg := strings.TrimSpace(string(raw))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &api.Error{
		Kind:    kindFromHTTPStatus(resp.StatusCode),
		Message: msg,
	}
}

func kindFromHTTPStatus(status int) api.ErrorKind {
	switch status {
	case http.StatusBadRequest:
		return api.ErrKindInvalid
	case http.StatusNotFound:
		return api.ErrKindNotFound
	case http.StatusConflict:
		return api.ErrKindConflict
	case http.StatusForbidden:
		return api.ErrKindPermission
	case http.StatusUnauthorized:
		return api.ErrKindUnauthorized
	case http.StatusRequestEntityTooLarge:
		return api.ErrKindTooLarge
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		return api.ErrKindUnavailable
	default:
		return api.ErrKindInternal
	}
}

// SessionUsage returns the token, cost and tool usage of a session.
func (c *Client) SessionUsage(ctx context.Context, sessionID string) (api.SessionUsage, error) {
	path, err := c.sessionEndpoint(sessionID, "/usage")
	if err != nil {
		return api.SessionUsage{}, err
	}
	var out api.SessionUsage
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return api.SessionUsage{}, err
	}
	return out, nil
}

// Usage returns the usage summary of the workspace or of all workspaces.
func (c *Client) Usage(ctx context.Context, req api.UsageRequest) (api.UsageSummary, error) {
	if err := c.requireCWD(); err != nil {
		return api.UsageSummary{}, err
	}
	query := url.Values{}
	if req.Scope != "" {
		query.Set("scope", string(req.Scope))
	}
	if req.GroupBy != "" {
		query.Set("group_by", string(req.GroupBy))
	}
	if !req.Since.IsZero() {
		query.Set("since", req.Since.UTC().Format(time.RFC3339))
	}
	if !req.Until.IsZero() {
		query.Set("until", req.Until.UTC().Format(time.RFC3339))
	}
	var out api.UsageSummary
	if err := c.doJSON(ctx, http.MethodGet, "/v1/usage", query, nil, &out); err != nil {
		return api.UsageSummary{}, err
	}
	return out, nil
}

// QueryMetrics runs a generic metrics query.
func (c *Client) QueryMetrics(ctx context.Context, q api.MetricsQuery) (api.MetricsResult, error) {
	if err := c.requireCWD(); err != nil {
		return api.MetricsResult{}, err
	}
	var out api.MetricsResult
	if err := c.doJSON(ctx, http.MethodPost, "/v1/metrics/query", nil, q, &out); err != nil {
		return api.MetricsResult{}, err
	}
	return out, nil
}
