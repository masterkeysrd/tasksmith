package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/shell"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
)

const settingsFileName = "settings.json"

// Settings is the persisted JSON document stored at
// $XDG_CONFIG_HOME/tasksmith/settings.json (global) and
// $XDG_DATA_HOME/tasksmith/workspaces/<hash>/settings.json (project override).
type Settings struct {
	Attribution *api.AttributionSettings `json:"attribution,omitempty"`
	CLI         *api.CLISettings         `json:"cli,omitempty"`
	Prompts     *api.PromptSettings      `json:"prompts,omitempty"`
	Shell       *api.ShellSettings       `json:"shell,omitempty"`
}

// Attribution holds the resolved git commit trailer and pull request footer
// strings published to WARP templates under {{.Attribution.*}}.
// Empty strings mean attribution is disabled on that surface.
type Attribution struct {
	Commit string
	PR     string
}

// PromptFeature describes a built-in, client-agnostic prompt capability
// instruction gated by settings.json under prompts.features.
type PromptFeature struct {
	Name           string
	DefaultEnabled bool
	Description    string
	Instruction    string
}

var builtinPromptFeatures = []PromptFeature{
	{
		Name:           "mermaid",
		DefaultEnabled: true,
		Description:    "Enable fenced Mermaid diagram guidance (flowcharts, sequence, ER diagrams).",
		Instruction: "Use concise fenced `mermaid` blocks (`flowchart`/`graph`, " +
			"`sequenceDiagram`, or `erDiagram`) when a visual diagram genuinely " +
			"clarifies architecture, control flow, or data relationships. " +
			"Keep node and edge labels short (2-4 words).",
	},
	{
		Name:           "math",
		DefaultEnabled: true,
		Description:    "Enable LaTeX math formatting guidance ($...$ and $$...$$).",
		Instruction: "Use standard LaTeX math notation (`$...$` inline, `$$...$$` display) " +
			"when writing mathematical formulas or equations.",
	},
}

// BuiltinPromptFeatures returns metadata for all built-in prompt capability
// toggles in deterministic order.
func BuiltinPromptFeatures() []api.PromptFeatureInfo {
	out := make([]api.PromptFeatureInfo, len(builtinPromptFeatures))
	for i, feat := range builtinPromptFeatures {
		out[i] = api.PromptFeatureInfo{
			Name:           feat.Name,
			DefaultEnabled: feat.DefaultEnabled,
			Description:    feat.Description,
		}
	}

	return out
}

func isBuiltinPromptFeature(name string) bool {
	for _, feat := range builtinPromptFeatures {
		if feat.Name == name {
			return true
		}
	}

	return false
}

// EffectivePrompts holds the resolved prompt feature flags and appended user
// instructions merged from built-in defaults, global settings.json, and
// per-workspace settings.json.
type EffectivePrompts struct {
	Features map[string]bool
	Append   []string
}

// DefaultPrompts returns the built-in default prompt feature configuration with
// no appended user instructions.
func DefaultPrompts() EffectivePrompts {
	features := make(map[string]bool, len(builtinPromptFeatures))

	for _, feat := range builtinPromptFeatures {
		features[feat.Name] = feat.DefaultEnabled
	}

	return EffectivePrompts{
		Features: features,
	}
}

func (p EffectivePrompts) clone() EffectivePrompts {
	return EffectivePrompts{
		Features: maps.Clone(p.Features),
		Append:   slices.Clone(p.Append),
	}
}

// FeatureEnabled reports whether the named prompt feature is enabled.
func (p EffectivePrompts) FeatureEnabled(name string) bool {
	if p.Features == nil {
		return false
	}

	return p.Features[name]
}

// RenderCapabilitiesBlock renders enabled built-in feature instructions inside
// an <output_capabilities> block in deterministic registry order. Unknown
// feature keys in settings.json are ignored. Returns "" when no built-in
// features are enabled.
func (p EffectivePrompts) RenderCapabilitiesBlock() string {
	var lines []string

	for _, feat := range builtinPromptFeatures {
		if !p.FeatureEnabled(feat.Name) {
			continue
		}

		lines = append(lines, "- "+feat.Instruction)
	}

	if len(lines) == 0 {
		return ""
	}

	return "<output_capabilities>\n" + strings.Join(lines, "\n") + "\n</output_capabilities>"
}

