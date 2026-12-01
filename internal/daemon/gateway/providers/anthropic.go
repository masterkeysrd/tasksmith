package providers

import (
	"context"
	"maps"

	"github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/masterkeysrd/loom/llm"
	loomanthropic "github.com/masterkeysrd/loom/providers/anthropic"

	tsapi "github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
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
	anthropicProv := loomanthropic.NewProvider(&client)
	inst.LLM = anthropicProv
	inst.LLMMiddlewares = []llm.Middleware{anthropicCachingMiddleware()}

	return inst, nil
}

// anthropicCachingMiddleware attaches Anthropic's automatic prompt-caching
// extension to every session turn so the API places its cache breakpoint on
// the last cacheable block of the request. Anthropic only caches explicitly
// marked prefixes, so without this extension multi-turn sessions re-bill the
// entire prompt on every call. Title-generation calls are skipped because
// their one-shot prompts can never produce a cache hit worth the write cost.
func anthropicCachingMiddleware() llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if req != nil {
				skip := false
				if sc, ok := scope.From(ctx); ok && sc.Purpose == tsapi.PurposeTitle {
					skip = true
				}

				if !skip {
					if _, exists := req.Extensions[loomanthropic.PromptCaching{}.ExtensionID()]; !exists {
						reqCopy := *req
						reqCopy.Extensions = make(map[string]llm.Extension, len(req.Extensions)+1)
						maps.Copy(reqCopy.Extensions, req.Extensions)
						reqCopy.Extensions[loomanthropic.PromptCaching{}.ExtensionID()] = loomanthropic.PromptCaching{
							Auto: true,
						}
						req = &reqCopy
					}
				}
			}

			return next(ctx, req)
		}
	}
}
