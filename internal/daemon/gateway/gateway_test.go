package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	loomantigravity "github.com/masterkeysrd/loom/providers/antigravity"
	"github.com/masterkeysrd/loom/tool"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/warp"
	"github.com/openai/openai-go/v4"
)

func TestConfigFingerprint(t *testing.T) {
	manager := testAuthManager()
	cfg1 := Config{
		Providers: []ProviderConfig{
			{
				Name: "ollama",
				Type: "ollama",
			},
			{
				Name: "anthropic",
				Type: "anthropic",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "X-Api-Key",
					Token:  &auth.CredentialSource{Env: "ANTHROPIC_API_KEY"},
				},
			},
		},
		Env: map[string]string{
			"ANTHROPIC_API_KEY": "sk-ant-12345",
			"UNRELATED_VAR":     "should_not_affect_hash",
		},
	}

	cfg2 := Config{
		Providers: []ProviderConfig{
			{
				Name: "anthropic",
				Type: "anthropic",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "X-Api-Key",
					Token:  &auth.CredentialSource{Env: "ANTHROPIC_API_KEY"},
				},
			},
			{
				Name: "ollama",
				Type: "ollama",
			},
		},
		Env: map[string]string{
			"ANTHROPIC_API_KEY": "sk-ant-12345",
			"SOME_OTHER_VAR":    "different_value",
		},
	}

	fp1 := cfg1.Fingerprint(manager)
	fp2 := cfg2.Fingerprint(manager)

	if fp1 != fp2 {
		t.Fatalf("expected identical fingerprints for equivalent configs, got %q vs %q", fp1, fp2)
	}

	// Modifying relevant auth credential MUST change fingerprint
	cfg3 := cfg1

	cfg3.Env = map[string]string{
		"ANTHROPIC_API_KEY": "sk-ant-ROTATED",
	}
	if cfg3.Fingerprint(manager) == fp1 {
		t.Fatalf("expected fingerprint to change when ANTHROPIC_API_KEY changes")
	}
}

func TestStrictAuthValidation(t *testing.T) {
	manager := testAuthManager()
	ctx := context.Background()

	t.Setenv("ANTHROPIC_API_KEY", "")

	// 1. Missing credentials: New() must succeed lazily, with warning populated
	cfgMissing := Config{
		Providers: []ProviderConfig{
			{
				Name: "anthropic",
				Type: "anthropic",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "X-Api-Key",
					Token:  &auth.CredentialSource{Env: "ANTHROPIC_API_KEY"},
				},
			},
			{
				Name:     "ollama",
				Type:     "ollama",
				Endpoint: "http://127.0.0.1:11434",
			},
		},
		Env: map[string]string{
			"OTHER_KEY": "foo",
		},
	}

	gw, err := New(ctx, cfgMissing)
	if err != nil {
		t.Fatalf("expected New() to succeed lazily with missing provider credentials, got: %v", err)
	}
	defer checkClose(t, gw)

	// Verify ListProviders includes warning on unauthenticated provider
	providers := gw.ListProviders()
	var anthropicInfo, ollamaInfo *ProviderInfo

	for i := range providers {
		if providers[i].Name == "anthropic" {
			anthropicInfo = &providers[i]
		}

		if providers[i].Name == "ollama" {
			ollamaInfo = &providers[i]
		}
	}

	if anthropicInfo == nil || anthropicInfo.Warning == "" {
		t.Fatalf("expected warning on anthropic provider, got info: %+v", anthropicInfo)
	}

	expectedWarning := `provider "anthropic": missing required environment variable "ANTHROPIC_API_KEY"`
	if anthropicInfo.Warning != expectedWarning {
		t.Errorf("anthropic warning = %q, want %q", anthropicInfo.Warning, expectedWarning)
	}

	if ollamaInfo == nil || ollamaInfo.Warning != "" {
		t.Errorf("expected no warning on ollama provider, got: %q", ollamaInfo.Warning)
	}

	// Calling ResolveLLM for unauthenticated provider returns ErrMissingCredential
	_, err = gw.LLM(ctx, models.Model{ID: "anthropic/claude-3-7-sonnet"}, llm.ModelConfig{})
	if !errors.Is(err, ErrMissingCredential) {
		t.Fatalf("expected ErrMissingCredential for ResolveLLM on unauthenticated provider, got %v", err)
	}

	_, err = gw.Decision(ctx, models.Model{ID: "anthropic/claude-3-7-sonnet"}, llm.ModelConfig{})
	if !errors.Is(err, ErrMissingCredential) {
		t.Fatalf("expected ErrMissingCredential for ResolveDecision on unauthenticated provider, got %v", err)
	}

	_, err = gw.Embedding(ctx, models.Model{ID: "anthropic/claude-3-7-sonnet"})
	if !errors.Is(err, ErrMissingCredential) {
		t.Fatalf("expected ErrMissingCredential for ResolveEmbedding on unauthenticated provider, got %v", err)
	}

	// Calling ResolveLLM for healthy provider succeeds!
	healthyLLM, err := gw.LLM(ctx, models.Model{ID: "ollama/llama3.2", ProviderType: "ollama"}, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("expected healthy provider ResolveLLM to succeed, got %v", err)
	}

	if healthyLLM.Name() != "llama3.2" {
		t.Errorf("expected llama3.2, got %q", healthyLLM.Name())
	}

	// 2. Test os.Getenv fallback via t.Setenv
	t.Setenv("ANTHROPIC_API_KEY", "env-fallback-secret")

	gwWithHostEnv, err := New(ctx, Config{
		Providers: []ProviderConfig{
			{
				Name: "anthropic",
				Type: "anthropic",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "X-Api-Key",
					Token:  &auth.CredentialSource{Env: "ANTHROPIC_API_KEY"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("expected New() to succeed with host env fallback, got: %v", err)
	}
	defer checkClose(t, gwWithHostEnv)

	hostProviders := gwWithHostEnv.ListProviders()
	if len(hostProviders) != 1 || hostProviders[0].Warning != "" {
		t.Errorf("expected no warning when credential is provided via os.Getenv, got: %+v", hostProviders)
	}

	// Verify fingerprint includes the host env fallback
	fp := (&Config{
		Providers: []ProviderConfig{
			{
				Name: "anthropic",
				Type: "anthropic",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "X-Api-Key",
					Token:  &auth.CredentialSource{Env: "ANTHROPIC_API_KEY"},
				},
			},
		},
	}).Fingerprint(manager)
	if fp == "" || fp == "nil" {
		t.Fatalf("expected valid fingerprint with os.Getenv fallback, got %q", fp)
	}
}

func TestPoolContentAddressable(t *testing.T) {
	ctx := context.Background()

	pool := NewPool()
	defer checkClose(t, pool)

	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name:     "ollama",
				Type:     "ollama",
				Endpoint: "http://127.0.0.1:11434",
			},
		},
	}

	gw1, err := pool.Acquire(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected acquire error: %v", err)
	}

	gw2, err := pool.Acquire(ctx, cfg)
	if err != nil {
		t.Fatalf("unexpected acquire error: %v", err)
	}

	if gw1 != gw2 {
		t.Fatalf("expected pool to return the exact same Gateway instance for identical configuration")
	}

	// Change configuration -> new gateway
	cfg2 := Config{
		Providers: []ProviderConfig{
			{
				Name:     "ollama",
				Type:     "ollama",
				Endpoint: "http://127.0.0.1:11435",
			},
		},
	}

	gw3, err := pool.Acquire(ctx, cfg2)
	if err != nil {
		t.Fatalf("unexpected acquire error for cfg2: %v", err)
	}

	if gw3 == gw1 {
		t.Fatalf("expected different gateway instance for different config")
	}
}

