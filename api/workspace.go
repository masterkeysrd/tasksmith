package api

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// HeaderCWD is the HTTP request header carrying the client's working directory.
const HeaderCWD = "X-TaskSmith-CWD"

// Workspace describes the resolved configuration metadata for a workspace directory.
type Workspace struct {
	Name            string   `json:"name"`
	RootDir         string   `json:"root_dir"`
	CWD             string   `json:"cwd,omitempty"`
	DefaultAgent    string   `json:"default_agent"`
	DefaultModel    *Model   `json:"default_model,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
	SandboxWarnings []string `json:"sandbox_warnings,omitempty"`
	IsRestricted    bool     `json:"is_restricted,omitempty"`
	// SandboxMode reports the sandbox isolation backend new sessions in this
	// workspace get by default ("native" or "local").
	SandboxMode SandboxMode `json:"sandbox_mode,omitempty"`
	// ShellFlavor reports the resolved bash-tool shell syntax family for this
	// workspace ("posix" or "powershell").
	ShellFlavor string `json:"shell_flavor,omitempty"`
}

// WorkspaceFile describes a file or directory in the workspace available for context mention.
type WorkspaceFile struct {
	// Workspace-relative slash path; directories do NOT need trailing slash here (note: @file:<dir>/ uses
	// trailing slash in prompt tokens!)
	Path string `json:"path"`
	// Shortest unique slash-delimited suffix across the workspace (directories end with "/")
	ShortPath string `json:"short_path,omitempty"`
	Name      string `json:"name"`             // Basename
	Dir       string `json:"dir,omitempty"`    // Parent directory ("" for root items)
	IsDir     bool   `json:"is_dir,omitempty"` // True when entry is a directory
	Recent    bool   `json:"recent,omitempty"` // True when recently read/modified in the session
	// False when blocked by explicit workspace/agent policies or deny rules
	Allowed bool `json:"allowed"`
}

// AttachmentKind discriminates the resource kind of an [Attachment].
type AttachmentKind string

const (
	AttachmentFile   AttachmentKind = "file"
	AttachmentRule   AttachmentKind = "rule"
	AttachmentMCP    AttachmentKind = "mcp"
	AttachmentSymbol AttachmentKind = "symbol"
	AttachmentSkill  AttachmentKind = "skill"
	AttachmentMedia  AttachmentKind = "media"
)

// Attachment binds an inline reference token in a user message to its canonical workspace target.
type Attachment struct {
	Kind AttachmentKind `json:"kind"`
	// Token in user text, e.g. "@composer.go", "@rule:go-verification-gate", "@mcp:notes:notes://spec-1",
	// "[Image #1]"
	Ref string `json:"ref,omitempty"`
	// Canonical workspace-relative path (trailing "/" for dirs), rule name, "<server>:<uri>", or media
	// sha256
	Target string `json:"target"`
	// Optional 1-based start line for file/symbol slices
	StartLine int `json:"start_line,omitempty"`
	// Optional 1-based end line for file/symbol slices
	EndLine int `json:"end_line,omitempty"`
	// True when an interactive user explicitly confirmed a prohibited MCP resource once
	AllowProhibited bool `json:"allow_prohibited,omitempty"`
	// Lightweight descriptor for AttachmentMedia payloads
	Media *Media `json:"media,omitempty"`
}

// ListFilesRequest configures a workspace file search or listing.
type ListFilesRequest struct {
	Query         string `json:"query,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	IncludeHidden *bool  `json:"include_hidden,omitempty"` // Defaults to true (excluding .git and .env secrets)
}

// TrustStatus summarizes trust and executable configuration status for a directory.
type TrustStatus struct {
	Path               string                  `json:"path"`
	IsTrusted          bool                    `json:"is_trusted"`
	FingerprintChanged bool                    `json:"fingerprint_changed,omitempty"`
	Executables        ExecutableConfigSummary `json:"executables"`
}

