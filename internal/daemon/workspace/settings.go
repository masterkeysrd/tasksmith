package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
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
	Instruction    string
}

var builtinPromptFeatures = []PromptFeature{
	{
		Name:           "mermaid",
		DefaultEnabled: true,
		Instruction: "Use concise fenced `mermaid` blocks (`flowchart`/`graph`, " +
			"`sequenceDiagram`, or `erDiagram`) when a visual diagram genuinely " +
			"clarifies architecture, control flow, or data relationships. " +
			"Keep node and edge labels short (2-4 words).",
	},
	{
		Name:           "math",
		DefaultEnabled: true,
		Instruction: "Use standard LaTeX math notation (`$...$` inline, `$$...$$` display) " +
			"when writing mathematical formulas or equations.",
	},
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
