package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	loomanthropic "github.com/masterkeysrd/loom/providers/anthropic"
	loomantigravity "github.com/masterkeysrd/loom/providers/antigravity"
	loomgenai "github.com/masterkeysrd/loom/providers/genai"
	loomollama "github.com/masterkeysrd/loom/providers/ollama"
	loomopenai "github.com/masterkeysrd/loom/providers/openai"
	loomtypesafe "github.com/masterkeysrd/loom/providers/typesafe"
	"github.com/ollama/ollama/api"
	"github.com/openai/openai-go/v3"
	openaiopt "github.com/openai/openai-go/v3/option"
	"google.golang.org/genai"

	tsapi "github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/netutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
)

type providerInstance struct {
	cfg                 ProviderConfig
	cleanup             func()
	llmProv             llm.Provider
	decisionProv        decision.Provider
	embeddingProv       embedding.Provider
	profileDiscovery    *profileDiscovery
	authErr             error
	warning             string
	credRevision        string
	openaiResponsesOpts *loomopenai.ResponsesOptions
}

func (inst *providerInstance) isOAuth() bool {
	return (inst.cfg.Auth != nil && inst.cfg.Auth.Scheme() == auth.TypeOAuth2) || auth.HasOAuth(inst.cfg.Type)
}

func (inst *providerInstance) clients() [3]any {
	return [3]any{inst.llmProv, inst.decisionProv, inst.embeddingProv}
}

