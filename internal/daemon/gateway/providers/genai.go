package providers

import (
	"context"
	"fmt"
	"strings"

	loomgenai "github.com/masterkeysrd/loom/providers/genai"
	"google.golang.org/genai"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func openGenAI(ctx context.Context, cfg Spec) (*Instance, error) {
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

	if endpoint, apiVersion := splitGenAIEndpoint(cfg.Endpoint); endpoint != "" {
		clientCfg.HTTPOptions.BaseURL = endpoint
		clientCfg.HTTPOptions.APIVersion = apiVersion
	}

	genaiProv, err := loomgenai.NewProvider(ctx, clientCfg)
	if err != nil {
		inst.AuthErr = fmt.Errorf("gateway: genai provider error: %w", err)
		inst.Warning = inst.AuthErr.Error()

		return inst, nil
	}
	inst.LLM = genaiProv
	inst.Embedding = genaiProv
	inst.Decision = genaiProv

	return inst, nil
}

// genaiAPIVersions are the Google Generative Language API version segments that
// may already be part of a configured endpoint.
var genaiAPIVersions = []string{"v1alpha", "v1beta", "v1"}

// splitGenAIEndpoint separates a trailing API version segment from a configured
// Google GenAI endpoint. The SDK appends its own version segment to the base URL,
// so an endpoint authored as "https://proxy.example.com/v1beta" must become base
// "https://proxy.example.com" plus version "v1beta" instead of requesting
// "/v1beta/v1beta/models/...". An endpoint without a version segment keeps an
// empty version, letting the SDK apply its default.
func splitGenAIEndpoint(endpoint string) (baseURL, apiVersion string) {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if trimmed == "" {
		return "", ""
	}

	for _, version := range genaiAPIVersions {
		if before, ok := strings.CutSuffix(trimmed, "/"+version); ok {
			return before, version
		}
	}

	return trimmed, ""
}
