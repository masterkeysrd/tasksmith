package providers_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	loomantigravity "github.com/masterkeysrd/loom/providers/antigravity"
	loomgenai "github.com/masterkeysrd/loom/providers/genai"
	loomopenai "github.com/masterkeysrd/loom/providers/openai"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"google.golang.org/genai"
)

func TestValidateSpec(t *testing.T) {
	for _, kind := range []string{providers.CodexName, providers.ClaudeCodeName, providers.GitHubCopilotName} {
		spec := providers.Spec{
			Name: kind,
			Type: kind,
			Auth: &auth.Config{Type: auth.TypeOAuth2},
		}
		if err := providers.ValidateSpec(spec); err != nil {
			t.Fatal(err)
		}

		for name, override := range map[string]func(*providers.Spec){
			"alias":      func(s *providers.Spec) { s.Name = "alias" },
			"type":       func(s *providers.Spec) { s.Type = "openai" },
			"scheme":     func(s *providers.Spec) { s.Auth = nil },
			"endpoint":   func(s *providers.Spec) { s.Endpoint = "override" },
			"header":     func(s *providers.Spec) { s.Headers = map[string]string{"custom": "header"} },
			"config":     func(s *providers.Spec) { s.Config = map[string]any{"custom": true} },
			"credential": func(s *providers.Spec) { s.Auth.Token = &auth.CredentialSource{Env: "TOKEN"} },
		} {
			s := spec
			cfg := *spec.Auth
			s.Auth = &cfg
			override(&s)

			if err := providers.ValidateSpec(s); !errors.Is(err, providers.ErrInvalidConfig) {
				t.Errorf("%s %s override: got %v", kind, name, err)
			}
		}
	}
}

func initialized(t *testing.T, spec providers.Spec) *providers.Instance {
	t.Helper()

	spec.Manager = providers.NewAuthManager(auth.ManagerConfig{})

	inst, err := providers.Open(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}

	if inst.Cleanup != nil {
		t.Cleanup(inst.Cleanup)
	}

	if inst.AuthErr != nil {
		t.Fatal(inst.AuthErr)
	}

	return inst
}

func wireRequest(t *testing.T, ctx context.Context, spec providers.Spec, req *llm.Request) map[string]any {
	t.Helper()

	requests := make(chan map[string]any, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ":fetchAvailableModels") {
			_, _ = w.Write([]byte(`{"models":{}}`))
			return
		}

		var body map[string]any

		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}

		select {
		case requests <- body:
		default:
			t.Errorf("unexpected additional request to %s", r.URL.Path)
		}

		http.Error(w, "request captured", http.StatusBadRequest)
	}))
	defer srv.Close()

	spec.Endpoint = srv.URL
	inst := initialized(t, spec)
	next := inst.LLM.Stream

	for _, mw := range slices.Backward(inst.LLMMiddlewares) {
		next = mw(next)
	}

	stream, err := next(ctx, req)
	if err == nil {
		for _, streamErr := range stream {
			if streamErr != nil {
				err = streamErr
				break
			}
		}
	}

	select {
	case body := <-requests:
		return body
	default:
		t.Fatalf("no %s request received: %v", spec.Type, err)
		return nil
	}
}

func TestOpenAIResponsesOptions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]any
		store  bool
		stores []any
	}{
		{name: "defaults"},
		{
			name: "camel",
			config: map[string]any{
				"apiMode":               "responses",
				"store":                 true,
				"usePreviousResponseID": true,
				"webSearch":             true,
				"codeInterpreter":       true,
				"fileSearch": map[string]any{
					"vectorStoreIDs": []any{"vs_1", "vs_2"},
					"maxNumResults":  20,
				},
			},
			store:  true,
			stores: []any{"vs_1", "vs_2"},
		},
		{
			name: "snake",
			config: map[string]any{
				"api_mode":                 "chat_completions",
				"store":                    false,
				"use_previous_response_id": true,
				"web_search":               true,
				"code_interpreter":         true,
				"file_search": map[string]any{
					"vector_store_ids": []string{"vs_snake"},
					"max_num_results":  5,
				},
			},
			stores: []any{"vs_snake"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := providers.Spec{Type: "openai", Config: tc.config}
			previous := message.NewAssistantText("previous")
			previous.Metadata = map[string]any{loomopenai.ResponseIDKey: "resp_1"}
			req := &llm.Request{
				Model:    "gpt-5-pro",
				Messages: []message.Message{previous, message.NewUserText("hello")},
			}

			body := wireRequest(t, t.Context(), spec, req)
			if body["store"] != tc.store {
				t.Fatalf("wrong storage policy: %v", body)
			}

			var previousID any
			if tc.store {
				previousID = "resp_1"
			}

			if body["previous_response_id"] != previousID {
				t.Fatalf("unexpected response chain: %v", body)
			}

			tools, _ := body["tools"].([]any)
			byType := make(map[string]map[string]any)

			for _, tool := range tools {
				item := tool.(map[string]any)
				byType[item["type"].(string)] = item
			}

			wantTools := len(tc.stores) > 0
			if (byType["web_search"] != nil) != wantTools ||
				(byType["code_interpreter"] != nil) != wantTools ||
				(wantTools && !reflect.DeepEqual(byType["file_search"]["vector_store_ids"], tc.stores)) ||
				(byType["file_search"] != nil) != wantTools {
				t.Fatalf("unexpected tools: %v", tools)
			}
		})
	}
}

