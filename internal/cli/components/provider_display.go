package components

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
)

// FormatQuotaErrorHint returns a TUI/REPL-native recovery hint for a
// client-agnostic quota error diagnostic.
func FormatQuotaErrorHint(qe api.QuotaError, provider string) string {
	prov := strings.TrimSpace(provider)

	switch qe.Action {
	case api.QuotaActionSignIn:
		if prov != "" {
			return fmt.Sprintf("Run /login %s (or `tasksmith auth login %s`).", prov, prov)
		}

		return "Run /login to sign in again."
	case api.QuotaActionConfigure:
		return "Check provider configuration in /providers."
	case api.QuotaActionRetry:
		if qe.Kind == api.QuotaErrorNetwork {
			return "Check your network connection and retry."
		}

		return "Try refreshing shortly (/usage quotas)."
	default:
		return ""
	}
}

func ProviderDisplayName(name, displayName string) string {
	if label := strings.TrimSpace(displayName); label != "" && label != name {
		return label
	}

	switch name {
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "codex":
		return "Codex"
	case "claudecode":
		return "Claude Code"
	case "github-copilot":
		return "GitHub Copilot"
	case "google-genai":
		return "Google GenAI"
	case "antigravity":
		return "Antigravity"
	case "ollama":
		return "Ollama"
	case "typesafe":
		return "TypeSafe"
	case "custom":
		return "Custom"
	default:
		return name
	}
}