func TestModelResolution(t *testing.T) {
	ctx := context.Background()

	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name:     "ollama",
				Type:     "ollama",
				Endpoint: "http://127.0.0.1:11434",
			},
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to create gateway: %v", err)
	}
	defer checkClose(t, gw)

	completion := models.Model{ID: "ollama/llama3.2", Capabilities: models.Capabilities{Completion: new(true)}}
	native := models.Model{
		ID:           "ollama/nimble-v3",
		Capabilities: models.Capabilities{Completion: new(false), Decision: new(true)},
		Pricing:      &api.ModelPricing{Input: 2},
	}
	embeddingModel := models.Model{
		ID:           "ollama/nomic-embed-text",
		Capabilities: models.Capabilities{Embedding: new(true)},
		Pricing:      &api.ModelPricing{Input: 3},
	}

	llmModel, err := gw.LLM(ctx, completion, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("failed to resolve LLM: %v", err)
	}

	if llmModel.Name() != "llama3.2" {
		t.Fatalf("expected resolved model name 'llama3.2', got %q", llmModel.Name())
	}

	// 2. Resolve Native Decision
	decModel, err := gw.Decision(ctx, native, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("failed to resolve decision model: %v", err)
	}

	if decModel.Name() != "nimble-v3" || decModel.Profile() == nil || decModel.Profile().Pricing.Input != 2 {
		t.Fatalf("unexpected decision model: %q, %+v", decModel.Name(), decModel.Profile())
	}

	// 3. Resolve Decision on a completion-only model -> Transparent LLM Adapter fallback
	adaptedDecModel, err := gw.Decision(ctx, completion, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("failed to resolve adapted decision model on llama3.2: %v", err)
	}

	if adaptedDecModel.Name() != "llama3.2" {
		t.Fatalf("expected adapted decision model name 'llama3.2', got %q", adaptedDecModel.Name())
	}

	// 4. Resolve Embedding
	embModel, err := gw.Embedding(ctx, embeddingModel)
	if err != nil {
		t.Fatalf("failed to resolve embedding model: %v", err)
	}

	if embModel.Name() != "nomic-embed-text" || embModel.Profile() == nil || embModel.Profile().Pricing.Input != 3 {
		t.Fatalf("unexpected embedding model: %q, %+v", embModel.Name(), embModel.Profile())
	}

	// 5. Embedding resolution on non-embedding model fails
	_, err = gw.Embedding(ctx, completion)
	if err == nil {
		t.Fatalf("expected error when resolving embedding on non-embedding model")
	}

	if !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("expected ErrUnsupportedCapability, got %v", err)
	}

	// 6. Test provider list
	providers := gw.ListProviders()
	if len(providers) != 1 || providers[0].Name != "ollama" {
		t.Fatalf("unexpected provider list: %+v", providers)
	}
}

func TestGatewayClose(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "ollama",
				Type: "ollama",
			},
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to init: %v", err)
	}

	if err := gw.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}

	// Post-close resolution should fail
	if _, err := gw.LLM(
		ctx,
		models.Model{ID: "ollama/llama3.2", ProviderType: "ollama"},
		llm.ModelConfig{},
	); !errors.Is(
		err,
		ErrGatewayClosed,
	) {
		t.Fatalf("expected ErrGatewayClosed, got %v", err)
	}
}

type mockStreamProvider struct {
	llm.Provider
	streamErr error
	syncErr   error
}

func (m *mockStreamProvider) Name() string                    { return "mock" }
func (m *mockStreamProvider) ListProfiles() []profile.Profile { return nil }
func (m *mockStreamProvider) GetProfile(string) (profile.Profile, bool) {
	return profile.Profile{}, false
}
func (m *mockStreamProvider) SearchProfiles(string) []profile.Profile { return nil }
func (m *mockStreamProvider) OverrideProfile(string, profile.Profile) {}

func (m *mockStreamProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	if m.syncErr != nil {
		return nil, m.syncErr
	}

	return func(yield func(message.AssistantChunk, error) bool) {
		if m.streamErr != nil {
			yield(message.AssistantChunk{}, m.streamErr)
			return
		}
		yield(message.AssistantChunk{
			Content: []message.Block{&message.TextBlock{Text: "ok"}},
			Done:    true,
		}, nil)
	}, nil
}

