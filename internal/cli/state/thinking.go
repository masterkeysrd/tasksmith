package state

import (
	"fmt"

	"github.com/masterkeysrd/tasksmith/api"
)

const ThinkingProviderDefault = "provider default"

func ThinkingDisplay(setting *api.ThinkingSetting) string {
	if setting == nil {
		return ThinkingProviderDefault
	}

	switch setting.Type {
	case "effort":
		return setting.Effort
	case "budget", "budget_tokens":
		return fmt.Sprintf("budget %d tokens", setting.Budget)
	case "toggle":
		if setting.Enabled {
			return "thinking on"
		}

		return "thinking off"
	case "adaptive":
		return "adaptive"
	}

	return ThinkingProviderDefault
}
