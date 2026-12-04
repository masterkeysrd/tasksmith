package providers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"

	"github.com/masterkeysrd/loom/embedding"
	"github.com/masterkeysrd/loom/llm"
	loomanthropic "github.com/masterkeysrd/loom/providers/anthropic"
	loomopenai "github.com/masterkeysrd/loom/providers/openai"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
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

func capture(t *testing.T, ctx context.Context, inst *providers.Instance) *llm.Request {
	t.Helper()

	return captureRequest(t, ctx, inst, &llm.Request{})
}

func captureRequest(t *testing.T, ctx context.Context, inst *providers.Instance, input *llm.Request) *llm.Request {
	t.Helper()

	var captured *llm.Request

	called := false

	var next llm.Streamer = func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
		called = true
		captured = req

		return nil, nil
	}

	for _, mw := range slices.Backward(inst.LLMMiddlewares) {
		next = mw(next)
	}

	if _, err := next(ctx, input); err != nil {
		t.Fatal(err)
	}

	if !called {
		t.Fatal("middleware did not forward the request")
	}

	return captured
}

func TestOpenAIResponsesOptions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config map[string]any
		want   loomopenai.ResponsesOptions
	}{
		{name: "defaults", want: loomopenai.ResponsesOptions{Store: new(false)}},
		{
			name: "camel",
			config: map[string]any{
				"apiMode":               "responses",
				"store":                 true,
				"usePreviousResponseID": true,
				"webSearch":             true,
				"codeInterpreter":       true,
				"fileSearch":            map[string]any{"vectorStoreIDs": []any{"vs_1", "vs_2"}, "maxNumResults": 20},
			},
			want: loomopenai.ResponsesOptions{
				Store:                 new(true),
				UsePreviousResponseID: true,
				WebSearch:             true,
				CodeInterpreter:       true,
				FileSearch: &loomopenai.FileSearchConfig{
					VectorStoreIDs: []string{"vs_1", "vs_2"},
					MaxNumResults:  20,
				},
			},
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
			want: loomopenai.ResponsesOptions{
				Store:                 new(false),
				UsePreviousResponseID: true,
				WebSearch:             true,
				CodeInterpreter:       true,
				FileSearch: &loomopenai.FileSearchConfig{
					VectorStoreIDs: []string{"vs_snake"},
					MaxNumResults:  5,
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := initialized(t, providers.Spec{Type: "openai", Config: tc.config})

			req := capture(t, t.Context(), inst)
			if got := req.Extensions[loomopenai.ResponsesExtensionID]; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("request options = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestAnthropicCaching(t *testing.T) {
	inst := initialized(t, providers.Spec{Type: "anthropic"})
	key := loomanthropic.PromptCaching{}.ExtensionID()

	got := capture(t, t.Context(), inst).Extensions[key]
	if got != (loomanthropic.PromptCaching{Auto: true}) {
		t.Fatalf("cache options = %#v", got)
	}

	ctx := scope.With(t.Context(), scope.Scope{Purpose: api.PurposeTitle})
	if _, ok := capture(t, ctx, inst).Extensions[key]; ok {
		t.Fatal("unexpected title cache options")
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
