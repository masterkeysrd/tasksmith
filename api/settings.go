package api

import (
	"slices"
)

// DefaultTipsEnabled is the built-in default for cli.tips when unset in
// global settings.json.
const DefaultTipsEnabled = true

// DefaultCopyOnSelect is the built-in default for cli.copy_on_select when
// unset in global settings.json.
const DefaultCopyOnSelect = true

// DefaultIconsMode is the built-in default for cli.icons when unset in
// global settings.json.
const DefaultIconsMode = "auto"

// DefaultBellMode is the built-in default for cli.bell when unset in
// global settings.json.
const DefaultBellMode = "unfocused"

// BellMode configures terminal bell alerts in the CLI.
type BellMode string

const (
	BellModeUnfocused BellMode = "unfocused"
	BellModeAlways    BellMode = "always"
	BellModeOff       BellMode = "off"
)

// Valid reports whether m is a supported terminal bell mode.
func (m BellMode) Valid() bool {
	switch m {
	case BellModeUnfocused, BellModeAlways, BellModeOff:
		return true
	default:
		return false
	}
}

// IconMode configures icon rendering in the CLI.
type IconMode string

const (
	IconModeAuto    IconMode = "auto"
	IconModeNerd    IconMode = "nerd"
	IconModeUnicode IconMode = "unicode"
	IconModeASCII   IconMode = "ascii"
)

// Valid reports whether m is a supported icon mode.
func (m IconMode) Valid() bool {
	switch m {
	case IconModeAuto, IconModeNerd, IconModeUnicode, IconModeASCII:
		return true
	default:
		return false
	}
}

// DefaultShell is the built-in default for shell when unset in settings.json.
const DefaultShell = "auto"

// Settings represents one scope's settings.json document (or the resolved
// effective settings across defaults, global, and project scopes).
type Settings struct {
	Attribution *AttributionSettings `json:"attribution,omitempty"`
	Prompts     *PromptSettings      `json:"prompts,omitempty"`
	CLI         *CLISettings         `json:"cli,omitempty"`
	Shell       *ShellSettings       `json:"shell,omitempty"`
}

// Clone returns a deep copy of s.
func (s Settings) Clone() Settings {
	return Settings{
		Attribution: s.Attribution.Clone(),
		Prompts:     s.Prompts.Clone(),
		CLI:         s.CLI.Clone(),
		Shell:       s.Shell.Clone(),
	}
}

// PromptFeatureInfo describes one built-in prompt capability toggle so clients
// can render feature controls without hardcoding feature names.
type PromptFeatureInfo struct {
	Name           string `json:"name"`
	DefaultEnabled bool   `json:"default_enabled"`
	Description    string `json:"description"`
}

// SettingsDefaults advertises built-in defaults and toggleable prompt features.
type SettingsDefaults struct {
	CommitAttribution   string              `json:"commit_attribution"`
	PRAttribution       string              `json:"pr_attribution"`
	PromptFeatures      []PromptFeatureInfo `json:"prompt_features"`
	TipsDefault         bool                `json:"tips_default"`
	CopyOnSelectDefault bool                `json:"copy_on_select_default"`
	IconsDefault        string              `json:"icons_default"`
	BellDefault         string              `json:"bell_default"`
	ShellDefault        string              `json:"shell_default"`
}

// SettingsPaths reports the portable display paths for global and project
// settings.json files.
type SettingsPaths struct {
	Global  string `json:"global,omitempty"`
	Project string `json:"project,omitempty"`
}

// SettingsResponse returns the stored global and project settings.json
// documents alongside resolved effective values, built-in defaults, and paths.
type SettingsResponse struct {
	Global    Settings         `json:"global"`
	Project   Settings         `json:"project"`
	Effective Settings         `json:"effective"`
	Defaults  SettingsDefaults `json:"defaults"`
	Paths     SettingsPaths    `json:"paths"`
}

// Clone returns a deep copy of r.
func (r SettingsResponse) Clone() SettingsResponse {
	return SettingsResponse{
		Global:    r.Global.Clone(),
		Project:   r.Project.Clone(),
		Effective: r.Effective.Clone(),
		Defaults: SettingsDefaults{
			CommitAttribution:   r.Defaults.CommitAttribution,
			PRAttribution:       r.Defaults.PRAttribution,
			PromptFeatures:      slices.Clone(r.Defaults.PromptFeatures),
			TipsDefault:         r.Defaults.TipsDefault,
			CopyOnSelectDefault: r.Defaults.CopyOnSelectDefault,
			IconsDefault:        r.Defaults.IconsDefault,
			BellDefault:         r.Defaults.BellDefault,
			ShellDefault:        r.Defaults.ShellDefault,
		},
		Paths: r.Paths,
	}
}

// AttributionPatch describes partial updates to a scope's "attribution" object.
// Use PatchSet("") to explicitly disable attribution on a surface, or
// PatchReset[string]() to remove the key and inherit from lower precedence.
type AttributionPatch struct {
	Commit PatchValue[string] `json:"commit,omitzero"`
	PR     PatchValue[string] `json:"pr,omitzero"`
}

// PromptsPatch describes partial updates to a scope's "prompts" object.
// In Features, non-nil *bool values set the feature override and nil values
// delete that feature key from the scope. Append uses PatchValue semantics so
// PatchSet([]string{}) sets an explicit empty slice while PatchReset deletes
// the "append" key.
type PromptsPatch struct {
	Features map[string]*bool     `json:"features,omitempty"`
	Append   PatchValue[[]string] `json:"append,omitzero"`
}

// CLIPatch describes partial updates to global "cli" preferences.
type CLIPatch struct {
	Tips         PatchValue[bool]   `json:"tips,omitzero"`
	CopyOnSelect PatchValue[bool]   `json:"copy_on_select,omitzero"`
	Icons        PatchValue[string] `json:"icons,omitzero"`
	Bell         PatchValue[string] `json:"bell,omitzero"`
}

// ShellPatch describes partial updates to a scope's "shell" object.
type ShellPatch struct {
	Program PatchValue[string] `json:"program,omitzero"`
}

// UpdateSettingsRequest patches one scope's settings.json document.
type UpdateSettingsRequest struct {
	Scope       PermissionScope   `json:"scope"`
	Attribution *AttributionPatch `json:"attribution,omitempty"`
	Prompts     *PromptsPatch     `json:"prompts,omitempty"`
	CLI         *CLIPatch         `json:"cli,omitempty"`
	Shell       *ShellPatch       `json:"shell,omitempty"`
}