// ExecutableConfigSummary summarizes the executable configurations in a project.
type ExecutableConfigSummary struct {
	MCPServers  []string `json:"mcp_servers,omitempty"`
	CustomTools []string `json:"custom_tools,omitempty"`
	Decisions   []string `json:"decisions,omitempty"`
	HasEnv      bool     `json:"has_env,omitempty"`
}

// TrustScope determines the boundary of a workspace trust decision.
type TrustScope string

const (
	// TrustScopeFolder trusts only the specific folder path.
	TrustScopeFolder TrustScope = "folder"
	// TrustScopeParent trusts every subfolder under the parent path.
	TrustScopeParent TrustScope = "parent"
)

// Valid reports whether s is a supported trust scope.
func (s TrustScope) Valid() bool {
	return s == TrustScopeFolder || s == TrustScopeParent
}

// TrustFolderRequest configures a directory trust action.
type TrustFolderRequest struct {
	Path  string     `json:"path"`
	Scope TrustScope `json:"scope,omitempty"`
}

// Default git commit and pull request attribution strings offered during setup
// when the user opts into TaskSmith attribution. Daemon runtime behavior
// defaults to disabled (empty strings) when no settings.json configures them.
const (
	DefaultCommitAttribution = "Co-Authored-By: TaskSmith <tasksmith-agentic[bot]@users.noreply.github.com>"
	DefaultPRAttribution     = "*Generated with [TaskSmith](https://github.com/masterkeysrd/tasksmith)*"
)

// AttributionSettings configures optional git commit trailers and PR body
// footers stored in settings.json. Nil fields inherit from a lower-precedence
// scope (project -> global -> disabled default); an explicit empty string
// disables attribution on that surface.
type AttributionSettings struct {
	Commit *string `json:"commit,omitempty"`
	PR     *string `json:"pr,omitempty"`
}

// IsEnabled reports whether at least one attribution surface has a non-empty
// value configured.
func (a *AttributionSettings) IsEnabled() bool {
	if a == nil {
		return false
	}

	if a.Commit != nil && strings.TrimSpace(*a.Commit) != "" {
		return true
	}

	if a.PR != nil && strings.TrimSpace(*a.PR) != "" {
		return true
	}

	return false
}

// Clone returns a deep copy of a, or nil when a is nil.
func (a *AttributionSettings) Clone() *AttributionSettings {
	if a == nil {
		return nil
	}

	out := &AttributionSettings{}

	if a.Commit != nil {
		v := *a.Commit
		out.Commit = &v
	}

	if a.PR != nil {
		v := *a.PR
		out.PR = &v
	}

	return out
}

// CLISettings configures interactive CLI user preferences stored in
// $XDG_CONFIG_HOME/tasksmith/settings.json under "cli".
type CLISettings struct {
	Tips         *bool   `json:"tips,omitempty"`
	CopyOnSelect *bool   `json:"copy_on_select,omitempty"`
	Icons        *string `json:"icons,omitempty"`
	Bell         *string `json:"bell,omitempty"`
}

// TipsEnabled reports whether interactive CLI tips are enabled, defaulting to
// true when unset.
func (c *CLISettings) TipsEnabled() bool {
	if c == nil || c.Tips == nil {
		return true
	}

	return *c.Tips
}

// CopyOnSelectEnabled reports whether dragging to select text automatically
// copies it to the clipboard, defaulting to true when unset.
func (c *CLISettings) CopyOnSelectEnabled() bool {
	if c == nil || c.CopyOnSelect == nil {
		return DefaultCopyOnSelect
	}

	return *c.CopyOnSelect
}

// IconsMode reports the configured CLI icon mode ("auto", "nerd", "unicode",
// or "ascii"), defaulting to "auto" when unset or unrecognized.
func (c *CLISettings) IconsMode() string {
	if c == nil || c.Icons == nil {
		return DefaultIconsMode
	}

	norm := strings.ToLower(strings.TrimSpace(*c.Icons))
	if IconMode(norm).Valid() {
		return norm
	}

	return DefaultIconsMode
}

