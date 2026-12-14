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
)

const cliSettingsFileName = "settings.json"

type cliSettingsDoc struct {
	CLI *api.CLISettings `json:"cli,omitempty"`
}

func cliSettingsPath() (string, error) {
	return xdg.SubConfigDir(cliSettingsFileName)
}

// LoadCLISettings reads user CLI preferences from
// $XDG_CONFIG_HOME/tasksmith/settings.json into appStore. Missing files,
// missing keys, or unreadable files keep the enabled default.
func LoadCLISettings(appStore *kites.Store[AppState]) {
	enabled := LoadTipsEnabled()
	appStore.Update(kites.Bind((*AppState).SetTipsEnabled, enabled))
}

// LoadTipsEnabled reads cli.tips from $XDG_CONFIG_HOME/tasksmith/settings.json,
// defaulting to true when the file or field is absent or cannot be parsed.
func LoadTipsEnabled() bool {
	path, err := cliSettingsPath()
	if err != nil {
		return true
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return true
	}

	if strings.TrimSpace(string(data)) == "" {
		return true
	}

	var doc cliSettingsDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return true
	}

	return doc.CLI.TipsEnabled()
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
