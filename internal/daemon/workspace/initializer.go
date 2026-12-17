package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/env"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/version"
	"github.com/masterkeysrd/warp"
)

// InitOptions configures the initialization of a workspace directory.
type InitOptions struct {
	Scope            string                    `json:"scope,omitempty"` // "user", "workspace", "project"
	ProjectName      string                    `json:"project_name,omitempty"`
	Provider         string                    `json:"provider,omitempty"`
	ProviderType     string                    `json:"provider_type,omitempty"`
	SelectedProvider string                    `json:"selected_provider,omitempty"`
	APIKey           string                    `json:"api_key,omitempty"`
	Endpoint         string                    `json:"endpoint,omitempty"`
	DefaultModels    map[warp.ModelRole]string `json:"default_models,omitempty"`
	DefaultAgent     string                    `json:"default_agent,omitempty"`
	ModelAliases     map[string]string         `json:"model_aliases,omitempty"`
	DisabledTools    []string                  `json:"disabled_tools,omitempty"`
	DisabledMCPs     []string                  `json:"disabled_mcps,omitempty"`
	AuthorizedTools  []string                  `json:"authorized_tools,omitempty"`
	TrustOnly        bool                      `json:"trust_only,omitempty"`
	AuthType         string                    `json:"auth_type,omitempty"`
	AuthEnv          string                    `json:"auth_env,omitempty"`
	AuthFile         string                    `json:"auth_file,omitempty"`
	AuthHeader       string                    `json:"auth_header,omitempty"`
}

func (o InitOptions) providerName() string {
	if o.Provider != "" {
		return o.Provider
	}

	return o.SelectedProvider
}

// IsConfigured reports whether dir contains a WORKSPACE.md file or a .agents directory.
func IsConfigured(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}

	wsFile := filepath.Join(absDir, warp.WorkspaceFileName)
	if info, err := os.Stat(wsFile); err == nil && !info.IsDir() {
		return true
	}

	agentsDir := filepath.Join(absDir, warp.DefaultAgentsDir)
	if info, err := os.Stat(agentsDir); err == nil && info.IsDir() {
		return true
	}

	return false
}

// IsInitialized reports whether dir is already configured on disk (via WORKSPACE.md
// or .agents/) or has a workspace.json (or legacy setup.json) sentinel in its
// XDG workspace data directory.
func IsInitialized(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}

	absDir, err := fsutils.CleanPath(dir)
	if err != nil {
		absDir, err = filepath.Abs(dir)
		if err != nil {
			absDir = dir
		}
	}

	if IsConfigured(absDir) {
		return true
	}

	wsDir, err := xdg.WorkspaceDir(absDir)
	if err != nil {
		return false
	}

	metaPath := filepath.Join(wsDir, WorkspaceMetadataFile)
	if info, err := os.Stat(metaPath); err == nil && !info.IsDir() {
		return true
	}

	sentinelPath := filepath.Join(wsDir, legacySetupFile)
	if info, err := os.Stat(sentinelPath); err == nil && !info.IsDir() {
		return true
	}

	return false
}

// CopyConfig copies WORKSPACE.md, .agents/ (recursively), .env, and warp.lock
// (each if present) from srcDir into dstDir. It is used during bare-repository
// worktree promotion flows (C3a/C3b) to transfer workspace configuration into a
// newly created worktree.
func CopyConfig(srcDir, dstDir string) error {
	if strings.TrimSpace(srcDir) == "" || strings.TrimSpace(dstDir) == "" {
		return errors.New("workspace: source and destination directories must not be empty")
	}

	srcAbs, err := filepath.Abs(srcDir)
	if err != nil {
		return fmt.Errorf("workspace: resolve source dir: %w", err)
	}

	dstAbs, err := filepath.Abs(dstDir)
	if err != nil {
		return fmt.Errorf("workspace: resolve destination dir: %w", err)
	}

	if err := os.MkdirAll(dstAbs, 0o755); err != nil {
		return fmt.Errorf("workspace: create destination dir: %w", err)
	}

	// 1. Copy WORKSPACE.md if present
	srcWS := filepath.Join(srcAbs, warp.WorkspaceFileName)
	if info, err := os.Stat(srcWS); err == nil && !info.IsDir() {
		if err := copyFile(srcWS, filepath.Join(dstAbs, warp.WorkspaceFileName), info.Mode().Perm()); err != nil {
			return fmt.Errorf("workspace: copy WORKSPACE.md: %w", err)
		}
	}

	// 2. Copy .agents/ recursively if present
	srcAgents := filepath.Join(srcAbs, warp.DefaultAgentsDir)
	if info, err := os.Stat(srcAgents); err == nil && info.IsDir() {
		dstAgents := filepath.Join(dstAbs, warp.DefaultAgentsDir)
		if err := copyDirRecursive(srcAgents, dstAgents); err != nil {
			return fmt.Errorf("workspace: copy .agents: %w", err)
		}
	}

	// 3. Copy .env if present
	srcEnv := filepath.Join(srcAbs, ".env")
	if info, err := os.Stat(srcEnv); err == nil && !info.IsDir() {
		if err := copyFile(srcEnv, filepath.Join(dstAbs, ".env"), info.Mode().Perm()); err != nil {
			return fmt.Errorf("workspace: copy .env: %w", err)
		}
	}

	// 4. Copy warp.lock if present so a promoted worktree keeps the same
	// verified plugin set (WARP verifies plugin hashes against warp.lock).
	srcLock := filepath.Join(srcAbs, "warp.lock")
	if info, err := os.Stat(srcLock); err == nil && !info.IsDir() {
		if err := copyFile(srcLock, filepath.Join(dstAbs, "warp.lock"), info.Mode().Perm()); err != nil {
			return fmt.Errorf("workspace: copy warp.lock: %w", err)
		}
	}

	return nil
}

