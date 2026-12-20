package server

import (
	"context"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
)

type SystemBackend interface {
	Health(ctx context.Context) (*api.HealthResponse, error)
	Shutdown(ctx context.Context) error
}

type EventBackend interface {
	AddSubscriber(
		ctx context.Context,
		subscriberID, since string,
		topics ...string,
	) (*broker.Subscriber, []string, error)
	RemoveSubscriber(sub *broker.Subscriber)
	Subscribe(ctx context.Context, subscriberID, since string, topics ...string) ([]string, error)
	Unsubscribe(ctx context.Context, subscriberID string, topics ...string) ([]string, error)
	FormatEvent(msg broker.Message) (api.Event, error)
	Done() <-chan struct{}
}

type WorkspaceBackend interface {
	GetWorkspace(ctx context.Context, workspace string) (*api.Workspace, error)
	ReloadWorkspace(ctx context.Context, workspace string) error
	ListAgents(ctx context.Context, workspace string) ([]api.Agent, error)
	GetAgent(ctx context.Context, workspace, name string) (*api.Agent, error)
	ListCommands(ctx context.Context, workspace string) ([]api.Command, error)
	GetCommand(ctx context.Context, workspace, name string) (*api.Command, error)
	ListSkills(ctx context.Context, workspace string) ([]api.Skill, error)
	GetSkill(ctx context.Context, workspace, name string) (*api.Skill, error)
	ListRules(ctx context.Context, workspace string) ([]api.Rule, error)
	ListTools(ctx context.Context, workspace, agent string) ([]api.Tool, error)
	// SetToolEnabled patches tool availability (manifest spec.enabled or a
	// WORKSPACE.md tools policy exclusion) and reloads the workspace.
	SetToolEnabled(ctx context.Context, workspace, name string, enabled bool) ([]api.Tool, error)
	ListModels(ctx context.Context, workspace string) ([]api.Model, error)
	GetModel(ctx context.Context, workspace, id string) (*api.Model, error)
	// GetModelQuota returns a nil payload when the model's provider does not
	// report quotas; the router renders that as HTTP 204.
	GetModelQuota(ctx context.Context, workspace, id string) (*api.ModelQuota, error)
	// GetQuotaSnapshots returns the multi-bucket quota snapshots across all
	// quota-capable providers in the workspace.
	GetQuotaSnapshots(ctx context.Context, workspace string) (*api.QuotaSnapshotResponse, error)
	GetPermissions(ctx context.Context, workspace string) (*api.PermissionsResponse, error)
	AddPermissionRule(
		ctx context.Context,
		workspace string,
		req api.PermissionRuleRequest,
	) (*api.PermissionsResponse, error)
	RemovePermissionRule(
		ctx context.Context,
		workspace string,
		req api.PermissionRuleRequest,
	) (*api.PermissionsResponse, error)
	GetSandbox(ctx context.Context, workspace string) (*api.SandboxResponse, error)
	UpdateSandbox(ctx context.Context, workspace string, req api.UpdateSandboxRequest) (*api.SandboxResponse, error)
	GetSettings(ctx context.Context, workspace string) (*api.SettingsResponse, error)
	UpdateSettings(ctx context.Context, workspace string, req api.UpdateSettingsRequest) (*api.SettingsResponse, error)
	GetTrustStatus(ctx context.Context, workspace string) (*api.TrustStatus, error)
	TrustWorkspace(ctx context.Context, req api.TrustFolderRequest) error
	RevokeTrust(ctx context.Context, workspace string) error
	GetWorkspaceStatus(ctx context.Context, workspace string) (*api.WorkspaceStatus, error)
	InitWorkspace(ctx context.Context, req api.InitWorkspaceRequest) (*api.InitWorkspaceResponse, error)
	VerifyProvider(ctx context.Context, req api.VerifyProviderRequest) (*api.VerifyProviderResponse, error)
	StartProviderAuth(ctx context.Context, provider string) (*api.ProviderAuthResponse, error)
	GetProviderAuthStatus(ctx context.Context, provider string) (*api.ProviderAuthResponse, error)
	// CompleteProviderAuth feeds a redirect URL the user copied from their
	// browser to the provider OAuth flow in progress.
	CompleteProviderAuth(
		ctx context.Context,
		provider string,
		req api.ProviderAuthCallbackRequest,
	) (*api.ProviderAuthResponse, error)
	LogoutProviderAuth(ctx context.Context, provider string) (*api.ProviderAuthResponse, error)
	ListProviders(ctx context.Context) ([]api.ProviderSummary, error)
	// ListWorkspaceProviders returns the ModelProviders this workspace resolved
	// across tiers, including disabled and shadowed manifests.
	ListWorkspaceProviders(ctx context.Context, workspace string) ([]api.WorkspaceProvider, error)
	// SetProviderEnabled patches spec.enabled on the owning manifest (or writes
	// a workspace shadow for an inherited provider) and reloads the workspace.
	SetProviderEnabled(ctx context.Context, workspace, name string, enabled bool) ([]api.WorkspaceProvider, error)
	UpdateProviderModels(
		ctx context.Context,
		workspace, name string,
		req api.UpdateProviderModelsRequest,
	) ([]api.WorkspaceProvider, error)
	CreateProvider(ctx context.Context, workspace string, req api.CreateProviderRequest) (*api.WorkspaceProvider, error)
	AssignModelAliases(
		ctx context.Context,
		workspace string,
		req api.AssignModelAliasesRequest,
	) (*api.AssignModelAliasesResponse, error)
	ListAliasAssignments(ctx context.Context, workspace string) ([]api.AliasAssignment, error)
	// ListProviderCatalog lists the models a configured provider's type offers.
	// A provider whose type has no catalog answers with an empty listing.
	ListProviderCatalog(ctx context.Context, workspace, name string) ([]api.ProviderCatalogEntry, error)
	ListWorkspaceFiles(ctx context.Context, workspace string, req api.ListFilesRequest) ([]api.WorkspaceFile, error)
}

