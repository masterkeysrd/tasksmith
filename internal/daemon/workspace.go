package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/runtime"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

// WorkspaceBackend implementation

func (d *Daemon) GetWorkspace(ctx context.Context, rawWS string) (*api.Workspace, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	var resolvedDefault *api.Model
	cat := rt.Workspace().Catalog()
	defaultAgent := cat.DefaultAgentName()

	var candidates []string
	if resolvedAgent, err := cat.ResolveAgent(
		defaultAgent,
	); err == nil && resolvedAgent != nil &&
		resolvedAgent.Agent != nil {
		candidates = resolvedAgent.Agent.Spec.Models
	}

	if model, ok := rt.Catalog().ResolveContext(ctx, models.RoleCompletion, candidates...); ok {
		converted := model.ToAPI()

		var agentThinking *api.ThinkingSetting
		if ag, ok := cat.GetAgent(defaultAgent); ok {
			agentThinking = ag.Thinking
		}
		converted.ThinkingDefault = model.EffectiveThinking(nil, agentThinking)
		resolvedDefault = &converted
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cleanDir, _ := fsutils.CleanPath(rawWS)

	// Workspace warnings are durable startup diagnostics. MCP server health changes
	// during the session, so the CLI reports it in /warnings from the MCP listing
	// instead of this response.
	var sandboxWarnings []string

	// The effective sandbox posture comes from sandbox.json (global + project
	// scopes); a manager failure degrades to the platform default rather than
	// failing the whole workspace read, but the read failure itself is surfaced
	// as a warning so a malformed file is never silent.
	sandboxMode := sandbox.DefaultMode()

	if cfgMgr := rt.SandboxConfig(); cfgMgr != nil {
		if eff, err := cfgMgr.Effective(); err == nil {
			if resolved, err := eff.ResolveMode(""); err == nil {
				sandboxMode = resolved
			}

			if avail := sandbox.Availability(); !avail.Available {
				// Without an explicit mode the user has not opted into local
				// isolation, so tell them kernel sandboxing is off by default
				// here; an explicit native request on such a host always
				// deserves the warning too.
				if eff.Mode == "" || eff.Mode == api.SandboxNative {
					detail := "Using local isolation."
					if rem := strings.TrimSpace(avail.Remediation); rem != "" {
						detail = "Using local isolation. " + rem
					}

					sandboxWarnings = append(sandboxWarnings, "Kernel sandboxing unavailable\n"+detail)
				}
			}
		} else {
			sandboxWarnings = append(
				sandboxWarnings,
				"Could not read sandbox.json\n"+
					"Using default sandbox posture. Check global and project sandbox.json for syntax errors.",
			)
		}
	}

	warnings := append([]string(nil), sandboxWarnings...)
	if wsWarnings := rt.Workspace().Catalog().Warnings(); len(wsWarnings) > 0 {
		warnings = append(warnings, wsWarnings...)
	}
	warnedProviders := make(map[string]bool)
	invalidByName := make(map[string]bool)

	if gw := rt.Gateway(); gw != nil {
		for _, p := range gw.ListProviders() {
			if p.InvalidConfig {
				invalidByName[p.Name] = true
			}

			if p.Warning != "" {
				warnings = append(warnings, p.Warning)
				warnedProviders[p.Name] = true
			}
		}
	}

	wsEnv := rt.Workspace().Env()
	for _, rec := range rt.Workspace().ProviderRecords() {
		if !rec.Enabled || rec.Shadowed || warnedProviders[rec.Name] {
			continue
		}

		status, _, _ := providerStatusFor(rec, wsEnv, invalidByName[rec.Name], d.auth)
		if status == string(auth.HealthExpired) || status == string(auth.HealthInvalid) {
			failure := gateway.ProviderAuthError{
				Provider: rec.Name,
				OAuth:    status == string(auth.HealthExpired),
			}
			warnings = append(warnings, failure.UserMessage())
		}
	}

	return &api.Workspace{
		Name:            rt.Workspace().Name(),
		RootDir:         rt.Workspace().RootDir(),
		CWD:             cleanDir,
		DefaultAgent:    defaultAgent,
		DefaultModel:    resolvedDefault,
		Warnings:        warnings,
		SandboxWarnings: sandboxWarnings,
		IsRestricted:    rt.Workspace().IsRestricted(),
		SandboxMode:     sandboxMode,
		ShellFlavor:     rt.Workspace().RuntimeEnv().ShellFlavor,
	}, nil
}

func (d *Daemon) ReloadWorkspace(ctx context.Context, rawWS string) error {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return err
	}

	return rt.Reload(ctx)
}

