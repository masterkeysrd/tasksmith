package permissions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

// Config configures the root permission [Manager].
type Config struct {
	Workspace  *workspace.Workspace
	GlobalPath string // optional override for tests; defaults to filepath.Join(xdg.ConfigDir(), "permissions.json")
}

// Manager coordinates global and project-level permission persistence and
// attaches session-scoped permission managers.
type Manager interface {
	Get(scope api.PermissionScope) (api.Permissions, error)
	Set(scope api.PermissionScope, perms api.Permissions) error
	Effective() (api.Permissions, error)
	AddRule(scope api.PermissionScope, effect api.PermissionEffect, rule string) error
	RemoveRule(scope api.PermissionScope, effect api.PermissionEffect, rule string) error
	Attach(mode api.PermissionMode, initial api.Permissions, onUpdate func(api.Permissions) error) SessionManager
}

type manager struct {
	ws          *workspace.Workspace
	globalPath  string
	projectPath string
}

var policyLocks sync.Map

func policyLock(path string) *sync.Mutex {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	key := fsutils.ResolveDeepestExisting(filepath.Dir(abs))
	lock, _ := policyLocks.LoadOrStore(filepath.Join(key, filepath.Base(abs)), new(sync.Mutex))

	return lock.(*sync.Mutex)
}

var _ Manager = (*manager)(nil)

// New constructs a [Manager] configured for the given workspace.
func New(cfg Config) (Manager, error) {
	if cfg.Workspace == nil {
		return nil, fmt.Errorf("%w: workspace is required", ErrInvalidConfig)
	}

	globalPath := strings.TrimSpace(cfg.GlobalPath)
	if globalPath == "" {
		p, err := xdg.SubConfigDir("permissions.json")
		if err != nil {
			return nil, fmt.Errorf("permissions: resolve global config dir: %w", err)
		}
		globalPath = p
	}

	globalPath, err := filepath.Abs(globalPath)
	if err != nil {
		return nil, err
	}

	wsDataDir, err := xdg.WorkspaceDir(cfg.Workspace.RootDir())
	if err != nil {
		return nil, fmt.Errorf("permissions: resolve workspace dir: %w", err)
	}
	projectPath := filepath.Join(wsDataDir, "permissions.json")

	return &manager{
		ws:          cfg.Workspace,
		globalPath:  globalPath,
		projectPath: projectPath,
	}, nil
}

func (m *manager) filePath(scope api.PermissionScope) (string, error) {
	switch scope {
	case api.ScopeGlobal:
		return m.globalPath, nil
	case api.ScopeProject:
		return m.projectPath, nil
	default:
		return "", fmt.Errorf("%w: unsupported scope %q", ErrInvalidScope, scope)
	}
}

func readFromFile(path string) (api.Permissions, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return api.Permissions{}, nil
		}

		return api.Permissions{}, fmt.Errorf("permissions: read %q: %w", path, err)
	}

	var perms api.Permissions
	if err := json.Unmarshal(data, &perms); err != nil {
		return api.Permissions{}, fmt.Errorf("permissions: parse %q: %w", path, err)
	}

	return perms, nil
}

func deduplicateRules(rules []string) []string {
	if len(rules) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(rules))
	var result []string

	for _, r := range rules {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}

		if _, ok := seen[r]; !ok {
			seen[r] = struct{}{}
			result = append(result, r)
		}
	}

	return result
}

func writeToFile(path string, perms api.Permissions) error {
	if err := ValidatePermissions(perms); err != nil {
		return err
	}

	if perms.Schema == 0 {
		perms.Schema = 1
	}
	perms.Allow = deduplicateRules(perms.Allow)
	perms.Deny = deduplicateRules(perms.Deny)

	if err := fsutils.WriteJSONAtomic(path, perms, 0o600); err != nil {
		return fmt.Errorf("permissions: write %q: %w", path, err)
	}

	return nil
}