func TestOpenAIErrorEnrichment(t *testing.T) {
	ctx := context.Background()

	openaiErr := &openai.Error{
		StatusCode: 400,
		Message:    "Invalid model 'gpt-6.1-terra'",
	}

	// Verify that the SDK's raw Error() sanitizes away the message
	if strings.Contains(openaiErr.Error(), "Invalid model 'gpt-6.1-terra'") {
		t.Fatalf("expected openai.Error.Error() to be sanitized, but it contained the message: %q", openaiErr.Error())
	}

	wrappedErr := fmt.Errorf("stream error: %w", openaiErr)

	mockProv := &mockStreamProvider{
		streamErr: wrappedErr,
	}

	gw := &gatewayImpl{
		providers: map[string]*providerInstance{
			"mock": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "mock", Type: "openai"},
				llmProv: mockProv,
			},
		},
	}

	model, err := gw.LLM(ctx, models.Model{ID: "mock/gpt-6.1-terra", ProviderType: "openai"}, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("ResolveLLM failed: %v", err)
	}

	// Invoke the model which drains the stream and returns the stream error
	_, err = model.Invoke(ctx, []message.Message{message.NewUserText("Hello")})
	if err == nil {
		t.Fatal("expected error from model.Invoke, got nil")
	}

	// Verify err.Error() contains the enriched message
	if !strings.Contains(err.Error(), "Invalid model 'gpt-6.1-terra'") {
		t.Errorf("expected err.Error() to contain 'Invalid model \\'gpt-6.1-terra\\'', got: %q", err.Error())
	}

	// Verify errors.As succeeds for *openai.Error
	var target *openai.Error
	if !errors.As(err, &target) || target == nil {
		t.Fatalf("expected errors.As(err, &target) to succeed, got %v", err)
	}

	if target.StatusCode != 400 {
		t.Errorf("target.StatusCode = %d, want 400", target.StatusCode)
	}

	if target.Message != "Invalid model 'gpt-6.1-terra'" {
		t.Errorf("target.Message = %q, want 'Invalid model \\'gpt-6.1-terra\\''", target.Message)
	}
}

func TestAnthropicErrorEnrichment(t *testing.T) {
	ctx := context.Background()
	rawJSON := `{"type":"error","error":{"type":"invalid_request_error","message":"model not found: claude-custom-4"}}`

	var anthropicErr anthropic.Error
	if err := json.Unmarshal([]byte(rawJSON), &anthropicErr); err != nil {
		t.Fatalf("json.Unmarshal anthropic.Error: %v", err)
	}

	gw := &gatewayImpl{
		providers: map[string]*providerInstance{
			"mock": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "mock", Type: "anthropic"},
				llmProv: &mockStreamProvider{
					streamErr: fmt.Errorf("provider failure: %w", &anthropicErr),
				},
			},
		},
	}

	model, err := gw.LLM(ctx, models.Model{ID: "mock/claude-custom-4", ProviderType: "anthropic"}, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("ResolveLLM failed: %v", err)
	}

	_, err = model.Invoke(ctx, []message.Message{message.NewUserText("Hello")})
	if err == nil {
		t.Fatal("expected error from model.Invoke, got nil")
	}

	if !strings.Contains(err.Error(), "model not found: claude-custom-4") {
		t.Errorf("expected enriched anthropic error to contain message, got: %q", err.Error())
	}

	var target *anthropic.Error
	if !errors.As(err, &target) || target == nil {
		t.Fatalf("expected errors.As for *anthropic.Error to succeed")
	}
}

func TestOpenAIConfig_InvalidAPIMode(t *testing.T) {
	ctx := context.Background()

	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "openai-invalid",
				Type: "openai",
				Config: map[string]any{
					"apiMode": "unsupported_mode",
				},
			},
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("expected New to isolate invalid apiMode instead of failing, got: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	expectedSubstring := `invalid openai apiMode "unsupported_mode"`

	provs := gw.ListProviders()
	if len(provs) != 1 || !provs[0].InvalidConfig || !strings.Contains(provs[0].Warning, expectedSubstring) {
		t.Fatalf("expected InvalidConfig warning containing %q, got: %+v", expectedSubstring, provs)
	}

	_, err = gw.LLM(ctx, models.Model{ID: "openai-invalid/gpt-4o", ProviderType: "openai"}, llm.ModelConfig{})
	if !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), expectedSubstring) {
		t.Errorf("expected ErrInvalidConfig containing %q, got: %v", expectedSubstring, err)
	}
}

func TestGoogleGenAIAndGeminiProviderTypes(t *testing.T) {
	ctx := context.Background()

	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "my-google-genai",
				Type: "google-genai",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "x-goog-api-key",
					Token:  &auth.CredentialSource{Env: "GOOGLE_API_KEY"},
				},
			},
			{
				Name: "my-gemini",
				Type: "gemini",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "x-goog-api-key",
					Token:  &auth.CredentialSource{Env: "GEMINI_API_KEY"},
				},
			},
		},
		Env: map[string]string{
			"GOOGLE_API_KEY": "fake-google-key",
			"GEMINI_API_KEY": "fake-gemini-key",
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to initialize gateway with google-genai and gemini types: %v", err)
	}
	defer checkClose(t, gw)
}

func TestGatewayModelProfile(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "test-openai",
				Type: "openai",
				Auth: &auth.Config{Type: auth.TypeBearer, Token: &auth.CredentialSource{Env: "OPENAI_API_KEY"}},
			},
		},
		Env: map[string]string{
			"OPENAI_API_KEY": "fake-openai-key",
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to initialize gateway: %v", err)
	}
	defer checkClose(t, gw)

	merged := models.Merge(
		"test-openai/custom-spec-model",
		"openai",
		&warp.ProviderModel{
			ID:     "custom-spec-model",
			Name:   "Custom Spec Model",
			Limits: warp.ProviderModelLimits{Context: 256000, Output: 32000},
		},
		nil,
	)
	if merged.Limits.Context != 256000 || merged.Limits.Output != 32000 {
		t.Errorf("unexpected limits from spec: %+v", merged.Limits)
	}

	profCatalog, okCatalog := gw.GetProfile("test-openai/gpt-4o")
	if okCatalog && profCatalog.Limits.Context <= 0 {
		t.Errorf("expected positive context limit for gpt-4o, got %d", profCatalog.Limits.Context)
	}
}

