package state

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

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

func ModelDisplay(model *api.Model, setting *api.ThinkingSetting) (string, string) {
	label, thinking := "default", ThinkingProviderDefault
	if model != nil {
		label = cmp.Or(
			strings.TrimSpace(model.Label),
			strings.TrimSpace(model.Name),
			strings.TrimSpace(model.ID),
			label,
		)
		if resolved := ModelThinkingDefault(model); resolved != nil {
			thinking = ThinkingDisplay(resolved)
		}
	}

	if setting != nil {
		thinking = ThinkingDisplay(setting)
	}

	return label, thinking
}

// ModelThinkingDefault reports the thinking a model applies without any session
// or agent override. The daemon resolves this into ThinkingDefault; the scan of
// declared capabilities keeps the status line correct when it does not.
func ModelThinkingDefault(model *api.Model) *api.ThinkingSetting {
	if model.ThinkingDefault != nil {
		return model.ThinkingDefault
	}

	for _, option := range model.Thinking {
		if option.IsDefault {
			return thinkingCapabilityDefault(option)
		}
	}

	for _, option := range model.Thinking {
		if option.Type == "effort" && option.Default != "" {
			return &api.ThinkingSetting{Type: "effort", Effort: option.Default}
		}
	}

	return nil
}

func thinkingCapabilityDefault(option api.ThinkingCapability) *api.ThinkingSetting {
	switch option.Type {
	case "effort":
		if option.Default == "" {
			return nil
		}

		return &api.ThinkingSetting{Type: "effort", Effort: option.Default}
	case "budget", "budget_tokens":
		budget, err := strconv.Atoi(option.Default)
		if err != nil || budget <= 0 {
			budget = option.Min
		}

		if budget <= 0 {
			return nil
		}

		return &api.ThinkingSetting{Type: "budget", Budget: budget}
	case "toggle":
		if option.Default == "false" {
			return nil
		}

		return &api.ThinkingSetting{Type: "toggle", Enabled: true}
	case "adaptive":
		return &api.ThinkingSetting{Type: "adaptive"}
	}

	return nil
}