// ListWorkspaceFiles searches and ranks workspace files and directories for context mentions.
func (d *Daemon) ListWorkspaceFiles(
	ctx context.Context,
	rawWS string,
	req api.ListFilesRequest,
) ([]api.WorkspaceFile, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	return rt.ListFiles(ctx, req)
}

func (d *Daemon) GetPermissions(ctx context.Context, rawWS string) (*api.PermissionsResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	proj, err := rt.Permissions().Get(api.ScopeProject)
	if err != nil {
		return nil, err
	}

	glob, err := rt.Permissions().Get(api.ScopeGlobal)
	if err != nil {
		return nil, err
	}

	return &api.PermissionsResponse{
		Project: proj,
		Global:  glob,
	}, nil
}

func (d *Daemon) AddPermissionRule(
	ctx context.Context,
	rawWS string,
	req api.PermissionRuleRequest,
) (*api.PermissionsResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if err := rt.Permissions().AddRule(req.Scope, req.Effect, req.Rule); err != nil {
		return nil, err
	}

	return d.GetPermissions(ctx, rawWS)
}

func (d *Daemon) RemovePermissionRule(
	ctx context.Context,
	rawWS string,
	req api.PermissionRuleRequest,
) (*api.PermissionsResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	if err := rt.Permissions().RemoveRule(req.Scope, req.Effect, req.Rule); err != nil {
		return nil, err
	}

	return d.GetPermissions(ctx, rawWS)
}

// GetSandbox returns the workspace's sandbox posture: the stored global and
// project sandbox.json scopes, their effective merge, host kernel backend
// diagnostics, and the canonical resolved path rules for transparent
// inspection in clients.
func (d *Daemon) GetSandbox(ctx context.Context, rawWS string) (*api.SandboxResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	cfgMgr := rt.SandboxConfig()
	if cfgMgr == nil {
		return nil, errs.E(
			errs.Internal, api.ErrCodeInternal,
			"daemon: sandbox settings manager is unavailable for this workspace",
		)
	}

	project, err := cfgMgr.Get(api.ScopeProject)
	if err != nil {
		return nil, err
	}

	global, err := cfgMgr.Get(api.ScopeGlobal)
	if err != nil {
		return nil, err
	}

	eff, err := cfgMgr.Effective()
	if err != nil {
		return nil, err
	}

	return &api.SandboxResponse{
		Global:        global,
		Project:       project,
		Effective:     eff.Settings,
		Availability:  sandbox.Availability(),
		ResolvedPaths: eff.ResolvedPaths(),
		Restricted:    cfgMgr.Restricted(),
	}, nil
}

// UpdateSandbox validates and atomically overwrites one scope's sandbox.json
// settings, then refreshes the kernel path policy of every open session in the
// workspace so edits take effect on the next command without restarting them.
// It returns the updated [api.SandboxResponse].
func (d *Daemon) UpdateSandbox(
	ctx context.Context,
	rawWS string,
	req api.UpdateSandboxRequest,
) (*api.SandboxResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	cfgMgr := rt.SandboxConfig()
	if cfgMgr == nil {
		return nil, errs.E(
			errs.Internal, api.ErrCodeInternal,
			"daemon: sandbox settings manager is unavailable for this workspace",
		)
	}

	if err := cfgMgr.Set(req.Scope, req.Settings); err != nil {
		return nil, err
	}

	d.runtimes.RefreshSandbox(rt, req.Scope)

	return d.GetSandbox(ctx, rawWS)
}

// GetSettings returns the stored global and project settings.json documents,
// resolved effective values, built-in defaults, and portable display paths.
func (d *Daemon) GetSettings(ctx context.Context, rawWS string) (*api.SettingsResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	ws := rt.Workspace()

	return workspace.GetSettings(ws.RootDir(), ws.PortablePath)
}