func TestOpenAIStrictResponseSchema(t *testing.T) {
	for _, tc := range []struct {
		name    string
		apiMode string
		extract func(map[string]any) map[string]any
	}{
		{
			name:    "responses",
			apiMode: "responses",
			extract: func(body map[string]any) map[string]any {
				text, _ := body["text"].(map[string]any)
				format, _ := text["format"].(map[string]any)

				return format
			},
		},
		{
			name:    "chat_completions",
			apiMode: "chat_completions",
			extract: func(body map[string]any) map[string]any {
				rf, _ := body["response_format"].(map[string]any)
				js, _ := rf["json_schema"].(map[string]any)

				return js
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"answer": {Type: "string"},
					"nested": {
						Type:       "object",
						Properties: map[string]*jsonschema.Schema{"ok": {Type: "boolean"}},
					},
				},
			}
			spec := providers.Spec{
				Type:   "openai",
				Config: map[string]any{"apiMode": tc.apiMode},
			}
			req := &llm.Request{
				Model:          "gpt-5-mini",
				Messages:       []message.Message{message.NewUserText("hello")},
				ResponseSchema: schema,
			}

			body := wireRequest(t, t.Context(), spec, req)
			format := tc.extract(body)
			gotSchema, _ := format["schema"].(map[string]any)
			props, _ := gotSchema["properties"].(map[string]any)
			nested, _ := props["nested"].(map[string]any)

			if format["strict"] != true ||
				gotSchema["additionalProperties"] != false ||
				nested["additionalProperties"] != false ||
				!reflect.DeepEqual(gotSchema["required"], []any{"answer", "nested"}) ||
				!reflect.DeepEqual(nested["required"], []any{"ok"}) {
				t.Fatalf("unexpected strict schema payload: %#v", format)
			}

			if schema.AdditionalProperties != nil || len(schema.Required) != 0 {
				t.Fatal("input schema was mutated")
			}
		})
	}
}

func TestAnthropicCaching(t *testing.T) {
	spec := providers.Spec{Type: "anthropic", Auth: &auth.Config{Type: auth.TypeNone}}
	req := &llm.Request{
		Model:    "claude-sonnet-4-5",
		Messages: []message.Message{message.NewUserText("hello")},
	}

	ctx := scope.With(t.Context(), scope.Scope{Purpose: api.PurposeTitle})
	if body := wireRequest(t, ctx, spec, req); body["cache_control"] != nil {
		t.Fatalf("unexpected title caching: %v", body)
	}

	body := wireRequest(t, t.Context(), spec, req)
	if !reflect.DeepEqual(body["cache_control"], map[string]any{"type": "ephemeral"}) {
		t.Fatalf("unexpected cache policy: %v", body)
	}
}

