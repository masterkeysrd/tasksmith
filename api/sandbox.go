package api

import "slices"

// SandboxMode identifies the OS isolation backend enforced by a session sandbox.
type SandboxMode string

const (
	SandboxNative SandboxMode = "native"
	SandboxLocal  SandboxMode = "local"
)

func (m SandboxMode) String() string {
	return string(m)
}

func (m SandboxMode) IsValid() bool {
	switch m {
	case SandboxNative, SandboxLocal:
		return true
	default:
		return false
	}
}

// SandboxNetworkMode identifies the subprocess network posture enforced on
// child processes inside a native sandbox.
type SandboxNetworkMode string

const (
	// SandboxNetworkOpen grants child processes direct network access.
	SandboxNetworkOpen SandboxNetworkMode = "open"
	// SandboxNetworkAllowlist routes child process traffic through the
	// daemon's domain-allowlisting proxy.
	SandboxNetworkAllowlist SandboxNetworkMode = "allowlist"
	// SandboxNetworkDisabled removes child process networking entirely.
	SandboxNetworkDisabled SandboxNetworkMode = "disabled"
)

func (m SandboxNetworkMode) String() string {
	return string(m)
}

func (m SandboxNetworkMode) IsValid() bool {
	switch m {
	case SandboxNetworkOpen, SandboxNetworkAllowlist, SandboxNetworkDisabled:
		return true
	default:
		return false
	}
}

// SandboxFilesystemSettings carries user-configurable filesystem overrides in
// sandbox.json. Paths may be absolute or start with "~"; project-scope entries
// may additionally be relative to the workspace root.
type SandboxFilesystemSettings struct {
	AllowWrite []string `json:"allowWrite,omitempty"`
	DenyWrite  []string `json:"denyWrite,omitempty"`
	DenyRead   []string `json:"denyRead,omitempty"`
	AllowRead  []string `json:"allowRead,omitempty"`
}

// Clone returns a deep copy of SandboxFilesystemSettings.
func (s SandboxFilesystemSettings) Clone() SandboxFilesystemSettings {
	return SandboxFilesystemSettings{
		AllowWrite: slices.Clone(s.AllowWrite),
		DenyWrite:  slices.Clone(s.DenyWrite),
		DenyRead:   slices.Clone(s.DenyRead),
		AllowRead:  slices.Clone(s.AllowRead),
	}
}

// SandboxNetworkSettings carries user-configurable network overrides in
// sandbox.json.
type SandboxNetworkSettings struct {
	Mode           SandboxNetworkMode `json:"mode,omitempty"`
	AllowedDomains []string           `json:"allowedDomains,omitempty"`
	DeniedDomains  []string           `json:"deniedDomains,omitempty"`
}

// Clone returns a deep copy of SandboxNetworkSettings.
func (s SandboxNetworkSettings) Clone() SandboxNetworkSettings {
	return SandboxNetworkSettings{
		Mode:           s.Mode,
		AllowedDomains: slices.Clone(s.AllowedDomains),
		DeniedDomains:  slices.Clone(s.DeniedDomains),
	}
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	c := *v

	return &c
}

// SandboxSettings mirrors one scope's sandbox.json document. Boolean knobs are
// pointers so an omitted key in project scope inherits from global instead of
// overwriting it with false.
type SandboxSettings struct {
	Schema            int                       `json:"schema,omitempty"`
	Mode              SandboxMode               `json:"mode,omitempty"`
	FailIfUnavailable *bool                     `json:"failIfUnavailable,omitempty"`
	AllowUnsandboxed  *bool                     `json:"allowUnsandboxed,omitempty"`
	AutoAllowBash     *bool                     `json:"autoAllowBash,omitempty"`
	ExcludedCommands  []string                  `json:"excludedCommands,omitempty"`
	Filesystem        SandboxFilesystemSettings `json:"filesystem,omitzero"`
	Network           SandboxNetworkSettings    `json:"network,omitzero"`
}

// Clone returns a deep copy of SandboxSettings.
func (s SandboxSettings) Clone() SandboxSettings {
	return SandboxSettings{
		Schema:            s.Schema,
		Mode:              s.Mode,
		FailIfUnavailable: cloneBoolPtr(s.FailIfUnavailable),
		AllowUnsandboxed:  cloneBoolPtr(s.AllowUnsandboxed),
		AutoAllowBash:     cloneBoolPtr(s.AutoAllowBash),
		ExcludedCommands:  slices.Clone(s.ExcludedCommands),
		Filesystem:        s.Filesystem.Clone(),
		Network:           s.Network.Clone(),
	}
}

// SandboxAvailability reports the host kernel sandbox backend's health.
type SandboxAvailability struct {
	Available   bool   `json:"available"`
	Backend     string `json:"backend,omitempty"` // "seatbelt", "bubblewrap", or ""
	Error       string `json:"error,omitempty"`
	Remediation string `json:"remediation,omitempty"`
}

