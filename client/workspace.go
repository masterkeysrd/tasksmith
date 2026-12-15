package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
)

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

func (c *Client) InitWorkspaceWithResult(
	ctx context.Context,
	req api.InitWorkspaceRequest,
) (api.InitWorkspaceResponse, error) {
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
func (c *Client) VerifyProvider(
	ctx context.Context,
	req api.VerifyProviderRequest,
) (*api.VerifyProviderResponse, error) {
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
func (c *Client) CompleteProviderAuth(
	ctx context.Context,
	provider string,
	req api.ProviderAuthCallbackRequest,
) (*api.ProviderAuthResponse, error) {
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
	if err := c.doJSON(
		ctx,
		http.MethodPatch,
		path,
		nil,
		api.SetProviderEnabledRequest{Enabled: enabled},
		&out,
	); err != nil {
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
	if err := c.doJSON(
		ctx,
		http.MethodPatch,
		path,
		nil,
		api.SetToolEnabledRequest{Enabled: enabled},
		&out,
	); err != nil {
		return nil, err
	}

	return out, nil
}

// UpdateProviderModels rewrites the named provider manifest's declared models
// and optional default completion model, reloads the workspace, and returns
// the updated provider listing.
func (c *Client) UpdateProviderModels(
	ctx context.Context,
	name string,
	req api.UpdateProviderModelsRequest,
) ([]api.WorkspaceProvider, error) {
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
func (c *Client) AssignModelAliases(
	ctx context.Context,
	req api.AssignModelAliasesRequest,
) (api.AssignModelAliasesResponse, error) {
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
func (c *Client) AddPermissionRule(
	ctx context.Context,
	req api.PermissionRuleRequest,
) (*api.PermissionsResponse, error) {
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
func (c *Client) RemovePermissionRule(
	ctx context.Context,
	req api.PermissionRuleRequest,
) (*api.PermissionsResponse, error) {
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

// GetSettings retrieves global and project settings.json documents, effective
// resolved values, built-in defaults, and portable display paths.
func (c *Client) GetSettings(ctx context.Context) (*api.SettingsResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}

	var out api.SettingsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/settings", nil, nil, &out); err != nil {
		return nil, err
	}

	return &out, nil
}

// UpdateSettings atomically patches one settings.json scope (global or project)
// and returns the refreshed settings snapshot.
func (c *Client) UpdateSettings(ctx context.Context, req api.UpdateSettingsRequest) (*api.SettingsResponse, error) {
	if err := c.requireCWD(); err != nil {
		return nil, err
	}

	var out api.SettingsResponse
	if err := c.doJSON(ctx, http.MethodPatch, "/v1/settings", nil, req, &out); err != nil {
		return nil, err
	}

	return &out, nil
}
