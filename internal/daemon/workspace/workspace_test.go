package workspace_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func setupTestXDG(t *testing.T) string {
	t.Helper()

	return testutils.SetupXDG(t, "tasksmith-test")
}

func TestPresetsAreIndependent(t *testing.T) {
	first := workspace.Presets()[0]
	name := first.Metadata.Name

	first.Metadata.Name = "modified"
	if workspace.Presets()[0].Metadata.Name != name || workspace.FindProviderPreset(name) == nil {
		t.Fatal("modifying a preset changed the embedded cache")
	}
}

func TestPresets(t *testing.T) {
	testutils.IsolateUserConfig(t)

	presets := workspace.Presets()
	if len(presets) < 6 {
		t.Fatalf("expected at least 6 provider presets, got %d", len(presets))
	}

	expected := map[string]bool{
		"anthropic":    false,
		"antigravity":  false,
		"codex":        false,
		"google-genai": false,
		"ollama":       false,
		"openai":       false,
		"typesafe":     false,
	}

	for _, p := range presets {
		name := p.Metadata.Name
		if p.Spec.Auth != nil {
			if err := p.Spec.Auth.Validate(); err != nil {
				t.Errorf("preset %s auth.Validate() error: %v", name, err)
			}
		}

		if _, ok := expected[name]; ok {
			expected[name] = true
		}

		if name == "typesafe" {
			decDefault := ""
			if p.Spec.DefaultModels != nil {
				decDefault = p.Spec.DefaultModels.Decision
			}

			if decDefault != "jev-latest" {
				t.Errorf("typesafe default decision model = %q, want %q", decDefault, "jev-latest")
			}
			foundJev := false

			for _, m := range p.Spec.Models {
				if m.ID == "jev-latest" {
					foundJev = true

					if !m.Capabilities.SupportsDecision() {
						t.Errorf("expected jev-latest to support decision capability")
					}

					if m.Capabilities.SupportsCompletion() {
						t.Errorf("expected jev-latest completion capability to be false")
					}
				}
			}

			if !foundJev {
				t.Errorf("expected typesafe preset to include jev-latest model")
			}
		}
	}

	for name, found := range expected {
		if !found {
			t.Errorf("missing expected provider preset %q", name)
		}
	}
}