func (inst *providerInstance) failConfig(err error) (*providerInstance, error) {
	if !errors.Is(err, ErrInvalidConfig) {
		err = fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	inst.authErr = err
	inst.warning = fmt.Sprintf("provider %q disabled: %v", inst.cfg.Name, err)

	return inst, nil
}

func (inst *providerInstance) initBrowserCompletion(client interface {
	llm.Provider
	llm.ModelLister
}, err error) (*providerInstance, error) {
	if err == nil && inst.credRevision != auth.CredentialRevision(inst.cfg.Type, inst.cfg.Name) {
		err = fmt.Errorf("%w: registration changed while initializing %q", ErrMissingCredential, inst.cfg.Name)
	}

	if errors.Is(err, ErrInvalidConfig) {
		return inst.failConfig(err)
	}

	if err != nil {
		inst.authErr = err
		inst.warning = err.Error()

		return inst, nil
	}
	inst.llmProv = client
	inst.profileDiscovery = &profileDiscovery{lister: client}

	return inst, nil
}

func initProvider(ctx context.Context, cfg ProviderConfig, env map[string]string) (*providerInstance, error) {
	inst := &providerInstance{cfg: cfg}

	if inst.isOAuth() {
		inst.credRevision = auth.CredentialRevision(cfg.Type, cfg.Name)
	}

	pType := strings.TrimSpace(cfg.Type)
	if pType == "" {
		return inst.failConfig(fmt.Errorf("%w: provider %q is missing a type", ErrInvalidConfig, cfg.Name))
	}

	if cfg.Auth != nil {
		switch cfg.Auth.Scheme() {
		case auth.TypeBearer, auth.TypeAPIKey, auth.TypeBasic, auth.TypeNone, auth.TypeOAuth2:
		default:
			return inst.failConfig(
				fmt.Errorf(
					"%w: provider %q has unknown auth type %q (expected bearer, api-key, basic, none, or oauth2)",
					ErrInvalidConfig,
					cfg.Name,
					cfg.Auth.Type,
				),
			)
		}
	}

	overrides := cfg.Endpoint != "" || len(cfg.Headers) != 0 || len(cfg.Config) != 0

	switch pType {
	case providers.ClaudeCodeName:
		return inst.initBrowserCompletion(providers.NewClaudeCode(cfg.Name, cfg.Auth, overrides))
	case providers.GitHubCopilotName:
		return inst.initBrowserCompletion(providers.NewCopilot(cfg.Name, cfg.Auth, overrides))
	case providers.CodexName:
		client, err := providers.NewCodex(cfg.Name, cfg.Auth, overrides)
		if client != nil {
			inst.cleanup = func() { _ = client.Close() }
		}

		return inst.initBrowserCompletion(client, err)
	case "ollama":
		endpoint := cfg.Endpoint
		if endpoint == "" {
			endpoint = "http://127.0.0.1:11434"
		}

		if _, err := url.Parse(endpoint); err != nil {
			return inst.failConfig(fmt.Errorf("%w: invalid ollama endpoint %q: %w", ErrInvalidConfig, endpoint, err))
		}
	case "openai":
		_, respOpts, err := parseOpenAIConfig(cfg.Name, cfg.Config)
		if err != nil {
			return inst.failConfig(err)
		}
		inst.openaiResponsesOpts = respOpts
	case "antigravity":
		if _, err := parseAntigravityConfig(cfg.Name, cfg.Config, cfg.Headers); err != nil {
			return inst.failConfig(err)
		}
	case "anthropic", "typesafe", "genai", "google-genai", "gemini":
		// valid provider types
	default:
		return inst.failConfig(fmt.Errorf("%w: unknown provider type %q", ErrInvalidConfig, cfg.Type))
	}

	token, err := auth.ResolveCredential(cfg.Auth, env)
	if err != nil {
		if errors.Is(err, ErrMissingCredential) {
			if cfg.Auth != nil && cfg.Auth.Token != nil && cfg.Auth.Token.Env != "" {
				inst.authErr = fmt.Errorf(
					"%w: provider %q requires environment variable %q",
					ErrMissingCredential,
					cfg.Name,
					cfg.Auth.Token.Env,
				)
				inst.warning = fmt.Sprintf(
					"provider %q: missing required environment variable %q",
					cfg.Name,
					cfg.Auth.Token.Env,
				)
			} else {
				inst.authErr = fmt.Errorf("provider %q auth error: %w", cfg.Name, err)
				inst.warning = inst.authErr.Error()
			}

			return inst, nil
		}
		inst.authErr = fmt.Errorf("provider %q auth error: %w", cfg.Name, err)
		inst.warning = inst.authErr.Error()

		return inst, nil
	}

	if token != "" {
		inst.credRevision = auth.SecretRevision(token)
	}

	base := http.DefaultTransport
	if t, ok := base.(*http.Transport); ok {
		cloned := t.Clone()
		inst.cleanup = cloned.CloseIdleConnections
		base = cloned
	}
	transport := auth.BuildHTTPTransport(base, cfg.Auth, token, cfg.Headers, pType)
	httpClient := &http.Client{Transport: transport, CheckRedirect: netutils.CheckSameOriginRedirect}

	switch pType {
	case "ollama":
		endpoint := cfg.Endpoint
		if endpoint == "" {
			endpoint = "http://127.0.0.1:11434"
		}

		u, err := url.Parse(endpoint)
		if err != nil {
			return inst.failConfig(fmt.Errorf("%w: invalid ollama endpoint %q: %w", ErrInvalidConfig, endpoint, err))
		}
		client := api.NewClient(u, httpClient)
		ollamaProv := (&loomollama.Provider{}).NewProvider(client, u)
		inst.llmProv = ollamaProv
		inst.decisionProv = ollamaProv
		inst.embeddingProv = ollamaProv

	case "openai":
		openaiOpts, _, _ := parseOpenAIConfig(cfg.Name, cfg.Config)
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
		inst.llmProv = openaiProv
		inst.decisionProv = openaiProv
		inst.embeddingProv = openaiProv

	case "anthropic":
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
		inst.llmProv = anthropicProv

	case "typesafe":
		var opts []loomtypesafe.Option
		if token != "" {
			opts = append(opts, loomtypesafe.WithAPIKey(token))
		}

		if cfg.Endpoint != "" {
			opts = append(opts, loomtypesafe.WithBaseURL(cfg.Endpoint))
		}
		opts = append(opts, loomtypesafe.WithHTTPClient(httpClient))

		typesafeProv, err := loomtypesafe.NewProvider(opts...)
		if err != nil {
			inst.authErr = fmt.Errorf("gateway: typesafe provider error: %w", err)
			inst.warning = inst.authErr.Error()

			return inst, nil
		}
		inst.decisionProv = typesafeProv

	case "genai", "google-genai", "gemini":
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
			inst.authErr = fmt.Errorf("%w: provider %q requires an API key", ErrMissingCredential, cfg.Name)
			inst.warning = inst.authErr.Error()

			return inst, nil
		}

		if endpoint, apiVersion := splitGenAIEndpoint(cfg.Endpoint); endpoint != "" {
			clientCfg.HTTPOptions.BaseURL = endpoint
			clientCfg.HTTPOptions.APIVersion = apiVersion
		}

		genaiProv, err := loomgenai.NewProvider(ctx, clientCfg)
		if err != nil {
			inst.authErr = fmt.Errorf("gateway: genai provider error: %w", err)
			inst.warning = inst.authErr.Error()

			return inst, nil
		}
		inst.llmProv = genaiProv
		inst.embeddingProv = genaiProv

	case "antigravity":
		ts, hasCredentials, err := auth.ProviderTokenSource(ctx, cfg.Name, pType, token)
		if err != nil {
			inst.authErr = err
			inst.warning = err.Error()

			return inst, nil
		}

		if bound, ok := ts.(interface{ CredentialRevision() string }); ok {
			inst.credRevision = bound.CredentialRevision()
		}

		if !hasCredentials {
			if cfg.Auth != nil && cfg.Auth.Token != nil && cfg.Auth.Token.Env != "" {
				inst.authErr = fmt.Errorf(
					"%w: provider %q requires OAuth login (or %s)",
					ErrMissingCredential,
					cfg.Name,
					cfg.Auth.Token.Env,
				)
			} else {
				inst.authErr = fmt.Errorf("%w: provider %q requires OAuth login", ErrMissingCredential, cfg.Name)
			}
			inst.warning = fmt.Sprintf(
				"provider %q: authentication required (run /login %s to sign in)",
				cfg.Name,
				cfg.Name,
			)
		}

		agCfg, err := parseAntigravityConfig(cfg.Name, cfg.Config, cfg.Headers)
		if err != nil {
			return inst.failConfig(err)
		}

		if rts, ok := ts.(auth.RefreshableTokenSource); ok && !hasCustomAuthOverride(cfg) {
			httpClient.Transport = auth.NewRefreshOnUnauthorizedTransport(httpClient.Transport, rts.ForceRefresh)
		}
		agCfg.TokenSource = ts
		agCfg.BaseURL = cfg.Endpoint
		agCfg.HTTPClient = httpClient

		antigravityProv, err := loomantigravity.NewProvider(agCfg)
		if err != nil {
			inst.authErr = fmt.Errorf("gateway: antigravity provider error: %w", err)
			inst.warning = inst.authErr.Error()

			return inst, nil
		}
		inst.llmProv = antigravityProv

	default:
		return inst.failConfig(fmt.Errorf("%w: unknown provider type %q", ErrInvalidConfig, cfg.Type))
	}

	return inst, nil
}