func TestGenAIOptions(t *testing.T) {
	for _, tc := range []struct {
		tier  genai.ServiceTier
		input string
		level genai.MediaResolution
	}{
		{genai.ServiceTierFlex, "low", genai.MediaResolutionLow},
		{genai.ServiceTierStandard, "medium", genai.MediaResolutionMedium},
		{genai.ServiceTierPriority, "high", genai.MediaResolutionHigh},
	} {
		spec := providers.Spec{
			Type: "gemini",
			Auth: &auth.Config{Type: auth.TypeNone},
			Config: map[string]any{
				"serviceTier":     string(tc.tier),
				"mediaResolution": tc.input,
			},
		}
		req := &llm.Request{
			Model:    "gemini-3-flash-preview",
			Messages: []message.Message{message.NewUserText("hello")},
		}

		body := wireRequest(t, t.Context(), spec, req)

		config, _ := body["generationConfig"].(map[string]any)
		if body["serviceTier"] != string(tc.tier) || config["mediaResolution"] != string(tc.level) {
			t.Fatalf("unexpected Gemini options: %#v", body)
		}
	}
}

func TestGenAITitleCaching(t *testing.T) {
	spec := providers.Spec{
		Type:   "genai",
		Auth:   &auth.Config{Type: auth.TypeNone},
		Config: map[string]any{"service_tier": "flex"},
	}
	tier := loomgenai.ServiceTier{Tier: genai.ServiceTierPriority}
	req := &llm.Request{
		Model:      "gemini-3-flash-preview",
		Messages:   []message.Message{message.NewUserText("hello")},
		Extensions: map[string]llm.Extension{tier.ExtensionID(): tier},
	}

	ctx := scope.With(t.Context(), scope.Scope{Purpose: api.PurposeTitle})
	body := wireRequest(t, ctx, spec, req)

	cache, _ := body["cacheControl"].(map[string]any)
	if cache["mode"] != string(genai.RequestCacheControlModeOff) || body["serviceTier"] != string(tier.Tier) {
		t.Fatalf("unexpected title options: %v", body)
	}

	normal := wireRequest(t, t.Context(), spec, req)
	if len(req.Extensions) != 1 || normal["cacheControl"] != nil {
		t.Fatalf("title options leaked: %v", normal)
	}
}

func TestAntigravityResolution(t *testing.T) {
	spec := providers.Spec{
		Name: "antigravity",
		Type: "antigravity",
		Auth: &auth.Config{
			Type:  auth.TypeOAuth2,
			Token: &auth.CredentialSource{Env: "AG_TEST_TOKEN"},
		},
		Env: map[string]string{"AG_TEST_TOKEN": "fixture"},
		Config: map[string]any{
			"media_resolution": "medium",
			"companionProject": "test",
		},
	}

	ctx := scope.With(t.Context(), scope.Scope{SessionID: "s1", TurnID: "turn"})
	req := &llm.Request{
		Model:    "gemini-3-flash-preview",
		Messages: []message.Message{message.NewUserText("hello")},
	}

	body := wireRequest(t, ctx, spec, req)
	request, _ := body["request"].(map[string]any)

	config, _ := request["generationConfig"].(map[string]any)
	if config["mediaResolution"] != loomantigravity.MediaResolutionMedium ||
		request["session_id"] != "s1" ||
		body["user_prompt_id"] != "turn" {
		t.Fatalf("unexpected antigravity request: %v", body)
	}

	title := scope.With(t.Context(), scope.Scope{
		Purpose:   api.PurposeTitle,
		SessionID: "s1",
		TurnID:    "turn",
	})
	body = wireRequest(t, title, spec, req)

	request, _ = body["request"].(map[string]any)
	if request["session_id"] == "s1" || body["user_prompt_id"] == "turn" || len(req.Extensions) != 0 {
		t.Fatalf("session leaked into title or original request: %v", body)
	}
}

func TestInvalidGeminiOptions(t *testing.T) {
	for _, spec := range []providers.Spec{
		{Type: "genai", Config: map[string]any{"serviceTier": "fast"}},
		{Type: "gemini", Config: map[string]any{"mediaResolution": 42}},
		{Type: "antigravity", Config: map[string]any{"mediaResolution": "max"}},
	} {
		spec.Manager = providers.NewAuthManager(auth.ManagerConfig{})
		if _, err := providers.Open(t.Context(), spec); !errors.Is(err, providers.ErrInvalidConfig) {
			t.Errorf("%s accepted %#v: %v", spec.Type, spec.Config, err)
		}
	}
}

func TestGenAIDecision(t *testing.T) {
	inst := initialized(t, providers.Spec{
		Type: "google-genai",
		Auth: &auth.Config{Type: auth.TypeNone},
	})
	if inst.Decision == nil {
		t.Fatal("google-genai opened without a decision provider")
	}
}