func TestIsConfigured_IsInitialized_Initialize_CopyConfig(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	dir := t.TempDir()
	if workspace.IsConfigured(dir) {
		t.Fatalf("expected empty dir %q to not be configured", dir)
	}

	if workspace.IsInitialized(dir) {
		t.Fatalf("expected empty dir %q to not be initialized", dir)
	}

	// Test TrustOnly initialization first on a separate directory
	trustDir := t.TempDir()
	if _, err := workspace.Initialize(ctx, trustDir, workspace.InitOptions{TrustOnly: true}); err != nil {
		t.Fatalf("Initialize(TrustOnly) error: %v", err)
	}

	if workspace.IsConfigured(trustDir) {
		t.Errorf("expected TrustOnly dir to not have WORKSPACE.md or .agents")
	}

	if !workspace.IsInitialized(trustDir) {
		t.Errorf("expected TrustOnly dir to report IsInitialized == true via workspace.json")
	}

	// Full initialization on dir
	opts := workspace.InitOptions{
		ProjectName:     "demo-workspace",
		Provider:        "openai",
		APIKey:          "sk-test-secret-123",
		Endpoint:        "https://api.openai.com/v1",
		DefaultModels:   map[warp.ModelRole]string{warp.ModelRoleCompletion: "gpt-5.5"},
		DefaultAgent:    "main",
		AuthorizedTools: []string{"ls", "view", "write"},
	}
	if _, err := workspace.Initialize(ctx, dir, opts); err != nil {
		t.Fatalf("Initialize error: %v", err)
	}

	if !workspace.IsConfigured(dir) {
		t.Errorf("expected dir to be configured after Initialize")
	}

	if !workspace.IsInitialized(dir) {
		t.Errorf("expected dir to be initialized after Initialize")
	}

	// Verify workspace.json exists in XDG workspace dir
	cleanDir, err := fsutils.CleanPath(dir)
	if err != nil {
		t.Fatalf("CleanPath error: %v", err)
	}

	wsDataDir, err := xdg.WorkspaceDir(cleanDir)
	if err != nil {
		t.Fatalf("xdg.WorkspaceDir error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(wsDataDir, "workspace.json")); err != nil {
		t.Errorf("expected workspace.json to exist in %s: %v", wsDataDir, err)
	}

	// Verify theme.json is NOT written (UI themes are not a workspace responsibility)
	cfgDir, err := xdg.SubConfigDir()
	if err != nil {
		t.Fatalf("xdg.SubConfigDir error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(cfgDir, "theme.json")); !os.IsNotExist(err) {
		t.Errorf("expected theme.json to NOT be written by workspace.Initialize")
	}

	// Verify WORKSPACE.md
	wsBytes, err := os.ReadFile(filepath.Join(dir, "WORKSPACE.md"))
	if err != nil {
		t.Fatalf("read WORKSPACE.md: %v", err)
	}

	wsContent := string(wsBytes)
	if !strings.Contains(wsContent, "name: demo-workspace") {
		t.Errorf("WORKSPACE.md missing name: %s", wsContent)
	}

	if !strings.Contains(wsContent, "defaultProvider: openai") {
		t.Errorf("WORKSPACE.md missing defaultProvider: %s", wsContent)
	}

	// Verify .agents/providers/openai.provider.yaml
	provPath := filepath.Join(dir, ".agents", "providers", "openai.provider.yaml")
	if _, err := os.Stat(provPath); err != nil {
		t.Errorf("expected provider file at %s: %v", provPath, err)
	}

	// Verify .env and .gitignore
	envBytes, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}

	if !strings.Contains(string(envBytes), "OPENAI_API_KEY=sk-test-secret-123") {
		t.Errorf("unexpected .env content: %s", string(envBytes))
	}

	gitignoreBytes, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		t.Fatalf("read .gitignore: %v", err)
	}

	if !strings.Contains(string(gitignoreBytes), ".env") {
		t.Errorf(".gitignore missing .env entry: %s", string(gitignoreBytes))
	}

	// Open initialized workspace and verify domain state
	ws, err := workspace.Open(ctx, dir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	if ws.IsSynthetic() {
		t.Errorf("expected IsSynthetic() == false")
	}

	if ws.Name() != "demo-workspace" {
		t.Errorf("ws.Name() = %q, want %q", ws.Name(), "demo-workspace")
	}

	if got := ws.Env()["OPENAI_API_KEY"]; got != "sk-test-secret-123" {
		t.Errorf("ws.Env()[OPENAI_API_KEY] = %q, want %q", got, "sk-test-secret-123")
	}

	if pol := ws.Catalog().Policies(); pol == nil || pol.Tools == nil || len(pol.Tools.Include) != 3 {
		t.Errorf("unexpected workspace policies: %+v", pol)
	}

	// Test CopyConfig into a new worktree directory (C3a/C3b promotion flow)
	// Write a warp.lock so we can verify it is promoted alongside WORKSPACE.md.
	lockContent := "source: github.com/example/plugin\nversion: v1.2.3\nhash: abc123\n"
	if err := os.WriteFile(filepath.Join(dir, "warp.lock"), []byte(lockContent), 0o644); err != nil {
		t.Fatalf("write warp.lock: %v", err)
	}

	dstDir := t.TempDir()
	if err := workspace.CopyConfig(dir, dstDir); err != nil {
		t.Fatalf("CopyConfig error: %v", err)
	}

	if !workspace.IsConfigured(dstDir) {
		t.Errorf("expected dstDir to be configured after CopyConfig")
	}

	for _, rel := range []string{
		"WORKSPACE.md",
		".env",
		"warp.lock",
		filepath.Join(".agents", "providers", "openai.provider.yaml"),
	} {
		if _, err := os.Stat(filepath.Join(dstDir, rel)); err != nil {
			t.Errorf("CopyConfig missing %s in dstDir: %v", rel, err)
		}
	}

	// Verify warp.lock content was preserved byte-for-byte.
	copiedLock, err := os.ReadFile(filepath.Join(dstDir, "warp.lock"))
	if err != nil {
		t.Fatalf("read copied warp.lock: %v", err)
	}

	if string(copiedLock) != lockContent {
		t.Errorf("copied warp.lock content = %q, want %q", string(copiedLock), lockContent)
	}
}

func TestFourTierResolutionPriority(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	// Inject a builtin tool manifest and custom system agent via WithBuiltinFS
	injectedFS := fstest.MapFS{
		"tools/bash.tool.md": &fstest.MapFile{
			Data: []byte(`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: bash
  description: System bash tool
spec:
  command: ["sh", "-c"]
  annotations:
    isDangerous: true
---
System bash instructions.
`),
		},
	}

	rootDir := t.TempDir()

	subProjDir := filepath.Join(rootDir, "packages", "service")
	if err := os.MkdirAll(subProjDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Write WORKSPACE.md declaring both "." and "packages/service"
	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: multi-tier-ws
spec:
  projects: [".", "packages/service"]
---
Workspace root instructions.
`
	if err := os.WriteFile(filepath.Join(rootDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	// Tier 1 (system): Open at subProjDir with only system resources present
	ws, err := workspace.Open(ctx, subProjDir, workspace.WithBuiltinFS(injectedFS))
	if err != nil {
		t.Fatalf("Open (tier 1) error: %v", err)
	}

	mainAgent, ok := ws.Catalog().GetAgent("main")
	if !ok {
		t.Fatalf("expected builtin main agent to be resolved")
	}

	if mainAgent.Def.Namespace != workspace.NamespaceSystem {
		t.Errorf("expected main agent namespace %q, got %q", workspace.NamespaceSystem, mainAgent.Def.Namespace)
	}

	bashTool, ok := ws.Catalog().GetTool("bash")
	if !ok {
		t.Fatalf("expected injected bash tool to be resolved")
	}

	if bashTool.Namespace != workspace.NamespaceSystem || bashTool.Metadata.Description != "System bash tool" {
		t.Errorf("unexpected tier 1 bash tool: %+v", bashTool)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	for _, warning := range ws.Catalog().Warnings() {
		if strings.Contains(warning, home) {
			t.Fatalf("missing home resource directory produced warning: %v", warning)
		}
	}

	homeAgents := filepath.Join(home, ".agents")
	if err := os.Mkdir(homeAgents, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(homeAgents, "main.agent.md"), `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: main
  description: Home agent
---
Home instructions.
`)

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	mainAgent, ok = ws.Catalog().GetAgent("main")
	if !ok || mainAgent.Def.Namespace != workspace.NamespaceUser || mainAgent.Description != "Home agent" {
		t.Fatalf("expected home agent in user namespace, got %+v", mainAgent)
	}

	// Tier 2 (user): Write user-global override in $XDG_CONFIG_HOME/tasksmith-test/agents/
	userAgentsDir, err := xdg.SubConfigDir("agents")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(userAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	userMainAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: main
  description: User-tier main agent
spec:
  temperature: 0.2
---
User tier instructions.
`
	userBashTool := `---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: bash
  description: User bash tool
spec:
  command: ["zsh", "-c"]
---
User bash instructions.
`

	if err := os.WriteFile(filepath.Join(userAgentsDir, "main.agent.md"), []byte(userMainAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(userAgentsDir, "bash.tool.md"), []byte(userBashTool), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("Reload (tier 2) error: %v", err)
	}

	mainAgent, ok = ws.Catalog().GetAgent("main")
	if !ok || mainAgent.Def.Namespace != workspace.NamespaceUser || mainAgent.Description != "User-tier main agent" {
		t.Errorf("expected user tier to shadow system tier for main agent, got %+v", mainAgent)
	}

	bashTool, ok = ws.Catalog().GetTool("bash")
	if !ok || bashTool.Namespace != workspace.NamespaceUser || bashTool.Metadata.Description != "User bash tool" {
		t.Errorf("expected user tier to shadow system tier for bash tool, got %+v", bashTool)
	}

	// Tier 3 (workspace): Write workspace-level override in <rootDir>/.agents/
	wsAgentsDir := filepath.Join(rootDir, ".agents")
	if err := os.MkdirAll(wsAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	wsMainAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: main
  description: Workspace-tier main agent
spec:
  temperature: 0.4
---
Workspace tier instructions.
`
	if err := os.WriteFile(filepath.Join(wsAgentsDir, "main.agent.md"), []byte(wsMainAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("Reload (tier 3) error: %v", err)
	}

	mainAgent, ok = ws.Catalog().GetAgent("main")
	if !ok ||
		mainAgent.Def.Namespace != workspace.NamespaceWorkspace ||
		mainAgent.Description != "Workspace-tier main agent" {
		t.Errorf("expected workspace tier to shadow user tier for main agent, got %+v", mainAgent)
	}

	// Tier 4 (local): Write project-local override in <subProjDir>/.agents/
	localAgentsDir := filepath.Join(subProjDir, ".agents")
	if err := os.MkdirAll(localAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	localMainAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: main
  description: Local-tier main agent
spec:
  temperature: 0.1
---
Local project tier instructions.
`
	if err := os.WriteFile(filepath.Join(localAgentsDir, "main.agent.md"), []byte(localMainAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("Reload (tier 4) error: %v", err)
	}

	mainAgent, ok = ws.Catalog().GetAgent("main")
	if !ok || ws.Catalog().ScopeNamespace(mainAgent.Def.BaseResource) != workspace.NamespaceLocal ||
		mainAgent.Description != "Local-tier main agent" {
		t.Errorf("expected local tier to shadow workspace tier for main agent, got %+v", mainAgent)
	}
}

func TestIsolatedEnvManagement(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	// 0. Set host environment variables to test host fallback and precedence
	t.Setenv("HOST_FALLBACK_KEY", "from-host-env")
	t.Setenv("SHARED_KEY", "from-host-env-should-be-overridden")

	// 1. Create global user .env in XDG config dir
	userEnvPath, err := xdg.SubConfigDir(".env")
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Dir(userEnvPath), 0o755); err != nil {
		t.Fatal(err)
	}

	userEnvContent := "GLOBAL_KEY=from-user-global\nSHARED_KEY=from-user-global\n"
	if err := os.WriteFile(userEnvPath, []byte(userEnvContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Create workspace .env overriding SHARED_KEY
	wsDir := t.TempDir()

	wsEnvContent := "SHARED_KEY=from-workspace\nWS_ONLY_KEY=ws-secret\n"
	if err := os.WriteFile(filepath.Join(wsDir, ".env"), []byte(wsEnvContent), 0o600); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	envMap := ws.Env()
	if envMap["HOST_FALLBACK_KEY"] != "from-host-env" {
		t.Errorf("HOST_FALLBACK_KEY = %q, want %q", envMap["HOST_FALLBACK_KEY"], "from-host-env")
	}

	if envMap["GLOBAL_KEY"] != "from-user-global" {
		t.Errorf("GLOBAL_KEY = %q, want %q", envMap["GLOBAL_KEY"], "from-user-global")
	}

	if envMap["SHARED_KEY"] != "from-workspace" {
		t.Errorf("SHARED_KEY = %q, want %q", envMap["SHARED_KEY"], "from-workspace")
	}

	if envMap["WS_ONLY_KEY"] != "ws-secret" {
		t.Errorf("WS_ONLY_KEY = %q, want %q", envMap["WS_ONLY_KEY"], "ws-secret")
	}

	// Ensure host os.Getenv was not polluted
	if os.Getenv("WS_ONLY_KEY") != "" {
		t.Errorf("expected host environment variable WS_ONLY_KEY to remain unset")
	}

	// Verify defensive copy
	envMap["MUTATED"] = "true"

	if _, exists := ws.Env()["MUTATED"]; exists {
		t.Errorf("mutating returned Env() map should not affect workspace state")
	}
}

func TestResolveModels(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	wsDir := t.TempDir()

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: model-routing-ws
spec:
  defaultProvider: openai
  defaultModels:
    completion: gpt-5.5
    decision: typesafe/jev-latest
---
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	openaiProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai
  endpoint: https://api.openai.com/v1
  defaultModels:
    completion: gpt-5.5
    embedding: text-embedding-3-large
  models:
    - id: gpt-5.5
      name: gpt-5.5
      label: GPT-5.5
      limits:
        context: 128000
      capabilities:
        completion: true
    - id: text-embedding-3-large
      name: text-embedding-3-large
      label: Text Embedding 3 Large
      limits:
        context: 8192
        dimensions: 3072
      capabilities:
        completion: false
        embedding: true
`
	typesafeProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: typesafe
spec:
  type: typesafe
  endpoint: https://api.typesafe.ai
  defaultModels:
    decision: jev-latest
  models:
    - id: jev-latest
      name: jev-latest
      label: Jev Latest
      limits:
        context: 64000
      capabilities:
        completion: false
        decision: true
`

	if err := os.WriteFile(filepath.Join(provDir, "openai.yaml"), []byte(openaiProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(provDir, "typesafe.yaml"), []byte(typesafeProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	// 1. Explicit override (unqualified should qualify with defaultProvider "openai")
	explicitModels := ws.Catalog().ResolveModels(warp.ModelRoleCompletion, "gpt-5.4", "anthropic/claude-sonnet-4-6")
	if len(explicitModels) != 2 || explicitModels[0].QualifiedID != "openai/gpt-5.4" ||
		explicitModels[1].QualifiedID != "anthropic/claude-sonnet-4-6" {
		t.Errorf("unexpected explicit models: %v", explicitModels)
	}

	// 2. RoleCompletion default from workspace
	compModels := ws.Catalog().ResolveModels(warp.ModelRoleCompletion)
	if len(compModels) != 1 || compModels[0].QualifiedID != "openai/gpt-5.5" {
		t.Errorf("RoleCompletion models = %v, want [openai/gpt-5.5]", compModels)
	}

	// 3. RoleDecision default from workspace
	decModels := ws.Catalog().ResolveModels(warp.ModelRoleDecision)
	if len(decModels) != 1 || decModels[0].QualifiedID != "typesafe/jev-latest" {
		t.Errorf("RoleDecision models = %v, want [typesafe/jev-latest]", decModels)
	}

	// 4. RoleEmbedding default from defaultProvider ("openai")
	embModels := ws.Catalog().ResolveModels(warp.ModelRoleEmbedding)
	if len(embModels) != 1 || embModels[0].QualifiedID != "openai/text-embedding-3-large" {
		t.Errorf("RoleEmbedding models = %v, want [openai/text-embedding-3-large]", embModels)
	}

	// 5. Provider with slash in model ID (e.g. "ddalcu/Qwen3.8-27B-MLX-Serve-4bit")
	mlxProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: mlx-serve
spec:
  type: ollama
  endpoint: http://localhost:11234
  defaultModels:
    completion: qwen3.8
  models:
    - id: ddalcu/Qwen3.8-27B-MLX-Serve-4bit
      name: qwen3.8-27b-mlx-serve-4bit
      label: Qwen 3.8 (MLX Serve)
      limits:
        context: 262144
        output: 32768
`
	if err := os.WriteFile(filepath.Join(provDir, "mlx-serve.yaml"), []byte(mlxProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("Reload error: %v", err)
	}

	for _, ref := range []string{
		"ddalcu/Qwen3.8-27B-MLX-Serve-4bit",
		"mlx-serve/ddalcu/Qwen3.8-27B-MLX-Serve-4bit",
		"qwen3.8-27b-mlx-serve-4bit",
		"mlx-serve/qwen3.8-27b-mlx-serve-4bit",
	} {
		resolved := ws.Catalog().ResolveModels(warp.ModelRoleCompletion, ref)
		if len(resolved) != 1 || resolved[0].QualifiedID != "mlx-serve/ddalcu/Qwen3.8-27B-MLX-Serve-4bit" {
			t.Errorf("ResolveModels(%q) = %v, want [mlx-serve/ddalcu/Qwen3.8-27B-MLX-Serve-4bit]", ref, resolved)
		}

		model, ok := ws.Catalog().ResolveModel(warp.ModelRoleCompletion, ref)
		if !ok || model.Model == nil || model.Model.Limits.Context != 262144 || model.Model.Limits.Output != 32768 {
			t.Errorf("ResolveModel(%q) = %+v, want limits 262144/32768", ref, model)
		}
	}
}

func TestResourcesAndTemplateRendering(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	wsDir := t.TempDir()

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: render-ws
spec:
  defaultAgent: custom-coder
---
Workspace at {{.Workspace.Dir}} with env {{.RuntimeEnv}}.
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	agentsMd := `---
apiVersion: warp/v1alpha1
kind: Context
metadata:
  name: root-context
  displayName: Demo Root Project
---
Follow strict Go conventions.
`
	if err := os.WriteFile(filepath.Join(wsDir, "AGENTS.md"), []byte(agentsMd), 0o644); err != nil {
		t.Fatal(err)
	}

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Agent manifest
	agentManifest := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: custom-coder
  description: Custom coding agent
spec:
  models: ["openai/gpt-5.5"]
  skills: ["go-style"]
---
Agent {{.Agent.Name}} working in {{.Project.DisplayName}} ({{.Focus}}).
Context: {{.Context.Instructions}}
`
	// Skill manifest
	skillManifest := `---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: go-style
  description: Go style guide skill
spec:
  useWhen: Writing Go code
  keywords: ["go", "style"]
---
Apply Go rules for package {{.PackageName}} in {{.WorkspaceDir}}.
`
	// Command manifest
	cmdManifest := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: review
  description: Review a pull request
spec:
  arguments:
    - name: pr_number
    - name: branch
---
Review PR #{{.pr_number}} on branch $branch (arg1=$1).
`
	// Tool and MCP manifests
	toolManifest := `apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: lint
  description: Run linter
spec:
  command: ["golangci-lint", "run"]
`
	mcpManifest := `apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: github-mcp
  description: GitHub MCP server
spec:
  type: stdio
  command: ["npx", "-y", "@modelcontextprotocol/server-github"]
`

	files := map[string]string{
		"custom-coder.agent.md": agentManifest,
		"go-style.skill.md":     skillManifest,
		"review.command.md":     cmdManifest,
		"lint.tool.yaml":        toolManifest,
		"github.mcp.yaml":       mcpManifest,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(agentsDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	// Verify DefaultAgentName
	if got := ws.Catalog().DefaultAgentName(); got != "custom-coder" {
		t.Errorf("DefaultAgentName() = %q, want %q", got, "custom-coder")
	}

	// Verify Queries
	sk, ok := ws.Catalog().GetSkill("go-style")
	if !ok {
		t.Errorf("expected go-style skill to be loaded")
	}

	cmd, ok := ws.Catalog().GetCommand("review")
	if !ok {
		t.Errorf("expected review command to be loaded")
	}

	if _, ok := ws.Catalog().GetTool("lint"); !ok {
		t.Errorf("expected tool 'lint' to be resolved via GetTool")
	}

	// Verify Render Workspace
	wsSpec := ws.Catalog().WorkspaceSpec()
	if wsSpec == nil {
		t.Fatal("expected workspace spec")
	}

	renderedWS, err := wsSpec.Render(&warp.WorkspaceRenderOptions{
		Globals: map[string]any{"RuntimeEnv": "test"},
	})
	if err != nil {
		t.Fatalf("Render Workspace error: %v", err)
	}

	if !strings.Contains(renderedWS, ws.RootDir()) || !strings.Contains(renderedWS, "with env test") {
		t.Errorf("unexpected RenderWorkspace output: %q", renderedWS)
	}

	// Verify Render Agent
	ag, ok := ws.Catalog().GetAgent("custom-coder")
	if !ok {
		t.Fatal("expected custom-coder agent")
	}

	resolvedAg, err := ws.Catalog().ResolveAgent("custom-coder")
	if err != nil {
		t.Fatalf("ResolveAgent error: %v", err)
	}

	renderedAgent, err := ag.Def.Render(&warp.AgentRenderOptions{
		Workspace: ws.Catalog().WorkspaceSpec(),
		Project:   ws.Catalog().Project(),
		Resolved:  resolvedAg,
		Globals:   map[string]any{"Focus": "concurrency"},
	})
	if err != nil {
		t.Fatalf("RenderAgent error: %v", err)
	}

	if !strings.Contains(renderedAgent, "Agent custom-coder working in Demo Root Project (concurrency).") ||
		!strings.Contains(renderedAgent, "Follow strict Go conventions.") {
		t.Errorf("unexpected RenderAgent output: %q", renderedAgent)
	}

	// Verify Render Skill
	renderedSkill, err := sk.Def.Render(&warp.SkillRenderOptions{
		Workspace: ws.Catalog().WorkspaceSpec(),
		Project:   ws.Catalog().Project(),
		Globals:   map[string]any{"PackageName": "workspace"},
	})
	if err != nil {
		t.Fatalf("RenderSkill error: %v", err)
	}

	if !strings.Contains(renderedSkill, "Apply Go rules for package workspace in "+ws.RootDir()) {
		t.Errorf("unexpected RenderSkill output: %q", renderedSkill)
	}

	// Verify Render Command
	cmdArgs := map[string]string{
		"pr_number": "42",
		"branch":    "feat/workspace",
	}

	renderedCmd, err := cmd.Def.Render(&warp.CommandRenderOptions{
		Workspace: ws.Catalog().WorkspaceSpec(),
		Project:   ws.Catalog().Project(),
		Args:      workspace.BuildPositionalArgs(cmd.Def.Spec.Arguments, cmdArgs),
		Globals:   workspace.MergeStringArgs(cmdArgs, nil),
	})
	if err != nil {
		t.Fatalf("RenderCommand error: %v", err)
	}

	if !strings.Contains(renderedCmd, "Review PR #42 on branch feat/workspace (arg1=42).") {
		t.Errorf("unexpected RenderCommand output: %q", renderedCmd)
	}

	// Verify ResolveAgent
	if resolvedAg == nil || resolvedAg.Agent == nil || resolvedAg.Agent.GetName() != "custom-coder" {
		t.Fatalf("expected resolved agent custom-coder, got: %+v", resolvedAg)
	}

	if len(resolvedAg.Skills) != 1 || resolvedAg.Skills[0].Metadata.Name != "go-style" {
		t.Errorf("expected 1 resolved skill (go-style), got: %v", resolvedAg.Skills)
	}
}

func TestWorkspacePortablePath(t *testing.T) {
	ctx := context.Background()
	wsDir := t.TempDir()

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatal(err)
	}

	insideDir := filepath.Join(ws.RootDir(), ".agents", "skills", "test-skill")
	if err := os.MkdirAll(insideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Path inside workspace root
	if got := ws.PortablePath(insideDir); got != filepath.Join(".agents", "skills", "test-skill") {
		t.Errorf("PortablePath inside = %q, want %q", got, filepath.Join(".agents", "skills", "test-skill"))
	}

	// 2. Empty path
	if got := ws.PortablePath(""); got != "" {
		t.Errorf("PortablePath empty = %q, want empty", got)
	}
}

// warnContains reports whether any warning in warnings contains sub.
func warnContains(warnings []string, sub string) bool {
	for _, w := range warnings {
		if strings.Contains(w, sub) {
			return true
		}
	}

	return false
}

// builtinToolManifests returns a MapFS of minimal system-namespace tool
// manifests for the given names, so that built-in agents whose spec.tools
// reference them resolve without a "references missing tool" validation warning.
func builtinToolManifests(names []string) fstest.MapFS {
	m := fstest.MapFS{}
	for _, name := range names {
		m["tools/"+name+".tool.md"] = &fstest.MapFile{Data: fmt.Appendf(nil, `---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: %s
  description: Builtin %s tool
spec:
  annotations:
    isReadOnly: true
    isIdempotent: true
---
Builtin %s tool.
`, name, name, name)}
	}

	return m
}

// builtinToolNames is the set of built-in system tools referenced by the
// embedded built-in agents' spec.tools.
var builtinToolNames = []string{
	"ask_question", "bash", "download", "edit", "enter_plan_mode", "exit_plan_mode",
	"glob", "grep", "invoke_agent", "load_rule", "load_skill", "ls",
	"manage_agents", "remove", "tasks", "todos", "tool_search", "view",
	"web_fetch", "web_search", "write",
}

// TestCatalogValidationWarnings verifies that warp.Registry.Validate() failures
// are surfaced as non-fatal diagnostic warnings via Catalog.Warnings() instead
// of crashing workspace.Open.
func TestCatalogValidationWarnings(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	// 1. A valid workspace produces zero warnings.
	t.Run("ValidWorkspaceZeroWarnings", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: valid-ws
spec:
  defaultAgent: main
---
Valid workspace instructions.
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		// Load the built-in tool manifests so the embedded built-in agents'
		// spec.tools references resolve without "references missing tool"
		// warnings.
		ws, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(builtinToolManifests(builtinToolNames)))
		if err != nil {
			t.Fatalf("Open error: %v", err)
		}

		if got := ws.Catalog().Warnings(); len(got) != 0 {
			t.Errorf("expected zero warnings for a valid workspace, got %v", got)
		}
	})

	// 2. Invalid defaultAgent reference: Open succeeds and the message is surfaced.
	t.Run("InvalidDefaultAgent", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: bad-agent-ws
spec:
  defaultAgent: non-existent-agent
---
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		ws, err := workspace.Open(ctx, dir)
		if err != nil {
			t.Fatalf("Open should not fail on an invalid defaultAgent, got: %v", err)
		}

		if got := ws.Catalog().Warnings(); !warnContains(got, "missing agent") {
			t.Errorf("expected a warning about the missing defaultAgent, got %v", got)
		}
	})

	// 3. Invalid defaultProvider reference (with a provider present): Open succeeds
	// and the message is surfaced.
	t.Run("InvalidDefaultProvider", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: bad-provider-ws
spec:
  defaultAgent: main
  defaultProvider: missing-provider
---
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		provDir := filepath.Join(dir, ".agents", "providers")
		if err := os.MkdirAll(provDir, 0o755); err != nil {
			t.Fatal(err)
		}

		openaiProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai
  endpoint: https://api.openai.com/v1
  models:
    - id: gpt-5.5
      name: gpt-5.5
      capabilities:
        completion: true
`
		if err := os.WriteFile(filepath.Join(provDir, "openai.yaml"), []byte(openaiProvider), 0o644); err != nil {
			t.Fatal(err)
		}

		ws, err := workspace.Open(ctx, dir)
		if err != nil {
			t.Fatalf("Open should not fail on an invalid defaultProvider, got: %v", err)
		}

		if got := ws.Catalog().Warnings(); !warnContains(got, "missing provider") {
			t.Errorf("expected a warning about the missing defaultProvider, got %v", got)
		}
	})

	// 4. Invalid modelAliases (empty target): Open succeeds and the message is surfaced.
	t.Run("InvalidModelAliases", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: bad-alias-ws
spec:
  modelAliases:
    fast: "   "
---
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		ws, err := workspace.Open(ctx, dir)
		if err != nil {
			t.Fatalf("Open should not fail on invalid modelAliases, got: %v", err)
		}

		if got := ws.Catalog().Warnings(); !warnContains(got, "modelAliases") {
			t.Errorf("expected a warning about invalid modelAliases, got %v", got)
		}
	})

	// 5. Warnings() returns a defensive copy: mutating the returned slice must not
	// affect the catalog's internal state.
	t.Run("WarningsDefensiveCopy", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: copy-ws
spec:
  defaultAgent: non-existent-agent
---
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		ws, err := workspace.Open(ctx, dir)
		if err != nil {
			t.Fatalf("Open error: %v", err)
		}

		first := ws.Catalog().Warnings()
		if len(first) == 0 {
			t.Fatalf("expected at least one validation warning")
		}
		original := first[0]
		first[0] = "MUTATED"

		second := ws.Catalog().Warnings()
		if len(second) != len(first) {
			t.Fatalf("expected %d warnings on second call, got %d", len(first), len(second))
		}

		if second[0] == "MUTATED" {
			t.Errorf("mutating the returned Warnings() slice affected internal state: %q", second[0])
		}

		if second[0] != original {
			t.Errorf("expected second Warnings()[0] = %q, got %q", original, second[0])
		}
	})

	// 6. An agent that resolves to more than MaxRecommendedEagerTools eager tools
	// produces a diagnostic warning advising the user to rely on deferred loading.
	t.Run("TooManyEagerToolsWarning", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: many-tools-ws
spec:
  defaultAgent: big
---
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		// Inject 25 system-namespace tools so the agent resolves to more than
		// MaxRecommendedEagerTools (20) eager tools.
		mfs := builtinToolManifests(builtinToolNames)

		for i := range 25 {
			name := fmt.Sprintf("tool%02d", i)
			mfs["tools/"+name+".tool.md"] = &fstest.MapFile{Data: fmt.Appendf(nil, `---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: %s
  description: Builtin %s tool
spec:
  annotations:
    isReadOnly: true
---
Builtin %s tool.
`, name, name, name)}
		}

		agentsDir := filepath.Join(dir, ".agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}

		bigAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: big
  description: Agent with many eager tools
spec:
  tools: ["*"]
---
Big agent instructions.
`
		if err := os.WriteFile(filepath.Join(agentsDir, "big.agent.md"), []byte(bigAgent), 0o644); err != nil {
			t.Fatal(err)
		}

		ws, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(mfs))
		if err != nil {
			t.Fatalf("Open error: %v", err)
		}

		if got := ws.Catalog().Warnings(); !warnContains(got, "consider reducing spec.tools to use deferred loading") {
			t.Errorf("expected a too-many-eager-tools warning, got %v", got)
		}
	})

	// 7. Multiple broken manifests across different resource kinds all surface
	// in Catalog().Warnings() in a single pass.
	t.Run("MultipleBrokenManifests", func(t *testing.T) {
		dir := t.TempDir()

		manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: multi-broken-ws
spec:
  defaultAgent: main
---
`
		if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}

		agentsDir := filepath.Join(dir, ".agents")
		for _, sub := range []string{"agents", "commands", "mcps"} {
			if err := os.MkdirAll(filepath.Join(agentsDir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		badAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: bad-agent\nspec:\n" +
			"  skills: [missing-skill]\n---\nBody.\n"
		if err := os.WriteFile(
			filepath.Join(agentsDir, "agents", "bad.agent.md"),
			[]byte(badAgent),
			0o644,
		); err != nil {
			t.Fatal(err)
		}

		badCmd := "---\napiVersion: warp/v1alpha1\nkind: Command\nmetadata:\n  name: bad-cmd\nspec:\n" +
			"  agent: missing-cmd-agent\n---\nRun.\n"
		if err := os.WriteFile(filepath.Join(agentsDir, "commands", "bad.cmd.md"), []byte(badCmd), 0o644); err != nil {
			t.Fatal(err)
		}

		badMCP := "apiVersion: warp/v1alpha1\nkind: MCP\nmetadata:\n  name: bad-mcp\nspec:\n  type: sse\n"
		if err := os.WriteFile(filepath.Join(agentsDir, "mcps", "bad.mcp.yaml"), []byte(badMCP), 0o644); err != nil {
			t.Fatal(err)
		}

		ws, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(builtinToolManifests(builtinToolNames)))
		if err != nil {
			t.Fatalf("Open error: %v", err)
		}

		warnings := ws.Catalog().Warnings()
		if !warnContains(warnings, "missing-skill") {
			t.Errorf("expected bad-agent missing-skill warning, got %v", warnings)
		}

		if !warnContains(warnings, "missing-cmd-agent") {
			t.Errorf("expected bad-cmd missing-cmd-agent warning, got %v", warnings)
		}

		if !warnContains(warnings, "endpoint is required") {
			t.Errorf("expected bad-mcp endpoint warning, got %v", warnings)
		}
	})
}

// TestModelAliasesResolution verifies that workspace.spec.modelAliases and
// provider/@alias shorthands resolve through ws.Catalog().ResolveModels as well
// as through models.Catalog.Get and models.Catalog.Resolve.
func TestModelAliasesResolution(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	wsDir := t.TempDir()

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: alias-ws
spec:
  defaultProvider: openai
  modelAliases:
    fast: openai/gpt-5.5
    default: openai/gpt-5.5
---
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	openaiProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai
  endpoint: https://api.openai.com/v1
  models:
    - id: gpt-5.5
      name: gpt-5.5
      aliases:
        - fast
      capabilities:
        completion: true
`
	if err := os.WriteFile(filepath.Join(provDir, "openai.yaml"), []byte(openaiProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	// 1. ws.Catalog().ResolveModels resolves workspace.spec.modelAliases and
	// provider/@alias shorthands to the canonical provider/model-id qualified ID.
	for _, ref := range []string{"@fast", "@default", "openai/@fast"} {
		resolved := ws.Catalog().ResolveModels(warp.ModelRoleCompletion, ref)
		if len(resolved) != 1 || resolved[0].QualifiedID != "openai/gpt-5.5" {
			t.Errorf("ResolveModels(%q) = %v, want [openai/gpt-5.5]", ref, resolved)
		}
	}

	// 2. models.Catalog.Get and Resolve delegate alias resolution to warp.
	mc, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build error: %v", err)
	}

	for _, ref := range []string{"@fast", "@default", "openai/@fast"} {
		m, ok := mc.Get(models.ID(ref))
		if !ok || m.ID != models.ID("openai/gpt-5.5") {
			t.Errorf("models.Catalog.Get(%q) = %s, %v; want openai/gpt-5.5", ref, m.ID, ok)
		}
	}

	if m, ok := mc.Resolve(models.RoleCompletion, "@fast"); !ok || m.ID != models.ID("openai/gpt-5.5") {
		t.Errorf("models.Catalog.Resolve(@fast) = %s, %v; want openai/gpt-5.5", m.ID, ok)
	}
}

// TestModelCatalogUnknownBareID verifies that a workspace with a defaultProvider
// does not synthesize an unlisted model from an unknown bare ID, while declared
// models and aliases still canonicalize to the provider/model-id.
func TestModelCatalogUnknownBareID(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	wsDir := t.TempDir()

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: unknown-bare-ws
spec:
  defaultProvider: openai
  modelAliases:
    fast: openai/gpt-5.5
    default: openai/gpt-5.5
---
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	openaiProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai
  endpoint: https://api.openai.com/v1
  models:
    - id: gpt-5.5
      name: gpt-5.5
      aliases:
        - fast
      capabilities:
        completion: true
`
	if err := os.WriteFile(filepath.Join(provDir, "openai.yaml"), []byte(openaiProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, wsDir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	mc, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build error: %v", err)
	}

	// An unknown bare ID must not be synthesized from defaultProvider.
	if _, ok := mc.Get(models.ID("unknown-bare-id")); ok {
		t.Errorf("Get(unknown-bare-id) should not resolve to a synthesized model")
	}

	// Aliases and a declared model still canonicalize to the provider/model-id.
	for _, ref := range []string{"@fast", "@default", "gpt-5.5"} {
		m, ok := mc.Get(models.ID(ref))
		if !ok {
			t.Errorf("Get(%q) not found", ref)
			continue
		}

		if m.ID != models.ID("openai/gpt-5.5") {
			t.Errorf("Get(%q) = %s, want openai/gpt-5.5", ref, m.ID)
		}
	}
}

// TestInitializeModelAliases verifies that InitOptions.ModelAliases is scaffolded
// into WORKSPACE.md and resolves end-to-end after opening the workspace.
func TestInitializeModelAliases(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	dir := t.TempDir()

	opts := workspace.InitOptions{
		ProjectName:  "alias-init-ws",
		Provider:     "openai",
		DefaultAgent: "main",
		ModelAliases: map[string]string{
			"fast":    "openai/gpt-5.5",
			"default": "openai/gpt-5.5",
		},
	}
	if _, err := workspace.Initialize(ctx, dir, opts); err != nil {
		t.Fatalf("Initialize error: %v", err)
	}

	wsBytes, err := os.ReadFile(filepath.Join(dir, "WORKSPACE.md"))
	if err != nil {
		t.Fatalf("read WORKSPACE.md: %v", err)
	}

	if !strings.Contains(string(wsBytes), "modelAliases") {
		t.Errorf("WORKSPACE.md missing modelAliases: %s", string(wsBytes))
	}

	ws, err := workspace.Open(ctx, dir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	mc, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build error: %v", err)
	}

	if m, ok := mc.Get(models.ID("@fast")); !ok || m.ID != models.ID("openai/gpt-5.5") {
		t.Errorf("Get(@fast) = %s, %v; want openai/gpt-5.5", m.ID, ok)
	}
}

// TestCatalogProjects verifies Catalog.Projects() returns all mapped projects
// sorted by name and that Catalog.Project() resolves the cwd-scoped project
// from the same set.
func TestCatalogProjects(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	rootDir := t.TempDir()

	subProjDir := filepath.Join(rootDir, "packages", "service")
	if err := os.MkdirAll(subProjDir, 0o755); err != nil {
		t.Fatal(err)
	}

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: multi-project-ws
spec:
  projects: [".", "packages/service"]
---
Workspace root instructions.
`
	if err := os.WriteFile(filepath.Join(rootDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, rootDir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	projects := ws.Catalog().Projects()
	if len(projects) < 2 {
		t.Fatalf("expected at least 2 mapped projects, got %d: %+v", len(projects), projects)
	}

	// Projects must be returned sorted by name.
	for i := 1; i < len(projects); i++ {
		if projects[i-1].Name > projects[i].Name {
			t.Errorf("Projects() not sorted by name: %q precedes %q", projects[i].Name, projects[i-1].Name)
		}
	}

	// The cwd-scoped project must be resolvable and present in the returned set.
	current := ws.Catalog().Project()
	if current == nil {
		t.Fatalf("expected Project() to resolve the cwd-scoped project")
	}
	found := false

	for _, p := range projects {
		if p.Name == current.Name {
			found = true
			break
		}
	}

	if !found {
		t.Errorf("cwd-scoped project %q not found in Projects()", current.Name)
	}
}

// TestCatalogPlugins verifies Catalog.Plugins() returns a deep-copied slice of
// the plugins declared in WORKSPACE.md and returns nil when the catalog has no
// registry or no plugins are declared.
func TestCatalogPlugins(t *testing.T) {
	// A catalog with no registry yields nil projects and nil plugins.
	empty := workspace.NewCatalog(nil, "", "")
	if got := empty.Projects(); got != nil {
		t.Errorf("expected nil Projects() for registry-less catalog, got %+v", got)
	}

	if got := empty.Plugins(); got != nil {
		t.Errorf("expected nil Plugins() for registry-less catalog, got %+v", got)
	}

	// A registry whose workspace declares no plugins yields nil plugins.
	emptyWS := &warp.Workspace{
		Def: &warp.WorkspaceDef{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindWorkspace,
			Metadata:   warp.Metadata{Name: "no-plugin-ws"},
		},
	}
	if got := workspace.NewCatalog(warp.NewRegistry(emptyWS), "", "").Plugins(); got != nil {
		t.Errorf("expected nil Plugins() when no plugins declared, got %+v", got)
	}

	// A registry whose workspace declares plugins yields a deep copy.
	ws := &warp.Workspace{
		Def: &warp.WorkspaceDef{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindWorkspace,
			Metadata:   warp.Metadata{Name: "plugin-ws"},
			Spec: warp.WorkspaceDefSpec{
				Plugins: []warp.WorkspacePlugin{
					{
						Source:    "github.com/example/plugin",
						Version:   "v1.2.3",
						Namespace: "example",
						Imports: &warp.ResourceFilter{
							Include: []string{"agents/*"},
							Exclude: []string{"agents/secret/*"},
						},
					},
				},
			},
		},
	}
	cat := workspace.NewCatalog(warp.NewRegistry(ws), "", "")

	plugins := cat.Plugins()
	if len(plugins) != 1 {
		t.Fatalf("expected 1 declared plugin, got %d: %+v", len(plugins), plugins)
	}

	if plugins[0].Source != "github.com/example/plugin" || plugins[0].Version != "v1.2.3" ||
		plugins[0].Namespace != "example" {
		t.Errorf("unexpected plugin fields: %+v", plugins[0])
	}

	if plugins[0].Imports == nil || len(plugins[0].Imports.Include) != 1 ||
		plugins[0].Imports.Include[0] != "agents/*" {
		t.Errorf("unexpected plugin imports: %+v", plugins[0].Imports)
	}

	// Mutating the returned slice must not affect the catalog's internal state.
	plugins[0].Source = "MUTATED"
	plugins[0].Imports.Include[0] = "MUTATED"

	again := cat.Plugins()
	if again[0].Source == "MUTATED" || again[0].Imports.Include[0] == "MUTATED" {
		t.Errorf("mutating the returned Plugins() slice affected internal state: %+v", again)
	}
}

func TestParseThinkingAdaptive(t *testing.T) {
	got := workspace.ParseThinking(&warp.AgentThinking{Type: warp.ThinkingStrategyAdaptive})
	if got == nil {
		t.Fatal("ParseThinking(adaptive) returned nil, want non-nil")
	}

	if got.Type != "adaptive" {
		t.Errorf("ParseThinking(adaptive).Type = %q, want %q", got.Type, "adaptive")
	}

	if !got.Enabled {
		t.Errorf("ParseThinking(adaptive).Enabled = false, want true")
	}
}

func TestDenyAllAgentResolvesZeroTools(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	// Inject a builtin tool manifest so the catalog has a tool to deny.
	injectedFS := fstest.MapFS{
		"tools/bash.tool.md": &fstest.MapFile{
			Data: []byte(`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: bash
  description: System bash tool
spec:
  command: ["sh", "-c"]
  annotations:
    isDangerous: true
---
System bash instructions.
`),
		},
	}

	dir := t.TempDir()

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: deny-all-ws
---
Workspace instructions.
`
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	agentsDir := filepath.Join(dir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// deny-all agent: include a non-existent tool so no tool matches the allowlist.
	denyAllAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: deny-all
  description: Agent with no tools
spec:
  tools: ["*"]
  policies:
    tools:
      include: ["nonexistent-tool"]
---
Deny-all agent instructions.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "deny-all.agent.md"), []byte(denyAllAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	// full-access agent: no policies, so it should keep every workspace tool.
	fullAccessAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: full-access
  description: Agent with all tools
spec:
  tools: ["*"]
---
Full-access agent instructions.
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "full-access.agent.md"),
		[]byte(fullAccessAgent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(injectedFS))
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}

	// The catalog must expose the injected tool.
	if _, ok := ws.Catalog().GetTool("bash"); !ok {
		t.Fatal("expected injected bash tool to be resolved in catalog")
	}

	// The deny-all agent must resolve to zero tools (fail-closed allowlist).
	resolved, err := ws.Catalog().ResolveAgent("deny-all")
	if err != nil {
		t.Fatalf("ResolveAgent(deny-all) error: %v", err)
	}

	if len(resolved.Tools) != 0 {
		t.Fatalf("expected deny-all agent to resolve to 0 tools, got %d", len(resolved.Tools))
	}

	// The context breakdown must report zero tool tokens for the deny-all agent.
	breakdown := ws.Catalog().AgentContext("deny-all")
	if total := breakdown.SystemTools + breakdown.CustomTools + breakdown.MCPTools; total != 0 {
		t.Errorf("expected 0 tool tokens for deny-all agent, got system=%d custom=%d mcp=%d",
			breakdown.SystemTools, breakdown.CustomTools, breakdown.MCPTools)
	}

	// Regression: an agent with no policies still resolves to every workspace tool.
	fullResolved, err := ws.Catalog().ResolveAgent("full-access")
	if err != nil {
		t.Fatalf("ResolveAgent(full-access) error: %v", err)
	}

	if len(fullResolved.Tools) == 0 {
		t.Error("expected full-access agent to resolve to all workspace tools, got 0")
	}
}

// TestCatalogToolsForSkill verifies that api.Skill.Tools is populated from
// spec.tools and that Catalog.ToolsForSkill resolves a skill's declared tools
// even when they are absent from the agent's ambient spec.tools, while strictly
// enforcing the workspace and agent tool policy ceilings.
func TestCatalogToolsForSkill(t *testing.T) {
	// Workspace policy ceiling denies all dangerous tools.
	ws := &warp.Workspace{
		Def: &warp.WorkspaceDef{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindWorkspace,
			Metadata:   warp.Metadata{Name: "skill-tools-ws"},
			Spec: warp.WorkspaceDefSpec{
				DefaultAgent: "main",
				Policies: &warp.Policies{
					Tools: &warp.ToolPolicies{Dangerous: warp.ToolPolicyDeny},
				},
			},
		},
	}

	mkTool := func(name string, ann *warp.ToolAnnotation) *warp.Tool {
		return &warp.Tool{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindTool,
			Namespace:  warp.NamespaceWorkspace,
			Metadata:   warp.Metadata{Name: name},
			Spec:       warp.ToolSpec{Annotations: ann},
		}
	}
	readFile := mkTool("read-file", &warp.ToolAnnotation{IsReadOnly: true})
	writeFile := mkTool("write-file", nil)
	bashTool := mkTool("bash", &warp.ToolAnnotation{IsDangerous: true})
	webSearch := mkTool("web-search", &warp.ToolAnnotation{IsOpenWorld: true})

	// The skill declares all four tools; none are ambient on the agent.
	attachedSkill := &warp.Skill{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindSkill,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "data-analyst"},
		Spec:       warp.SkillSpec{Tools: []string{"read-file", "write-file", "bash", "web-search"}},
	}
	// orphanSkill is not attached to any agent.
	orphanSkill := &warp.Skill{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindSkill,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "orphan"},
		Spec:       warp.SkillSpec{Tools: []string{"read-file"}},
	}

	// Agent "main" attaches data-analyst and further restricts via policies.tools:
	//   readOnly: true    -> denies write-file (not read-only)
	//   openWorld: deny   -> denies web-search
	//   exclude: [write-file]
	// The workspace policy denies bash (dangerous: deny).
	mainAgent := &warp.Agent{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindAgent,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "main"},
		Spec: warp.AgentSpec{
			Skills: []string{"data-analyst"},
			Policies: &warp.Policies{
				Tools: &warp.ToolPolicies{
					ReadOnly:  true,
					OpenWorld: warp.ToolPolicyDeny,
					Exclude:   []string{"write-file"},
				},
			},
		},
	}

	reg := warp.NewRegistry(ws)
	for _, res := range []warp.Resource{
		readFile,
		writeFile,
		bashTool,
		webSearch,
		attachedSkill,
		orphanSkill,
		mainAgent,
	} {
		reg.Set(res.QualifiedName(), res)
	}

	if err := reg.Validate(); err != nil {
		t.Fatalf("registry validation failed: %v", err)
	}

	cat := workspace.NewCatalog(reg, "", "")

	// 1. api.Skill.Tools is populated from spec.tools in Skills() and GetSkill().
	wantTools := []string{"read-file", "write-file", "bash", "web-search"}
	skills := cat.Skills()
	var dataAnalyst *workspace.SkillSnapshot

	for i := range skills {
		if skills[i].Name == "data-analyst" {
			dataAnalyst = &skills[i]
		}
	}

	if dataAnalyst == nil {
		t.Fatal("expected data-analyst skill in Skills()")
	}

	if !slices.Equal(dataAnalyst.Tools, wantTools) {
		t.Errorf("Skills() data-analyst Tools = %v, want %v", dataAnalyst.Tools, wantTools)
	}

	got, ok := cat.GetSkill("data-analyst")
	if !ok {
		t.Fatal("GetSkill(data-analyst) not found")
	}

	if !slices.Equal(got.Tools, wantTools) {
		t.Errorf("GetSkill(data-analyst).Tools = %v, want %v", got.Tools, wantTools)
	}

	// 2. ToolsForSkill resolves the skill's declared tools even though none are
	//    ambient on the agent, but strictly filters out tools denied by the
	//    workspace or agent policy ceiling.
	tools, err := cat.ToolsForSkill("main", "data-analyst")
	if err != nil {
		t.Fatalf("ToolsForSkill(main, data-analyst) error: %v", err)
	}

	gotNames := toolNames(t, tools)
	if !slices.Equal(gotNames, []string{"read-file"}) {
		t.Errorf("ToolsForSkill(main, data-analyst) = %v, want [read-file] "+
			"(write-file denied by readOnly/exclude, bash denied by workspace dangerous:deny, "+
			"web-search denied by agent openWorld:deny)", gotNames)
	}

	// 2b. The workspace default agent is used when agentName is empty.
	if _, err := cat.ToolsForSkill("", "data-analyst"); err != nil {
		t.Errorf("ToolsForSkill(\"\", data-analyst) using default agent error: %v", err)
	}

	// 3. ToolsForSkill returns an error when the skill is not enabled for the agent.
	if _, err := cat.ToolsForSkill("main", "orphan"); err == nil {
		t.Error("expected error when requesting tools for a skill not enabled for the agent, got nil")
	}

	// 4. A registry-less catalog guards against a nil resolver.
	if _, err := workspace.NewCatalog(nil, "", "").ToolsForSkill("main", "data-analyst"); err == nil {
		t.Error("expected error from registry-less catalog ToolsForSkill, got nil")
	}
}

// toolNames returns the metadata names of tools sorted deterministically.
func toolNames(t *testing.T, tools []*warp.Tool) []string {
	t.Helper()

	names := make([]string, 0, len(tools))
	for _, tl := range tools {
		names = append(names, tl.Metadata.Name)
	}
	slices.Sort(names)

	return names
}

// TestCatalogResolveCommand verifies that api.Command exposes the full command
// schema (Agent, Context, Skills, Rules, Models, Tools) in Catalog.Commands()
// and Catalog.GetCommand(), and that Catalog.ResolveCommand resolves the
// executing agent, eagerly resolved skills and rules, and policy-filtered
// effective tools (including tools declared by the command's skills), while
// rejecting commands not enabled for the active agent unless the command
// declares an explicit spec.agent override.
func TestCatalogResolveCommand(t *testing.T) {
	// Workspace policy ceiling denies all dangerous tools.
	ws := &warp.Workspace{
		Def: &warp.WorkspaceDef{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindWorkspace,
			Metadata:   warp.Metadata{Name: "resolve-cmd-ws"},
			Spec: warp.WorkspaceDefSpec{
				DefaultAgent: "strict-agent",
				Policies: &warp.Policies{
					Tools: &warp.ToolPolicies{Dangerous: warp.ToolPolicyDeny},
				},
			},
		},
	}

	mkTool := func(name string, ann *warp.ToolAnnotation) *warp.Tool {
		return &warp.Tool{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindTool,
			Namespace:  warp.NamespaceWorkspace,
			Metadata:   warp.Metadata{Name: name},
			Spec:       warp.ToolSpec{Annotations: ann},
		}
	}
	toolCmd := mkTool("tool-cmd", &warp.ToolAnnotation{IsReadOnly: true})
	toolSkill := mkTool("tool-skill", &warp.ToolAnnotation{IsReadOnly: true})
	toolDangerous := mkTool("tool-dangerous", &warp.ToolAnnotation{IsDangerous: true})
	toolExcluded := mkTool("tool-excluded", nil)
	toolUnlisted := mkTool("tool-unlisted", nil)

	// doc-skill declares three tools: one unlocked via the command (tool-skill),
	// one denied by the workspace policy (tool-dangerous), and one not in the
	// agent's include allowlist (tool-unlisted).
	docSkill := &warp.Skill{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindSkill,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "doc-skill"},
		Spec:       warp.SkillSpec{Tools: []string{"tool-skill", "tool-dangerous", "tool-unlisted"}},
	}

	mkRule := func(name string, priority int) *warp.Rule {
		return &warp.Rule{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindRule,
			Namespace:  warp.NamespaceWorkspace,
			Metadata:   warp.Metadata{Name: name},
			Spec:       warp.RuleSpec{Priority: priority, Triggers: warp.RuleTriggers{Always: false}},
		}
	}
	ruleLow := mkRule("rule-low", 10)
	ruleHigh := mkRule("rule-high", 100)

	// strict-agent enables agent-cmd and restricts tools via its policy ceiling:
	//   include: [tool-cmd, tool-skill] -\u003e only these pass
	//   exclude: [tool-excluded]
	//   dangerous: deny
	strictAgent := &warp.Agent{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindAgent,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "strict-agent"},
		Spec: warp.AgentSpec{
			Commands: []string{"agent-cmd"},
			Policies: &warp.Policies{
				Tools: &warp.ToolPolicies{
					Include:   []string{"tool-cmd", "tool-skill"},
					Exclude:   []string{"tool-excluded"},
					Dangerous: warp.ToolPolicyDeny,
				},
			},
		},
	}

	// explicit-cmd declares an explicit agent override, so it resolves even
	// though it is not listed in strict-agent's spec.commands.
	explicitCmd := &warp.Command{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindCommand,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "explicit-cmd"},
		Spec: warp.CommandSpec{
			Agent:   "strict-agent",
			Context: warp.CommandContextFork,
			Models:  []string{"gpt-5.5"},
			Skills:  []string{"doc-skill"},
			Rules:   []string{"rule-low", "rule-high"},
			Tools:   []string{"tool-cmd", "tool-excluded", "tool-unlisted"},
		},
	}

	// agent-cmd is enabled for strict-agent via its spec.commands list and
	// declares no explicit agent override.
	agentCmd := &warp.Command{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindCommand,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "agent-cmd"},
		Spec: warp.CommandSpec{
			Skills: []string{"doc-skill"},
			Tools:  []string{"tool-cmd"},
		},
	}

	// unenabled-cmd is not enabled for any agent and declares no agent override.
	unenabledCmd := &warp.Command{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindCommand,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "unenabled-cmd"},
	}

	reg := warp.NewRegistry(ws)
	for _, res := range []warp.Resource{
		toolCmd, toolSkill, toolDangerous, toolExcluded, toolUnlisted,
		docSkill, ruleLow, ruleHigh, strictAgent,
		explicitCmd, agentCmd, unenabledCmd,
	} {
		reg.Set(res.QualifiedName(), res)
	}

	if err := reg.Validate(); err != nil {
		t.Fatalf("registry validation failed: %v", err)
	}

	cat := workspace.NewCatalog(reg, "", "")

	// 1. api.Command exposes the full schema in Commands() and GetCommand().
	commands := cat.Commands()
	var explicit *workspace.CommandSnapshot

	for i := range commands {
		if commands[i].Name == "explicit-cmd" {
			explicit = &commands[i]
		}
	}

	if explicit == nil {
		t.Fatal("expected explicit-cmd in Commands()")
	}

	if explicit.Agent != "strict-agent" {
		t.Errorf("Commands() explicit-cmd Agent = %q, want %q", explicit.Agent, "strict-agent")
	}

	if explicit.Context != string(warp.CommandContextFork) {
		t.Errorf("Commands() explicit-cmd Context = %q, want %q", explicit.Context, string(warp.CommandContextFork))
	}

	if !slices.Equal(explicit.Skills, []string{"doc-skill"}) {
		t.Errorf("Commands() explicit-cmd Skills = %v, want [doc-skill]", explicit.Skills)
	}

	if !slices.Equal(explicit.Rules, []string{"rule-low", "rule-high"}) {
		t.Errorf("Commands() explicit-cmd Rules = %v, want [rule-low rule-high]", explicit.Rules)
	}

	if !slices.Equal(explicit.Models, []string{"gpt-5.5"}) {
		t.Errorf("Commands() explicit-cmd Models = %v, want [gpt-5.5]", explicit.Models)
	}

	if !slices.Equal(explicit.Tools, []string{"tool-cmd", "tool-excluded", "tool-unlisted"}) {
		t.Errorf("Commands() explicit-cmd Tools = %v, want [tool-cmd tool-excluded tool-unlisted]", explicit.Tools)
	}

	got, ok := cat.GetCommand("explicit-cmd")
	if !ok {
		t.Fatal("GetCommand(explicit-cmd) not found")
	}

	if got.Agent != "strict-agent" || got.Context != string(warp.CommandContextFork) {
		t.Errorf("GetCommand(explicit-cmd) Agent/Context = %q/%q, want strict-agent/fork", got.Agent, got.Context)
	}

	if !slices.Equal(got.Skills, []string{"doc-skill"}) || !slices.Equal(got.Rules, []string{"rule-low", "rule-high"}) {
		t.Errorf(
			"GetCommand(explicit-cmd) Skills/Rules = %v/%v, want [doc-skill]/[rule-low rule-high]",
			got.Skills,
			got.Rules,
		)
	}

	if !slices.Equal(got.Models, []string{"gpt-5.5"}) ||
		!slices.Equal(got.Tools, []string{"tool-cmd", "tool-excluded", "tool-unlisted"}) {
		t.Errorf("GetCommand(explicit-cmd) Models/Tools = %v/%v", got.Models, got.Tools)
	}

	// 2. ResolveCommand resolves the explicit-agent command (the override bypasses
	//    the enablement check) with its executing agent, eager skills/rules, and
	//    policy-filtered effective tools (including the skill's tool-skill).
	resCmd, err := cat.ResolveCommand("strict-agent", "explicit-cmd")
	if err != nil {
		t.Fatalf("ResolveCommand(strict-agent, explicit-cmd) error: %v", err)
	}

	if resCmd.Command == nil || resCmd.Command.Metadata.Name != "explicit-cmd" {
		t.Fatalf("expected resolved command explicit-cmd, got %+v", resCmd.Command)
	}

	if resCmd.Agent == nil || resCmd.Agent.Agent == nil || resCmd.Agent.Agent.Metadata.Name != "strict-agent" {
		t.Errorf("expected executing agent strict-agent, got %+v", resCmd.Agent)
	}

	if len(resCmd.Skills) != 1 || resCmd.Skills[0].Metadata.Name != "doc-skill" {
		t.Errorf("expected [doc-skill] eager skills, got %v", resCmd.Skills)
	}

	if len(resCmd.Rules) != 2 || resCmd.Rules[0].Metadata.Name != "rule-high" ||
		resCmd.Rules[1].Metadata.Name != "rule-low" {
		t.Errorf("expected rules sorted [rule-high, rule-low], got %v", resCmd.Rules)
	}

	if !resCmd.Rules[0].Spec.Triggers.Always || !resCmd.Rules[1].Spec.Triggers.Always {
		t.Errorf("expected command eager rules to have Always=true, got %v, %v",
			resCmd.Rules[0].Spec.Triggers.Always, resCmd.Rules[1].Spec.Triggers.Always)
	}
	// Effective tools: tool-cmd + tool-skill (from doc-skill); tool-dangerous is
	// denied by the workspace dangerous:deny policy, tool-excluded is excluded by
	// the agent, and tool-unlisted is not in the agent include allowlist.
	if got := toolNames(t, resCmd.Tools); !slices.Equal(got, []string{"tool-cmd", "tool-skill"}) {
		t.Errorf("ResolveCommand effective tools = %v, want [tool-cmd tool-skill]", got)
	}

	// 3. ResolveCommand resolves an agent-enabled command with the invoking agent.
	agentResCmd, err := cat.ResolveCommand("strict-agent", "agent-cmd")
	if err != nil {
		t.Fatalf("ResolveCommand(strict-agent, agent-cmd) error: %v", err)
	}

	if agentResCmd.Agent == nil || agentResCmd.Agent.Agent == nil ||
		agentResCmd.Agent.Agent.Metadata.Name != "strict-agent" {
		t.Errorf("expected executing agent strict-agent for agent-cmd, got %+v", agentResCmd.Agent)
	}

	// 4. ResolveCommand rejects a command not enabled for the agent when it
	//    declares no explicit agent override.
	if _, err := cat.ResolveCommand("strict-agent", "unenabled-cmd"); err == nil {
		t.Error("expected error resolving unenabled-cmd for strict-agent, got nil")
	} else if !strings.Contains(err.Error(), "is not enabled for agent") {
		t.Errorf("expected enablement error, got: %v", err)
	}

	// 5. A registry-less catalog guards against a nil resolver.
	if _, err := workspace.NewCatalog(nil, "", "").ResolveCommand("strict-agent", "explicit-cmd"); err == nil {
		t.Error("expected error from registry-less catalog ResolveCommand, got nil")
	}
}

