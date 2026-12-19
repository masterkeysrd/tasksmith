package providers

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"

	loomopenai "github.com/masterkeysrd/loom/providers/openai"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/openai/openai-go/v4"
	openaiopt "github.com/openai/openai-go/v4/option"
)

type openAINext openaiopt.MiddlewareNext

func (next openAINext) RoundTrip(req *http.Request) (*http.Response, error) {
	return next(req)
}

func openAILoopbackHTTP(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" {
		return false
	}

	host := u.Hostname()

	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func openOpenAI(ctx context.Context, cfg Spec) (*Instance, error) {
	openaiOpts, err := parseOpenAIConfig(cfg.Name, cfg.Config)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	inst := &Instance{}

	sdkHeaders := []string{"Authorization"}

	httpClient, token := inst.httpClient(cfg, sdkHeaders)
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

	if openAILoopbackHTTP(cfg.Endpoint) {
		credentials := cfg.Auth
		headers := maps.Clone(cfg.Headers)
		applyHeaders := func(req *http.Request, next openaiopt.MiddlewareNext) (*http.Response, error) {
			transport := auth.BuildHTTPTransport(openAINext(next), credentials, token, headers, sdkHeaders)

			return transport.RoundTrip(req)
		}

		opts = append(opts, openaiopt.WithUnsafeAllowHTTP(), openaiopt.WithMiddleware(applyHeaders))
	}

	client := openai.NewClient(opts...)
	openaiProv := loomopenai.New(&client, openaiOpts...)
	inst.LLM = openaiProv
	inst.Decision = openaiProv
	inst.Embedding = openaiProv

	return inst, nil
}

func parseOpenAIConfig(provName string, raw map[string]any) ([]loomopenai.Option, error) {
	var loomOpts []loomopenai.Option

	var apiModeVal string

	if v, ok := getMapValue(raw, "apiMode", "api_mode"); ok {
		if s, ok := v.(string); ok {
			apiModeVal = strings.TrimSpace(s)
		} else {
			return nil, fmt.Errorf(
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
		return nil, fmt.Errorf(
			"gateway: provider %q: invalid openai apiMode %q (must be \"responses\" or \"chat_completions\")",
			provName,
			apiModeVal,
		)
	}

	if apiModeVal == "" {
		if v, ok := getMapValue(raw, "responsesAPI", "responses_api"); ok {
			if b, ok := v.(bool); ok {
				mode := loomopenai.APIModeChatCompletions

				if b {
					mode = loomopenai.APIModeResponses
				}

				loomOpts = append(loomOpts, loomopenai.WithAPIMode(mode))
			}
		}
	}

	storeVal := false

	if v, ok := getMapValue(raw, "store", "store"); ok {
		if b, ok := v.(bool); ok {
			storeVal = b
		}
	}

	respOpts := loomopenai.ResponsesOptions{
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

	return append(loomOpts, loomopenai.WithResponsesOptions(respOpts)), nil
}