// UpdateSettings validates and atomically patches one scope's settings.json
// file, refreshes live workspace/catalog settings and active sessions, and
// returns the updated [api.SettingsResponse].
func (d *Daemon) UpdateSettings(
	ctx context.Context,
	rawWS string,
	req api.UpdateSettingsRequest,
) (*api.SettingsResponse, error) {
	rt, err := d.workspace(ctx, rawWS)
	if err != nil {
		return nil, err
	}

	ws := rt.Workspace()
	if err := workspace.UpdateSettings(ws.RootDir(), req); err != nil {
		return nil, err
	}

	d.runtimes.RefreshSettings(rt, req.Scope)

	return d.GetSettings(ctx, rawWS)
}

func (d *Daemon) GetTrustStatus(ctx context.Context, rawWS string) (*api.TrustStatus, error) {
	cleanDir, err := fsutils.CleanPath(rawWS)
	if err != nil {
		return nil, err
	}

	isTrusted, fpChanged, err := workspace.IsTrusted(cleanDir)
	if err != nil {
		return nil, err
	}

	summary, err := workspace.ScanExecutableConfig(cleanDir)
	if err != nil {
		return nil, err
	}

	return &api.TrustStatus{
		Path:               cleanDir,
		IsTrusted:          isTrusted,
		FingerprintChanged: fpChanged,
		Executables: api.ExecutableConfigSummary{
			MCPServers:  summary.MCPServers,
			CustomTools: summary.CustomTools,
			Decisions:   summary.Decisions,
			HasEnv:      summary.HasEnv,
		},
	}, nil
}

func (d *Daemon) TrustWorkspace(ctx context.Context, req api.TrustFolderRequest) error {
	cleanDir, err := fsutils.CleanPath(req.Path)
	if err != nil {
		return err
	}

	scope := req.Scope
	if scope == "" {
		scope = api.TrustScopeFolder
	}

	if !scope.Valid() {
		return errs.E(errs.Invalid, api.ErrCodeBadRequest, fmt.Sprintf("invalid trust scope %q", scope))
	}

	prev, hadPrev, err := workspace.LookupTrustEntry(cleanDir)
	if err != nil {
		return err
	}

	if err := workspace.TrustFolder(cleanDir, scope); err != nil {
		return err
	}

	if err := d.reloadWorkspacesUnder(context.WithoutCancel(ctx), cleanDir); err != nil {
		if restoreErr := workspace.RestoreTrustEntry(cleanDir, prev, hadPrev); restoreErr != nil {
			return fmt.Errorf("%w (rollback trust: %v)", err, restoreErr)
		}

		if rollbackErr := d.reloadWorkspacesUnder(context.WithoutCancel(ctx), cleanDir); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("reload after trust rollback: %w", rollbackErr))
		}

		return err
	}

	return nil
}

func (d *Daemon) RevokeTrust(ctx context.Context, rawWS string) error {
	cleanDir, err := fsutils.CleanPath(rawWS)
	if err != nil {
		return err
	}

	if err := workspace.RevokeTrust(cleanDir); err != nil {
		return err
	}

	return d.reloadWorkspacesUnder(context.WithoutCancel(ctx), cleanDir)
}

func (d *Daemon) GetWorkspaceStatus(ctx context.Context, rawWS string) (*api.WorkspaceStatus, error) {
	cleanDir, err := fsutils.CleanPath(rawWS)
	if err != nil {
		return nil, err
	}

	isTrusted, fpChanged, err := workspace.IsTrusted(cleanDir)
	if err != nil {
		return nil, err
	}

	summary, err := workspace.ScanExecutableConfig(cleanDir)
	if err != nil {
		return nil, err
	}

	isConfigured := workspace.IsConfigured(cleanDir)
	_, errAgents := os.Stat(filepath.Join(cleanDir, "AGENTS.md"))
	hasAgentsMD := (errAgents == nil)

	globalProviders := d.scanGlobalProviders()
	globalMCPs := d.scanGlobalMCPs()

	var missingCredentials []string
	if isConfigured {
		missingCredentials = d.checkMissingCredentials(cleanDir)
	}

	var attribution *api.AttributionSettings

	if globalSettings, settingsErr := workspace.LoadGlobalSettings(); settingsErr != nil {
		d.logger.Warn("failed to load global settings for workspace status", log.String("error", settingsErr.Error()))
	} else {
		attribution = globalSettings.Attribution.Clone()
	}

	needsOnboarding := (!isTrusted || fpChanged || !isConfigured || len(missingCredentials) > 0)

	return &api.WorkspaceStatus{
		Path:               cleanDir,
		IsTrusted:          isTrusted,
		FingerprintChanged: fpChanged,
		IsConfigured:       isConfigured,
		HasAgentsMD:        hasAgentsMD,
		Executables: api.ExecutableConfigSummary{
			MCPServers:  summary.MCPServers,
			CustomTools: summary.CustomTools,
			Decisions:   summary.Decisions,
			HasEnv:      summary.HasEnv,
		},
		GlobalProviders:    globalProviders,
		GlobalMCPs:         globalMCPs,
		MissingCredentials: missingCredentials,
		Attribution:        attribution,
		NeedsOnboarding:    needsOnboarding,
	}, nil
}