// RenderAppendBlock renders non-empty user instructions inside a
// <user_instructions> block, one entry per bullet line. Returns "" when no
// instructions are configured.
func (p EffectivePrompts) RenderAppendBlock() string {
	var lines []string

	for _, entry := range p.Append {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}

		if strings.HasPrefix(trimmed, "- ") {
			lines = append(lines, trimmed)
			continue
		}

		lines = append(lines, "- "+trimmed)
	}

	if len(lines) == 0 {
		return ""
	}

	return "<user_instructions>\n" + strings.Join(lines, "\n") + "\n</user_instructions>"
}

// GlobalSettingsPath returns $XDG_CONFIG_HOME/tasksmith/settings.json.
func GlobalSettingsPath() (string, error) {
	return xdg.SubConfigDir(settingsFileName)
}

// ProjectSettingsPath returns $XDG_DATA_HOME/tasksmith/workspaces/<hash>/settings.json
// for the given workspace root directory.
func ProjectSettingsPath(rootDir string) (string, error) {
	wsDir, err := xdg.WorkspaceDir(rootDir)
	if err != nil {
		return "", err
	}

	return filepath.Join(wsDir, settingsFileName), nil
}

// LoadGlobalSettings reads the user's global settings.json. Missing files
// return a zero [Settings] value with nil error.
func LoadGlobalSettings() (Settings, error) {
	path, err := GlobalSettingsPath()
	if err != nil {
		return Settings{}, fmt.Errorf("workspace: resolve global settings path: %w", err)
	}

	return readSettingsFile(path)
}

// LoadEffectiveAttribution merges global and per-workspace settings.json
// attribution preferences. Unconfigured fields default to disabled (empty).
// Project-scope non-nil fields override global-scope fields, including explicit
// empty strings that disable a globally configured trailer or footer.
func LoadEffectiveAttribution(rootDir string) (Attribution, error) {
	globalSettings, projectSettings, err := loadDualScopeSettings(rootDir)
	if err != nil {
		return Attribution{}, err
	}

	return mergeAttribution(globalSettings.Attribution, projectSettings.Attribution), nil
}

// LoadEffectivePrompts merges built-in defaults with global and per-workspace
// settings.json prompt preferences. Feature flags override per key (omitted keys
// inherit from lower-precedence scopes); non-empty append lines are trimmed and
// concatenated in scope order (global then project).
func LoadEffectivePrompts(rootDir string) (EffectivePrompts, error) {
	globalSettings, projectSettings, err := loadDualScopeSettings(rootDir)
	if err != nil {
		return EffectivePrompts{}, err
	}

	return mergePrompts(globalSettings.Prompts, projectSettings.Prompts), nil
}

// LoadEffectiveShell merges global and per-workspace settings.json shell
// preferences. Project overrides global; empty or unset values default to "auto".
func LoadEffectiveShell(rootDir string) (string, error) {
	globalSettings, projectSettings, err := loadDualScopeSettings(rootDir)
	if err != nil {
		return api.DefaultShell, err
	}

	return mergeShell(globalSettings.Shell, projectSettings.Shell), nil
}

func loadDualScopeSettings(rootDir string) (Settings, Settings, error) {
	globalPath, err := GlobalSettingsPath()
	if err != nil {
		return Settings{}, Settings{}, fmt.Errorf("workspace: resolve global settings path: %w", err)
	}

	globalSettings, err := readSettingsFile(globalPath)
	if err != nil {
		return Settings{}, Settings{}, err
	}

	var projectSettings Settings

	if strings.TrimSpace(rootDir) != "" {
		projectPath, pathErr := ProjectSettingsPath(rootDir)
		if pathErr != nil {
			return Settings{}, Settings{}, fmt.Errorf("workspace: resolve project settings path: %w", pathErr)
		}

		projectSettings, err = readSettingsFile(projectPath)
		if err != nil {
			return Settings{}, Settings{}, err
		}
	}

	return globalSettings, projectSettings, nil
}