// SandboxResolvedPaths exposes the effective canonical kernel path rules for
// transparent inspection in clients.
type SandboxResolvedPaths struct {
	WorkDir    string   `json:"workDir,omitempty"`
	AllowWrite []string `json:"allowWrite,omitempty"`
	DenyWrite  []string `json:"denyWrite,omitempty"`
	DenyRead   []string `json:"denyRead,omitempty"`
	AllowRead  []string `json:"allowRead,omitempty"`
}

// SandboxResponse returns the stored sandbox settings per scope plus the
// effective merge and host diagnostics.
type SandboxResponse struct {
	Global        SandboxSettings      `json:"global"`
	Project       SandboxSettings      `json:"project"`
	Effective     SandboxSettings      `json:"effective"`
	Availability  SandboxAvailability  `json:"availability"`
	ResolvedPaths SandboxResolvedPaths `json:"resolvedPaths"`
	// Restricted reports whether the workspace is untrusted, which forces
	// allowUnsandboxed off regardless of the stored scopes.
	Restricted bool `json:"restricted"`
}

// UpdateSandboxRequest overwrites one scope's sandbox settings.
type UpdateSandboxRequest struct {
	Scope    PermissionScope `json:"scope"`
	Settings SandboxSettings `json:"settings"`
}

// ActionType classifies the category of a tool operation.
type ActionType string

const (
	ActionRead    ActionType = "read"
	ActionUnknown ActionType = "unknown"
	ActionNet     ActionType = "net"
	ActionWrite   ActionType = "write"
	ActionExec    ActionType = "exec"
	ActionDelete  ActionType = "delete"
)

// String returns the canonical lowercase name of the action type.
func (a ActionType) String() string {
	switch a {
	case ActionRead, ActionUnknown, ActionNet, ActionWrite, ActionExec, ActionDelete:
		return string(a)
	default:
		return string(ActionUnknown)
	}
}

// Severity returns the numeric severity rank of the action type, ordered from
// lowest (ActionRead = 0) to highest (ActionDelete = 5).
func (a ActionType) Severity() int {
	switch a {
	case ActionRead:
		return 0
	case ActionUnknown:
		return 1
	case ActionNet:
		return 2
	case ActionWrite:
		return 3
	case ActionExec:
		return 4
	case ActionDelete:
		return 5
	default:
		return 1
	}
}

// SafetyLevel classifies the risk profile of a planned tool operation.
type SafetyLevel string

const (
	SafetySafe    SafetyLevel = "safe"
	SafetyOutside SafetyLevel = "outside"
	SafetyUnknown SafetyLevel = "unknown"
	SafetyUnsafe  SafetyLevel = "unsafe"
)

// String returns the canonical lowercase name of the safety level.
func (s SafetyLevel) String() string {
	switch s {
	case SafetySafe, SafetyOutside, SafetyUnknown, SafetyUnsafe:
		return string(s)
	default:
		return string(SafetyUnknown)
	}
}

// Severity returns the numeric risk rank of the safety level, ordered from
// safest (SafetySafe = 0) to most unsafe (SafetyUnsafe = 3).
func (s SafetyLevel) Severity() int {
	switch s {
	case SafetySafe:
		return 0
	case SafetyOutside:
		return 1
	case SafetyUnknown:
		return 2
	case SafetyUnsafe:
		return 3
	default:
		return 2
	}
}

// PermissionScope specifies the boundary tier for an allowed permission rule.
type PermissionScope string

const (
	ScopeSession PermissionScope = "session"
	ScopeProject PermissionScope = "project"
	ScopeGlobal  PermissionScope = "global"
)

// PermissionEffect defines whether a permission rule allows or denies matching tool calls.
type PermissionEffect string

const (
	EffectAllow PermissionEffect = "allow"
	EffectDeny  PermissionEffect = "deny"
)

// Permissions holds allow and deny rules and the default mode for a single scope.
type Permissions struct {
	Schema      int            `json:"schema,omitempty"`
	DefaultMode PermissionMode `json:"defaultMode,omitempty"`
	Allow       []string       `json:"allow,omitempty"`
	Deny        []string       `json:"deny,omitempty"`
}

// Clone returns a deep copy of Permissions.
func (p Permissions) Clone() Permissions {
	return Permissions{
		Schema:      p.Schema,
		DefaultMode: p.DefaultMode,
		Allow:       slices.Clone(p.Allow),
		Deny:        slices.Clone(p.Deny),
	}
}

// PermissionsResponse returns the configured project and global permissions.
type PermissionsResponse struct {
	Project Permissions `json:"project"`
	Global  Permissions `json:"global"`
}

// PermissionRuleRequest specifies a rule mutation on project or global permissions.
type PermissionRuleRequest struct {
	Scope  PermissionScope  `json:"scope"`
	Effect PermissionEffect `json:"effect"`
	Rule   string           `json:"rule"`
}