// Initialize initializes the workspace directory at dir according to opts.
// It records a setup.json sentinel in the XDG workspace data directory, writes
// any provided APIKey into <dir>/.env (ensuring .env is listed in .gitignore),
// and—unless opts.TrustOnly is true—writes WORKSPACE.md and .agents/providers/<provider>.yaml.
func Initialize(ctx context.Context, dir string, opts InitOptions) ([]api.SkippedPresetAlias, error) {
	provName := opts.providerName()
	if provName != "" && !validManifestName(provName) {
		return nil, fmt.Errorf("workspace: invalid provider name %q", provName)
	}

	var skipped []api.SkippedPresetAlias

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("workspace: directory path must not be empty")
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace: resolve directory %q: %w", dir, err)
	}

	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, fmt.Errorf("workspace: ensure directory %q: %w", absDir, err)
	}

	// 1. Write workspace.json metadata in XDG workspace directory
	if err := WriteMetadata(absDir, Metadata{
		Schema:  WorkspaceMetadataSchema,
		Version: version.Get(),
	}); err != nil {
		return nil, fmt.Errorf("workspace: write %s: %w", WorkspaceMetadataFile, err)
	}

	baseProvider := FindProviderPreset(provName)
	var destination *Workspace

	modelAliases := maps.Clone(opts.ModelAliases)
	if baseProvider != nil && (!opts.TrustOnly || opts.Scope == "user") {
		destination, err = Open(ctx, absDir, WithRestrictedMode(true))
		if err != nil {
			return nil, fmt.Errorf("workspace: inspect existing model aliases: %w", err)
		}

		if current := destination.Catalog().WorkspaceSpec(); current != nil && current.Def != nil {
			modelAliases = maps.Clone(current.Def.Spec.ModelAliases)
			if modelAliases == nil && len(opts.ModelAliases) > 0 {
				modelAliases = make(map[string]string)
			}
			maps.Copy(modelAliases, opts.ModelAliases)
		}
	}

	// If provider scope is "user" (global), write to ~/.config/tasksmith/ and omit repo config.
	if opts.Scope == "user" {
		if opts.APIKey != "" {
			envVarName := "API_KEY"
			if opts.AuthEnv != "" {
				envVarName = opts.AuthEnv
			} else if envName := ProviderAuthPrimaryEnv(baseProviderAuth(baseProvider)); envName != "" {
				envVarName = envName
			}

			cfgDir, err := xdg.SubConfigDir()
			if err != nil {
				return nil, fmt.Errorf("workspace: get user config dir: %w", err)
			}

			envPath := filepath.Join(cfgDir, ".env")
			if err := env.SetInFile(envPath, envVarName, opts.APIKey); err != nil {
				return nil, fmt.Errorf("workspace: write user .env: %w", err)
			}
		}

		if provName != "" {
			userProvidersDir, err := xdg.SubConfigDir("agents/providers")
			if err != nil {
				return nil, fmt.Errorf("workspace: get user providers dir: %w", err)
			}

			if err := os.MkdirAll(userProvidersDir, 0o755); err != nil {
				return nil, fmt.Errorf("workspace: create user providers dir: %w", err)
			}

			targetFile := filepath.Join(userProvidersDir, provName+".provider.yaml")
			if _, err := os.Lstat(targetFile); os.IsNotExist(err) {
				var providerSpec warp.ModelProviderSpec

				providerSpec.Type = cmp.Or(strings.TrimSpace(opts.ProviderType), provName)
				if baseProvider != nil {
					providerSpec = *baseProvider.Spec.DeepCopy()
					skipped = destination.FilterPresetAliases(provName, opts.Scope, &providerSpec, nil)
				}

				if opts.Endpoint != "" {
					providerSpec.Endpoint = opts.Endpoint
				}
				applySetupAuth(&providerSpec, baseProvider, opts)
				provDef := &warp.ModelProvider{
					APIVersion: warp.APIVersion,
					Kind:       warp.KindModelProvider,
					Metadata: warp.Metadata{
						Name: provName,
					},
					Spec: providerSpec,
				}

				provData, err := warp.Format(provDef)
				if err != nil {
					return nil, fmt.Errorf("workspace: format user provider manifest: %w", err)
				}

				if err := fsutils.WriteFileAtomic(targetFile, provData, 0o644); err != nil {
					return nil, fmt.Errorf("workspace: write user provider manifest: %w", err)
				}
			}
		}

		return skipped, nil
	}

	// 2. Persist API key in <dir>/.env and ensure .env is in <dir>/.gitignore
	if opts.APIKey != "" {
		envVarName := "API_KEY"
		if opts.AuthEnv != "" {
			envVarName = opts.AuthEnv
		} else if envName := ProviderAuthPrimaryEnv(baseProviderAuth(baseProvider)); envName != "" {
			envVarName = envName
		}

		envPath := filepath.Join(absDir, ".env")
		if err := env.SetInFile(envPath, envVarName, opts.APIKey); err != nil {
			return nil, fmt.Errorf("workspace: write .env: %w", err)
		}

		if err := EnsureGitignoreEntry(absDir, ".env"); err != nil {
			return nil, fmt.Errorf("workspace: update .gitignore: %w", err)
		}
	}

	// 3. If TrustOnly is set, skip writing WORKSPACE.md and .agents/providers/
	if opts.TrustOnly {
		return skipped, nil
	}

	// 4. Write WORKSPACE.md
	projectName := opts.ProjectName
	if projectName == "" {
		projectName = filepath.Base(absDir)
	}

	var policies *warp.Policies

	if len(opts.DisabledTools) > 0 {
		excluded := slices.Clone(opts.DisabledTools)
		sort.Strings(excluded)
		policies = &warp.Policies{
			Tools: &warp.ToolPolicies{
				Exclude: excluded,
			},
		}
	} else if len(opts.AuthorizedTools) > 0 {
		allowed := slices.Clone(opts.AuthorizedTools)
		sort.Strings(allowed)
		policies = &warp.Policies{
			Tools: &warp.ToolPolicies{
				Include: allowed,
			},
		}
	}

	if len(opts.DisabledMCPs) > 0 {
		excluded := slices.Clone(opts.DisabledMCPs)
		sort.Strings(excluded)

		if policies == nil {
			policies = &warp.Policies{}
		}
		policies.MCPs = &warp.ResourceFilter{Exclude: excluded}
	}

	var defaultModels *warp.ModelDefaults
	if len(opts.DefaultModels) > 0 {
		defaultModels = &warp.ModelDefaults{
			Completion: opts.DefaultModels[warp.ModelRoleCompletion],
			Decision:   opts.DefaultModels[warp.ModelRoleDecision],
			Embedding:  opts.DefaultModels[warp.ModelRoleEmbedding],
		}
	}

	wsDef := &warp.WorkspaceDef{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindWorkspace,
		Metadata: warp.Metadata{
			Name: projectName,
		},
		Spec: warp.WorkspaceDefSpec{
			Projects:        []string{"."},
			DefaultProvider: provName,
			DefaultModels:   defaultModels,
			DefaultAgent:    opts.DefaultAgent,
			ModelAliases:    modelAliases,
			Policies:        policies,
		},
	}

	wsData, err := warp.Format(wsDef)
	if err != nil {
		return nil, fmt.Errorf("workspace: format WORKSPACE.md: %w", err)
	}

	root, err := os.OpenRoot(absDir)
	if err != nil {
		return nil, err
	}

	defer func() { _ = root.Close() }()

	if err := root.WriteFile(warp.WorkspaceFileName, wsData, 0o644); err != nil {
		return nil, fmt.Errorf("workspace: write WORKSPACE.md: %w", err)
	}

	// 5. Write .agents/providers/<provider>.yaml when a provider is specified
	if provName != "" {
		providersDir := filepath.Join(warp.DefaultAgentsDir, "providers")
		if err := root.MkdirAll(providersDir, 0o755); err != nil {
			return nil, fmt.Errorf("workspace: create providers directory: %w", err)
		}

		var providerSpec warp.ModelProviderSpec
		if baseProvider != nil {
			providerSpec = *baseProvider.Spec.DeepCopy()
		} else {
			providerSpec.Type = cmp.Or(strings.TrimSpace(opts.ProviderType), provName)
		}

		if opts.Endpoint != "" {
			providerSpec.Endpoint = opts.Endpoint
		}

		if defaultModels != nil {
			providerSpec.DefaultModels = defaultModels.DeepCopy()
		}

		applySetupAuth(&providerSpec, baseProvider, opts)

		providerRes := &warp.ModelProvider{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata: warp.Metadata{
				Name: provName,
			},
			Spec: providerSpec,
		}

		if baseProvider != nil {
			skipped = destination.FilterPresetAliases(provName, opts.Scope, &providerSpec, opts.ModelAliases)
		}

		providerData, err := warp.Format(providerRes)
		if err != nil {
			return nil, fmt.Errorf("workspace: format provider manifest: %w", err)
		}

		providerPath := filepath.Join(providersDir, provName+".provider.yaml")
		if err := root.WriteFile(providerPath, providerData, 0o644); err != nil {
			return nil, fmt.Errorf("workspace: write provider manifest: %w", err)
		}
	}

	return skipped, nil
}

