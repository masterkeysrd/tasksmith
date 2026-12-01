package providers

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/masterkeysrd/loom/llm"
	loomopenai "github.com/masterkeysrd/loom/providers/openai"
	"github.com/openai/openai-go/v3"
	openaiopt "github.com/openai/openai-go/v3/option"
)

func openAIStrictResponseSchemaMiddleware() llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if req == nil || req.ResponseSchema == nil {
				return next(ctx, req)
			}
			cloned := *req
			cloned.ResponseSchema = req.ResponseSchema.CloneSchemas()
			normalizeStrictResponseSchema(cloned.ResponseSchema)

			return next(ctx, &cloned)
		}
	}
}

func normalizeStrictResponseSchema(s *jsonschema.Schema) {
	if s == nil {
		return
	}

	for _, schemas := range []map[string]*jsonschema.Schema{
		s.Properties, s.PatternProperties, s.Defs, s.Definitions, s.DependencySchemas, s.DependentSchemas,
	} {
		for _, child := range schemas {
			normalizeStrictResponseSchema(child)
		}
	}

	for _, schemas := range [][]*jsonschema.Schema{
		s.ItemsArray, s.PrefixItems, s.AllOf, s.AnyOf, s.OneOf,
	} {
		for _, child := range schemas {
			normalizeStrictResponseSchema(child)
		}
	}

	for _, child := range []*jsonschema.Schema{
		s.AdditionalProperties, s.PropertyNames, s.UnevaluatedProperties,
		s.Items, s.AdditionalItems, s.Contains, s.UnevaluatedItems,
		s.Not, s.If, s.Then, s.Else, s.ContentSchema,
	} {
		normalizeStrictResponseSchema(child)
	}

	if s.AdditionalProperties == nil &&
		(s.Type == "object" || slices.Contains(s.Types, "object") || len(s.Properties) > 0) {
		s.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
		if s.Properties == nil {
			s.Properties = map[string]*jsonschema.Schema{}
		}
	}
}

func openOpenAI(ctx context.Context, cfg Spec) (*Instance, error) {
	openaiOpts, defaults, err := parseOpenAIConfig(cfg.Name, cfg.Config)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	inst := &Instance{}

	httpClient, token := inst.httpClient(cfg, []string{"Authorization"})
	if inst.AuthErr != nil {
		return inst, nil
	}
	var opts []openaiopt.RequestOption

	opts = append(opts, openaiopt.WithHTTPClient(httpClient))
	if token != "" {
		opts = append(opts, openaiopt.WithAPIKey(token))
	}

	if cfg.Endpoint != "" {
		opts = append(opts, openaiopt.WithBaseURL(cfg.Endpoint))
	}
	client := openai.NewClient(opts...)
	openaiProv := loomopenai.NewProvider(&client, openaiOpts...)
	inst.LLM = openaiProv
	inst.Decision = openaiProv
	inst.Embedding = openaiProv
	inst.LLMMiddlewares = []llm.Middleware{
		openAIResponsesOptionsMiddleware(defaults),
		openAIStrictResponseSchemaMiddleware(),
	}

	return inst, nil
}

