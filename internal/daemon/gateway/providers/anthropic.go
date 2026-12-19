package providers

import (
	"context"

	"github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/masterkeysrd/loom/llm"
	loomanthropic "github.com/masterkeysrd/loom/providers/anthropic"

	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func openAnthropic(ctx context.Context, cfg Spec) (*Instance, error) {
	inst := &Instance{}

	httpClient, token := inst.httpClient(cfg, []string{"X-Api-Key", "Authorization"})
	if inst.AuthErr != nil {
		return inst, nil
	}
	var opts []anthropicopt.RequestOption
	opts = append(opts, anthropicopt.WithHTTPClient(httpClient))
	// Anthropic's SDK blocks any request that carries no credential of its own,
	// so a placeholder stands in when the upstream needs none (auth.type "none").
	anthropicKey := token
	if anthropicKey == "" && cfg.Auth.Scheme() == auth.TypeNone {
		anthropicKey = auth.PlaceholderSDKCredential
	}

	if anthropicKey != "" {
		opts = append(opts, anthropicopt.WithAPIKey(anthropicKey))
	}

	if cfg.Endpoint != "" {
		opts = append(opts, anthropicopt.WithBaseURL(cfg.Endpoint))
	}
	client := anthropic.NewClient(opts...)
	inst.LLM = loomanthropic.New(&client, loomanthropic.WithPromptCaching(loomanthropic.PromptCaching{Auto: true}))
	inst.LLMMiddlewares = []llm.Middleware{titleCacheOverride(loomanthropic.PromptCaching{})}

	return inst, nil
}