// EnsureGitignoreEntry appends entry to <dir>/.gitignore under a secrets
// heading when it is not already listed, creating the file when missing.
func EnsureGitignoreEntry(dir, entry string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	existing, err := root.ReadFile(".gitignore")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	for line := range strings.SplitSeq(string(existing), "\n") {
		if strings.TrimSpace(line) == entry {
			return nil
		}
	}

	var b strings.Builder
	if len(existing) > 0 {
		b.Write(existing)

		if existing[len(existing)-1] != '\n' {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("# TaskSmith secrets\n")
	b.WriteString(entry)
	b.WriteByte('\n')

	return root.WriteFile(".gitignore", []byte(b.String()), 0o644)
}

func copyFile(src, dst string, perm os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}

	return os.WriteFile(dst, data, perm)
}

func baseProviderAuth(p *warp.ModelProvider) *warp.ProviderAuth {
	if p == nil {
		return nil
	}

	return p.Spec.Auth
}

func copyDirRecursive(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}

		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		return copyFile(path, target, info.Mode().Perm())
	})
}

func applySetupAuth(providerSpec *warp.ModelProviderSpec, baseProvider *warp.ModelProvider, opts InitOptions) {
	switch {
	case opts.AuthType != "":
		authConf := &warp.ProviderAuth{
			Type: opts.AuthType,
		}
		if opts.AuthType == warp.AuthTypeAPIKey && opts.AuthHeader != "" {
			authConf.Header = opts.AuthHeader
		}

		if opts.AuthFile != "" {
			authConf.Token = fmt.Sprintf("${file:%s}", opts.AuthFile)
		} else if opts.AuthEnv != "" {
			authConf.Token = fmt.Sprintf("${env:%s}", opts.AuthEnv)
		} else if envName := ProviderAuthPrimaryEnv(baseProviderAuth(baseProvider)); envName != "" {
			authConf.Token = fmt.Sprintf("${env:%s}", envName)
		} else if opts.AuthType != warp.AuthTypeNone &&
			opts.AuthType != warp.AuthTypeOAuth2 &&
			opts.AuthType != warp.AuthTypeClientCredentials &&
			opts.AuthType != warp.AuthTypeEnterprise {
			authConf.Token = "${env:API_KEY}"
		}
		providerSpec.Auth = authConf
	case baseProvider != nil && baseProvider.Spec.Auth != nil:
		authConf := baseProvider.Spec.Auth.DeepCopy()
		switch {
		case opts.AuthFile != "":
			authConf.Token = fmt.Sprintf("${file:%s}", opts.AuthFile)
		case opts.AuthEnv != "":
			authConf.Token = fmt.Sprintf("${env:%s}", opts.AuthEnv)
		case opts.APIKey != "" &&
			authConf.Token == "" &&
			authConf.Type != warp.AuthTypeOAuth2 &&
			authConf.Type != warp.AuthTypeNone:
			authConf.Token = "${env:API_KEY}"
		}
		providerSpec.Auth = authConf
	case opts.APIKey != "" || opts.AuthEnv != "":
		envKey := opts.AuthEnv
		if envKey == "" {
			envKey = "API_KEY"
		}
		providerSpec.Auth = &warp.ProviderAuth{
			Type:  warp.AuthTypeBearer,
			Token: fmt.Sprintf("${env:%s}", envKey),
		}
	}
}