// UpdateGlobalAttribution persists attribution preferences into
// $XDG_CONFIG_HOME/tasksmith/settings.json using an atomic file replace while
// preserving all other top-level settings (such as "cli").
func UpdateGlobalAttribution(attr *api.AttributionSettings) error {
	globalPath, err := GlobalSettingsPath()
	if err != nil {
		return fmt.Errorf("workspace: resolve global settings path: %w", err)
	}

	if err := fsutils.UpdateJSONObjectFile(globalPath, 0o600, func(doc map[string]json.RawMessage) error {
		normalized := normalizeAttributionInput(attr)
		if normalized == nil {
			delete(doc, "attribution")
			return nil
		}

		rawAttr, err := fsutils.MarshalRawJSON(normalized)
		if err != nil {
			return fmt.Errorf("workspace: marshal attribution settings: %w", err)
		}

		doc["attribution"] = rawAttr

		return nil
	}); err != nil {
		return fmt.Errorf("workspace: update settings %q: %w", globalPath, err)
	}

	return nil
}

func mergeAttribution(layers ...*api.AttributionSettings) Attribution {
	var out Attribution

	for _, layer := range layers {
		if layer == nil {
			continue
		}

		if layer.Commit != nil {
			out.Commit = strings.TrimSpace(*layer.Commit)
		}

		if layer.PR != nil {
			out.PR = strings.TrimSpace(*layer.PR)
		}
	}

	return out
}

func mergePrompts(layers ...*api.PromptSettings) EffectivePrompts {
	out := DefaultPrompts()

	for _, layer := range layers {
		if layer == nil {
			continue
		}

		for rawKey, enabled := range layer.Features {
			key := strings.TrimSpace(rawKey)
			if key == "" {
				continue
			}

			out.Features[key] = enabled
		}

		for _, line := range layer.Append {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				out.Append = append(out.Append, trimmed)
			}
		}
	}

	return out
}

func mergeShell(layers ...*api.ShellSettings) string {
	out := api.DefaultShell

	for _, layer := range layers {
		if layer == nil || layer.Program == nil {
			continue
		}

		norm, err := shell.ValidatePreference(*layer.Program)
		if err != nil {
			continue
		}

		out = norm
	}

	return out
}

func normalizeAttributionInput(attr *api.AttributionSettings) *api.AttributionSettings {
	if attr == nil {
		return nil
	}

	out := &api.AttributionSettings{}

	if attr.Commit != nil {
		v := strings.TrimSpace(*attr.Commit)
		out.Commit = &v
	}

	if attr.PR != nil {
		v := strings.TrimSpace(*attr.PR)
		out.PR = &v
	}

	return out
}

func readSettingsFile(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Settings{}, nil
		}

		return Settings{}, fmt.Errorf("workspace: read settings %q: %w", path, err)
	}

	if strings.TrimSpace(string(data)) == "" {
		return Settings{}, nil
	}

	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("workspace: parse settings %q: %w", path, err)
	}

	return s, nil
}