// MCPBackend serves the workspace's configured MCP servers: their discovered
// tools, prompts, and resources, plus restart, interactive authorization,
// prompt rendering, resource reads, and manifest policy updates.
type MCPBackend interface {
	ListBuiltinMCPs(ctx context.Context, workspace string) ([]api.BuiltinMCP, error)
	EnableBuiltinMCP(ctx context.Context, workspace string, req api.EnableBuiltinMCPRequest) ([]api.MCPServer, error)
	ListMCPs(ctx context.Context, workspace string) ([]api.MCPServer, error)
	// SetMCPEnabled patches MCP server availability (manifest spec.enabled or
	// a WORKSPACE.md MCPs policy exclusion) and reloads the workspace.
	SetMCPEnabled(ctx context.Context, workspace, name string, enabled bool) ([]api.MCPServer, error)
	RestartMCP(ctx context.Context, workspace, name string) (api.MCPServer, error)
	AuthenticateMCP(ctx context.Context, workspace, name string) (api.MCPAuthResponse, error)
	// CompleteMCPAuth feeds a redirect URL the user copied from their browser to
	// the authorization flow in progress for a server.
	CompleteMCPAuth(ctx context.Context, workspace, name string, req api.MCPAuthCallbackRequest) error
	GetMCPPrompt(
		ctx context.Context,
		workspace, name, prompt string,
		req api.MCPPromptRequest,
	) (api.MCPPromptResponse, error)
	ReadMCPResource(
		ctx context.Context,
		workspace, name string,
		req api.MCPResourceRequest,
	) (api.MCPResourceResponse, error)
	AllowMCPPolicy(ctx context.Context, workspace, name string, req api.MCPAllowPolicyRequest) (api.MCPServer, error)
}

type SessionBackend interface {
	Done() <-chan struct{}
	CreateSession(ctx context.Context, workspace string, req api.CreateSessionRequest) (*api.Session, bool, error)
	PreviewSession(ctx context.Context, workspace string, req api.PreviewSessionRequest) (*api.SessionPreview, error)
	ListSessions(ctx context.Context, workspace string) ([]api.Session, error)
	LatestSession(ctx context.Context, workspace string) (*api.Session, error)
	GetSession(ctx context.Context, workspace, id string) (*api.Session, error)
	UpdateSession(ctx context.Context, workspace, id string, req api.UpdateSessionRequest) (*api.Session, error)
	ForkSession(ctx context.Context, workspace, id string, req api.ForkSessionRequest) (*api.Session, error)
	DeleteSession(ctx context.Context, workspace, id string) error
	Timeline(ctx context.Context, workspace, id string) ([]api.TimelineEntry, error)
	Send(ctx context.Context, workspace, id string, req api.SendRequest) error
	UploadMedia(ctx context.Context, workspace, id, mimeType, filename string, data []byte) (*api.Media, error)
	ListMedia(ctx context.Context, workspace, id string, opts api.MediaListOptions) (api.MediaList, error)
	ReadMedia(ctx context.Context, workspace, id, sha256 string) ([]byte, api.MediaItem, error)
	Cancel(ctx context.Context, workspace, id string) error
	PopQueue(ctx context.Context, workspace, id string) ([]api.QueueItem, error)

	Changes(ctx context.Context, workspace, id string) ([]api.FileChange, error)
	Diff(ctx context.Context, workspace, id, path, entryID string) (*api.DiffResponse, error)
	Revert(ctx context.Context, workspace, id string, req api.RevertRequest) error

	Tasks(ctx context.Context, workspace, id string) ([]api.Task, error)
	KillTask(ctx context.Context, workspace, id, taskID string) error
	StreamTaskOutput(ctx context.Context, workspace, id, taskID string) (<-chan string, string, func(), error)
}

// MetricsBackend serves read-only usage and metrics queries.
type MetricsBackend interface {
	MetricsQuery(ctx context.Context, req api.MetricsQuery) (*api.MetricsResult, error)
	SessionUsage(ctx context.Context, workspace, id string) (*api.SessionUsage, error)
	Usage(ctx context.Context, workspace string, req api.UsageRequest) (*api.UsageSummary, error)
}

type Backend interface {
	SystemBackend
	EventBackend
	WorkspaceBackend
	MCPBackend
	SessionBackend
	MetricsBackend
}