func TestGenAIImageCompletion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const path = "/v1beta/models/gemini-nano-banana-3:streamGenerateContent"
		if r.URL.Path != path {
			t.Errorf("request path = %q, want %q", r.URL.Path, path)
		}

		w.Header().Set("Content-Type", "text/event-stream")

		_, _ = w.Write([]byte(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Here it is."},` +
			`{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]},"finishReason":"STOP"}]}` + "\n\n"))
	}))
	defer srv.Close()

	inst := initialized(t, providers.Spec{
		Type:     "google-genai",
		Endpoint: srv.URL,
		Auth:     &auth.Config{Type: auth.TypeNone},
	})

	model, err := llm.NewModel(inst.LLM, "gemini-nano-banana-3", nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := model.Invoke(t.Context(), message.MessageList{message.NewUserText("Draw a banana.")})
	if err != nil {
		t.Fatal(err)
	}

	if got := resp.Content.Text(); got != "Here it is." {
		t.Errorf("response text = %q", got)
	}

	for _, block := range resp.Content {
		if img, ok := block.(*message.ImageBlock); ok {
			if img.MIMEType != "image/png" || string(img.Data) != "\x89PNG\r\n\x1a\n" {
				t.Errorf("unexpected returned image: %+v", img)
			}

			return
		}
	}

	t.Fatal("completion did not contain an image block")
}

func TestGenAIRequestPath(t *testing.T) {
	for _, tc := range []struct{ driver, endpoint, prefix string }{
		{"genai", "/v1alpha", "/v1alpha"}, {"google-genai", "/v1beta/", "/v1beta"}, {"gemini", "/v1", "/v1"},
		{"gemini", "", "/v1beta"}, {"gemini", "/relay", "/relay/v1beta"}, {"genai", "/rev1", "/rev1/v1beta"},
	} {
		t.Run(tc.driver+tc.endpoint, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if want := tc.prefix + "/models/text-embedding-004:batchEmbedContents"; r.URL.Path != want {
					t.Errorf("request path = %q, want %q", r.URL.Path, want)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"embeddings":[]}`))
			}))
			defer srv.Close()
			inst := initialized(
				t,
				providers.Spec{
					Type:     tc.driver,
					Endpoint: srv.URL + tc.endpoint,
					Auth:     &auth.Config{Type: auth.TypeNone},
				},
			)

			_, err := inst.Embedding.Embed(
				t.Context(),
				&embedding.Request{Model: "text-embedding-004", Inputs: []embedding.Input{{Text: "hello"}}},
			)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOpenInvalidConfig(t *testing.T) {
	manager := auth.NewManager(auth.ManagerConfig{})

	for _, spec := range []providers.Spec{
		{Manager: manager},
		{Manager: manager, Type: "unknown"},
		{
			Manager: manager,
			Type:    "openai",
			Auth:    &auth.Config{Type: "unknown"},
		},
		{
			Manager:  manager,
			Type:     "ollama",
			Endpoint: "%",
		},
		{Manager: nil, Type: "openai"},
	} {
		if _, err := providers.Open(t.Context(), spec); !errors.Is(err, providers.ErrInvalidConfig) {
			t.Errorf("Open(%+v): %v", spec, err)
		}
	}
}

func TestProbeOllama(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/relay/api/tags" || r.URL.RawQuery != "" {
			t.Errorf("probe URL = %s", r.URL)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	if err := providers.ProbeOllama(t.Context(), srv.URL+"/relay?ignored#fragment"); err != nil {
		t.Fatal(err)
	}

	if err := providers.ProbeOllama(t.Context(), "relative"); err == nil || err.Error() != "invalid Ollama endpoint" {
		t.Fatalf("invalid endpoint: %v", err)
	}

	redirect := httptest.NewServer(
		http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, srv.URL, http.StatusFound) },
		),
	)
	defer redirect.Close()

	if err := providers.ProbeOllama(
		t.Context(),
		redirect.URL,
	); err == nil ||
		err.Error() != "Ollama probe returned 302 Found" {
		t.Fatalf("redirect: %v", err)
	}
}

func TestDefaultAntigravityDriver(t *testing.T) {
	mgr := providers.NewAuthManager(auth.ManagerConfig{})
	if !mgr.HasOAuth("antigravity") {
		t.Fatal("missing Antigravity driver")
	}
}