// GetSettings loads global and project settings.json files for rootDir and
// returns their per-scope documents, merged effective settings, defaults, and
// portable display paths.
func GetSettings(rootDir string, portablePath func(string) string) (*api.SettingsResponse, error) {
	globalPath, err := GlobalSettingsPath()
	if err != nil {
		return nil, fmt.Errorf("workspace: resolve global settings path: %w", err)
	}

	globalSettings, err := readSettingsFile(globalPath)
	if err != nil {
		return nil, err
	}

	var projectPath string

	var projectSettings Settings

	if strings.TrimSpace(rootDir) != "" {
		projectPath, err = ProjectSettingsPath(rootDir)
		if err != nil {
			return nil, fmt.Errorf("workspace: resolve project settings path: %w", err)
		}

		projectSettings, err = readSettingsFile(projectPath)
		if err != nil {
			return nil, err
		}
	}

	effAttr := mergeAttribution(globalSettings.Attribution, projectSettings.Attribution)
	effPrompts := mergePrompts(globalSettings.Prompts, projectSettings.Prompts)
	effShell := mergeShell(globalSettings.Shell, projectSettings.Shell)

	appendOut := slices.Clone(effPrompts.Append)
	if appendOut == nil {
		appendOut = []string{}
	}

	globalDoc := api.Settings{
		Attribution: globalSettings.Attribution.Clone(),
		Prompts:     globalSettings.Prompts.Clone(),
		CLI:         globalSettings.CLI.Clone(),
		Shell:       globalSettings.Shell.Clone(),
	}

	projectDoc := api.Settings{
		Attribution: projectSettings.Attribution.Clone(),
		Prompts:     projectSettings.Prompts.Clone(),
		Shell:       projectSettings.Shell.Clone(),
	}

	displayGlobal := globalPath
	displayProject := projectPath

	if portablePath != nil {
		if globalPath != "" {
			displayGlobal = portablePath(globalPath)
		}

		if projectPath != "" {
			displayProject = portablePath(projectPath)
		}
	}

	commit := effAttr.Commit
	pr := effAttr.PR
	tips := globalSettings.CLI.TipsEnabled()
	copyOnSelect := globalSettings.CLI.CopyOnSelectEnabled()
	icons := globalSettings.CLI.IconsMode()
	bell := globalSettings.CLI.BellMode()

	return &api.SettingsResponse{
		Global:  globalDoc,
		Project: projectDoc,
		Effective: api.Settings{
			Attribution: &api.AttributionSettings{
				Commit: &commit,
				PR:     &pr,
			},
			Prompts: &api.PromptSettings{
				Features: effPrompts.Features,
				Append:   appendOut,
			},
			CLI: &api.CLISettings{
				Tips:         &tips,
				CopyOnSelect: &copyOnSelect,
				Icons:        &icons,
				Bell:         &bell,
			},
			Shell: &api.ShellSettings{
				Program: &effShell,
			},
		},
		Defaults: api.SettingsDefaults{
			CommitAttribution:   api.DefaultCommitAttribution,
			PRAttribution:       api.DefaultPRAttribution,
			PromptFeatures:      BuiltinPromptFeatures(),
			TipsDefault:         api.DefaultTipsEnabled,
			CopyOnSelectDefault: api.DefaultCopyOnSelect,
			IconsDefault:        api.DefaultIconsMode,
			BellDefault:         api.DefaultBellMode,
			ShellDefault:        api.DefaultShell,
		},
		Paths: api.SettingsPaths{
			Global:  displayGlobal,
			Project: displayProject,
		},
	}, nil
}

// UpdateSettings validates and atomically patches one scope's settings.json
// file while preserving unknown top-level and nested keys.
func UpdateSettings(rootDir string, req api.UpdateSettingsRequest) error {
	patch, err := validateSettingsUpdate(rootDir, req)
	if err != nil {
		return err
	}

	if err := fsutils.UpdateJSONObjectFile(patch.targetPath, 0o600, func(doc map[string]json.RawMessage) error {
		if req.Attribution != nil {
			if err := applyAttributionPatch(doc, req.Attribution); err != nil {
				return err
			}
		}

		if req.Prompts != nil {
			if err := applyPromptsPatch(doc, req.Prompts, patch.features, patch.appendLines); err != nil {
				return err
			}
		}

		if req.CLI != nil {
			if err := applyCLIPatch(doc, req.CLI, patch.cliIcons, patch.cliBell); err != nil {
				return err
			}
		}

		if req.Shell != nil {
			if err := applyShellPatch(doc, req.Shell, patch.shellVal); err != nil {
				return err
			}
		}

		return nil
	}); err != nil {
		if _, ok := errors.AsType[*errs.Error](err); ok {
			return err
		}

		return fmt.Errorf("workspace: update settings %q: %w", patch.targetPath, err)
	}

	return nil
}

type validatedSettingsPatch struct {
	targetPath  string
	features    map[string]*bool
	appendLines []string
	cliIcons    string
	cliBell     string
	shellVal    string
}