// Effective returns the merged permissions across global and project scopes matching §2.3.
func (m *manager) Effective() (api.Permissions, error) {
	global, err := m.Get(api.ScopeGlobal)
	if err != nil {
		return api.Permissions{}, err
	}

	project, err := m.Get(api.ScopeProject)
	if err != nil {
		return api.Permissions{}, err
	}

	mode := global.DefaultMode
	if project.DefaultMode != "" {
		mode = project.DefaultMode
	}

	return api.Permissions{
		Schema:      1,
		DefaultMode: mode,
		Allow:       deduplicateRules(append(slices.Clone(global.Allow), project.Allow...)),
		Deny:        deduplicateRules(append(slices.Clone(global.Deny), project.Deny...)),
	}, nil
}

// Get returns the stored [api.Permissions] for ScopeProject or ScopeGlobal.
func (m *manager) Get(scope api.PermissionScope) (api.Permissions, error) {
	path, err := m.filePath(scope)
	if err != nil {
		return api.Permissions{}, err
	}

	p, err := readFromFile(path)
	if err != nil {
		return api.Permissions{}, err
	}

	return p.Clone(), nil
}

// Set overwrites the stored [api.Permissions] for ScopeProject or ScopeGlobal.
func (m *manager) Set(scope api.PermissionScope, perms api.Permissions) error {
	path, err := m.filePath(scope)
	if err != nil {
		return err
	}

	mu := policyLock(path)
	mu.Lock()
	defer mu.Unlock()

	return writeToFile(path, perms)
}

// AddRule appends rule to the specified scope and effect if not already present.
func (m *manager) AddRule(scope api.PermissionScope, effect api.PermissionEffect, rule string) error {
	if _, _, err := ParseRule(rule); err != nil {
		return err
	}

	path, err := m.filePath(scope)
	if err != nil {
		return err
	}

	mu := policyLock(path)
	mu.Lock()
	defer mu.Unlock()

	perms, err := readFromFile(path)
	if err != nil {
		return err
	}

	switch effect {
	case api.EffectAllow:
		if !slices.Contains(perms.Allow, rule) {
			perms.Allow = append(perms.Allow, rule)
		}
	case api.EffectDeny:
		if !slices.Contains(perms.Deny, rule) {
			perms.Deny = append(perms.Deny, rule)
		}
	default:
		return fmt.Errorf("%w: invalid effect %q", ErrInvalidRule, effect)
	}

	return writeToFile(path, perms)
}

// RemoveRule deletes all occurrences of rule from the specified scope and effect.
func (m *manager) RemoveRule(scope api.PermissionScope, effect api.PermissionEffect, rule string) error {
	path, err := m.filePath(scope)
	if err != nil {
		return err
	}

	mu := policyLock(path)
	mu.Lock()
	defer mu.Unlock()

	perms, err := readFromFile(path)
	if err != nil {
		return err
	}

	switch effect {
	case api.EffectAllow:
		perms.Allow = slices.DeleteFunc(perms.Allow, func(r string) bool { return r == rule })
	case api.EffectDeny:
		perms.Deny = slices.DeleteFunc(perms.Deny, func(r string) bool { return r == rule })
	default:
		return fmt.Errorf("%w: invalid effect %q", ErrInvalidRule, effect)
	}

	return writeToFile(path, perms)
}

// Attach binds a new [SessionManager] initialized with the given permission mode,
// initial session permissions, and update callback.
func (m *manager) Attach(
	mode api.PermissionMode,
	initial api.Permissions,
	onUpdate func(api.Permissions) error,
) SessionManager {
	if mode == "" {
		mode = api.ModeDefault
	}

	return &sessionManager{
		sessionState: &sessionState{
			manager:     m,
			ws:          m.ws,
			mode:        mode,
			permissions: initial.Clone(),
			onUpdate:    onUpdate,
		},
	}
}

// UpdateGlobal updates the user global permissions default mode.
func UpdateGlobal(defaultMode api.PermissionMode) error {
	globalPath, err := xdg.SubConfigDir("permissions.json")
	if err != nil {
		return err
	}
	mu := policyLock(globalPath)
	mu.Lock()
	defer mu.Unlock()

	perms, err := readFromFile(globalPath)
	if err != nil {
		return err
	}

	if defaultMode != "" {
		perms.DefaultMode = defaultMode
	}

	if perms.DefaultMode != "" && !perms.DefaultMode.IsValid() {
		return fmt.Errorf("%w: invalid default mode %q", ErrInvalidConfig, perms.DefaultMode)
	}

	return writeToFile(globalPath, perms)
}