// BellMode reports the configured terminal bell mode ("unfocused", "always",
// or "off"), defaulting to "unfocused" when unset or unrecognized.
func (c *CLISettings) BellMode() string {
	if c == nil || c.Bell == nil {
		return DefaultBellMode
	}

	norm := strings.ToLower(strings.TrimSpace(*c.Bell))
	if BellMode(norm).Valid() {
		return norm
	}

	return DefaultBellMode
}

// Clone returns a deep copy of c, or nil when c is nil.
func (c *CLISettings) Clone() *CLISettings {
	if c == nil {
		return nil
	}

	out := &CLISettings{
		Tips:         cloneBoolPtr(c.Tips),
		CopyOnSelect: cloneBoolPtr(c.CopyOnSelect),
	}

	if c.Icons != nil {
		v := *c.Icons
		out.Icons = &v
	}

	if c.Bell != nil {
		v := *c.Bell
		out.Bell = &v
	}

	return out
}

// ShellSettings configures the shell executable preference stored in
// settings.json under "shell".
type ShellSettings struct {
	Program *string `json:"program,omitempty"`
}

// Clone returns a deep copy of s, or nil when s is nil.
func (s *ShellSettings) Clone() *ShellSettings {
	if s == nil {
		return nil
	}

	out := &ShellSettings{}

	if s.Program != nil {
		v := *s.Program
		out.Program = &v
	}

	return out
}

// PromptSettings configures optional built-in prompt feature guidance and
// extra user-supplied instructions appended to top-level session system
// prompts. In Features, omitted keys inherit from a lower-precedence scope
// (project -> global -> built-in default); an explicit false disables the
// feature.
type PromptSettings struct {
	Features map[string]bool `json:"features,omitempty"`
	Append   []string        `json:"append,omitempty"`
}

// Clone returns a deep copy of p, or nil when p is nil.
func (p *PromptSettings) Clone() *PromptSettings {
	if p == nil {
		return nil
	}

	return &PromptSettings{
		Features: maps.Clone(p.Features),
		Append:   slices.Clone(p.Append),
	}
}

// DefaultAttributionSettings returns the default enabled attribution strings.
func DefaultAttributionSettings() *AttributionSettings {
	commit := DefaultCommitAttribution
	pr := DefaultPRAttribution

	return &AttributionSettings{
		Commit: &commit,
		PR:     &pr,
	}
}

// DisabledAttributionSettings returns explicit empty strings disabling both
// commit and pull request attribution.
func DisabledAttributionSettings() *AttributionSettings {
	emptyCommit := ""
	emptyPR := ""

	return &AttributionSettings{
		Commit: &emptyCommit,
		PR:     &emptyPR,
	}
}

// WorkspaceStatus summarizes the onboarding and configuration state of a workspace directory.
type WorkspaceStatus struct {
	Path               string                  `json:"path"`
	IsTrusted          bool                    `json:"is_trusted"`
	FingerprintChanged bool                    `json:"fingerprint_changed,omitempty"`
	IsConfigured       bool                    `json:"is_configured"`
	HasAgentsMD        bool                    `json:"has_agents_md"`
	Executables        ExecutableConfigSummary `json:"executables"`
	GlobalProviders    []ProviderSummary       `json:"global_providers,omitempty"`
	GlobalMCPs         []string                `json:"global_mcps,omitempty"`
	MissingCredentials []string                `json:"missing_credentials,omitempty"`
	Attribution        *AttributionSettings    `json:"attribution,omitempty"`
	NeedsOnboarding    bool                    `json:"needs_onboarding"`
}

// InitWorkspaceRequest represents the payload for POST /v1/workspace/init.
type InitWorkspaceRequest struct {
	CWD           string               `json:"cwd"`
	Scope         string               `json:"scope,omitempty"` // "user", "workspace", "project"
	ProjectName   string               `json:"project_name,omitempty"`
	Provider      string               `json:"provider,omitempty"`
	ProviderType  string               `json:"provider_type,omitempty"`
	APIKey        string               `json:"api_key,omitempty"`
	Endpoint      string               `json:"endpoint,omitempty"`
	AuthType      string               `json:"auth_type,omitempty"`
	AuthEnv       string               `json:"auth_env,omitempty"`
	DefaultModels map[string]string    `json:"default_models,omitempty"`
	DefaultMode   PermissionMode       `json:"default_mode,omitempty"`
	Attribution   *AttributionSettings `json:"attribution,omitempty"`
	// DisabledTools and DisabledMCPs are onboarding choices. They are written
	// deterministically into the workspace's WORKSPACE.md policies
	// (spec.policies.tools.exclude / spec.policies.mcps.exclude), never into
	// permissions.json. Ignored for the "user" scope, which has no repository.
	DisabledTools []string `json:"disabled_tools,omitempty"`
	DisabledMCPs  []string `json:"disabled_mcps,omitempty"`
}

