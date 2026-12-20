package state

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/masterkeysrd/kite/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/ui/components/icon"
)

const cliSettingsFileName = "settings.json"

type cliSettingsDoc struct {
	CLI *api.CLISettings `json:"cli,omitempty"`
}

func cliSettingsPath() (string, error) {
	return xdg.SubConfigDir(cliSettingsFileName)
}

func loadCLISettingsDoc() *api.CLISettings {
	path, err := cliSettingsPath()
	if err != nil {
		return nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	if strings.TrimSpace(string(data)) == "" {
		return nil
	}

	var doc cliSettingsDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}

	return doc.CLI
}

// LoadCLISettings reads user CLI preferences from
// $XDG_CONFIG_HOME/tasksmith/settings.json into appStore and applies the
// resolved icon mode to the icon registry. Missing files, missing keys, or
// unreadable files keep built-in defaults.
func LoadCLISettings(appStore *kites.Store[AppState]) {
	cliCfg := loadCLISettingsDoc()
	appStore.Update(kites.Bind((*AppState).SetTipsEnabled, cliCfg.TipsEnabled()))
	appStore.Update(kites.Bind((*AppState).SetBellMode, cliCfg.BellMode()))
	ApplyIconMode(appStore, cliCfg.IconsMode())
}

// LoadTipsEnabled reads cli.tips from $XDG_CONFIG_HOME/tasksmith/settings.json,
// defaulting to true when the file or field is absent or cannot be parsed.
func LoadTipsEnabled() bool {
	return loadCLISettingsDoc().TipsEnabled()
}

// LoadIconsMode reads cli.icons from $XDG_CONFIG_HOME/tasksmith/settings.json,
// defaulting to "auto" when the file or field is absent or cannot be parsed.
func LoadIconsMode() string {
	return loadCLISettingsDoc().IconsMode()
}

// LoadBellMode reads cli.bell from $XDG_CONFIG_HOME/tasksmith/settings.json,
// defaulting to "unfocused" when the file or field is absent or cannot be parsed.
func LoadBellMode() string {
	return loadCLISettingsDoc().BellMode()
}

// ApplyIconMode resolves configured ("auto", "nerd", "unicode", or "ascii"),
// applies the resolved mode to the global icon registry, and syncs AppState
// (setting UsingIconFallback only when configured is "auto" and detection
// resolved to "unicode").
func ApplyIconMode(appStore *kites.Store[AppState], configured string) {
	mode := icon.Mode(strings.ToLower(strings.TrimSpace(configured)))
	if !api.IconMode(mode).Valid() {
		mode = icon.ModeAuto
	}

	resolved := mode
	if mode == icon.ModeAuto {
		resolved = icon.DetectMode()
	}

	icon.SetMode(resolved)

	usingFallback := mode == icon.ModeAuto && resolved == icon.ModeUnicode

	if appStore != nil {
		appStore.Update(func(s *AppState) {
			s.SetIconState(string(mode), string(resolved), usingFallback)
		})
	}
}

// SaveTipsEnabled persists cli.tips to $XDG_CONFIG_HOME/tasksmith/settings.json
// using an atomic 0600 file replace while preserving all other top-level keys
// (such as "attribution") and any other keys under "cli".
func SaveTipsEnabled(appStore *kites.Store[AppState], enabled bool) error {
	path, err := cliSettingsPath()
	if err != nil {
		return fmt.Errorf("cli settings: resolve path: %w", err)
	}

	if err := fsutils.UpdateJSONObjectFile(path, 0o600, func(doc map[string]json.RawMessage) error {
		cliObj := make(map[string]json.RawMessage)

		if rawCLI, ok := doc["cli"]; ok {
			trimmed := bytes.TrimSpace(rawCLI)
			if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
				if err := json.Unmarshal(trimmed, &cliObj); err != nil {
					return fmt.Errorf("cli settings: parse cli section in %q: %w", path, err)
				}
			}
		}

		rawBool, err := fsutils.MarshalRawJSON(enabled)
		if err != nil {
			return fmt.Errorf("cli settings: marshal tips preference: %w", err)
		}

		cliObj["tips"] = rawBool

		rawCLI, err := fsutils.MarshalRawJSON(cliObj)
		if err != nil {
			return fmt.Errorf("cli settings: marshal cli section: %w", err)
		}

		doc["cli"] = rawCLI

		return nil
	}); err != nil {
		return fmt.Errorf("cli settings: update %q: %w", path, err)
	}

	if appStore != nil {
		appStore.Update(kites.Bind((*AppState).SetTipsEnabled, enabled))
	}

	return nil
}