func TestCatalogLLMUsesIsolatedProfiles(t *testing.T) {
	ctx := context.Background()

	gw, err := New(
		ctx,
		Config{
			Providers: []ProviderConfig{
				{
					Name: "openai",
					Type: "openai",
					Auth: &auth.Config{Type: auth.TypeBearer, Token: &auth.CredentialSource{Env: "OPENAI_API_KEY"}},
				},
			},
			Env: map[string]string{"OPENAI_API_KEY": "fake"},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, gw)
	factory := gw.(*gatewayImpl)
	model := models.Model{
		ID:           "openai/gpt-4o",
		ProviderType: "openai",
		Limits:       models.Limits{Context: 1234, Output: 123},
		Pricing:      &api.ModelPricing{Input: 7},
	}

	first, err := factory.LLM(ctx, model, llm.ModelConfig{})
	if err != nil {
		t.Fatal(err)
	}
	model.Pricing = &api.ModelPricing{Input: 9}

	second, err := factory.LLM(ctx, model, llm.ModelConfig{})
	if err != nil {
		t.Fatal(err)
	}

	if first.Profile().Pricing.Input != 7 || second.Profile().Pricing.Input != 9 ||
		first.Profile().Limits.Context != 1234 {
		t.Fatalf("profiles not isolated: %+v / %+v", first.Profile(), second.Profile())
	}

	base, ok := gw.GetProfile("openai/gpt-4o")
	if !ok || base.Pricing.Input == 7 || base.Pricing.Input == 9 {
		t.Fatalf("shared provider was modified: %+v", base)
	}
}

func TestGatewayBaseProfiles(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "test-openai",
				Type: "openai",
				Auth: &auth.Config{Type: auth.TypeBearer, Token: &auth.CredentialSource{Env: "OPENAI_API_KEY"}},
			},
		},
		Env: map[string]string{"OPENAI_API_KEY": "fake-openai-key"},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to initialize gateway: %v", err)
	}
	defer checkClose(t, gw)

	prof, ok := gw.GetProfile("test-openai/gpt-4o")
	if !ok {
		t.Fatal("expected base profile for test-openai/gpt-4o")
	}

	if prof.ID == "" {
		t.Fatalf("expected non-empty profile id, got %+v", prof)
	}

	if _, ok := gw.GetProfile("gpt-4o"); ok {
		t.Fatal("unqualified profile ID should be rejected")
	}

	if _, ok := gw.GetProfile("test-openai/gpt-4o"); !ok {
		t.Fatal("qualified profile ID should be routed")
	}

	// Unknown provider/model returns false.
	if _, ok := gw.GetProfile("nope/model"); ok {
		t.Fatal("GetProfile should fail for unknown provider")
	}
}

func TestGatewayModelProfile_MergedOverrides(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "test-openai",
				Type: "openai",
				Auth: &auth.Config{Type: auth.TypeBearer, Token: &auth.CredentialSource{Env: "OPENAI_API_KEY"}},
			},
		},
		Env: map[string]string{
			"OPENAI_API_KEY": "fake-openai-key",
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to initialize gateway: %v", err)
	}
	defer checkClose(t, gw)

	base, ok := gw.GetProfile("test-openai/gpt-4o")
	if !ok {
		t.Fatal("expected built-in profile")
	}

	prof := models.Merge(
		"test-openai/gpt-4o",
		"openai",
		&warp.ProviderModel{
			ID:     "gpt-4o",
			Name:   "Custom GPT-4o Override",
			Limits: warp.ProviderModelLimits{Context: 300000, Output: 40000},
		},
		&base,
	)
	if prof.Name != "Custom GPT-4o Override" {
		t.Errorf("Name = %q, want 'Custom GPT-4o Override'", prof.Name)
	}

	if prof.Limits.Context != 300000 || prof.Limits.Output != 40000 {
		t.Errorf("unexpected limits: %+v, want Context=300000, Output=40000", prof.Limits)
	}

	if prof.Capabilities.Tools == nil || *prof.Capabilities.Tools != base.Capabilities.ToolCall {
		t.Fatalf("built-in capability lost: %+v", prof.Capabilities)
	}
}

func TestModelResolutionWithSlashInModelID(t *testing.T) {
	ctx := context.Background()

	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name:     "mlx-serve",
				Type:     "ollama",
				Endpoint: "http://localhost:11234",
			},
		},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to initialize gateway: %v", err)
	}
	defer checkClose(t, gw)

	effective := models.Merge(
		"mlx-serve/ddalcu/Qwen3.8-27B-MLX-Serve-4bit",
		"ollama",
		&warp.ProviderModel{
			ID:     "ddalcu/Qwen3.8-27B-MLX-Serve-4bit",
			Limits: warp.ProviderModelLimits{Context: 262144, Output: 32768},
		},
		nil,
	)

	m, err := gw.LLM(ctx, effective, llm.ModelConfig{})
	if err != nil {
		t.Fatalf("LLM unexpected error: %v", err)
	}

	if m.Name() != "ddalcu/Qwen3.8-27B-MLX-Serve-4bit" {
		t.Errorf("LLM.Name() = %q, want %q", m.Name(), "ddalcu/Qwen3.8-27B-MLX-Serve-4bit")
	}

	if prof := m.Profile(); prof == nil || prof.Limits.Context != 262144 || prof.Limits.Output != 32768 {
		t.Errorf("model profile = %+v, want limits 262144/32768", prof)
	}

	if _, err := gw.LLM(
		ctx,
		models.Model{ID: "unknown-prov/some-model"},
		llm.ModelConfig{},
	); !errors.Is(
		err,
		ErrProviderNotFound,
	) {
		t.Fatalf("expected ErrProviderNotFound for unknown provider, got: %v", err)
	}
}

// capturingProvider records the last request it receives so middleware
// transformation can be asserted. It reports no native deferred/inline tool
// support so the gateway's fallback middlewares are active.
type capturingProvider struct {
	llm.Provider
	lastRequest *llm.Request
	response    llm.StreamResponse
}

func (c *capturingProvider) Name() string { return "capture" }
func (c *capturingProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	c.lastRequest = req

	if c.response != nil {
		return c.response, nil
	}

	return func(yield func(message.AssistantChunk, error) bool) {
		yield(message.AssistantChunk{Content: []message.Block{&message.TextBlock{Text: "ok"}}, Done: true}, nil)
	}, nil
}
func (c *capturingProvider) GetProfile(string) (profile.Profile, bool) {
	return profile.Profile{}, false
}
func (c *capturingProvider) SupportsDeferredTools(string) bool { return false }
func (c *capturingProvider) SupportsInlineTools(string) bool   { return false }

type quotaCapableProvider struct {
	capturingProvider
	quota llm.QuotaBuckets
	found bool
	err   error
}

func (q *quotaCapableProvider) GetQuota(context.Context, string) (llm.QuotaBuckets, bool, error) {
	if q.err != nil {
		return nil, false, q.err
	}

	return q.quota, q.found, nil
}