func (d *Daemon) scanGlobalMCPs() []string {
	var mcps []string
	seen := make(map[string]struct{})

	for _, userDir := range xdg.UserResourceDirs() {
		entries, err := os.ReadDir(filepath.Join(userDir, "mcps"))
		if err != nil {
			continue
		}

		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}

			name := entry.Name()
			if !strings.HasSuffix(name, ".mcp.yaml") && !strings.HasSuffix(name, ".yaml") {
				continue
			}

			cleanName := strings.TrimSuffix(strings.TrimSuffix(name, ".mcp.yaml"), ".yaml")
			if _, ok := seen[cleanName]; ok {
				continue
			}
			seen[cleanName] = struct{}{}
			mcps = append(mcps, cleanName)
		}
	}
	sort.Strings(mcps)

	return mcps
}

func (d *Daemon) InitWorkspace(ctx context.Context, req api.InitWorkspaceRequest) (*api.InitWorkspaceResponse, error) {
	d.providerInstallMu.Lock()
	defer d.providerInstallMu.Unlock()

	cleanDir, err := fsutils.CleanPath(req.CWD)
	if err != nil {
		return nil, err
	}

	var defaultModels map[warp.ModelRole]string
	if len(req.DefaultModels) > 0 {
		defaultModels = make(map[warp.ModelRole]string)
		for k, v := range req.DefaultModels {
			defaultModels[warp.ModelRole(k)] = v
		}
	}

	opts := workspace.InitOptions{
		Scope:         req.Scope,
		ProjectName:   req.ProjectName,
		Provider:      req.Provider,
		ProviderType:  req.ProviderType,
		APIKey:        req.APIKey,
		Endpoint:      req.Endpoint,
		AuthType:      req.AuthType,
		AuthEnv:       req.AuthEnv,
		DefaultModels: defaultModels,
		DisabledTools: req.DisabledTools,
		DisabledMCPs:  req.DisabledMCPs,
	}

	skipped, err := workspace.Initialize(ctx, cleanDir, opts)
	if err != nil {
		return nil, err
	}

	if req.DefaultMode != "" {
		if err := permissions.UpdateGlobal(req.DefaultMode); err != nil {
			return nil, fmt.Errorf("daemon: update default permission mode: %w", err)
		}
	}

	if req.Attribution != nil {
		if err := workspace.UpdateGlobalAttribution(req.Attribution); err != nil {
			return nil, fmt.Errorf("daemon: update attribution settings: %w", err)
		}
	}

	d.reloadAllWorkspaces(ctx)

	return &api.InitWorkspaceResponse{Status: "ok", SkippedPresetAliases: skipped}, nil
}

func (d *Daemon) workspace(ctx context.Context, dir string) (*runtime.Workspace, error) {
	return d.runtimes.Open(ctx, dir)
}

func (d *Daemon) Workspaces() []string { return d.runtimes.Names() }

func (d *Daemon) reloadAllWorkspaces(ctx context.Context) {
	if err := d.reloadWorkspacesUnder(ctx, ""); err != nil {
		d.logger.Warn("failed to reload workspaces", log.String("error", err.Error()))
	}
}

func (d *Daemon) reloadWorkspacesUnder(ctx context.Context, dir string) error {
	owners := d.runtimes.ForRoot(dir)
	var errs []error

	for _, owner := range owners {
		if err := owner.Reload(ctx); err != nil {
			errs = append(errs, fmt.Errorf("reload %q: %w", owner.Dir(), err))
		}
	}

	return errors.Join(errs...)
}