// Agent describes an effective agent configuration in a workspace.
type Agent struct {
	Name        string           `json:"name"`
	DisplayName string           `json:"display_name,omitempty"`
	Description string           `json:"description,omitempty"`
	Triggers    []string         `json:"triggers,omitempty"`
	Models      []string         `json:"models,omitempty"`
	Thinking    *ThinkingSetting `json:"thinking,omitempty"`
	Context     ContextBreakdown `json:"context"`
}

// CanHumanTrigger reports whether a human caller (the --agent flag, the /agent
// command, or human-initiated session creation) is allowed to invoke this agent.
// An empty Triggers list means the agent is unrestricted and may be invoked by
// any caller, including humans.
func (a Agent) CanHumanTrigger() bool {
	if len(a.Triggers) == 0 {
		return true
	}

	for _, t := range a.Triggers {
		if strings.EqualFold(t, "human") {
			return true
		}
	}

	return false
}

// Argument defines a structured parameter accepted by a command or skill.
type Argument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
}

// Command describes an executable slash command prompt template in the workspace.
type Command struct {
	Name         string     `json:"name"`
	DisplayName  string     `json:"display_name,omitempty"`
	Description  string     `json:"description,omitempty"`
	Agent        string     `json:"agent,omitempty"`
	Context      string     `json:"context,omitempty"`
	ArgumentHint string     `json:"argument_hint,omitempty"`
	Arguments    []Argument `json:"arguments,omitempty"`
	Models       []string   `json:"models,omitempty"`
	Tools        []string   `json:"tools,omitempty"`
	Skills       []string   `json:"skills,omitempty"`
	Rules        []string   `json:"rules,omitempty"`
	Namespace    string     `json:"namespace,omitempty"`
}

// Skill describes an expertise module or workflow in the workspace.
type Skill struct {
	Name         string     `json:"name"`
	DisplayName  string     `json:"display_name,omitempty"`
	Description  string     `json:"description,omitempty"`
	UseWhen      string     `json:"use_when,omitempty"`
	Keywords     []string   `json:"keywords,omitempty"`
	ArgumentHint string     `json:"argument_hint,omitempty"`
	Arguments    []Argument `json:"arguments,omitempty"`
	Tools        []string   `json:"tools,omitempty"`
	Namespace    string     `json:"namespace,omitempty"`
	Scope        string     `json:"scope,omitempty"`
	Instructions string     `json:"instructions,omitempty"`
	Tokens       int        `json:"tokens,omitempty"`
}

// RuleTriggers defines the activation conditions for a workspace rule.
type RuleTriggers struct {
	Always   bool     `json:"always,omitempty"`
	Globs    []string `json:"globs,omitempty"`
	UseWhen  string   `json:"use_when,omitempty"`
	Keywords []string `json:"keywords,omitempty"`
	Decision string   `json:"decision,omitempty"`
	Tools    []string `json:"tools,omitempty"`
}

// Rule describes an ambient coding standard, constraint, or guardrail in the workspace.
type Rule struct {
	Name         string       `json:"name"`
	DisplayName  string       `json:"display_name,omitempty"`
	Description  string       `json:"description,omitempty"`
	Priority     int          `json:"priority,omitempty"`
	Triggers     RuleTriggers `json:"triggers"`
	Namespace    string       `json:"namespace,omitempty"`
	Scope        string       `json:"scope,omitempty"`
	Path         string       `json:"path,omitempty"`
	Instructions string       `json:"instructions,omitempty"`
	Tokens       int          `json:"tokens,omitempty"`
}