func (q *quotaCapableProvider) GetQuotaSnapshot(context.Context) (llm.QuotaSnapshot, error) {
	if q.err != nil {
		return llm.QuotaSnapshot{}, q.err
	}

	if !q.found || len(q.quota) == 0 {
		return llm.QuotaSnapshot{}, nil
	}
	buckets := make(map[string]llm.QuotaBucket, len(q.quota))

	ids := make([]string, 0, len(q.quota))
	for _, b := range q.quota {
		buckets[b.ID] = b
		ids = append(ids, b.ID)
	}

	return llm.QuotaSnapshot{
		Buckets: buckets,
		Models:  map[string][]string{"gemini-pro": ids},
	}, nil
}

func TestGatewayQuota(t *testing.T) {
	ctx := context.Background()
	reset := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)

	t.Run("quota provider reports", func(t *testing.T) {
		prov := &quotaCapableProvider{
			quota: llm.QuotaBuckets{{ID: "default", RemainingFraction: 0.42, ResetAt: &reset}},
			found: true,
		}
		gw := &gatewayImpl{providers: map[string]*providerInstance{
			"antigravity": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "antigravity", Type: "antigravity"},
				llmProv: prov,
			},
		}}

		q, err := gw.Quota(ctx, models.Model{ID: "antigravity/gemini-pro"})
		if err != nil {
			t.Fatalf("Quota failed: %v", err)
		}

		if q == nil {
			t.Fatal("expected quota payload, got nil")
		}

		if len(q.Buckets) != 1 || q.Buckets[0].RemainingFraction != 0.42 {
			t.Fatalf("Buckets = %+v, want 1 bucket with RemainingFraction=0.42", q.Buckets)
		}

		if q.Buckets[0].ResetAt == nil || !q.Buckets[0].ResetAt.Equal(reset) {
			t.Errorf("ResetAt = %v, want %v", q.Buckets[0].ResetAt, reset)
		}
	})

	t.Run("quota provider preserves all buckets", func(t *testing.T) {
		earlierReset := reset.Add(-time.Hour)
		prov := &quotaCapableProvider{
			quota: llm.QuotaBuckets{
				{ID: "unlimited", Unlimited: true, RemainingFraction: 1.0},
				{ID: "7d", RemainingFraction: 0.85, ResetAt: &reset},
				{ID: "5h", RemainingFraction: 0.15, ResetAt: &earlierReset},
			},
			found: true,
		}
		gw := &gatewayImpl{providers: map[string]*providerInstance{
			"antigravity": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "antigravity", Type: "antigravity"},
				llmProv: prov,
			},
		}}

		q, err := gw.Quota(ctx, models.Model{ID: "antigravity/gemini-pro"})
		if err != nil {
			t.Fatalf("Quota failed: %v", err)
		}

		if q == nil || len(q.Buckets) != 3 {
			t.Fatalf("got quota %+v, want 3 buckets", q)
		}

		bottleneck, ok := q.Bottleneck()
		if !ok || bottleneck.ID != "5h" || bottleneck.RemainingFraction != 0.15 || bottleneck.ResetAt == nil ||
			!bottleneck.ResetAt.Equal(earlierReset) {
			t.Fatalf("got bottleneck %+v (ok=%v), want 5h at 0.15 ResetAt=%v", bottleneck, ok, earlierReset)
		}
	})

	t.Run("quota snapshots returns qualified models and shared buckets", func(t *testing.T) {
		prov := &quotaCapableProvider{
			quota: llm.QuotaBuckets{
				{ID: "5h", RemainingFraction: 0.42, ResetAt: &reset},
				{ID: "7d", RemainingFraction: 0.88},
			},
			found: true,
		}
		gw := &gatewayImpl{providers: map[string]*providerInstance{
			"antigravity": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "antigravity", Type: "antigravity"},
				llmProv: prov,
			},
			"openai": {cfg: ProviderConfig{Name: "openai", Type: "openai"}, llmProv: &capturingProvider{}},
		}}

		snapResp, err := gw.QuotaSnapshots(ctx)
		if err != nil {
			t.Fatalf("QuotaSnapshots failed: %v", err)
		}

		if len(snapResp.Providers) != 1 {
			t.Fatalf("providers = %d, want 1", len(snapResp.Providers))
		}

		pSnap := snapResp.Providers[0]
		if pSnap.Provider != "antigravity" || len(pSnap.Buckets) != 2 {
			t.Fatalf("provider snapshot = %+v", pSnap)
		}

		ids := pSnap.Models["antigravity/gemini-pro"]
		if len(ids) != 2 || ids[0] != "5h" || ids[1] != "7d" {
			t.Fatalf("model bindings = %+v", pSnap.Models)
		}
	})

	t.Run("non-quota provider yields nil", func(t *testing.T) {
		gw := &gatewayImpl{providers: map[string]*providerInstance{
			"openai": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "openai", Type: "openai"},
				llmProv: &capturingProvider{},
			},
		}}

		q, err := gw.Quota(ctx, models.Model{ID: "openai/gpt-5.5"})
		if err != nil {
			t.Fatalf("Quota failed: %v", err)
		}

		if q != nil {
			t.Errorf("expected nil quota for non-quota provider, got %+v", q)
		}
	})

	t.Run("unknown provider errors", func(t *testing.T) {
		gw := &gatewayImpl{providers: map[string]*providerInstance{}}
		if _, err := gw.Quota(ctx, models.Model{ID: "missing/model"}); !errors.Is(err, ErrProviderNotFound) {
			t.Errorf("expected ErrProviderNotFound, got %v", err)
		}
	})

	t.Run("quota snapshots propagate auth, network, and upstream errors without client strings", func(t *testing.T) {
		oauthCfg := &auth.Config{Type: auth.TypeOAuth2}
		gw := &gatewayImpl{providers: map[string]*providerInstance{
			"antigravity": {
				manager:      testAuthManager(),
				cfg:          ProviderConfig{Name: "antigravity", Type: "antigravity", Auth: oauthCfg},
				authErr:      fmt.Errorf("%w: not signed in", ErrMissingCredential),
				quotaCapable: true,
			},
			"api-key": {
				manager: testAuthManager(),
				cfg: ProviderConfig{
					Name: "api-key",
					Type: "custom-quota",
					Auth: &auth.Config{Type: auth.TypeBearer},
				},
				authErr:      fmt.Errorf("%w: missing key", ErrMissingCredential),
				quotaCapable: true,
			},
			"claudecode": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "claudecode", Type: "claudecode"},
				llmProv: &quotaCapableProvider{
					err: &net.DNSError{Err: "no such host", Name: "api.example.com"},
				},
			},
			"copilot": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "github-copilot", Type: "github-copilot"},
				llmProv: &quotaCapableProvider{
					err: &loomantigravity.APIError{
						StatusCode: 502,
						Status:     "BAD_GATEWAY",
						Message:    "upstream failed with Bearer secret-token-xyz",
					},
				},
			},
			"healthy": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "healthy", Type: "antigravity"},
				llmProv: &quotaCapableProvider{
					quota: llm.QuotaBuckets{{ID: "5h", RemainingFraction: 0.75, ResetAt: &reset}},
					found: true,
				},
			},
			"openai": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "openai", Type: "openai"},
				llmProv: &capturingProvider{},
			},
		}}

		if !gw.QuotaCapable(models.Model{ID: "antigravity/gemini-pro"}) {
			t.Fatal("unauthenticated quota-capable provider must still report QuotaCapable=true")
		}

		snapResp, err := gw.QuotaSnapshots(ctx)
		if err != nil {
			t.Fatalf("QuotaSnapshots failed: %v", err)
		}

		if len(snapResp.Providers) != 5 {
			t.Fatalf("providers = %d, want 5 (4 failed + 1 healthy): %+v", len(snapResp.Providers), snapResp.Providers)
		}

		byName := make(map[string]api.ProviderQuotaSnapshot, len(snapResp.Providers))
		for _, p := range snapResp.Providers {
			byName[p.Provider] = p

			if p.Error != nil {
				for _, forbidden := range []string{"/login", "/providers", "/usage", "tasksmith auth login"} {
					if strings.Contains(p.Error.Message, forbidden) ||
						strings.Contains(string(p.Error.Action), forbidden) {
						t.Errorf("provider %q quota error leaked client string %q: %+v", p.Provider, forbidden, p.Error)
					}
				}
			}
		}

		ag := byName["antigravity"]
		if ag.Error == nil ||
			ag.Error.Kind != api.QuotaErrorAuth ||
			ag.Error.Action != api.QuotaActionSignIn {
			t.Fatalf("antigravity snapshot = %+v, want auth error with sign_in action", ag)
		}

		ak := byName["api-key"]
		if ak.Error == nil ||
			ak.Error.Kind != api.QuotaErrorAuth ||
			ak.Error.Action != api.QuotaActionConfigure {
			t.Fatalf("api-key snapshot = %+v, want auth error with configure action", ak)
		}

		cc := byName["claudecode"]
		if cc.Error == nil ||
			cc.Error.Kind != api.QuotaErrorNetwork ||
			cc.Error.Action != api.QuotaActionRetry {
			t.Fatalf("claudecode snapshot = %+v, want network error with retry action", cc)
		}

		cp := byName["copilot"]
		if cp.Error == nil ||
			cp.Error.Kind != api.QuotaErrorUpstream ||
			cp.Error.Action != api.QuotaActionRetry ||
			strings.Contains(cp.Error.Message, "secret-token-xyz") {
			t.Fatalf("copilot snapshot = %+v, want sanitized upstream error with retry action", cp)
		}

		healthy := byName["healthy"]
		if healthy.Error != nil || healthy.Buckets["5h"].RemainingFraction != 0.75 {
			t.Fatalf("healthy snapshot = %+v, want live buckets without error", healthy)
		}
	})

	t.Run("Quota sanitizes errors and sets structured errs metadata", func(t *testing.T) {
		oauthCfg := &auth.Config{Type: auth.TypeOAuth2}
		gw := &gatewayImpl{providers: map[string]*providerInstance{
			"antigravity": {
				manager:      testAuthManager(),
				cfg:          ProviderConfig{Name: "antigravity", Type: "antigravity", Auth: oauthCfg},
				authErr:      fmt.Errorf("%w: token sk-secret-123456", ErrMissingCredential),
				quotaCapable: true,
			},
			"upstream": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "upstream", Type: "antigravity"},
				llmProv: &quotaCapableProvider{
					err: errors.New("upstream error Authorization: Bearer my-secret-jwt"),
				},
			},
		}}

		_, authErr := gw.Quota(ctx, models.Model{ID: "antigravity/gemini-pro"})
		if authErr == nil || strings.Contains(authErr.Error(), "sk-secret-123456") {
			t.Fatalf("authErr = %v, want non-nil sanitized error", authErr)
		}

		if errs.KindOf(authErr) != errs.Unauthorized {
			t.Fatalf("KindOf(authErr) = %v, want unauthorized", errs.KindOf(authErr))
		}

		details := errs.DetailsOf(authErr)
		if details["quota_error_kind"] != string(api.QuotaErrorAuth) ||
			details["quota_error_action"] != string(api.QuotaActionSignIn) {
			t.Fatalf("DetailsOf(authErr) = %+v", details)
		}

		if _, hasHint := details["hint"]; hasHint {
			t.Fatalf("DetailsOf(authErr) should not include hint: %+v", details)
		}

		_, upErr := gw.Quota(ctx, models.Model{ID: "upstream/gemini-pro"})
		if upErr == nil || strings.Contains(upErr.Error(), "my-secret-jwt") {
			t.Fatalf("upErr = %v, want non-nil sanitized error", upErr)
		}

		if errs.KindOf(upErr) != errs.Unavailable || errs.CodeOf(upErr) != api.ErrCodeQuotaUnavailable {
			t.Fatalf(
				"upErr kind=%v code=%v, want unavailable/quota_unavailable",
				errs.KindOf(upErr),
				errs.CodeOf(upErr),
			)
		}

		upDetails := errs.DetailsOf(upErr)
		if upDetails["quota_error_action"] != string(api.QuotaActionRetry) {
			t.Fatalf("DetailsOf(upErr) = %+v", upDetails)
		}
	})
}