func validateSettingsUpdate(
	rootDir string,
	req api.UpdateSettingsRequest,
) (validatedSettingsPatch, error) {
	var out validatedSettingsPatch

	switch req.Scope {
	case api.ScopeGlobal:
		path, err := GlobalSettingsPath()
		if err != nil {
			return out, fmt.Errorf("workspace: resolve global settings path: %w", err)
		}

		out.targetPath = path
	case api.ScopeProject:
		if strings.TrimSpace(rootDir) == "" {
			return out, errs.E(errs.Invalid, api.ErrCodeBadRequest, "workspace root directory is required")
		}

		path, err := ProjectSettingsPath(rootDir)
		if err != nil {
			return out, fmt.Errorf("workspace: resolve project settings path: %w", err)
		}

		out.targetPath = path
	default:
		return out, errs.E(
			errs.Invalid,
			api.ErrCodeBadRequest,
			fmt.Sprintf("invalid settings scope %q: expected %q or %q", req.Scope, api.ScopeGlobal, api.ScopeProject),
		)
	}

	if req.CLI != nil {
		if req.Scope != api.ScopeGlobal {
			return out, errs.E(
				errs.Invalid,
				api.ErrCodeBadRequest,
				"cli settings are only supported in global scope",
			)
		}

		if req.CLI.Icons.Set && req.CLI.Icons.Value != nil {
			norm := strings.ToLower(strings.TrimSpace(*req.CLI.Icons.Value))
			if !api.IconMode(norm).Valid() {
				return out, errs.E(
					errs.Invalid,
					api.ErrCodeBadRequest,
					fmt.Sprintf(
						"invalid cli.icons %q: expected auto, nerd, unicode, or ascii",
						*req.CLI.Icons.Value,
					),
				)
			}

			out.cliIcons = norm
		}

		if req.CLI.Bell.Set && req.CLI.Bell.Value != nil {
			norm := strings.ToLower(strings.TrimSpace(*req.CLI.Bell.Value))
			if !api.BellMode(norm).Valid() {
				return out, errs.E(
					errs.Invalid,
					api.ErrCodeBadRequest,
					fmt.Sprintf(
						"invalid cli.bell %q: expected unfocused, always, or off",
						*req.CLI.Bell.Value,
					),
				)
			}

			out.cliBell = norm
		}
	}

	if req.Prompts != nil {
		if len(req.Prompts.Features) > 0 {
			out.features = make(map[string]*bool, len(req.Prompts.Features))

			for rawKey, val := range req.Prompts.Features {
				key := strings.TrimSpace(rawKey)
				if key == "" || !isBuiltinPromptFeature(key) {
					return out, errs.E(
						errs.Invalid,
						api.ErrCodeBadRequest,
						fmt.Sprintf("unknown prompt feature %q", rawKey),
					)
				}

				if val == nil {
					out.features[key] = nil
					continue
				}

				v := *val
				out.features[key] = &v
			}
		}

		if req.Prompts.Append.Set && req.Prompts.Append.Value != nil {
			out.appendLines = make([]string, 0, len(*req.Prompts.Append.Value))

			for _, entry := range *req.Prompts.Append.Value {
				trimmed := strings.TrimSpace(entry)
				if trimmed == "" {
					return out, errs.E(
						errs.Invalid,
						api.ErrCodeBadRequest,
						"prompts.append entries must not be empty",
					)
				}

				out.appendLines = append(out.appendLines, trimmed)
			}
		}
	}

	if req.Shell != nil && req.Shell.Program.Set && req.Shell.Program.Value != nil {
		normalized, err := shell.ValidatePreference(*req.Shell.Program.Value)
		if err != nil {
			return out, errs.E(errs.Invalid, api.ErrCodeBadRequest, err.Error())
		}

		out.shellVal = normalized
	}

	return out, nil
}

func applyAttributionPatch(doc map[string]json.RawMessage, patch *api.AttributionPatch) error {
	return updateJSONSection(doc, "attribution", func(sec map[string]json.RawMessage) error {
		if patch.Commit.Set {
			if patch.Commit.Value == nil {
				delete(sec, "commit")
			} else {
				raw, err := fsutils.MarshalRawJSON(strings.TrimSpace(*patch.Commit.Value))
				if err != nil {
					return fmt.Errorf("workspace: marshal attribution.commit: %w", err)
				}

				sec["commit"] = raw
			}
		}

		if patch.PR.Set {
			if patch.PR.Value == nil {
				delete(sec, "pr")
			} else {
				raw, err := fsutils.MarshalRawJSON(strings.TrimSpace(*patch.PR.Value))
				if err != nil {
					return fmt.Errorf("workspace: marshal attribution.pr: %w", err)
				}

				sec["pr"] = raw
			}
		}

		return nil
	})
}