// ToolAnnotation defines the safety profile and behavioral constraints for a tool.
type ToolAnnotation struct {
	IsOpenWorld  bool   `json:"is_open_world,omitempty"`
	IsDangerous  bool   `json:"is_dangerous,omitempty"`
	IsReadOnly   bool   `json:"is_read_only,omitempty"`
	IsIdempotent bool   `json:"is_idempotent,omitempty"`
	UserHint     string `json:"user_hint,omitempty"`
}

// ToolStatus classifies a tool's availability in an agent's active toolset.
type ToolStatus string

const (
	// ToolStatusEager marks a tool loaded on the agent's first request.
	ToolStatusEager ToolStatus = "eager"
	// ToolStatusDeferred marks a policy-allowed tool held back from the initial
	// context and discoverable via tool_search.
	ToolStatusDeferred ToolStatus = "deferred"
	// ToolStatusDenied marks a tool blocked by the workspace or agent tool policy.
	ToolStatusDenied ToolStatus = "denied"
	// ToolStatusInactive marks a tool that is not applicable to the agent at all
	// (for example the subagent tools for an agent with no subagents), so it is
	// neither loaded, deferred, nor explicitly denied.
	ToolStatusInactive ToolStatus = "inactive"
	// ToolStatusDisabled marks a tool the workspace itself switched off — either
	// its manifest declares spec.enabled: false or WORKSPACE.md excludes it —
	// so it is never offered to any agent. /tools can re-enable it.
	ToolStatusDisabled ToolStatus = "disabled"
)

// DisabledReason explains why a tool or MCP server is unavailable, which also
// decides where re-enabling it is written.
type DisabledReason string

const (
	// DisabledByManifest means the resource's own manifest declares
	// spec.enabled: false; re-enabling patches that manifest.
	DisabledByManifest DisabledReason = "manifest"
	// DisabledByWorkspacePolicy means the workspace's WORKSPACE.md policies
	// exclude the resource; re-enabling removes the WORKSPACE.md entry.
	DisabledByWorkspacePolicy DisabledReason = "workspace_policy"
)

// Tool describes an available built-in or custom executable tool in the workspace.
type Tool struct {
	Name         string         `json:"name"`
	DisplayName  string         `json:"display_name,omitempty"`
	Description  string         `json:"description,omitempty"`
	Namespace    string         `json:"namespace,omitempty"`
	Scope        string         `json:"scope,omitempty"`
	Command      []string       `json:"command,omitempty"`
	InputSchema  map[string]any `json:"input_schema,omitempty"`
	OutputSchema map[string]any `json:"output_schema,omitempty"`
	Annotations  ToolAnnotation `json:"annotations"`
	Tokens       int            `json:"tokens,omitempty"`
	// Status is the tool's availability for the agent the request was scoped to.
	// It is empty when the listing was not scoped to an agent.
	Status ToolStatus `json:"status,omitempty"`
	// Enabled reports whether the tool can reach an agent at all: its manifest
	// (and, for an MCP tool, its parent server) is enabled and WORKSPACE.md does
	// not exclude it. Disabled tools stay listed so /tools can re-enable them.
	Enabled bool `json:"enabled"`
	// DisabledBy names why an unavailable tool is unavailable, and therefore
	// where re-enabling it lands. Empty when Enabled.
	DisabledBy DisabledReason `json:"disabled_by,omitempty"`
}

// SetToolEnabledRequest patches availability for one tool. Disabling a
// workspace-tier tool writes spec.enabled: false to its own manifest; disabling
// an inherited or built-in tool adds a WORKSPACE.md tools policy exclusion.
// Enabling removes whichever exclusion applies.
type SetToolEnabledRequest struct {
	Enabled bool `json:"enabled"`
}

// HealthResponse reports the daemon's process identity, build version,
// startup timestamp, and currently initialized workspace directories.
type HealthResponse struct {
	PID        int       `json:"pid"`
	Version    string    `json:"version,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	Workspaces []string  `json:"workspaces,omitempty"`
}