// TestGatewayDeferredAndInlineToolMiddleware verifies that the gateway wires
// Loom's DeferredToolsMiddleware and InlineToolsMiddleware so that, for a
// non-native provider, deferred tools are filtered from req.Tools and
// ToolReferenceBlocks are expanded in place.
func TestGatewayDeferredAndInlineToolMiddleware(t *testing.T) {
	ctx := context.Background()

	prov := &capturingProvider{}
	gw := &gatewayImpl{
		providers: map[string]*providerInstance{
			"cap": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "cap", Type: "openai"},
				llmProv: prov,
			},
		},
	}

	toolTrue := true

	model, err := gw.LLM(
		ctx,
		models.Model{ID: "cap/m", ProviderType: "openai", Capabilities: models.Capabilities{Tools: &toolTrue}},
		llm.ModelConfig{},
	)
	if err != nil {
		t.Fatalf("gw.LLM: %v", err)
	}

	// Bind one active tool and one deferred tool.
	model = model.BindToolDefs(
		tool.Definition{Name: "active_tool", Description: "An active tool"},
		tool.Definition{Name: "deferred_tool", Description: "A deferred tool", DeferLoading: true},
	)

	_, err = model.Invoke(ctx, []message.Message{
		message.NewUser(&message.ToolReferenceBlock{ToolName: "deferred_tool"}),
	})
	if err != nil {
		t.Fatalf("model.Invoke: %v", err)
	}

	if prov.lastRequest == nil {
		t.Fatal("provider did not receive a request")
	}

	// The deferred tool must be filtered out of req.Tools.
	for _, d := range prov.lastRequest.Tools {
		if d.Name == "deferred_tool" {
			t.Errorf("expected deferred_tool to be filtered from req.Tools, got %v", prov.lastRequest.Tools)
		}
	}

	// The tool reference must be expanded into a text block (not left as a
	// ToolReferenceBlock) in the message the provider receives.
	var expanded bool

	for _, b := range prov.lastRequest.Messages[0].GetContent() {
		if _, ok := b.(*message.ToolReferenceBlock); ok {
			t.Errorf("expected ToolReferenceBlock to be expanded, but it is still present")
		}

		if _, ok := b.(*message.TextBlock); ok {
			expanded = true
		}
	}

	if !expanded {
		t.Errorf(
			"expected ToolReferenceBlock to be expanded into a text block, got %v",
			prov.lastRequest.Messages[0].GetContent(),
		)
	}
}