func applyPromptsPatch(
	doc map[string]json.RawMessage,
	patch *api.PromptsPatch,
	normalizedFeatures map[string]*bool,
	normalizedAppend []string,
) error {
	return updateJSONSection(doc, "prompts", func(sec map[string]json.RawMessage) error {
		if len(normalizedFeatures) > 0 {
			if err := updateJSONSection(sec, "features", func(featSec map[string]json.RawMessage) error {
				for key, val := range normalizedFeatures {
					if val == nil {
						delete(featSec, key)
						continue
					}

					raw, err := fsutils.MarshalRawJSON(*val)
					if err != nil {
						return fmt.Errorf("workspace: marshal prompts.features.%s: %w", key, err)
					}

					featSec[key] = raw
				}

				return nil
			}); err != nil {
				return err
			}
		}

		if patch.Append.Set {
			if patch.Append.Value == nil {
				delete(sec, "append")
			} else {
				raw, err := fsutils.MarshalRawJSON(normalizedAppend)
				if err != nil {
					return fmt.Errorf("workspace: marshal prompts.append: %w", err)
				}

				sec["append"] = raw
			}
		}

		return nil
	})
}

func applyCLIPatch(
	doc map[string]json.RawMessage,
	patch *api.CLIPatch,
	normalizedIcons string,
	normalizedBell string,
) error {
	return updateJSONSection(doc, "cli", func(sec map[string]json.RawMessage) error {
		if patch.Tips.Set {
			if patch.Tips.Value == nil {
				delete(sec, "tips")
			} else {
				raw, err := fsutils.MarshalRawJSON(*patch.Tips.Value)
				if err != nil {
					return fmt.Errorf("workspace: marshal cli.tips: %w", err)
				}

				sec["tips"] = raw
			}
		}

		if patch.CopyOnSelect.Set {
			if patch.CopyOnSelect.Value == nil {
				delete(sec, "copy_on_select")
			} else {
				raw, err := fsutils.MarshalRawJSON(*patch.CopyOnSelect.Value)
				if err != nil {
					return fmt.Errorf("workspace: marshal cli.copy_on_select: %w", err)
				}

				sec["copy_on_select"] = raw
			}
		}

		if patch.Icons.Set {
			if patch.Icons.Value == nil {
				delete(sec, "icons")
			} else {
				raw, err := fsutils.MarshalRawJSON(normalizedIcons)
				if err != nil {
					return fmt.Errorf("workspace: marshal cli.icons: %w", err)
				}

				sec["icons"] = raw
			}
		}

		if patch.Bell.Set {
			if patch.Bell.Value == nil {
				delete(sec, "bell")
			} else {
				raw, err := fsutils.MarshalRawJSON(normalizedBell)
				if err != nil {
					return fmt.Errorf("workspace: marshal cli.bell: %w", err)
				}

				sec["bell"] = raw
			}
		}

		return nil
	})
}

func applyShellPatch(doc map[string]json.RawMessage, patch *api.ShellPatch, normalized string) error {
	return updateJSONSection(doc, "shell", func(sec map[string]json.RawMessage) error {
		if patch.Program.Set {
			if patch.Program.Value == nil {
				delete(sec, "program")
			} else {
				raw, err := fsutils.MarshalRawJSON(normalized)
				if err != nil {
					return fmt.Errorf("workspace: marshal shell.program: %w", err)
				}

				sec["program"] = raw
			}
		}

		return nil
	})
}

func updateJSONSection(
	parent map[string]json.RawMessage,
	key string,
	fn func(sec map[string]json.RawMessage) error,
) error {
	sec := make(map[string]json.RawMessage)

	if raw, ok := parent[key]; ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			if err := json.Unmarshal(trimmed, &sec); err != nil {
				return fmt.Errorf("workspace: parse %q section: %w", key, err)
			}
		}
	}

	if err := fn(sec); err != nil {
		return err
	}

	if len(sec) == 0 {
		delete(parent, key)
		return nil
	}

	rawSec, err := fsutils.MarshalRawJSON(sec)
	if err != nil {
		return fmt.Errorf("workspace: marshal %q section: %w", key, err)
	}

	parent[key] = rawSec

	return nil
}