func parseOpenAIConfig(provName string, raw map[string]any) ([]loomopenai.Option, *loomopenai.ResponsesOptions, error) {
	var loomOpts []loomopenai.Option

	var apiModeVal string

	if v, ok := getMapValue(raw, "apiMode", "api_mode"); ok {
		if s, ok := v.(string); ok {
			apiModeVal = strings.TrimSpace(s)
		} else {
			return nil, nil, fmt.Errorf(
				"gateway: provider %q: invalid openai apiMode %v (must be \"responses\" or \"chat_completions\")",
				provName,
				v,
			)
		}
	}

	switch apiModeVal {
	case "":
		// auto-detect per model
	case "responses":
		loomOpts = append(loomOpts, loomopenai.WithAPIMode(loomopenai.APIModeResponses))
	case "chat_completions":
		loomOpts = append(loomOpts, loomopenai.WithAPIMode(loomopenai.APIModeChatCompletions))
	default:
		return nil, nil, fmt.Errorf(
			"gateway: provider %q: invalid openai apiMode %q (must be \"responses\" or \"chat_completions\")",
			provName,
			apiModeVal,
		)
	}

	if apiModeVal == "" {
		if v, ok := getMapValue(raw, "responsesAPI", "responses_api"); ok {
			if b, ok := v.(bool); ok {
				loomOpts = append(loomOpts, loomopenai.WithResponsesAPI(b))
			}
		}
	}

	storeVal := false

	if v, ok := getMapValue(raw, "store", "store"); ok {
		if b, ok := v.(bool); ok {
			storeVal = b
		}
	}

	respOpts := &loomopenai.ResponsesOptions{
		Store: &storeVal,
	}

	if v, ok := getMapValue(raw, "usePreviousResponseID", "use_previous_response_id"); ok {
		if b, ok := v.(bool); ok {
			respOpts.UsePreviousResponseID = b
		}
	}

	if v, ok := getMapValue(raw, "webSearch", "web_search"); ok {
		if b, ok := v.(bool); ok {
			respOpts.WebSearch = b
		}
	}

	if v, ok := getMapValue(raw, "codeInterpreter", "code_interpreter"); ok {
		if b, ok := v.(bool); ok {
			respOpts.CodeInterpreter = b
		}
	}

	if v, ok := getMapValue(raw, "fileSearch", "file_search"); ok {
		if fsMap, ok := v.(map[string]any); ok {
			fsc := &loomopenai.FileSearchConfig{}

			if vsIDs, ok := getMapValue(fsMap, "vectorStoreIDs", "vector_store_ids"); ok {
				switch val := vsIDs.(type) {
				case []string:
					fsc.VectorStoreIDs = val
				case []any:
					for _, item := range val {
						if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
							fsc.VectorStoreIDs = append(fsc.VectorStoreIDs, strings.TrimSpace(s))
						}
					}
				}
			}

			if maxResults, ok := getMapValue(fsMap, "maxNumResults", "max_num_results"); ok {
				switch n := maxResults.(type) {
				case int:
					fsc.MaxNumResults = int64(n)
				case int64:
					fsc.MaxNumResults = n
				case float64:
					fsc.MaxNumResults = int64(n)
				}
			}
			respOpts.FileSearch = fsc
		}
	}

	return loomOpts, respOpts, nil
}

func openAIResponsesOptionsMiddleware(defaults *loomopenai.ResponsesOptions) llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if req != nil {
				extensions := make(map[string]llm.Extension, len(req.Extensions)+1)
				maps.Copy(extensions, req.Extensions)

				if ext, ok := extensions[loomopenai.ResponsesExtensionID]; ok {
					var opts loomopenai.ResponsesOptions
					switch v := ext.(type) {
					case loomopenai.ResponsesOptions:
						opts = v
					case *loomopenai.ResponsesOptions:
						if v != nil {
							opts = *v
						}
					}

					if opts.Store == nil && defaults.Store != nil {
						opts.Store = defaults.Store
					}

					if !opts.UsePreviousResponseID && defaults.UsePreviousResponseID {
						opts.UsePreviousResponseID = defaults.UsePreviousResponseID
					}

					if !opts.WebSearch && defaults.WebSearch {
						opts.WebSearch = defaults.WebSearch
					}

					if !opts.CodeInterpreter && defaults.CodeInterpreter {
						opts.CodeInterpreter = defaults.CodeInterpreter
					}

					if opts.FileSearch == nil && defaults.FileSearch != nil {
						opts.FileSearch = defaults.FileSearch
					}
					extensions[loomopenai.ResponsesExtensionID] = opts
				} else {
					var opts = *defaults
					extensions[loomopenai.ResponsesExtensionID] = opts
				}

				reqCopy := *req
				reqCopy.Extensions = extensions
				req = &reqCopy
			}

			return next(ctx, req)
		}
	}
}