func hasCustomAuthOverride(cfg ProviderConfig) bool {
	if cfg.Auth != nil && strings.TrimSpace(cfg.Auth.Header) != "" {
		return true
	}

	for k := range cfg.Headers {
		if http.CanonicalHeaderKey(strings.TrimSpace(k)) == "Authorization" {
			return true
		}
	}

	return false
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

func parseAntigravityConfig(
	provName string,
	raw map[string]any,
	headers map[string]string,
) (*loomantigravity.Config, error) {
	out := &loomantigravity.Config{}

	if v, ok := getMapValue(raw, "projectId", "project_id"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity projectId %v (must be a string)",
				provName,
				v,
			)
		}
		out.ProjectID = strings.TrimSpace(s)
	}

	if v, ok := getMapValue(raw, "companionProject", "companion_project"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity companionProject %v (must be a string)",
				provName,
				v,
			)
		}
		out.CompanionProject = strings.TrimSpace(s)
	}

	// Sync a custom User-Agent HTTP header into RequestEnvelope.UserAgent unless
	// config.userAgent explicitly overrides it.
	for k, v := range headers {
		if http.CanonicalHeaderKey(strings.TrimSpace(k)) == "User-Agent" && strings.TrimSpace(v) != "" {
			out.UserAgent = strings.TrimSpace(v)
		}
	}

	if v, ok := getMapValue(raw, "userAgent", "user_agent"); ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity userAgent %v (must be a string)",
				provName,
				v,
			)
		}
		out.UserAgent = strings.TrimSpace(s)
	}

	if v, ok := getMapValue(raw, "aliases", "aliases"); ok {
		switch m := v.(type) {
		case map[string]string:
			out.Aliases = make(map[string]string, len(m))
			for k, target := range m {
				key, val := strings.TrimSpace(k), strings.TrimSpace(target)
				if key != "" && val != "" {
					out.Aliases[key] = val
				}
			}
		case map[string]any:
			out.Aliases = make(map[string]string, len(m))
			for k, rawTarget := range m {
				target, ok := rawTarget.(string)
				if !ok {
					return nil, fmt.Errorf(
						"gateway: provider %q: invalid antigravity alias %q target %v (must be a string)",
						provName,
						k,
						rawTarget,
					)
				}

				key, val := strings.TrimSpace(k), strings.TrimSpace(target)
				if key != "" && val != "" {
					out.Aliases[key] = val
				}
			}
		default:
			return nil, fmt.Errorf(
				"gateway: provider %q: invalid antigravity aliases %v (must be a map of strings)",
				provName,
				v,
			)
		}
	}

	return out, nil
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

func getMapValue(m map[string]any, camel, snake string) (any, bool) {
	if m == nil {
		return nil, false
	}

	if v, ok := m[camel]; ok {
		return v, true
	}

	if v, ok := m[snake]; ok {
		return v, true
	}

	return nil, false
}

func openAIResponsesOptionsMiddleware(defaults *loomopenai.ResponsesOptions) llm.Middleware {
	if defaults == nil {
		return nil
	}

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

func antigravitySessionMiddleware() llm.Middleware {
	return func(next llm.Streamer) llm.Streamer {
		return func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if req != nil {
				sc, ok := scope.From(ctx)
				if ok && sc.Purpose != tsapi.PurposeTitle && (sc.SessionID != "" || sc.TurnID != "") {
					extensions := make(map[string]llm.Extension, len(req.Extensions)+1)
					maps.Copy(extensions, req.Extensions)

					var sess loomantigravity.Session

					if ext, exists := extensions[loomantigravity.SessionExtensionID]; exists {
						switch v := ext.(type) {
						case loomantigravity.Session:
							sess = v
						case *loomantigravity.Session:
							if v != nil {
								sess = *v
							}
						}
					}

					if sess.ID == "" {
						sess.ID = sc.SessionID
					}

					if sess.UserPromptID == "" {
						sess.UserPromptID = sc.TurnID
					}
					extensions[loomantigravity.SessionExtensionID] = sess

					reqCopy := *req
					reqCopy.Extensions = extensions
					req = &reqCopy
				}
			}

			return next(ctx, req)
		}
	}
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