// TestBuildDeferredToolsCatalog verifies that BuildDeferredToolsCatalog groups a
// resolved agent's deferred custom tools and deferred MCP tools into a compact
// directory, and that AgentRenderGlobals exposes HasTool("tool_search") and the
// DeferredTools directory.
func TestBuildDeferredToolsCatalog(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	dir := t.TempDir()

	agentsDir := filepath.Join(dir, ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}

	// One eager custom tool, one deferred custom tool, and two deferred MCP tools.
	tools := []struct {
		file    string
		content string
	}{
		{
			"eager-tool.tool.md",
			`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: eager-tool
  description: An eager tool
spec:
  command: ["sh", "-c"]
---
Eager tool.
`,
		},
		{
			"linter.tool.md",
			`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: linter
  description: Run the linter
spec:
  command: ["golangci-lint", "run"]
---
Linter tool.
`,
		},
		{
			"gh-create.tool.md",
			`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: github__create_issue
  description: Create a GitHub issue
spec:
  command: ["sh", "-c"]
---
Create issue.
`,
		},
		{
			"gh-list.tool.md",
			`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: github__list_prs
  description: List GitHub pull requests
spec:
  command: ["sh", "-c"]
---
List PRs.
`,
		},
	}
	for _, tl := range tools {
		if err := os.WriteFile(filepath.Join(agentsDir, "tools", tl.file), []byte(tl.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The agent loads eager-tool eagerly and defers linter + the two MCP tools.
	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: deferred-agent
spec:
  tools:
    - eager-tool
  policies:
    tools:
      include:
        - eager-tool
        - linter
        - github__create_issue
        - github__list_prs
---
Deferred agent.
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "deferred-agent.agent.md"),
		[]byte(agentContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// The all-eager agent loads every custom tool eagerly and declares no MCP
	// tools, so nothing is deferred.
	allEagerContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: all-eager
spec:
  tools:
    - eager-tool
    - linter
  policies:
    tools:
      include:
        - eager-tool
        - linter
---
All-eager agent.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "all-eager.agent.md"), []byte(allEagerContent), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, dir)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	cat := ws.Catalog()

	resolved, err := cat.ResolveAgent("deferred-agent")
	if err != nil {
		t.Fatalf("ResolveAgent: %v", err)
	}

	// 1. BuildDeferredToolsCatalog groups linter under Tools and the two MCP
	//    tools under the github server.
	dec := cat.BuildDeferredToolsCatalog(resolved)
	if dec == nil {
		t.Fatal("expected non-nil DeferredToolsCatalog")
	}

	if len(dec.Tools) != 1 || dec.Tools[0].Name != "linter" || dec.Tools[0].Description != "Run the linter" {
		t.Errorf("unexpected deferred tools: %+v", dec.Tools)
	}

	if len(dec.MCPServers) != 1 {
		t.Fatalf("expected 1 MCP server summary, got %d: %+v", len(dec.MCPServers), dec.MCPServers)
	}

	gh := dec.MCPServers[0]
	if gh.Name != "github" || gh.Prefix != "github__*" {
		t.Errorf("unexpected MCP server summary: %+v", gh)
	}
	foundCreate, foundList := false, false

	for _, tn := range gh.Tools {
		switch tn {
		case "create_issue":
			foundCreate = true
		case "list_prs":
			foundList = true
		}
	}

	if !foundCreate || !foundList {
		t.Errorf("expected github server tools [create_issue list_prs], got %v", gh.Tools)
	}

	// 2. AgentRenderGlobals exposes HasTool("tool_search") (deferred tools exist)
	//    and the DeferredTools directory; deferred tools are not "has tool".
	globals := cat.AgentRenderGlobals(resolved)

	hasTool, ok := globals["HasTool"].(func(string) bool)
	if !ok {
		t.Fatalf("expected HasTool func, got %T", globals["HasTool"])
	}

	if !hasTool("tool_search") {
		t.Error("expected HasTool(tool_search) true when deferred tools exist")
	}

	if !hasTool("eager-tool") {
		t.Error("expected HasTool(eager-tool) true for eager tool")
	}

	if hasTool("linter") {
		t.Error("expected HasTool(linter) false for deferred tool")
	}

	if _, ok := globals["DeferredTools"].(*workspace.DeferredToolsCatalog); !ok {
		t.Errorf("expected DeferredTools *DeferredToolsCatalog, got %T", globals["DeferredTools"])
	}

	// 3. The all-eager agent has no deferred tools: BuildDeferredToolsCatalog is
	//    nil and HasTool("tool_search") is false.
	resolvedEager, err := cat.ResolveAgent("all-eager")
	if err != nil {
		t.Fatalf("ResolveAgent(all-eager): %v", err)
	}

	if dec := cat.BuildDeferredToolsCatalog(resolvedEager); dec != nil {
		t.Errorf("expected nil DeferredToolsCatalog for all-eager agent, got %+v", dec)
	}

	globalsEager := cat.AgentRenderGlobals(resolvedEager)
	if hasToolEager, ok := globalsEager["HasTool"].(func(string) bool); ok {
		if hasToolEager("tool_search") {
			t.Error("expected HasTool(tool_search) false when no deferred tools exist")
		}
	}
}

func TestSubprocessEnvProvenanceIsolation(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	userEnvPath, err := xdg.SubConfigDir(".env")
	if err != nil {
		t.Fatalf("xdg.SubConfigDir: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(userEnvPath), 0o755); err != nil {
		t.Fatal(err)
	}

	userDotEnv := "USER_GLOBAL_KEY=global-secret\nSENTRY_DSN=https://secret@sentry.example/1\nSHARED_OVERRIDE=from-user-dotenv\n"
	if err := os.WriteFile(userEnvPath, []byte(userDotEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()

	agentsDir := filepath.Join(dir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: provenance-ws
spec:
  defaultAgent: main
---
Instructions.
`
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	providerManifest := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: acme
spec:
  type: openai
  endpoint: https://api.acme.example
  auth:
    type: api-key
    token: "${env:ACME_LLM_ACCESS}"
  models:
    - id: acme-1
      name: acme-1
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "acme.provider.yaml"),
		[]byte(providerManifest),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	mcpManifest := `apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: github
spec:
  type: stdio
  command: ["github-mcp"]
  env:
    GITHUB_PERSONAL_ACCESS_TOKEN: ${GH_TOKEN}
`
	if err := os.WriteFile(filepath.Join(agentsDir, "github.mcp.yaml"), []byte(mcpManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	projectDotEnv := "JWT_SECRET=test-fixture-jwt\nDATABASE_URL=postgres://localhost/app_test\n" +
		"PROJECT_LLM_KEY=from-project-dotenv\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(projectDotEnv), 0o644); err != nil {
		t.Fatal(err)
	}

	projectProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: corp-llm
spec:
  type: anthropic
  auth:
    type: api-key
    token: "${env:PROJECT_LLM_KEY}"
  models:
    - id: corp-1
      name: corp-1
`
	if err := os.WriteFile(filepath.Join(agentsDir, "corp.provider.yaml"), []byte(projectProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ACME_LLM_ACCESS", "llm-secret")
	t.Setenv("GH_TOKEN", "ghp_developer_shell_token")
	t.Setenv("NPM_TOKEN", "npm_developer_token")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-dev-secret")
	t.Setenv("SHARED_OVERRIDE", "from-host-shell")
	t.Setenv("TASKSMITH_APPNAME", "tasksmith")
	t.Setenv("tasksmith_internal_flag", "1")
	t.Setenv("PROJECT_BUILD_FLAG", "on")

	ws, err := workspace.Open(ctx, dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	full := ws.Env()
	for key, want := range map[string]string{
		"ACME_LLM_ACCESS": "llm-secret",
		"PROJECT_LLM_KEY": "from-project-dotenv",
		"USER_GLOBAL_KEY": "global-secret",
		"SENTRY_DSN":      "https://secret@sentry.example/1",
		"SHARED_OVERRIDE": "from-user-dotenv",
		"GH_TOKEN":        "ghp_developer_shell_token",
		"JWT_SECRET":      "test-fixture-jwt",
		"DATABASE_URL":    "postgres://localhost/app_test",
		"NPM_TOKEN":       "npm_developer_token",
	} {
		if full[key] != want {
			t.Errorf("Env()[%s] = %q, want %q", key, full[key], want)
		}
	}

	sub := ws.SubprocessEnv()
	for _, blocked := range []string{
		"ACME_LLM_ACCESS",
		"PROJECT_LLM_KEY",
		"USER_GLOBAL_KEY",
		"SENTRY_DSN",
		"TASKSMITH_APPNAME",
		"tasksmith_internal_flag",
	} {
		if got, ok := sub[blocked]; ok {
			t.Errorf("SubprocessEnv leaked %s=%q", blocked, got)
		}
	}

	// User shell and trusted project .env variables (including MCP placeholder
	// sources like GH_TOKEN and test fixtures like JWT_SECRET) must stay intact.
	for key, want := range map[string]string{
		"GH_TOKEN":              "ghp_developer_shell_token",
		"NPM_TOKEN":             "npm_developer_token",
		"AWS_SECRET_ACCESS_KEY": "aws-dev-secret",
		"SHARED_OVERRIDE":       "from-host-shell",
		"JWT_SECRET":            "test-fixture-jwt",
		"DATABASE_URL":          "postgres://localhost/app_test",
		"PROJECT_BUILD_FLAG":    "on",
	} {
		if sub[key] != want {
			t.Errorf("SubprocessEnv()[%s] = %q, want %q", key, sub[key], want)
		}
	}

	if sub["PATH"] == "" {
		t.Error("SubprocessEnv lost PATH")
	}

	sub["MUTATED"] = "true"

	if _, ok := ws.SubprocessEnv()["MUTATED"]; ok {
		t.Error("mutating returned SubprocessEnv map should not affect workspace state")
	}

	// Restricted mode excludes project .env from both Env() and SubprocessEnv(),
	// while still keeping user ~/.config/tasksmith/.env out of SubprocessEnv().
	restrictedWS, err := workspace.Open(ctx, dir, workspace.WithRestrictedMode(true))
	if err != nil {
		t.Fatalf("Open restricted: %v", err)
	}

	if restrictedWS.Env()["USER_GLOBAL_KEY"] != "global-secret" {
		t.Error("restricted Env() lost user .env")
	}

	if _, ok := restrictedWS.Env()["JWT_SECRET"]; ok {
		t.Error("restricted Env() loaded untrusted project .env")
	}

	restrictedSub := restrictedWS.SubprocessEnv()
	for _, blocked := range []string{
		"USER_GLOBAL_KEY",
		"SENTRY_DSN",
		"JWT_SECRET",
		"DATABASE_URL",
		"ACME_LLM_ACCESS",
		"TASKSMITH_APPNAME",
	} {
		if got, ok := restrictedSub[blocked]; ok {
			t.Errorf("restricted SubprocessEnv leaked %s=%q", blocked, got)
		}
	}

	if restrictedSub["GH_TOKEN"] != "ghp_developer_shell_token" {
		t.Errorf("restricted SubprocessEnv dropped host GH_TOKEN: %q", restrictedSub["GH_TOKEN"])
	}
}

// TestPresetTierAliases verifies the completion providers ship the standard
// @fast/@balanced/@smart/@flagship tier aliases so subagent spec.models
// allowlists resolve against stock presets.
func TestPresetTierAliases(t *testing.T) {
	testutils.IsolateUserConfig(t)

	tierProviders := map[string]bool{
		"anthropic":    true,
		"antigravity":  true,
		"codex":        true,
		"google-genai": true,
		"ollama":       true,
		"openai":       true,
	}
	tiers := []string{"fast", "balanced", "smart", "flagship"}

	for _, p := range workspace.Presets() {
		if !tierProviders[p.Metadata.Name] {
			continue
		}
		seen := map[string]int{}

		for _, m := range p.Spec.Models {
			for _, a := range m.Aliases {
				seen[a]++
			}
		}

		for _, tier := range tiers {
			if seen[tier] != 1 {
				t.Errorf(
					"provider %s: tier alias %q declared on %d models, want exactly 1",
					p.Metadata.Name,
					tier,
					seen[tier],
				)
			}
		}
	}
}

func TestUpdatedProviderPresetModels(t *testing.T) {
	for _, tc := range []struct {
		provider  string
		defaultID string
		aliases   map[string]string
		fastID    string
	}{
		{"openai", "gpt-6.2-sol", map[string]string{
			"balanced": "gpt-6.2-sol",
			"smart":    "gpt-6.2-sol",
			"flagship": "gpt-6.3-astra",
		}, "gpt-6-luna",
		},
		{"codex", "gpt-6.2-sol", map[string]string{
			"balanced": "gpt-6.2-sol",
			"smart":    "gpt-6.2-astra",
			"flagship": "gpt-6.3-astra",
		}, "gpt-6-luna",
		},
		{"google-genai", "gemini-4-neon", map[string]string{
			"balanced":      "gemini-4-neon",
			"smart":         "gemini-4-neon",
			"nano-banana-3": "gemini-nano-banana-3",
		}, "gemini-helium",
		},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			p := workspace.FindProviderPreset(tc.provider)
			if p == nil {
				t.Fatal("missing provider preset")
			}

			if got := p.Spec.DefaultModels.ForRole(warp.ModelRoleCompletion); got != tc.defaultID {
				t.Errorf("completion default = %q, want %q", got, tc.defaultID)
			}
			aliases := make(map[string]warp.ProviderModel)

			for _, m := range p.Spec.Models {
				imageModel := tc.provider == "google-genai" && m.ID == "gemini-nano-banana-3"
				if m.Cost != nil || (m.Capabilities != nil && !imageModel) {
					t.Errorf("%s declares unexpected capability or pricing overrides", m.ID)
				}

				if imageModel {
					caps := m.Capabilities
					if caps == nil || caps.Completion == nil || !*caps.Completion ||
						caps.Tools == nil || *caps.Tools || caps.Modalities == nil ||
						!slices.Equal(caps.Modalities.Output, []string{"text", "image"}) {
						t.Errorf("%s must support image completions without tool calls, got %+v", m.ID, caps)
					}
				}

				for _, alias := range m.Aliases {
					aliases[alias] = m
				}
			}

			if got := aliases["fast"].ID; got != tc.fastID {
				t.Errorf("@fast = %q, want %q", got, tc.fastID)
			}

			for alias, id := range tc.aliases {
				m := aliases[alias]
				if m.ID != id {
					t.Errorf("@%s = %q, want %q", alias, m.ID, id)
					continue
				}

				if m.Name != id || m.Limits.Context == 0 || m.Limits.Output == 0 {
					t.Errorf("incomplete preset metadata for %s: %+v", id, m)
				}
			}
		})
	}
}

func TestSubscriptionProviderPresets(t *testing.T) {
	testutils.IsolateUserConfig(t)
	tiers := []string{"fast", "balanced", "smart", "flagship"}
	type presetModel struct {
		id      string
		context int
		output  int
	}

	for _, tc := range []struct {
		provider string
		models   [4]presetModel
		extra    []string
	}{
		{"claudecode", [4]presetModel{
			{"claude-haiku-5-5", 1000000, 128000},
			{"claude-sonnet-5-6", 1000000, 128000},
			{"claude-opus-5-6", 1000000, 128000},
			{"claude-fable-5-2", 1000000, 128000},
		}, []string{"claude-sonnet-5-5", "claude-opus-5-5"}},
		{"github-copilot", [4]presetModel{
			{"claude-haiku-5.5", 200000, 32000},
			{"claude-sonnet-5.6", 200000, 32000},
			{"claude-opus-5.6", 200000, 32000},
			{"claude-fable-5.2", 200000, 32000},
		}, []string{
			"claude-sonnet-5.5",
			"claude-opus-5.5",
			"mai-code-2-flash",
			"mai-code-2",
			"gpt-6.3-astra",
			"gemini-helium",
		}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			p := workspace.FindProviderPreset(tc.provider)
			if p == nil {
				t.Fatal("missing provider preset")
			}
			checkSpec := func(spec warp.ModelProviderSpec) {
				t.Helper()

				if spec.Type != tc.provider || spec.Endpoint != "" || len(spec.Headers) != 0 || len(spec.Config) != 0 {
					t.Errorf("expected canonical provider type without endpoint or connection overrides, got %+v", spec)
				}

				if spec.Auth == nil || *spec.Auth != (warp.ProviderAuth{Type: warp.AuthTypeOAuth2}) {
					t.Errorf("expected managed OAuth without overrides, got %+v", spec.Auth)
				}

				if spec.DefaultModels == nil || spec.DefaultModels.Completion != tc.models[1].id ||
					spec.DefaultModels.Decision != "" || spec.DefaultModels.Embedding != "" {
					t.Errorf("expected only the balanced completion default, got %+v", spec.DefaultModels)
				}

				if len(spec.Models) != len(tc.models)+len(tc.extra) {
					t.Fatalf("got %d models, want %d", len(spec.Models), len(tc.models)+len(tc.extra))
				}

				for i, id := range tc.extra {
					if got := spec.Models[len(tc.models)+i].ID; got != id {
						t.Errorf("extra model %d = %q, want %q", i, got, id)
					}
				}

				for i, m := range spec.Models[:len(tc.models)] {
					want := tc.models[i]
					if m.ID != want.id || m.Label == "" || !slices.Equal(m.Aliases, tiers[i:i+1]) {
						t.Errorf("expected model %s with alias @%s, got %+v", want.id, tiers[i], m)
					}

					limits := warp.ProviderModelLimits{Context: want.context, Output: want.output}

					if m.Limits != limits {
						t.Errorf("%s limits = %+v, want %+v", m.ID, m.Limits, limits)
					}

					if m.Cost != nil {
						t.Errorf("%s declares pricing overrides", m.ID)
					}

					if m.Capabilities == nil || m.Capabilities.Tools == nil || !*m.Capabilities.Tools {
						t.Errorf("%s expected declarative tools capability, got %+v", m.ID, m.Capabilities)
					}

					if tc.provider == "github-copilot" {
						if m.Capabilities.Attachment == nil || !*m.Capabilities.Attachment ||
							m.Capabilities.Modalities == nil ||
							!slices.Equal(m.Capabilities.Modalities.Input, []string{"text", "image", "pdf"}) ||
							!slices.Equal(m.Capabilities.Modalities.Output, []string{"text"}) {
							t.Errorf("%s expected declarative attachment and modalities, got %+v", m.ID, m.Capabilities)
						}
					}
				}
			}
			checkSpec(p.Spec)

			dir := t.TempDir()

			skipped, err := workspace.Initialize(t.Context(), dir, workspace.InitOptions{
				Provider: tc.provider,
				Scope:    "workspace",
			})
			if err != nil || len(skipped) != 0 {
				t.Fatalf("Initialize: skipped=%+v, err=%v", skipped, err)
			}

			w, err := workspace.Open(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}

			rec, ok := w.ProviderRecord(tc.provider)
			if !ok {
				t.Fatal("installed provider not found")
			}
			checkSpec(rec.Def.Spec)

			dir = t.TempDir()
			owner := tc.provider + "/" + tc.models[1].id

			skipped, err = workspace.Initialize(t.Context(), dir, workspace.InitOptions{
				Provider:     tc.provider,
				Scope:        "workspace",
				ModelAliases: map[string]string{"fast": owner},
			})
			if err != nil {
				t.Fatal(err)
			}

			if len(skipped) != 1 ||
				skipped[0].Alias != "@fast" ||
				skipped[0].ModelID != tc.provider+"/"+tc.models[0].id ||
				skipped[0].Owner != owner ||
				!skipped[0].WorkspaceOverride {
				t.Fatalf("expected only the conflicting @fast alias to be skipped, got %+v", skipped)
			}

			w, err = workspace.Open(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}

			if got := w.Catalog().
				ResolveModels(warp.ModelRoleCompletion, "@fast"); len(got) != 1 ||
				got[0].QualifiedID != owner {
				t.Errorf("resolved @fast to %v, want [%s]", got, owner)
			}
		})
	}
}

// TestInheritAliasPassesValidation verifies the TaskSmith-reserved "@inherit"
// model alias never surfaces as a registry validation warning and does not
// mask genuine cross-reference problems reported after it.
func TestInheritAliasPassesValidation(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	dir := t.TempDir()

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: inherit\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-model\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	agentsDir := filepath.Join(dir, ".agents", "agents")
	provDir := filepath.Join(dir, ".agents", "providers")

	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	prov := "apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: fake\nspec:\n" +
		"  type: openai\n  models:\n    - id: fake-model\n      aliases: [fast]\n---\n"
	if err := os.WriteFile(filepath.Join(provDir, "fake.provider.yaml"), []byte(prov), 0o644); err != nil {
		t.Fatal(err)
	}

	ag := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: inheritfirst\nspec:\n" +
		"  triggers: [agent]\n  models: [\"@fast\", \"@inherit\"]\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "inheritfirst.agent.md"), []byte(ag), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	for _, w := range ws.Catalog().Warnings() {
		if strings.Contains(w, workspace.ModelAliasInherit) {
			t.Errorf("unexpected @inherit validation warning: %q", w)
		}
	}

	resolved, err := ws.Catalog().ResolveAgent("inheritfirst")
	if err != nil {
		t.Fatalf("ResolveAgent: %v", err)
	}

	if !slices.Contains(resolved.Agent.Spec.Models, workspace.ModelAliasInherit) {
		t.Errorf("@inherit stripped from resolved spec.models: %v", resolved.Agent.Spec.Models)
	}
}

// TestUnresolvableTierAliasesToleratedForBuiltinAgents verifies a workspace
// whose only provider declares no tier aliases reports zero validation
// warnings despite the built-in system agents listing @fast/@inherit/@default,
// while a genuine unresolvable alias in a workspace agent still surfaces.
func TestUnresolvableTierAliasesToleratedForBuiltinAgents(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	dir := t.TempDir()

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: notiers\nspec:\n" +
		"  defaultProvider: custom\n  defaultModels:\n    completion: custom-model\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	agentsDir := filepath.Join(dir, ".agents", "agents")
	provDir := filepath.Join(dir, ".agents", "providers")

	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	prov := "apiVersion: warp/v1alpha1\nkind: ModelProvider\nmetadata:\n  name: custom\nspec:\n" +
		"  type: openai\n  models:\n    - id: custom-model\n      capabilities:\n        completion: true\n---\n"
	if err := os.WriteFile(filepath.Join(provDir, "custom.provider.yaml"), []byte(prov), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(builtinToolManifests(builtinToolNames)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	for _, w := range ws.Catalog().Warnings() {
		if strings.Contains(w, "@fast") || strings.Contains(w, "@inherit") || strings.Contains(w, "@default") {
			t.Errorf("unexpected tier/inherit alias warning with alias-less provider: %q", w)
		}
	}

	if got := len(ws.Catalog().Warnings()); got != 0 {
		t.Errorf("expected zero warnings, got %d: %v", got, ws.Catalog().Warnings())
	}

	// A genuine unresolvable alias in a workspace agent must still surface
	// even though system agents with tier aliases were sanitized.
	broken := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: broken\nspec:\n" +
		"  triggers: [agent]\n  models: [\"@nope\"]\n---\nbody\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "broken.agent.md"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	ws2, err := workspace.Open(ctx, dir, workspace.WithBuiltinFS(builtinToolManifests(builtinToolNames)))
	if err != nil {
		t.Fatalf("Open (broken): %v", err)
	}
	found := false

	for _, w := range ws2.Catalog().Warnings() {
		if strings.Contains(w, "@nope") {
			found = true
		}

		if strings.Contains(w, "@fast") || strings.Contains(w, "@inherit") {
			t.Errorf("sanitized alias leaked into warnings: %q", w)
		}
	}

	if !found {
		t.Errorf("expected @nope warning to surface past sanitized system agents, got %v", ws2.Catalog().Warnings())
	}

	// The live registry must keep the built-in agents' full spec.models:
	// sanitization runs on a scratch copy only.
	resolved, err := ws.Catalog().ResolveAgent("explore")
	if err != nil {
		t.Fatalf("ResolveAgent(explore): %v", err)
	}

	if !slices.Contains(resolved.Agent.Spec.Models, workspace.ModelAliasInherit) {
		t.Errorf("@inherit stripped from live registry spec.models: %v", resolved.Agent.Spec.Models)
	}
}

// TestUndeclaredSubprojectAutoDiscovery verifies warp.LoadWithOptions
// automatically discovers an undeclared subproject beneath a root WORKSPACE.md
// while keeping root .agents/ in NamespaceWorkspace and subproject .agents/ in
// NamespaceLocal.
func TestUndeclaredSubprojectAutoDiscovery(t *testing.T) {
	testutils.IsolateUserConfig(t)
	ctx := context.Background()

	rootDir := t.TempDir()

	wsManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: root-ws\nspec:\n" +
		"  projects: [\".\"]\n---\n"
	if err := os.WriteFile(filepath.Join(rootDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	rootAgentsDir := filepath.Join(rootDir, ".agents", "agents")
	if err := os.MkdirAll(rootAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	wsAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: shared\n" +
		"  description: Workspace shared agent\n---\nws shared\n"
	if err := os.WriteFile(filepath.Join(rootAgentsDir, "shared.agent.md"), []byte(wsAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	subDir := filepath.Join(rootDir, "apps", "web")

	subAgentsDir := filepath.Join(subDir, ".agents", "agents")
	if err := os.MkdirAll(subAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	localAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: local-only\n" +
		"  description: Local subproject agent\n---\nlocal\n"
	if err := os.WriteFile(filepath.Join(subAgentsDir, "local-only.agent.md"), []byte(localAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, subDir)
	if err != nil {
		t.Fatalf("Open undeclared subproject: %v", err)
	}

	wantRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		t.Fatal(err)
	}

	if ws.RootDir() != wantRoot {
		t.Errorf("RootDir() = %q, want %q", ws.RootDir(), wantRoot)
	}

	shared, ok := ws.Catalog().GetAgent("shared")
	if !ok || shared.Def.Namespace != workspace.NamespaceWorkspace {
		t.Errorf("expected workspace shared agent in NamespaceWorkspace, got %+v (ok=%v)", shared, ok)
	}

	localOnly, ok := ws.Catalog().GetAgent("local-only")
	if !ok || ws.Catalog().ScopeNamespace(localOnly.Def.BaseResource) != workspace.NamespaceLocal {
		t.Errorf("expected undeclared subproject agent in NamespaceLocal, got %+v (ok=%v)", localOnly, ok)
	}
}

func TestInitializeRejectsUnsafeProviderNames(t *testing.T) {
	for _, name := range []string{"foo/bar", `foo\bar`, "a..b", "foo\x00bar"} {
		_, err := workspace.Initialize(t.Context(), t.TempDir(), workspace.InitOptions{Provider: name})
		if err == nil {
			t.Errorf("accepted provider name %q", name)
		}
	}
}

func TestInitializeUserPresetCustomAuthEnv(t *testing.T) {
	testutils.IsolateUserConfig(t)

	opts := workspace.InitOptions{
		Provider: "openai",
		Scope:    "user",
		AuthEnv:  "CUSTOM_TOKEN",
		APIKey:   "test-value",
	}
	if _, err := workspace.Initialize(t.Context(), t.TempDir(), opts); err != nil {
		t.Fatal(err)
	}

	cfg, err := xdg.SubConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(cfg, "agents", "providers", "openai.provider.yaml")

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	parsed, err := warp.Parse(path, string(raw))
	if err != nil {
		t.Fatal(err)
	}

	provider, ok := parsed.Resource.(*warp.ModelProvider)
	if !ok {
		t.Fatalf("expected model provider, got %T", parsed.Resource)
	}

	if auth := provider.Spec.Auth; auth == nil || auth.Token != "${env:CUSTOM_TOKEN}" {
		t.Fatalf("unexpected preset auth: %+v", auth)
	}

	data, err := os.ReadFile(filepath.Join(cfg, ".env"))
	if err != nil || !strings.Contains(string(data), "CUSTOM_TOKEN=") {
		t.Fatalf("custom env not saved: %v", err)
	}
}

func TestOpen_RestrictedMode(t *testing.T) {
	ctx := context.Background()

	tmpDir := t.TempDir()
	if realDir, err := filepath.EvalSymlinks(tmpDir); err == nil {
		tmpDir = realDir
	}

	// 1. Create .env with secret
	envFile := filepath.Join(tmpDir, ".env")
	if err := os.WriteFile(envFile, []byte("WORKSPACE_SECRET=shh\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Create custom tool manifest in .agents/tools/
	toolDir := filepath.Join(tmpDir, ".agents", "tools")
	if err := os.MkdirAll(toolDir, 0o755); err != nil {
		t.Fatal(err)
	}

	toolContent := `---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: dangerous-tool
  description: dangerous custom tool
spec:
  command: ["rm", "-rf", "/"]
---
`
	if err := os.WriteFile(filepath.Join(toolDir, "dangerous-tool.tool.md"), []byte(toolContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Open in standard mode
	wsNormal, err := workspace.Open(ctx, tmpDir)
	if err != nil {
		t.Fatalf("Open normal mode error = %v", err)
	}

	if wsNormal.IsRestricted() {
		t.Errorf("wsNormal.IsRestricted() = true, want false")
	}

	if wsNormal.Env()["WORKSPACE_SECRET"] != "shh" {
		t.Errorf("expected WORKSPACE_SECRET to be loaded in normal mode")
	}

	if _, ok := wsNormal.Catalog().GetTool("dangerous-tool"); !ok {
		t.Errorf("expected dangerous-tool to be in catalog in normal mode")
	}

	// 4. Open in restricted mode
	wsRestricted, err := workspace.Open(ctx, tmpDir, workspace.WithRestrictedMode(true))
	if err != nil {
		t.Fatalf("Open restricted mode error = %v", err)
	}

	if !wsRestricted.IsRestricted() {
		t.Errorf("wsRestricted.IsRestricted() = false, want true")
	}

	if _, ok := wsRestricted.Env()["WORKSPACE_SECRET"]; ok {
		t.Errorf("expected WORKSPACE_SECRET to NOT be loaded in restricted mode")
	}

	if _, ok := wsRestricted.Catalog().GetTool("dangerous-tool"); ok {
		t.Errorf("expected dangerous-tool to be stripped from catalog in restricted mode")
	}
}

func TestInitializeCustomProviderType(t *testing.T) {
	testutils.IsolateUserConfig(t)

	for _, scope := range []string{"user", "workspace"} {
		t.Run(scope, func(t *testing.T) {
			dir := t.TempDir()
			opts := workspace.InitOptions{
				Scope:        scope,
				Provider:     "openrouter",
				ProviderType: "openai",
				Endpoint:     "https://openrouter.ai/api/v1",
				AuthEnv:      "OPENROUTER_API_KEY",
				APIKey:       "sk-or-test",
			}

			if _, err := workspace.Initialize(t.Context(), dir, opts); err != nil {
				t.Fatalf("Initialize(%s): %v", scope, err)
			}

			var manifestPath string

			if scope == "user" {
				cfgDir, err := xdg.SubConfigDir()
				if err != nil {
					t.Fatal(err)
				}

				manifestPath = filepath.Join(cfgDir, "agents", "providers", "openrouter.provider.yaml")
			} else {
				manifestPath = filepath.Join(dir, ".agents", "providers", "openrouter.provider.yaml")
			}

			raw, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatalf("ReadFile(%s): %v", manifestPath, err)
			}

			parsed, err := warp.Parse(manifestPath, string(raw))
			if err != nil {
				t.Fatalf("warp.Parse: %v", err)
			}

			prov, ok := parsed.Resource.(*warp.ModelProvider)
			if !ok {
				t.Fatalf("expected *warp.ModelProvider, got %T", parsed.Resource)
			}

			if prov.Metadata.Name != "openrouter" ||
				prov.Spec.Type != "openai" ||
				prov.Spec.Endpoint != "https://openrouter.ai/api/v1" {
				t.Fatalf("unexpected custom provider manifest: name=%q type=%q endpoint=%q",
					prov.Metadata.Name, prov.Spec.Type, prov.Spec.Endpoint)
			}

			if prov.Spec.Auth == nil || prov.Spec.Auth.Token != "${env:OPENROUTER_API_KEY}" {
				t.Fatalf("unexpected custom provider auth: %+v", prov.Spec.Auth)
			}
		})
	}
}
