package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
)

const settingsFileName = "settings.json"

var settingsFileLocks sync.Map

// Settings is the persisted JSON document stored at
// $XDG_CONFIG_HOME/tasksmith/settings.json (global) and
// $XDG_DATA_HOME/tasksmith/workspaces/<hash>/settings.json (project override).
type Settings struct {
	Attribution *api.AttributionSettings `json:"attribution,omitempty"`
}

// Attribution holds the resolved git commit trailer and pull request footer
// strings published to WARP templates under {{.Attribution.*}}.
// Empty strings mean attribution is disabled on that surface.
type Attribution struct {
	Commit string
	PR     string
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
	var globalSettings Settings

	globalPath, err := GlobalSettingsPath()
	if err != nil {
		return Attribution{}, fmt.Errorf("workspace: resolve global settings path: %w", err)
	}

	globalSettings, err = readSettingsFile(globalPath)
	if err != nil {
		return Attribution{}, err
	}

	var projectSettings Settings

	if strings.TrimSpace(rootDir) != "" {
		projectPath, pathErr := ProjectSettingsPath(rootDir)
		if pathErr != nil {
			return Attribution{}, fmt.Errorf("workspace: resolve project settings path: %w", pathErr)
		}

		projectSettings, err = readSettingsFile(projectPath)
		if err != nil {
			return Attribution{}, err
		}
	}

	return mergeAttribution(globalSettings.Attribution, projectSettings.Attribution), nil
}

// UpdateGlobalAttribution persists attribution preferences into
// $XDG_CONFIG_HOME/tasksmith/settings.json using an atomic file replace.
func UpdateGlobalAttribution(attr *api.AttributionSettings) error {
	globalPath, err := GlobalSettingsPath()
	if err != nil {
		return fmt.Errorf("workspace: resolve global settings path: %w", err)
	}

	mu := settingsLock(globalPath)
	mu.Lock()
	defer mu.Unlock()

	current, err := readSettingsFile(globalPath)
	if err != nil {
		return err
	}

	current.Attribution = normalizeAttributionInput(attr)

	return writeSettingsFile(globalPath, current)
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

func writeSettingsFile(path string, s Settings) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("workspace: create settings dir %q: %w", dir, err)
	}

	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")

	if err := enc.Encode(s); err != nil {
		return fmt.Errorf("workspace: marshal settings: %w", err)
	}

	data := buf.Bytes()

	tmp, err := os.CreateTemp(dir, ".settings.*.tmp")
	if err != nil {
		return fmt.Errorf("workspace: create temp settings file: %w", err)
	}

	tmpPath := tmp.Name()
	cleanup := true

	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("workspace: chmod temp settings file: %w", err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("workspace: write temp settings file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("workspace: close temp settings file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("workspace: replace settings %q: %w", path, err)
	}

	cleanup = false

	return nil
}

func settingsLock(path string) *sync.Mutex {
	cleaned := filepath.Clean(path)
	actual, _ := settingsFileLocks.LoadOrStore(cleaned, &sync.Mutex{})

	return actual.(*sync.Mutex)
}
