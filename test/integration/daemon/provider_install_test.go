package daemon_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
)

func TestCreateProviderRejectsBrowserOAuthOverridesBeforeWriting(t *testing.T) {
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()
	seedWorkspaceProvider(t, wsDir, "existing", daemonTestProviderSpec)

	if _, err := cli.ListWorkspaceProviders(t.Context()); err != nil {
		t.Fatal(err)
	}

	userDir, err := xdg.SubConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	for _, scope := range []struct{ name, dir string }{{"workspace", wsDir}, {"user", userDir}} {
		for _, name := range []string{"codex", "claudecode", "github-copilot"} {
			for _, tc := range []struct {
				label string
				edit  func(*api.CreateProviderRequest)
			}{
				{"name", func(r *api.CreateProviderRequest) { r.Name = "renamed" }},
				{"type", func(r *api.CreateProviderRequest) { r.Type = "openai" }},
				{"endpoint", func(r *api.CreateProviderRequest) { r.Endpoint = "https://api.example.test/v1" }},
				{"auth env", func(r *api.CreateProviderRequest) { r.AuthEnv = "CUSTOM_TOKEN" }},
				{"api key", func(r *api.CreateProviderRequest) { r.APIKey = "test-key" }},
				{"auth type", func(r *api.CreateProviderRequest) { r.AuthType = "none" }},
			} {
				t.Run(scope.name+"/"+name+"/"+tc.label, func(t *testing.T) {
					req := api.CreateProviderRequest{Scope: scope.name, Name: name, Type: name}
					tc.edit(&req)
					_, err := cli.CreateProvider(t.Context(), req)

					var apiErr *api.Error
					if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid || apiErr.Code != "bad_request" {
						t.Errorf("CreateProvider error = %v, want 400 bad_request", err)
					}

					for _, path := range []string{
						filepath.Join(scope.dir, ".env"),
						filepath.Join(scope.dir, ".agents", "providers", req.Name+".provider.yaml"),
						filepath.Join(scope.dir, "agents", "providers", req.Name+".provider.yaml"),
					} {
						if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
							t.Errorf("stat %s after rejected create = %v, want not exist", path, err)
						}
					}
				})
			}
		}
	}
}

func TestCreateProviderCopiesOAuthPresetModels(t *testing.T) {
	for _, name := range []string{"antigravity", "codex", "claudecode", "github-copilot"} {
		t.Run(name, func(t *testing.T) {
			cli := driver.New(t, testEnv).Daemon().Client()
			ctx := t.Context()

			provider, err := cli.CreateProvider(ctx, api.CreateProviderRequest{Name: name})
			if err != nil {
				t.Fatal(err)
			}

			preset := workspace.FindProviderPreset(name)
			if provider.DefaultModel != preset.Spec.DefaultModels.Completion ||
				len(provider.Models) != len(preset.Spec.Models) {
				t.Fatalf("created provider = %+v, want default and models from the preset", provider)
			}

			catalog, err := cli.ListProviderCatalog(ctx, name)
			if err != nil || len(catalog) != len(preset.Spec.Models) {
				t.Fatalf("catalog before sign-in = %+v, %v", catalog, err)
			}
		})
	}
}

func TestCreatePresetRejectsImplicitAuthAtDifferentOrigin(t *testing.T) {
	cli := driver.New(t, testEnv).Daemon().Client()

	_, err := cli.CreateProvider(t.Context(), api.CreateProviderRequest{
		Scope: "workspace", Name: "openai", Type: "openai", Endpoint: "https://api.example.test/v1",
	})
	if err == nil || !strings.Contains(err.Error(), "explicit credential") {
		t.Fatalf("expected credential requirement, got %v", err)
	}
	t.Setenv("OPENAI_API_KEY", "vendor-only")

	created, err := cli.CreateProvider(t.Context(), api.CreateProviderRequest{
		Scope: "workspace", Name: "openai", Type: "openai", Endpoint: "https://api.example.test/v1",
		APIKey: "endpoint-only",
	})
	if err != nil {
		t.Fatal(err)
	}

	if created.AuthEnv == "OPENAI_API_KEY" || created.AuthEnv == "" || created.HasKey {
		t.Fatalf("custom endpoint did not isolate its credential: %+v", created)
	}
}

// TestCreateProviderCustomTypeDoesNotInheritPreset guards the secret-leak and
// dangling-default path: a custom provider named differently from its type may
// borrow the preset endpoint but must never copy the preset's auth (which
// would point an existing secret at a custom endpoint), config, default
// models, or model list.
func TestCreateProviderCustomTypeDoesNotInheritPreset(t *testing.T) {
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()
	ctx := context.Background()

	created, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
		Scope:    "workspace",
		Name:     "vllm",
		Type:     "openai",
		Endpoint: "http://localhost:8000/v1",
	})
	if err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	if created.Name != "vllm" {
		t.Fatalf("created = %+v, want vllm", created)
	}

	manifest, err := os.ReadFile(filepath.Join(wsDir, ".agents", "providers", "vllm.provider.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	got := string(manifest)
	if !strings.Contains(got, "endpoint: http://localhost:8000/v1") {
		t.Errorf("custom manifest lost the requested endpoint:\n%s", got)
	}

	for _, forbidden := range []string{"OPENAI_API_KEY", "defaultModels", "gpt-6", "store: false"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("custom manifest inherited preset %q:\n%s", forbidden, got)
		}
	}

	if strings.Contains(got, "auth:") {
		t.Errorf("keyless custom manifest declares auth:\n%s", got)
	}
}

