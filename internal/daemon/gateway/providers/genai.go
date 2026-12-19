package providers

import (
	"context"
	"fmt"
	"strings"

	"github.com/masterkeysrd/loom/llm"
	loomgenai "github.com/masterkeysrd/loom/providers/genai"
	"google.golang.org/genai"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func openGenAI(ctx context.Context, cfg Spec) (*Instance, error) {
	level, err := parseMediaResolution(cfg)
	if err != nil {
		return nil, err
	}

	var tier genai.ServiceTier

	if raw, ok := getMapValue(cfg.Config, "serviceTier", "service_tier"); ok {
		value, _ := raw.(string)
		tier = genai.ServiceTier(strings.ToLower(strings.TrimSpace(value)))

		switch tier {
		case genai.ServiceTierFlex, genai.ServiceTierStandard, genai.ServiceTierPriority:
		default:
			return nil, fmt.Errorf(
				"%w: provider %q: serviceTier must be flex, standard or priority",
				ErrInvalidConfig, cfg.Name,
			)
		}
	}

	inst := &Instance{}

	httpClient, token := inst.httpClient(cfg, []string{"x-goog-api-key", "Authorization"})
	if inst.AuthErr != nil {
		return inst, nil
	}
	clientCfg := &genai.ClientConfig{
		APIKey:     token,
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: httpClient,
	}
	// The SDK requires a non-empty key for the Gemini backend even when an
	// authenticating proxy fronts the endpoint. Declaring auth.type "none"
	// substitutes a placeholder that the transport strips before the wire.
	if clientCfg.APIKey == "" && cfg.Auth.Scheme() == auth.TypeNone {
		clientCfg.APIKey = auth.PlaceholderSDKCredential
	}

	if clientCfg.APIKey == "" {
		inst.AuthErr = fmt.Errorf("%w: provider %q requires an API key", auth.ErrMissingCredential, cfg.Name)
		inst.Warning = inst.AuthErr.Error()

		return inst, nil
	}

	if endpoint := strings.TrimSpace(cfg.Endpoint); endpoint != "" {
		clientCfg.HTTPOptions.BaseURL = endpoint
	}

	genaiProv, err := loomgenai.New(ctx, clientCfg,
		loomgenai.WithServiceTier(tier),
		loomgenai.WithMediaResolution(level),
	)
	if err != nil {
		inst.AuthErr = fmt.Errorf("gateway: genai provider error: %w", err)
		inst.Warning = inst.AuthErr.Error()

		return inst, nil
	}
	inst.LLM = genaiProv
	inst.Embedding = genaiProv
	inst.Decision = genaiProv
	inst.LLMMiddlewares = []llm.Middleware{
		titleCacheOverride(loomgenai.CacheControl{Mode: genai.RequestCacheControlModeOff}),
	}

	return inst, nil
}

func parseMediaResolution(cfg Spec) (genai.MediaResolution, error) {
	raw, ok := getMapValue(cfg.Config, "mediaResolution", "media_resolution")
	if !ok {
		return "", nil
	}

	value, _ := raw.(string)
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "low":
		return genai.MediaResolutionLow, nil
	case "medium":
		return genai.MediaResolutionMedium, nil
	case "high":
		return genai.MediaResolutionHigh, nil
	default:
		return "", fmt.Errorf(
			"%w: provider %q: mediaResolution must be low, medium or high",
			ErrInvalidConfig, cfg.Name,
		)
	}
}