func TestGatewayCoercesStreamedDeferredArguments(t *testing.T) {
	type input struct {
		Count int   `json:"count"`
		IDs   []int `json:"ids"`
	}

	lookup, err := tool.New("lookup", "Lookup", "Look up IDs", func(context.Context, input) (string, error) {
		return "ok", nil
	}, tool.WithDeferLoading())
	if err != nil {
		t.Fatal(err)
	}

	prov := &capturingProvider{response: func(yield func(message.AssistantChunk, error) bool) {
		for _, part := range []*message.ToolCallChunk{
			{ID: "call_1", Name: "lookup"},
			{ArgsChunk: `{"count":"2","ids":"[1`},
			{ArgsChunk: `0,20]"}`},
		} {
			if !yield(message.AssistantChunk{Content: message.Content{part}}, nil) {
				return
			}
		}

		yield(message.AssistantChunk{Done: true, DoneReason: "tool_calls"}, nil)
	}}
	gw := &gatewayImpl{
		providers: map[string]*providerInstance{
			"cap": {
				manager: testAuthManager(),
				cfg:     ProviderConfig{Name: "cap", Type: "openai"},
				llmProv: prov,
			},
		},
	}

	model, err := gw.LLM(t.Context(), models.Model{
		ID:           "cap/m",
		ProviderType: "openai",
		Capabilities: models.Capabilities{Tools: new(true)},
	}, llm.ModelConfig{})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := model.BindTools(lookup).Invoke(t.Context(), []message.Message{
		message.NewUser(&message.ToolReferenceBlock{ToolName: "lookup"}),
	})
	if err != nil {
		t.Fatal(err)
	}

	calls := resp.ToolCalls()
	if len(calls) != 1 ||
		calls[0].ID != "call_1" ||
		calls[0].Name != "lookup" {
		t.Fatalf("unexpected calls: %+v", calls)
	}

	args := calls[0].Args

	ids, ok := args["ids"].([]any)
	if args["count"] != float64(2) ||
		!ok ||
		len(ids) != 2 ||
		ids[0] != float64(10) ||
		ids[1] != float64(20) {
		t.Fatalf("unexpected coerced arguments: %#v", args)
	}
}