// TestCreateProviderHonorsNoneAuthType proves an explicit auth type "none"
// without a key or env var writes an unauthenticated manifest instead of
// silently falling through to the preset's auth.
func TestCreateProviderHonorsNoneAuthType(t *testing.T) {
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()
	ctx := context.Background()

	if _, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
		Scope: "workspace", Name: "local", Type: "ollama", AuthType: "none",
	}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	manifest, err := os.ReadFile(filepath.Join(wsDir, ".agents", "providers", "local.provider.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	got := string(manifest)
	if !strings.Contains(got, "type: none") {
		t.Errorf("manifest lacks auth type none:\n%s", got)
	}

	if strings.Contains(got, "OLLAMA_API_KEY") {
		t.Errorf("none-auth manifest still references a preset secret:\n%s", got)
	}
}

// TestCreateProviderPresetKeepsAuthScheme proves a preset-backed create with a
// pasted key preserves the preset's auth scheme and header (api-key +
// X-Api-Key for anthropic) rather than rewriting it to bearer, and routes the
// secret to the preset's own env var.
func TestCreateProviderPresetKeepsAuthScheme(t *testing.T) {
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()
	ctx := context.Background()

	if _, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
		Scope: "workspace", Name: "anthropic", Type: "anthropic", APIKey: "sk-ant-test",
	}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	manifest, err := os.ReadFile(filepath.Join(wsDir, ".agents", "providers", "anthropic.provider.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	got := string(manifest)
	if !strings.Contains(got, "type: api-key") || !strings.Contains(got, "header: X-Api-Key") {
		t.Errorf("preset auth scheme was clobbered:\n%s", got)
	}

	if strings.Contains(got, "type: bearer") {
		t.Errorf("preset auth rewritten to bearer:\n%s", got)
	}

	if !strings.Contains(got, "${env:ANTHROPIC_API_KEY}") {
		t.Errorf("preset env var not kept:\n%s", got)
	}

	envFile, err := os.ReadFile(filepath.Join(wsDir, ".env"))
	if err != nil {
		t.Fatalf("workspace .env not written: %v", err)
	}

	if !strings.Contains(string(envFile), "ANTHROPIC_API_KEY=sk-ant-test") {
		t.Errorf("secret not stored under the preset env var:\n%s", envFile)
	}
}

// TestCreateProviderCustomModelsDropPresetDefaults proves that replacing a
// preset's model list clears preset default-model references that no longer
// resolve instead of shipping a dangling completion default.
func TestCreateProviderCustomModelsDropPresetDefaults(t *testing.T) {
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()
	ctx := context.Background()

	if _, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
		Scope:  "workspace",
		Name:   "openai",
		Type:   "openai",
		Models: []api.ProviderModelRequest{{ID: "my-model", Name: "my-model"}},
	}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}

	manifest, err := os.ReadFile(filepath.Join(wsDir, ".agents", "providers", "openai.provider.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	got := string(manifest)
	if strings.Contains(got, "defaultModels") {
		t.Errorf("dangling preset defaults survived the model replacement:\n%s", got)
	}

	if !strings.Contains(got, "my-model") || strings.Contains(got, "gpt-6") {
		t.Errorf("model list not replaced as requested:\n%s", got)
	}
}

func TestCreateProviderForeignOriginOAuthAndCredentialLessPresets(t *testing.T) {
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()
	ctx := context.Background()

	// Credential-less preset (ollama) at a different origin succeeds without explicit authType.
	if _, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
		Scope:    "workspace",
		Name:     "ollama",
		Type:     "ollama",
		Endpoint: "http://127.0.0.1:11434",
	}); err != nil {
		t.Fatalf("CreateProvider(ollama foreign origin): %v", err)
	}

	// OAuth2 preset (antigravity) at a foreign origin must reject oauth2 auth.
	for _, authType := range []string{"oauth2", "OAuth2"} {
		_, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
			Scope:    "workspace",
			Name:     "antigravity",
			Type:     "antigravity",
			Endpoint: "https://foreign.example/v1",
			AuthType: authType,
		})
		if err == nil ||
			!strings.Contains(err.Error(), "oauth2 authentication cannot be used with a different endpoint origin") {
			t.Fatalf("foreign-origin antigravity with %q: expected OAuth2 origin error, got %v", authType, err)
		}
	}

	// OAuth2 preset at a foreign origin with an explicit API key must write bearer, not oauth2.
	if _, err := cli.CreateProvider(ctx, api.CreateProviderRequest{
		Scope:    "workspace",
		Name:     "antigravity",
		Type:     "antigravity",
		Endpoint: "https://foreign.example/v1",
		APIKey:   "endpoint-only-secret",
	}); err != nil {
		t.Fatalf("CreateProvider(antigravity foreign origin with APIKey): %v", err)
	}

	manifest, err := os.ReadFile(filepath.Join(wsDir, ".agents", "providers", "antigravity.provider.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	got := string(manifest)
	if strings.Contains(got, "type: oauth2") {
		t.Errorf("foreign-origin antigravity inherited oauth2 auth:\n%s", got)
	}

	if !strings.Contains(got, "type: bearer") || !strings.Contains(got, "ANTIGRAVITY_ENDPOINT_") {
		t.Errorf("expected bearer auth with endpoint-scoped env var:\n%s", got)
	}
}