func TestProviderGracefulDegradation(t *testing.T) {
	ctx := context.Background()

	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name:     "healthy-ollama",
				Type:     "ollama",
				Endpoint: "http://127.0.0.1:11434",
			},
			{
				Name:     "broken-endpoint",
				Type:     "ollama",
				Endpoint: "://invalid-url-with-no-scheme",
			},
			{
				Name: "genai-missing-key",
				Type: "genai",
				Auth: &auth.Config{
					Type:   auth.TypeAPIKey,
					Header: "x-goog-api-key",
					Token:  &auth.CredentialSource{Env: "NONEXISTENT_GOOGLE_API_KEY"},
				},
			},
			{
				Name: "genai-no-env-field",
				Type: "genai",
				Auth: &auth.Config{Type: auth.TypeBearer},
			},
		},
		Env: map[string]string{},
	}

	gw, err := New(ctx, cfg)
	if err != nil {
		t.Fatalf("expected New() to succeed with graceful degradation, got: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	providers := gw.ListProviders()
	if len(providers) != 4 {
		t.Fatalf("expected 4 providers in ListProviders(), got %d", len(providers))
	}

	warningByName := make(map[string]string)
	for _, p := range providers {
		warningByName[p.Name] = p.Warning
	}

	if warningByName["healthy-ollama"] != "" {
		t.Errorf("expected healthy-ollama to have empty warning, got: %q", warningByName["healthy-ollama"])
	}

	if !strings.Contains(warningByName["broken-endpoint"], "disabled") {
		t.Errorf("expected broken-endpoint warning to contain 'disabled', got: %q", warningByName["broken-endpoint"])
	}

	if !strings.Contains(warningByName["genai-missing-key"], "NONEXISTENT_GOOGLE_API_KEY") {
		t.Errorf("expected genai-missing-key warning to mention env var, got: %q", warningByName["genai-missing-key"])
	}

	if !strings.Contains(warningByName["genai-no-env-field"], "requires an environment variable") {
		t.Errorf(
			"expected genai-no-env-field warning to mention env requirement, got: %q",
			warningByName["genai-no-env-field"],
		)
	}

	// Healthy provider LLM works
	healthyModel, err := gw.LLM(
		ctx,
		models.Model{ID: "healthy-ollama/llama3.2", ProviderType: "ollama"},
		llm.ModelConfig{},
	)
	if err != nil {
		t.Fatalf("expected healthy-ollama LLM to succeed, got: %v", err)
	}

	if healthyModel.Name() != "llama3.2" {
		t.Errorf("expected model name 'llama3.2', got %q", healthyModel.Name())
	}

	// Broken provider LLM returns initialization error
	_, err = gw.LLM(ctx, models.Model{ID: "broken-endpoint/llama3.2", ProviderType: "ollama"}, llm.ModelConfig{})
	if err == nil {
		t.Fatal("expected broken-endpoint LLM to fail, got nil")
	}

	if !strings.Contains(err.Error(), "invalid ollama endpoint") {
		t.Errorf("expected broken-endpoint error to mention invalid ollama endpoint, got: %v", err)
	}

	// GenAI with missing env returns ErrMissingCredential
	_, err = gw.LLM(
		ctx,
		models.Model{ID: "genai-missing-key/gemini-2.0-flash", ProviderType: "genai"},
		llm.ModelConfig{},
	)
	if !errors.Is(err, ErrMissingCredential) {
		t.Fatalf("expected ErrMissingCredential for genai-missing-key, got: %v", err)
	}

	// GenAI without env field returns ErrMissingCredential
	_, err = gw.LLM(
		ctx,
		models.Model{ID: "genai-no-env-field/gemini-2.0-flash", ProviderType: "genai"},
		llm.ModelConfig{},
	)
	if !errors.Is(err, ErrMissingCredential) {
		t.Fatalf("expected ErrMissingCredential for genai-no-env-field, got: %v", err)
	}

	t.Run("single provider missing credential succeeds lazily", func(t *testing.T) {
		singleCfg := Config{
			Providers: []ProviderConfig{
				{
					Name: "genai",
					Type: "genai",
					Auth: &auth.Config{
						Type:   auth.TypeAPIKey,
						Header: "x-goog-api-key",
						Token:  &auth.CredentialSource{Env: "GOOGLE_API_KEY"},
					},
				},
			},
		}

		singleGW, err := New(ctx, singleCfg)
		if err != nil {
			t.Fatalf("expected single provider with missing key to succeed lazily, got: %v", err)
		}
		t.Cleanup(func() { _ = singleGW.Close() })

		provs := singleGW.ListProviders()
		if len(provs) != 1 || provs[0].Warning == "" {
			t.Fatalf("expected warning on single unauthenticated provider, got: %+v", provs)
		}
	})

	t.Run("single provider invalid config isolates fault", func(t *testing.T) {
		singleCfg := Config{
			Providers: []ProviderConfig{
				{
					Name:     "broken-ollama",
					Type:     "ollama",
					Endpoint: "://invalid-url",
				},
			},
		}

		singleGW, err := New(ctx, singleCfg)
		if err != nil {
			t.Fatalf("expected single provider with broken endpoint to isolate fault, got: %v", err)
		}
		t.Cleanup(func() { _ = singleGW.Close() })

		provs := singleGW.ListProviders()
		if len(provs) != 1 || !provs[0].InvalidConfig ||
			!strings.Contains(provs[0].Warning, "invalid ollama endpoint") {
			t.Fatalf("expected InvalidConfig warning on broken-ollama, got: %+v", provs)
		}

		if _, err := singleGW.LLM(
			ctx,
			models.Model{ID: "broken-ollama/llama3.2", ProviderType: "ollama"},
			llm.ModelConfig{},
		); !errors.Is(
			err,
			ErrInvalidConfig,
		) {
			t.Fatalf("expected ErrInvalidConfig targeting broken-ollama, got: %v", err)
		}
	})
}

func TestInvalidProviderFaultIsolation(t *testing.T) {
	ctx := context.Background()
	cfg := Config{
		Providers: []ProviderConfig{
			{
				Name: "broken-auth",
				Type: "anthropic",
				Auth: &auth.Config{Type: auth.Type("env")},
			},
			{
				Name: "unknown-kind",
				Type: "nonexistent-provider-type",
			},
			{
				Name: "missing-kind",
			},
			{
				Name: "healthy",
				Type: "openai",
				Auth: &auth.Config{Type: auth.TypeBearer, Token: &auth.CredentialSource{Env: "HEALTHY_OPENAI_KEY"}},
			},
		},
		Env: map[string]string{
			"HEALTHY_OPENAI_KEY": "sk-healthy",
		},
	}

	pool := NewPool()
	t.Cleanup(func() { _ = pool.Close() })

	gw, err := pool.Acquire(ctx, cfg)
	if err != nil {
		t.Fatalf("pool.Acquire should succeed when one provider is invalid, got: %v", err)
	}

	byName := make(map[string]ProviderInfo)
	for _, info := range gw.ListProviders() {
		byName[info.Name] = info
	}

	for _, bad := range []string{"broken-auth", "unknown-kind", "missing-kind"} {
		info := byName[bad]
		if !info.InvalidConfig || info.Warning == "" {
			t.Errorf("provider %q: expected InvalidConfig=true with warning, got %+v", bad, info)
		}

		modelsList, available, err := gw.ListModels(ctx, bad)
		if err != nil || available || len(modelsList) != 0 {
			t.Errorf("ListModels(%q) = (%v, %t, %v), want (nil, false, nil)", bad, modelsList, available, err)
		}

		target := models.Model{ID: models.Normalize(bad, "m"), ProviderType: info.Type}
		if _, err := gw.LLM(ctx, target, llm.ModelConfig{}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("LLM(%q) error = %v, want ErrInvalidConfig", bad, err)
		}

		if _, err := gw.Decision(ctx, target, llm.ModelConfig{}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Decision(%q) error = %v, want ErrInvalidConfig", bad, err)
		}

		if _, err := gw.Embedding(ctx, target); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Embedding(%q) error = %v, want ErrInvalidConfig", bad, err)
		}
	}

	if info := byName["healthy"]; info.InvalidConfig || info.Warning != "" {
		t.Errorf("healthy provider should have no warning or InvalidConfig, got %+v", info)
	}

	if _, err := gw.LLM(
		ctx,
		models.Model{ID: "healthy/gpt-4o", ProviderType: "openai"},
		llm.ModelConfig{},
	); err != nil {
		t.Fatalf("LLM targeting healthy provider failed: %v", err)
	}
}

func checkClose(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Errorf("close %T: %v", closer, err)
	}
}
