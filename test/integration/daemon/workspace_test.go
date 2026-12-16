package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
	"github.com/masterkeysrd/tasksmith/test/testutil"
	"github.com/masterkeysrd/warp"
)

func TestSubdirectorySharesCanonicalWorkspaceRuntime(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// Write a WORKSPACE.md sentinel in wsDir and create a nested subdirectory
	wsManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: root-ws\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatalf("WriteFile WORKSPACE.md: %v", err)
	}

	subDir := filepath.Join(wsDir, "cmd", "subapp")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll subDir: %v", err)
	}

	// Create session using wsDir
	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Root Session"})
	if err != nil {
		t.Fatalf("CreateSession at root: %v", err)
	}

	// Query ListSessions and GetSession using subDir -> must resolve to the same workspace runtime!
	subCLI := cli.WithCWD(subDir)

	list, err := subCLI.ListSessions(ctx)
	if err != nil {
		t.Fatalf("ListSessions from subDir: %v", err)
	}

	if len(list) != 1 || list[0].ID != sess.ID {
		t.Fatalf("ListSessions from subDir = %+v, want [%s]", list, sess.ID)
	}

	got, err := subCLI.GetSession(ctx, sess.ID)
	if err != nil || got.ID != sess.ID {
		t.Fatalf("GetSession from subDir = (%+v, %v)", got, err)
	}

	// Verify Health reports only 1 open workspace (the canonical root)
	health, err := cli.Health(ctx)
	if err != nil {
		t.Fatalf("Health: %v", err)
	}

	if len(health.Workspaces) != 1 {
		t.Fatalf("expected 1 canonical workspace in Health, got %v", health.Workspaces)
	}

	// Subscribe using subDir and Send using wsDir -> subscriber must receive events!
	subCtx, cancelSub := context.WithCancel(ctx)
	defer cancelSub()

	doneCh := make(chan struct{}, 1)
	subReady := make(chan struct{})

	go func() {
		for ev, sErr := range subCLI.EventsWithReady(
			subCtx, "", "", func(string) { close(subReady) },
			api.SessionStreamTopic(sess.ID),
		) {
			if sErr != nil {
				return
			}

			if ev.Type == api.EventCompleted {
				doneCh <- struct{}{}
				return
			}
		}
	}()

	select {
	case <-subReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subDir sub ready")
	}

	if err := cli.Send(ctx, sess.ID, api.SendRequest{Content: "hello from root"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for completed SSE event when subscribed via subDir")
	}
}

func TestWorkspaceAgentsModelsEndpoints(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// 1. GetWorkspace
	ws, err := cli.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}

	if ws.RootDir != wsDir {
		t.Errorf("ws.RootDir = %q, want %q", ws.RootDir, wsDir)
	}

	if ws.CWD != wsDir {
		t.Errorf("ws.CWD = %q, want %q", ws.CWD, wsDir)
	}

	if ws.DefaultAgent == "" {
		t.Errorf("ws.DefaultAgent should not be empty")
	}

	if !ws.SandboxMode.IsValid() {
		t.Errorf("ws.SandboxMode = %q, want native or local", ws.SandboxMode)
	}

	// 2. ListAgents
	agents, err := cli.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}

	if len(agents) == 0 {
		t.Fatalf("expected at least 1 agent, got 0")
	}
	var foundMain bool

	for _, ag := range agents {
		if ag.Name == "main" {
			foundMain = true
			break
		}
	}

	if !foundMain {
		t.Errorf("expected 'main' agent in ListAgents: %+v", agents)
	}

	// 3. GetAgent (found & 404)
	ag, err := cli.GetAgent(ctx, "main")
	if err != nil {
		t.Fatalf("GetAgent('main'): %v", err)
	}

	if ag.Name != "main" {
		t.Errorf("ag.Name = %q, want 'main'", ag.Name)
	}

	var apiErr *api.Error
	if _, err := cli.GetAgent(
		ctx,
		"nonexistent-agent",
	); !errors.As(err, &apiErr) ||
		apiErr.Kind != api.ErrKindNotFound {
		t.Errorf("GetAgent non-existent = %v, want 404 APIError", err)
	}

	// 4. ListModels
	models, err := cli.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	_ = models

	// 5. GetModel with bare name and qualified name (fallback / custom unlisted resolution)
	m1, err := cli.GetModel(ctx, "custom-model")
	if err != nil {
		t.Fatalf("GetModel('custom-model'): %v", err)
	}

	if m1.ID != "fake/custom-model" || m1.Provider != "fake" || m1.Name != "custom-model" ||
		m1.Label != "custom-model" {
		t.Errorf("m1 = %+v, want qualified custom-model", m1)
	}

	m2, err := cli.GetModel(ctx, "ollama/qwen3.8")
	if err != nil {
		t.Fatalf("GetModel('ollama/qwen3.8'): %v", err)
	}

	if m2.ID != "ollama/qwen3.8" || m2.Provider != "ollama" || m2.Name != "qwen3.8" {
		t.Errorf("m2 = %+v, want qualified model", m2)
	}
}

func TestWorkspacePermissionsEndpoints(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()

	// 1. Initial Permissions (empty)
	perms, err := cli.Permissions(ctx)
	if err != nil {
		t.Fatalf("Permissions: %v", err)
	}

	if len(perms.Project.Allow) != 0 || len(perms.Global.Allow) != 0 {
		t.Fatalf("expected empty initial permissions, got %+v", perms)
	}

	// 2. Add Project Allow Rule
	addResp, err := cli.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeProject,
		Effect: api.EffectAllow,
		Rule:   "bash(go *)",
	})
	if err != nil {
		t.Fatalf("AddPermissionRule (project allow): %v", err)
	}

	if !slices.Contains(addResp.Project.Allow, "bash(go *)") {
		t.Fatalf("expected bash(go *) in project allow, got %v", addResp.Project.Allow)
	}

	// 3. Add Global Deny Rule
	addGlobResp, err := cli.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeGlobal,
		Effect: api.EffectDeny,
		Rule:   "bash(rm *)",
	})
	if err != nil {
		t.Fatalf("AddPermissionRule (global deny): %v", err)
	}

	if !slices.Contains(addGlobResp.Global.Deny, "bash(rm *)") {
		t.Fatalf("expected bash(rm *) in global deny, got %v", addGlobResp.Global.Deny)
	}

	// 4. Verify Permissions endpoint reflects both
	pResp, err := cli.Permissions(ctx)
	if err != nil {
		t.Fatalf("Permissions after add: %v", err)
	}

	if !slices.Contains(pResp.Project.Allow, "bash(go *)") {
		t.Errorf("expected bash(go *) in project allow, got %v", pResp.Project.Allow)
	}

	if !slices.Contains(pResp.Global.Deny, "bash(rm *)") {
		t.Errorf("expected bash(rm *) in global deny, got %v", pResp.Global.Deny)
	}

	// 5. Remove Project Rule
	delResp, err := cli.RemovePermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeProject,
		Effect: api.EffectAllow,
		Rule:   "bash(go *)",
	})
	if err != nil {
		t.Fatalf("RemovePermissionRule: %v", err)
	}

	if slices.Contains(delResp.Project.Allow, "bash(go *)") {
		t.Errorf("expected bash(go *) removed from project allow, got %v", delResp.Project.Allow)
	}

	// 6. Validation errors (invalid rule, invalid scope, invalid effect)
	var apiErr *api.Error
	if _, err := cli.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeProject,
		Effect: api.EffectAllow,
		Rule:   "invalid-rule-format",
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 Bad Request for invalid rule format, got %v", err)
	}

	if _, err := cli.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  "unknown-scope",
		Effect: api.EffectAllow,
		Rule:   "bash(*)",
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 Bad Request for invalid scope, got %v", err)
	}

	if _, err := cli.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeProject,
		Effect: "unknown-effect",
		Rule:   "bash(*)",
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 Bad Request for invalid effect, got %v", err)
	}
}

func TestWorkspaceSandboxEndpoints(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()

	// 1. Initial sandbox posture: empty scopes over the built-in defaults.
	resp, err := cli.GetSandbox(ctx)
	if err != nil {
		t.Fatalf("GetSandbox: %v", err)
	}

	if resp.Global.Mode != "" || resp.Project.Mode != "" {
		t.Errorf("expected empty stored scopes, got global=%+v project=%+v", resp.Global, resp.Project)
	}

	if resp.Effective.AllowUnsandboxed == nil || !*resp.Effective.AllowUnsandboxed {
		t.Errorf("expected allowUnsandboxed true in trusted workspace effective settings, got %+v", resp.Effective)
	}

	if resp.ResolvedPaths.WorkDir == "" {
		t.Errorf("expected resolved workDir, got %+v", resp.ResolvedPaths)
	}

	if want := sandbox.Availability(); resp.Availability != want {
		t.Errorf("availability = %+v, want host probe %+v", resp.Availability, want)
	}

	if resp.Restricted {
		t.Errorf("expected unrestricted workspace posture, got restricted=true")
	}

	// 2. PUT project scope persists settings and reflects them in the response.
	putResp, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope: api.ScopeProject,
		Settings: api.SandboxSettings{
			Mode:             api.SandboxLocal,
			ExcludedCommands: []string{"git commit *"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateSandbox (project): %v", err)
	}

	if putResp.Project.Mode != api.SandboxLocal || !slices.Contains(putResp.Project.ExcludedCommands, "git commit *") {
		t.Errorf("project scope = %+v, want mode local with git commit exclusion", putResp.Project)
	}

	if putResp.Effective.Mode != api.SandboxLocal {
		t.Errorf("effective mode = %q, want local", putResp.Effective.Mode)
	}

	// 3. PUT global scope locks allowUnsandboxed off; the project scope can no
	//    longer widen it back (monotonic lock).
	lockedOff := false
	relaxedOn := true

	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeGlobal,
		Settings: api.SandboxSettings{AllowUnsandboxed: &lockedOff},
	}); err != nil {
		t.Fatalf("UpdateSandbox (global lock): %v", err)
	}

	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeProject,
		Settings: api.SandboxSettings{Mode: api.SandboxLocal, AllowUnsandboxed: &relaxedOn},
	}); err != nil {
		t.Fatalf("UpdateSandbox (project relax attempt): %v", err)
	}

	locked, err := cli.GetSandbox(ctx)
	if err != nil {
		t.Fatalf("GetSandbox after lock: %v", err)
	}

	if locked.Effective.AllowUnsandboxed == nil || *locked.Effective.AllowUnsandboxed {
		t.Errorf("expected global allowUnsandboxed:false lock to hold, got %+v", locked.Effective)
	}

	if len(locked.Effective.ExcludedCommands) != 0 {
		t.Errorf("expected exclusions disabled under allowUnsandboxed lock, got %v", locked.Effective.ExcludedCommands)
	}

	// 4. Validation errors surface as 400 Bad Request.
	var apiErr *api.Error
	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope: "unknown-scope",
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 for invalid scope, got %v", err)
	}

	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeProject,
		Settings: api.SandboxSettings{Mode: "docker"},
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 for invalid mode, got %v", err)
	}

	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope: api.ScopeGlobal,
		Settings: api.SandboxSettings{
			Filesystem: api.SandboxFilesystemSettings{AllowWrite: []string{"relative/path"}},
		},
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 for relative path in global scope, got %v", err)
	}

	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope: api.ScopeProject,
		Settings: api.SandboxSettings{
			Network: api.SandboxNetworkSettings{AllowedDomains: []string{"not a domain/"}},
		},
	}); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 for invalid domain pattern, got %v", err)
	}
}

func TestCustomWorkspaceProvidersAndEffort(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// Create workspace manifest declaring custom default agent
	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: configured-ws
spec:
  defaultAgent: custom-agent
---
Workspace instructions.
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatalf("WriteFile WORKSPACE.md: %v", err)
	}

	agentsDir := filepath.Join(wsDir, ".agents")

	provDir := filepath.Join(agentsDir, "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatalf("MkdirAll provDir: %v", err)
	}

	// Provider with model thinking capability (effort)
	provYAML := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: my-ollama
spec:
  type: ollama
  defaultModels:
    completion: qwen3.8
  models:
    - id: qwen3.8
      name: qwen3.8
      label: "Qwen 3.8"
      capabilities:
        completion: true
        thinking:
          - type: effort
            default: high
            allowedEfforts: ["low", "medium", "high"]
`
	if err := os.WriteFile(filepath.Join(provDir, "ollama.yaml"), []byte(provYAML), 0o644); err != nil {
		t.Fatalf("WriteFile ollama.yaml: %v", err)
	}

	// Agent with thinking effort
	agentMD := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: custom-agent
  displayName: "Custom Agent"
  description: "Specialized helper"
spec:
  models:
    - unavailable-provider/missing
    - my-ollama/qwen3.8
  thinking:
    type: effort
    effort: medium
---
Custom agent instructions.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "custom-agent.agent.md"), []byte(agentMD), 0o644); err != nil {
		t.Fatalf("WriteFile custom-agent.agent.md: %v", err)
	}

	// Query endpoints with a fresh client pointed to wsDir
	wsCLI := cli.WithCWD(wsDir)

	ws, err := wsCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("GetWorkspace: %v", err)
	}

	if ws.Name != "configured-ws" {
		t.Errorf("ws.Name = %q, want 'configured-ws'", ws.Name)
	}

	if ws.DefaultAgent != "custom-agent" {
		t.Errorf("ws.DefaultAgent = %q, want 'custom-agent'", ws.DefaultAgent)
	}

	preview, err := wsCLI.PreviewSession(
		ctx,
		api.PreviewSessionRequest{Config: api.SessionConfig{Agent: "custom-agent"}},
	)
	if err != nil || preview == nil || preview.Model == nil || preview.Model.ID != "my-ollama/qwen3.8" ||
		preview.Model.ThinkingDefault == nil ||
		preview.Model.ThinkingDefault.Effort != "medium" {
		t.Fatalf("draft preview = %+v, err = %v", preview, err)
	}

	if ws.DefaultModel == nil || ws.DefaultModel.ID != preview.Model.ID {
		t.Fatalf("workspace default = %+v, preview = %+v", ws.DefaultModel, preview)
	}

	explicit, err := wsCLI.PreviewSession(
		ctx,
		api.PreviewSessionRequest{Config: api.SessionConfig{Agent: "custom-agent", Model: "my-ollama/other-model"}},
	)
	if err != nil || explicit == nil || explicit.Model == nil || explicit.Model.ID != "my-ollama/other-model" {
		t.Fatalf("explicit preview = %+v, err = %v", explicit, err)
	}

	created, err := wsCLI.CreateSession(ctx, api.CreateSessionRequest{Config: api.SessionConfig{Agent: "custom-agent"}})
	if err != nil || created.Model == nil || created.Model.ID != preview.Model.ID {
		t.Fatalf("created session = %+v, err = %v", created, err)
	}

	ag, err := wsCLI.GetAgent(ctx, "custom-agent")
	if err != nil {
		t.Fatalf("GetAgent('custom-agent'): %v", err)
	}

	if ag.Name != "custom-agent" || ag.DisplayName != "Custom Agent" || ag.Thinking == nil ||
		ag.Thinking.Effort != "medium" {
		t.Errorf("ag = %+v, want Effort='medium'", ag)
	}

	mdl, err := wsCLI.GetModel(ctx, "my-ollama/qwen3.8")
	if err != nil {
		t.Fatalf("GetModel('my-ollama/qwen3.8'): %v", err)
	}

	if mdl.ID != "my-ollama/qwen3.8" || mdl.Provider != "my-ollama" || mdl.Name != "qwen3.8" ||
		mdl.Label != "Qwen 3.8" {
		t.Errorf("mdl = %+v, want Qwen 3.8", mdl)
	}

	if len(mdl.Thinking) != 1 || mdl.Thinking[0].Default != "high" || len(mdl.Thinking[0].Values) != 3 {
		t.Fatalf("unexpected model thinking: %+v", mdl.Thinking)
	}

	if mdl.Thinking[0].Values[0].Value != "low" || mdl.Thinking[0].Values[0].Description == "" {
		t.Fatalf("missing effort description: %+v", mdl.Thinking[0].Values)
	}

	models, err := wsCLI.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	var foundOllama bool

	for _, m := range models {
		if m.ID == "my-ollama/qwen3.8" {
			foundOllama = true

			if len(m.Thinking) != 1 || m.Thinking[0].Default != "high" || m.Label != "Qwen 3.8" ||
				!reflect.DeepEqual(m.Thinking, mdl.Thinking) {
				t.Errorf("listed model mismatch: %+v", m)
			}

			break
		}
	}

	if !foundOllama {
		t.Errorf("expected 'my-ollama/qwen3.8' in ListModels: %+v", models)
	}
}

func TestDaemonModelProfileEnrichment(t *testing.T) {
	ctx := context.Background()
	prov := &driver.FakeLLM{
		Profiles: map[string]profile.Profile{
			"fake-prov/enriched-model": {
				ID:   "enriched-model",
				Name: "Enriched Model Name",
				Limits: profile.Limits{
					Context: 128000,
					Output:  16384,
				},
			},
			"enriched-model": {
				ID:   "enriched-model",
				Name: "Enriched Model Name",
				Limits: profile.Limits{
					Context: 128000,
					Output:  16384,
				},
			},
		},
	}
	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	provYAML := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: fake-prov
spec:
  type: fake
  models:
    - id: enriched-model
`
	if err := os.WriteFile(filepath.Join(provDir, "fake.yaml"), []byte(provYAML), 0o644); err != nil {
		t.Fatalf("WriteFile fake.yaml: %v", err)
	}

	wsCLI := cli.WithCWD(wsDir)

	// Test ListModels enrichment
	models, err := wsCLI.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	var found bool

	for _, m := range models {
		if m.ID == "fake-prov/enriched-model" {
			found = true

			if m.Name != "Enriched Model Name" {
				t.Errorf("m.Name = %q, want 'Enriched Model Name'", m.Name)
			}

			if m.Label != "Enriched Model Name" {
				t.Errorf("m.Label = %q, want 'Enriched Model Name'", m.Label)
			}

			if m.ContextLimit != 128000 || m.OutputLimit != 16384 {
				t.Errorf("m limits = Context:%d Output:%d, want 128000/16384", m.ContextLimit, m.OutputLimit)
			}

			break
		}
	}

	if !found {
		t.Fatalf("expected 'fake-prov/enriched-model' in ListModels: %+v", models)
	}

	// Test GetModel enrichment with qualified ID
	m1, err := wsCLI.GetModel(ctx, "fake-prov/enriched-model")
	if err != nil {
		t.Fatalf("GetModel('fake-prov/enriched-model'): %v", err)
	}

	if m1.Name != "Enriched Model Name" || m1.Label != "Enriched Model Name" {
		t.Errorf("m1 Name/Label = %q/%q, want 'Enriched Model Name'", m1.Name, m1.Label)
	}

	if m1.ContextLimit != 128000 || m1.OutputLimit != 16384 {
		t.Errorf("m1 limits = Context:%d Output:%d, want 128000/16384", m1.ContextLimit, m1.OutputLimit)
	}

	// Test GetModel enrichment with unlisted / bare model
	m2, err := wsCLI.GetModel(ctx, "enriched-model")
	if err != nil {
		t.Fatalf("GetModel('enriched-model'): %v", err)
	}

	if m2.Name != "Enriched Model Name" || m2.Label != "Enriched Model Name" {
		t.Errorf("m2 Name/Label = %q/%q, want 'Enriched Model Name'", m2.Name, m2.Label)
	}

	if m2.ContextLimit != 128000 || m2.OutputLimit != 16384 {
		t.Errorf("m2 limits = Context:%d Output:%d, want 128000/16384", m2.ContextLimit, m2.OutputLimit)
	}
}

func TestHeaderCWDFallbackToQueryParam(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	unixClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return sys.DialIPC(ctx, cli.SocketPath())
			},
		},
	}

	// Make raw request using X-TaskSmith-CWD
	rawReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/workspace", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	rawReq.Header.Set("Accept", "application/json")
	rawReq.Header.Set(api.HeaderCWD, wsDir)

	resp, err := unixClient.Do(rawReq)
	if err != nil {
		t.Fatalf("httpClient.Do with header: %v", err)
	}
	defer checkClose(t, resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("response status with header = %d, want 200", resp.StatusCode)
	}

	// Make raw request using query param fallback ?workspace=...
	queryReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/workspace?workspace="+wsDir, nil)
	if err != nil {
		t.Fatalf("NewRequest query: %v", err)
	}
	queryReq.Header.Set("Accept", "application/json")

	qResp, err := unixClient.Do(queryReq)
	if err != nil {
		t.Fatalf("httpClient.Do with query: %v", err)
	}
	defer checkClose(t, qResp.Body)

	if qResp.StatusCode != http.StatusOK {
		t.Fatalf("response status with query = %d, want 200", qResp.StatusCode)
	}

	// Make raw request with no header and no query param -> 400 Bad Request
	emptyReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/workspace", nil)
	if err != nil {
		t.Fatalf("NewRequest empty: %v", err)
	}
	emptyReq.Header.Set("Accept", "application/json")

	eResp, err := unixClient.Do(emptyReq)
	if err != nil {
		t.Fatalf("httpClient.Do empty: %v", err)
	}
	defer checkClose(t, eResp.Body)

	if eResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("response status with empty workspace = %d, want 400", eResp.StatusCode)
	}
}

func TestSubprojectPreservesCWDAndLocalConfigs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	var (
		mu             sync.Mutex
		seenSubPrompts []string
		step           int
	)
	provider := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if len(req.Messages) > 0 {
				sysText := req.Messages[0].GetContent().Text()
				if !strings.Contains(sysText, "title-generator") {
					mu.Lock()
					seenSubPrompts = append(seenSubPrompts, sysText)
					step++
					curStep := step
					mu.Unlock()

					var content message.Content

					switch curStep {
					case 1:
						pwdCmd := "pwd"
						if runtime.GOOS == "windows" {
							pwdCmd = "(Get-Location).Path"
						}

						content = message.Content{&message.ToolCall{
							ID:   "bash-pwd",
							Name: "bash",
							Args: map[string]any{"command": pwdCmd},
						}}
					case 2:
						content = message.Content{&message.ToolCall{
							ID:   "view-sub",
							Name: "view",
							Args: map[string]any{"path": "sub.txt"},
						}}
					default:
						content = message.Content{&message.TextBlock{Text: "Done."}}
					}

					return func(yield func(message.AssistantChunk, error) bool) {
						yield(message.AssistantChunk{
							ID:      uuid.NewString(),
							Model:   req.Model,
							Content: content,
							Done:    true,
						}, nil)
					}, nil
				}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: message.Content{&message.TextBlock{Text: "Title"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(provider))
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// Workspace root configuration
	wsManifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: mono-repo
spec:
  projects: [".", "packages/sub", "packages/other"]
---
Root workspace.
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatalf("WriteFile WORKSPACE.md: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wsDir, "AGENTS.md"), []byte("Root AGENTS instructions."), 0o644); err != nil {
		t.Fatalf("WriteFile root AGENTS.md: %v", err)
	}

	if err := os.WriteFile(filepath.Join(wsDir, "root-only.txt"), []byte("from-root\n"), 0o644); err != nil {
		t.Fatalf("WriteFile root-only.txt: %v", err)
	}

	rootAgentsDir := filepath.Join(wsDir, ".agents")

	rootProvDir := filepath.Join(rootAgentsDir, "providers")
	if err := os.MkdirAll(rootProvDir, 0o755); err != nil {
		t.Fatalf("MkdirAll rootProvDir: %v", err)
	}

	provYAML := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: fake
spec:
  type: ollama
  defaultModels:
    completion: root-model
  models:
    - id: root-model
      capabilities:
        completion: true
        thinking:
          - type: effort
            default: high
            allowedEfforts: ["low", "high"]
    - id: sub-model
      capabilities:
        completion: true
        thinking:
          - type: effort
            default: high
            allowedEfforts: ["low", "high"]
`
	if err := os.WriteFile(filepath.Join(rootProvDir, "fake.yaml"), []byte(provYAML), 0o644); err != nil {
		t.Fatalf("WriteFile fake.yaml: %v", err)
	}

	rootAgentMD := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: main
  description: "Root agent"
spec:
  models: ["fake/root-model"]
  thinking:
    type: effort
    effort: high
---
Root agent instructions.
{{if .Context}}<project_context path="{{.Context.Path}}">{{.Context.Instructions}}</project_context>{{end}}
`
	if err := os.WriteFile(filepath.Join(rootAgentsDir, "main.agent.md"), []byte(rootAgentMD), 0o644); err != nil {
		t.Fatalf("WriteFile root main.agent.md: %v", err)
	}

	// Subproject configuration
	subDir := filepath.Join(wsDir, "packages", "sub")

	subAgentsDir := filepath.Join(subDir, ".agents")
	if err := os.MkdirAll(subAgentsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll subAgentsDir: %v", err)
	}

	if err := workspace.TrustFolder(subDir, api.TrustScopeFolder); err != nil {
		t.Fatalf("TrustFolder subDir: %v", err)
	}

	if err := os.WriteFile(
		filepath.Join(subDir, "AGENTS.md"),
		[]byte("Subproject AGENTS instructions."),
		0o644,
	); err != nil {
		t.Fatalf("WriteFile sub AGENTS.md: %v", err)
	}

	if err := os.WriteFile(filepath.Join(subDir, "sub.txt"), []byte("from-subproject\n"), 0o644); err != nil {
		t.Fatalf("WriteFile sub.txt: %v", err)
	}

	subAgentMD := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: main
  description: "Subproject agent"
spec:
  tools: ["bash", "view"]
  models: ["fake/sub-model"]
  thinking:
    type: effort
    effort: low
---
Subproject agent instructions.
{{if .Context}}<project_context path="{{.Context.Path}}">{{.Context.Instructions}}</project_context>{{end}}
`
	if err := os.WriteFile(filepath.Join(subAgentsDir, "main.agent.md"), []byte(subAgentMD), 0o644); err != nil {
		t.Fatalf("WriteFile sub main.agent.md: %v", err)
	}

	otherDir := filepath.Join(wsDir, "packages", "other")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatalf("MkdirAll otherDir: %v", err)
	}

	if err := os.WriteFile(filepath.Join(otherDir, "other.txt"), []byte("from-other\n"), 0o644); err != nil {
		t.Fatalf("WriteFile other.txt: %v", err)
	}

	rootCLI := cli.WithCWD(wsDir)
	subCLI := cli.WithCWD(subDir)
	otherCLI := cli.WithCWD(otherDir)

	// Open rootCLI FIRST and verify root workspace & session
	rootWS, err := rootCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("rootCLI.GetWorkspace: %v", err)
	}

	if rootWS.CWD != wsDir {
		t.Errorf("rootWS.CWD = %q, want %q", rootWS.CWD, wsDir)
	}

	rootAgent, err := rootCLI.GetAgent(ctx, "main")
	if err != nil {
		t.Fatalf("rootCLI.GetAgent('main'): %v", err)
	}

	if rootAgent.Thinking == nil || rootAgent.Thinking.Effort != "high" || rootAgent.Description != "Root agent" {
		t.Errorf("rootAgent = %+v, want Effort='high' and Description='Root agent'", rootAgent)
	}

	rootSess, err := rootCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "root-session"})
	if err != nil {
		t.Fatalf("rootCLI.CreateSession: %v", err)
	}

	if rootSess.WorkDir != wsDir {
		t.Errorf("rootSess.WorkDir = %q, want %q", rootSess.WorkDir, wsDir)
	}

	if rootSess.Config.Model != "fake/root-model" {
		t.Errorf("rootSess.Config.Model = %q, want fake/root-model", rootSess.Config.Model)
	}

	// Verify Subproject preserves subDir CWD, local agent/model overrides, and WorkDir
	subWS, err := subCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("subCLI.GetWorkspace: %v", err)
	}

	if subWS.CWD != subDir {
		t.Errorf("subWS.CWD = %q, want %q", subWS.CWD, subDir)
	}

	if subWS.RootDir != wsDir {
		t.Errorf("subWS.RootDir = %q, want %q", subWS.RootDir, wsDir)
	}

	if subWS.DefaultModel == nil || subWS.DefaultModel.ID != "fake/sub-model" ||
		subWS.DefaultModel.ThinkingDefault == nil ||
		subWS.DefaultModel.ThinkingDefault.Effort != "low" {
		t.Errorf("subWS.DefaultModel = %+v, want fake/sub-model with Effort='low'", subWS.DefaultModel)
	}

	subAgent, err := subCLI.GetAgent(ctx, "main")
	if err != nil {
		t.Fatalf("subCLI.GetAgent('main'): %v", err)
	}

	if subAgent.Thinking == nil || subAgent.Thinking.Effort != "low" || subAgent.Description != "Subproject agent" {
		t.Errorf("subAgent = %+v, want Effort='low' and Description='Subproject agent'", subAgent)
	}

	subPreview, err := subCLI.PreviewSession(ctx, api.PreviewSessionRequest{})
	if err != nil {
		t.Fatalf("subCLI.PreviewSession: %v", err)
	}

	if subPreview.Config.Model != "fake/sub-model" {
		t.Errorf("subPreview.Config.Model = %q, want fake/sub-model", subPreview.Config.Model)
	}

	if subPreview.Model == nil || subPreview.Model.ThinkingDefault == nil ||
		subPreview.Model.ThinkingDefault.Effort != "low" {
		t.Errorf("subPreview.Model = %+v, want ThinkingDefault.Effort='low'", subPreview.Model)
	}

	subSess, err := subCLI.CreateSession(ctx, api.CreateSessionRequest{
		Title:  "sub-session",
		Config: api.SessionConfig{Mode: api.ModeAuto},
	})
	if err != nil {
		t.Fatalf("subCLI.CreateSession: %v", err)
	}

	if subSess.WorkDir != subDir {
		t.Fatalf("subSess.WorkDir = %q, want %q", subSess.WorkDir, subDir)
	}

	if subSess.Config.Model != "fake/sub-model" {
		t.Errorf("subSess.Config.Model = %q, want fake/sub-model", subSess.Config.Model)
	}

	if subSess.Model == nil || subSess.Model.ThinkingDefault == nil || subSess.Model.ThinkingDefault.Effort != "low" {
		t.Errorf("subSess.Model = %+v, want ThinkingDefault.Effort='low'", subSess.Model)
	}

	// Execute bash (pwd) and view (sub.txt) in subSess
	ready := make(chan struct{})
	doneTurn := make(chan struct{})
	var (
		turnErr     error
		toolOutputs = make(map[string]api.Message)
	)

	go func() {
		for event, err := range subCLI.EventsWithReady(
			ctx, "", "", func(string) { close(ready) },
			api.SessionStreamTopic(subSess.ID),
		) {
			if err != nil {
				return
			}

			switch event.Type {
			case api.EventError:
				if ev, ok := event.Payload.(api.ErrorEvent); ok {
					turnErr = errors.New(ev.Error)
				}
				close(doneTurn)

				return
			case api.EventEntryAdded:
				if ev, ok := event.Payload.(api.EntryAddedEvent); ok && ev.Entry.Message != nil &&
					ev.Entry.Message.Role == api.RoleTool {
					toolOutputs[ev.Entry.Message.ToolCallID] = *ev.Entry.Message
				}
			case api.EventCompleted:
				close(doneTurn)
				return
			}
		}
	}()

	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := subCLI.Send(ctx, subSess.ID, api.SendRequest{Content: "Run pwd and read sub.txt"}); err != nil {
		t.Fatalf("subCLI.Send: %v", err)
	}

	select {
	case <-doneTurn:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if turnErr != nil {
		t.Fatalf("subSess turn error: %v", turnErr)
	}

	mu.Lock()
	if len(seenSubPrompts) == 0 {
		mu.Unlock()
		t.Fatal("expected subproject turn to invoke provider")
	}
	sysPrompt := seenSubPrompts[0]
	mu.Unlock()

	if !strings.Contains(sysPrompt, "Subproject agent instructions.") ||
		!strings.Contains(sysPrompt, "Subproject AGENTS instructions.") {
		t.Errorf("subSess system prompt missing subproject agent/AGENTS.md: %q", sysPrompt)
	}

	if strings.Contains(sysPrompt, "Root agent instructions.") ||
		strings.Contains(sysPrompt, "Root AGENTS instructions.") {
		t.Errorf("subSess system prompt leaked root agent/AGENTS.md: %q", sysPrompt)
	}

	bashMsg, ok := toolOutputs["bash-pwd"]
	if !ok || bashMsg.IsError {
		t.Fatalf("bash-pwd result = %+v (ok=%v)", bashMsg, ok)
	}

	var bashOut api.BashOutput
	if err := json.Unmarshal(bashMsg.StructuredContent, &bashOut); err != nil {
		t.Fatalf("decode bash output: %v", err)
	}

	if strings.TrimSpace(bashOut.Output) != subDir {
		t.Errorf("bash pwd = %q, want %q", strings.TrimSpace(bashOut.Output), subDir)
	}

	viewMsg, ok := toolOutputs["view-sub"]
	if !ok || viewMsg.IsError {
		t.Fatalf("view-sub result = %+v (ok=%v)", viewMsg, ok)
	}

	var viewOut api.ViewOutput
	if err := json.Unmarshal(viewMsg.StructuredContent, &viewOut); err != nil {
		t.Fatalf("decode view output: %v", err)
	}

	if !strings.Contains(viewOut.Content, "from-subproject") {
		t.Errorf("view sub.txt content = %q, want 'from-subproject'", viewOut.Content)
	}

	// Verify file indexing scopes to subDir (with and without SessionID)
	for _, sessID := range []string{"", subSess.ID} {
		files, err := subCLI.ListWorkspaceFiles(ctx, api.ListFilesRequest{SessionID: sessID, Limit: 50})
		if err != nil {
			t.Fatalf("subCLI.ListWorkspaceFiles(sessionID=%q): %v", sessID, err)
		}
		var sawSub, sawRoot, sawOther bool

		for _, f := range files {
			switch f.Path {
			case "sub.txt":
				sawSub = true
			case "root-only.txt":
				sawRoot = true
			case "other.txt":
				sawOther = true
			}
		}

		if !sawSub || sawRoot || sawOther {
			t.Errorf(
				"subCLI.ListWorkspaceFiles(sessionID=%q) = %+v (sawSub=%v, sawRoot=%v, sawOther=%v)",
				sessID,
				files,
				sawSub,
				sawRoot,
				sawOther,
			)
		}
	}

	// Verify LatestSession scopes per WorkDir (-c / --continue)
	latestRoot, err := rootCLI.LatestSession(ctx)
	if err != nil {
		t.Fatalf("rootCLI.LatestSession: %v", err)
	}

	if latestRoot == nil || latestRoot.ID != rootSess.ID {
		t.Errorf("rootCLI.LatestSession = %+v, want %q", latestRoot, rootSess.ID)
	}

	latestSub, err := subCLI.LatestSession(ctx)
	if err != nil {
		t.Fatalf("subCLI.LatestSession: %v", err)
	}

	if latestSub == nil || latestSub.ID != subSess.ID {
		t.Errorf("subCLI.LatestSession = %+v, want %q", latestSub, subSess.ID)
	}

	latestOther, err := otherCLI.LatestSession(ctx)
	if err != nil {
		t.Fatalf("otherCLI.LatestSession: %v", err)
	}

	if latestOther != nil {
		t.Errorf("otherCLI.LatestSession = %+v, want nil when subproject has no sessions", latestOther)
	}

	// Deleting a subproject session must never delete subDir on disk.
	disposable, err := subCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "disposable"})
	if err != nil {
		t.Fatalf("CreateSession disposable: %v", err)
	}

	if err := subCLI.DeleteSession(ctx, disposable.ID); err != nil {
		t.Fatalf("DeleteSession disposable: %v", err)
	}

	if _, err := os.Stat(filepath.Join(subDir, "sub.txt")); err != nil {
		t.Fatalf("DeleteSession removed subproject files: %v", err)
	}
}

func TestSubprojectReloadPropagatesFromRootToLiveSessions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	var (
		mu          sync.Mutex
		seenPrompts []string
	)
	prov := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if len(req.Messages) > 0 {
				sys := req.Messages[0].GetContent().Text()
				if !strings.Contains(sys, "title-generator") {
					mu.Lock()
					seenPrompts = append(seenPrompts, sys)
					mu.Unlock()
				}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: message.Content{&message.TextBlock{Text: "ok"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	subDir := filepath.Join(wsDir, "packages", "sub")
	if err := os.MkdirAll(filepath.Join(wsDir, ".agents", "providers"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(subDir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(subDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(wsDir, "WORKSPACE.md"),
		[]byte(
			"---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: reload-mono\nspec:\n"+
				"  projects: [\".\", \"packages/sub\"]\n---\n",
		),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	provYAML := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: fake
spec:
  type: ollama
  defaultModels:
    completion: m1
  models:
    - id: m1
      capabilities:
        completion: true
        thinking:
          - type: effort
            default: low
            allowedEfforts: ["low", "high"]
`
	if err := os.WriteFile(
		filepath.Join(wsDir, ".agents", "providers", "fake.yaml"),
		[]byte(provYAML),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	writeSubFiles := func(agentsText, effort string) {
		t.Helper()

		if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte(agentsText), 0o644); err != nil {
			t.Fatal(err)
		}

		agentMD := fmt.Sprintf(
			"---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: main\nspec:\n"+
				"  models: [\"fake/m1\"]\n  thinking:\n    type: effort\n    effort: %s\n---\n"+
				"Subagent body.\n{{if .Context}}<project_context "+
				"path=\"{{.Context.Path}}\">{{.Context.Instructions}}</project_context>{{end}}\n",
			effort,
		)
		if err := os.WriteFile(filepath.Join(subDir, ".agents", "main.agent.md"), []byte(agentMD), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSubFiles("SUB_AGENTS_V1", "low")

	rootCLI := cli.WithCWD(wsDir)
	subCLI := cli.WithCWD(subDir)

	if _, err := rootCLI.GetWorkspace(ctx); err != nil {
		t.Fatal(err)
	}

	subSess, err := subCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "sub-reload"})
	if err != nil {
		t.Fatal(err)
	}

	if subSess.Model == nil || subSess.Model.ThinkingDefault == nil || subSess.Model.ThinkingDefault.Effort != "low" {
		t.Fatalf("initial subSess.Model = %+v, want Effort='low'", subSess.Model)
	}

	// Mutate subproject config, then reload via ROOT runtime.
	writeSubFiles("SUB_AGENTS_V2", "high")

	if err := rootCLI.ReloadWorkspace(ctx); err != nil {
		t.Fatalf("rootCLI.ReloadWorkspace: %v", err)
	}

	// Live subproject session and subCLI preview/workspace must reflect reloaded subproject files.
	reloadedSess, err := subCLI.GetSession(ctx, subSess.ID)
	if err != nil {
		t.Fatal(err)
	}

	if reloadedSess.Model == nil || reloadedSess.Model.ThinkingDefault == nil ||
		reloadedSess.Model.ThinkingDefault.Effort != "high" {
		t.Errorf("reloaded subSess.Model = %+v, want Effort='high'", reloadedSess.Model)
	}

	subPreview, err := subCLI.PreviewSession(ctx, api.PreviewSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	if subPreview.Model == nil || subPreview.Model.ThinkingDefault == nil ||
		subPreview.Model.ThinkingDefault.Effort != "high" {
		t.Errorf("subPreview.Model after root reload = %+v, want Effort='high'", subPreview.Model)
	}

	ready := make(chan struct{})
	doneTurn := make(chan struct{})

	go func() {
		for event, err := range subCLI.EventsWithReady(
			ctx, "", "", func(string) { close(ready) },
			api.SessionStreamTopic(subSess.ID),
		) {
			if err != nil {
				return
			}

			if event.Type == api.EventCompleted || event.Type == api.EventError {
				close(doneTurn)
				return
			}
		}
	}()

	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := subCLI.Send(ctx, subSess.ID, api.SendRequest{Content: "hello"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-doneTurn:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	mu.Lock()
	defer mu.Unlock()

	if len(seenPrompts) == 0 || !strings.Contains(seenPrompts[0], "SUB_AGENTS_V2") {
		t.Errorf("live subproject session did not pick up SUB_AGENTS_V2 after root reload: %v", seenPrompts)
	}
}

func TestGetWorkspaceSurfacesWarnings(t *testing.T) {
	ctx := context.Background()
	isolated := driver.IsolateXDG(t)

	pool := &driver.FakeLLM{Providers: []gateway.ProviderInfo{
		{
			Name:    "anthropic",
			Warning: `provider "anthropic": missing required environment variable "ANTHROPIC_API_KEY"`,
		},
		{
			Name:    "ollama",
			Warning: "",
		},
	},
	}

	ws := testutil.NewWorkspace(t)
	d := driver.New(
		t,
		testEnv,
		driver.WithWorkspace(ws),
		isolated,
		driver.WithTrustedWorkspace(false),
		driver.WithGatewayPool(pool),
		driver.WithDisableMCPAutoConnect(false),
	)
	cli := d.Daemon().Client()

	getWorkspace := func() *api.Workspace {
		t.Helper()

		ws, err := cli.GetWorkspace(ctx)
		if err != nil {
			t.Fatalf("cli.GetWorkspace: %v", err)
		}

		return ws
	}
	initial := getWorkspace()

	if _, err := cli.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeGlobal,
		Settings: api.SandboxSettings{Mode: api.SandboxLocal},
	}); err != nil {
		t.Fatalf("cli.UpdateSandbox: %v", err)
	}

	local := getWorkspace()
	if local.SandboxMode != api.SandboxLocal || len(local.SandboxWarnings) != 0 {
		t.Errorf("explicit local mode: got mode %q, sandbox warnings %v", local.SandboxMode, local.SandboxWarnings)
	}

	if want := pool.Providers[0].Warning; !slices.Contains(local.Warnings, want) {
		t.Errorf("Warnings = %q, want provider warning %q", local.Warnings, want)
	}

	checkWarnings := func(ws *api.Workspace, wantSandboxPrefix string) {
		t.Helper()

		if wantSandboxPrefix == "" {
			if len(ws.SandboxWarnings) != 0 {
				t.Errorf("SandboxWarnings = %q, want none", ws.SandboxWarnings)
			}
		} else if len(ws.SandboxWarnings) != 1 || !strings.HasPrefix(ws.SandboxWarnings[0], wantSandboxPrefix) {
			t.Errorf("SandboxWarnings = %q, want one warning starting with %q", ws.SandboxWarnings, wantSandboxPrefix)
		}

		if want := slices.Concat(ws.SandboxWarnings, local.Warnings); !slices.Equal(ws.Warnings, want) {
			t.Errorf("Warnings = %q, want %q", ws.Warnings, want)
		}
	}
	if sandbox.NativeAvailable() != nil {
		checkWarnings(initial, "Kernel sandboxing unavailable\nUsing local isolation.")
	} else {
		checkWarnings(initial, "")
	}

	sandboxPath, err := xdg.SubConfigDir("sandbox.json")
	if err != nil {
		t.Fatalf("resolve sandbox config path: %v", err)
	}

	if err := os.WriteFile(sandboxPath, []byte("{"), 0o600); err != nil {
		t.Fatalf("write malformed sandbox config: %v", err)
	}

	invalid := getWorkspace()
	if want := sandbox.DefaultMode(); invalid.SandboxMode != want {
		t.Errorf("malformed config fallback mode = %q, want %q", invalid.SandboxMode, want)
	}
	checkWarnings(invalid, "Could not read sandbox.json\nUsing default sandbox posture.")
}

func TestWorkspaceToolsEndpoint(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := cli.CWD()
	srv := d.Daemon().Raw()

	toolsDir := filepath.Join(wsDir, ".agents", "tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	toolContent := `---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: linter
  displayName: Workspace Linter
  description: Lint the workspace sources
spec:
  command: ["golangci-lint", "run", "{{.Input.path}}"]
  annotations:
    isReadOnly: false
    isDangerous: true
    isOpenWorld: false
    isIdempotent: true
    userHint: "Lint %s"
  inputSchema:
    type: object
    properties:
      path:
        type: string
        description: Path to lint.
    required:
      - path
  outputSchema:
    type: string
---
Run the project linter over the requested path.
`
	if err := os.WriteFile(filepath.Join(toolsDir, "linter.tool.md"), []byte(toolContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	if err := srv.ReloadWorkspace(ctx, wsDir); err != nil {
		t.Fatalf("ReloadWorkspace: %v", err)
	}

	tools, err := cli.ListTools(ctx, "")
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	byName := make(map[string]api.Tool, len(tools))
	for _, tl := range tools {
		byName[tl.Name] = tl
	}

	// 1. Custom workspace tool round-trips with command, schemas, annotations,
	// and its project scope.
	linter, ok := byName["linter"]
	if !ok {
		t.Fatalf("custom tool missing from ListTools: %+v", tools)
	}

	if linter.DisplayName != "Workspace Linter" || linter.Description != "Lint the workspace sources" {
		t.Errorf("linter metadata = %+v", linter)
	}

	if linter.Scope != "Project" {
		t.Errorf("linter Scope = %q, want Project", linter.Scope)
	}

	if !slices.Equal(linter.Command, []string{"golangci-lint", "run", "{{.Input.path}}"}) {
		t.Errorf("linter Command = %v", linter.Command)
	}

	if linter.InputSchema["type"] != "object" {
		t.Errorf("linter InputSchema = %v, want object schema", linter.InputSchema)
	}

	if linter.OutputSchema["type"] != "string" {
		t.Errorf("linter OutputSchema = %v, want string schema", linter.OutputSchema)
	}

	if !linter.Annotations.IsDangerous || !linter.Annotations.IsIdempotent || linter.Annotations.IsReadOnly {
		t.Errorf("linter annotations = %+v", linter.Annotations)
	}

	if linter.Annotations.UserHint != "Lint %s" {
		t.Errorf("linter annotations UserHint = %q", linter.Annotations.UserHint)
	}

	if linter.Tokens <= 0 {
		t.Errorf("linter Tokens = %d, want > 0", linter.Tokens)
	}

	// 2. Built-in system tools are reported with the Builtin scope and their
	// declarative safety annotations.
	bash, ok := byName["bash"]
	if !ok {
		t.Fatalf("built-in tool bash missing from ListTools: %+v", tools)
	}

	if bash.Scope != "Builtin" {
		t.Errorf("bash Scope = %q, want Builtin", bash.Scope)
	}

	if !bash.Annotations.IsDangerous || !bash.Annotations.IsOpenWorld || bash.Annotations.IsReadOnly {
		t.Errorf("bash annotations = %+v", bash.Annotations)
	}

	if len(bash.Command) != 0 {
		t.Errorf("bash Command = %v, want empty for host-native tool", bash.Command)
	}

	view, ok := byName["view"]
	if !ok {
		t.Fatalf("built-in tool view missing from ListTools: %+v", tools)
	}

	if !view.Annotations.IsReadOnly || !view.Annotations.IsIdempotent {
		t.Errorf("view annotations = %+v", view.Annotations)
	}

	if view.Tokens <= 0 {
		t.Errorf("view Tokens = %d, want > 0", view.Tokens)
	}

	// 3. Tools are returned sorted by name.
	for i := 1; i < len(tools); i++ {
		if tools[i-1].Name > tools[i].Name {
			t.Fatalf("ListTools not sorted at index %d: %q before %q", i, tools[i-1].Name, tools[i].Name)
		}
	}

	// 4. Scoping the listing to an agent classifies each tool's availability for
	// that agent: the main agent lists view but not the custom linter, so the
	// linter is deferred and tool_search is auto-activated to discover it.
	scoped, err := cli.ListTools(ctx, "main")
	if err != nil {
		t.Fatalf("ListTools(main): %v", err)
	}

	scopedByName := make(map[string]api.Tool, len(scoped))
	for _, tl := range scoped {
		scopedByName[tl.Name] = tl
	}

	if got := scopedByName["view"].Status; got != api.ToolStatusEager {
		t.Errorf("view status for main = %q, want %q", got, api.ToolStatusEager)
	}

	if got := scopedByName["linter"].Status; got != api.ToolStatusDeferred {
		t.Errorf("linter status for main = %q, want %q", got, api.ToolStatusDeferred)
	}

	if got := scopedByName["tool_search"].Status; got != api.ToolStatusEager {
		t.Errorf("tool_search status for main = %q, want %q", got, api.ToolStatusEager)
	}

	if got := scopedByName["invoke_agent"].Status; got != api.ToolStatusEager {
		t.Errorf("invoke_agent status for main = %q, want %q", got, api.ToolStatusEager)
	}

	// 5. An unknown agent is rejected rather than silently unclassified.
	if _, err := cli.ListTools(ctx, "no-such-agent"); err == nil {
		t.Fatal("expected error listing tools for unknown agent")
	} else {
		var apiErr *api.Error
		if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindNotFound {
			t.Errorf("unknown agent error = %v, want 404 API error", err)
		}
	}
}

func checkClose(t *testing.T, closer io.Closer) {
	t.Helper()

	if err := closer.Close(); err != nil {
		t.Errorf("close %T: %v", closer, err)
	}
}

func TestPresetInstallationPreservesAliasOwners(t *testing.T) {
	for _, installer := range []string{"setup", "providers"} {
		for _, scenario := range []string{"fresh", "workspace", "user"} {
			t.Run(installer+"/"+scenario, func(t *testing.T) {
				d := driver.New(t, testEnv)
				cli := d.Daemon().Client()
				dir := cli.CWD()
				ctx := t.Context()
				scope := "workspace"
				var ownerPath string
				var before []byte
				wantSkipped := map[string]api.SkippedPresetAlias{}

				if scenario != "fresh" {
					const ownerManifest = `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: existing
spec:
  type: openai
  auth:
    type: none
  models:
    - id: existing-model
      name: existing-model
      aliases: [smart]
`
					var err error

					ownerPath, err = xdg.SubConfigDir("agents", "providers", "existing.provider.yaml")
					if err != nil {
						t.Fatal(err)
					}

					if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
						t.Fatal(err)
					}

					before = []byte(ownerManifest)
					if err := os.WriteFile(ownerPath, before, 0o644); err != nil {
						t.Fatal(err)
					}
					wantSkipped["@smart"] = api.SkippedPresetAlias{
						Alias:   "@smart",
						ModelID: "openai/gpt-6.2-sol",
						Owner:   "existing/existing-model",
					}
				}

				if scenario == "workspace" {
					const ws = `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: test
spec:
  projects: ['.']
  modelAliases:
    fast: existing/existing-model
---
`
					if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(ws), 0o644); err != nil {
						t.Fatal(err)
					}
					wantSkipped["@fast"] = api.SkippedPresetAlias{
						Alias:             "@fast",
						ModelID:           "openai/gpt-6-luna",
						Owner:             "existing/existing-model",
						WorkspaceOverride: true,
					}
				}

				if scenario == "user" {
					scope = "user"
					d.Env().Workspace().WithProvider("existing", "apiVersion: warp/v1alpha1\nkind: ModelProvider\n"+
						"metadata:\n  name: existing\nspec:\n  type: openai\n  enabled: false\n")
				}

				var skipped []api.SkippedPresetAlias

				if installer == "setup" {
					result, err := cli.InitWorkspaceWithResult(
						ctx,
						api.InitWorkspaceRequest{CWD: dir, Scope: scope, Provider: "openai"},
					)
					if err != nil {
						t.Fatal(err)
					}
					skipped = result.SkippedPresetAliases
				} else {
					result, err := cli.CreateProvider(ctx, api.CreateProviderRequest{Scope: scope, Name: "openai"})
					if err != nil {
						t.Fatal(err)
					}
					skipped = result.SkippedPresetAliases
				}

				if len(skipped) != len(wantSkipped) {
					t.Fatalf("skipped = %+v, want %+v", skipped, wantSkipped)
				}

				for _, warning := range skipped {
					if warning != wantSkipped[warning.Alias] {
						t.Errorf("unexpected warning: %+v", warning)
					}
				}

				providers, err := cli.ListWorkspaceProviders(ctx)
				if err != nil {
					t.Fatal(err)
				}

				index := slices.IndexFunc(providers, func(p api.WorkspaceProvider) bool { return p.Name == "openai" })
				if index < 0 {
					t.Fatal("missing installed openai provider")
				}
				installed := providers[index]

				presets := workspace.Presets()

				index = slices.IndexFunc(presets, func(p *warp.ModelProvider) bool {
					return p.Metadata.Name == "openai"
				})
				if index < 0 {
					t.Fatal("missing openai preset")
				}
				preset := presets[index]

				if len(installed.Models) != len(preset.Spec.Models) {
					t.Fatalf("installed provider = %+v; want all preset models", installed)
				}

				for i, model := range installed.Models {
					original := preset.Spec.Models[i]

					want := slices.DeleteFunc(slices.Clone(original.Aliases), func(alias string) bool {
						_, skip := wantSkipped["@"+alias]
						return skip
					})
					if model.ID != original.ID || !slices.Equal(model.Aliases, want) {
						t.Errorf("installed model = %+v; want ID %q with aliases %v", model, original.ID, want)
					}
				}

				if ownerPath != "" {
					after, err := os.ReadFile(ownerPath)
					if err != nil || !bytes.Equal(after, before) {
						t.Fatalf("existing provider manifest changed: %v", err)
					}
				}

				if scenario == "workspace" {
					assignments, err := cli.ListAliasAssignments(ctx)
					if err != nil {
						t.Fatal(err)
					}

					for _, alias := range []string{"smart", "fast"} {
						if !slices.ContainsFunc(assignments, func(a api.AliasAssignment) bool {
							return a.Alias == alias && a.Provider == "existing" && a.Model == "existing-model" &&
								!a.Duplicate &&
								a.WorkspaceDefault == (alias == "fast")
						}) {
							t.Errorf("alias %q lost its owner: %+v", alias, assignments)
						}
					}

					models, err := cli.ListModels(ctx)
					if err != nil {
						t.Fatal(err)
					}

					for _, id := range []string{"existing/existing-model", "openai/gpt-6.2-sol"} {
						if !slices.ContainsFunc(
							models,
							func(m api.Model) bool { return m.ID == id && m.Capabilities.SupportsCompletion() },
						) {
							t.Errorf("model %q is not selectable by ID", id)
						}
					}
				}
			})
		}
	}
}

func TestSubprojectSandboxTrustIsolation(t *testing.T) {
	ctx := context.Background()
	d := driver.New(t, testEnv)
	cli := d.Daemon().Client()
	wsDir := d.Env().Workspace().Dir()

	untrustedSubDir := filepath.Join(wsDir, "packages", "untrusted")
	if err := os.MkdirAll(untrustedSubDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(wsDir, "WORKSPACE.md"),
		[]byte(
			"---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: trust-iso\nspec:\n"+
				"  projects: [\".\", \"packages/untrusted\"]\n---\n",
		),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// Open the UNTRUSTED subproject FIRST to ensure it does not taint the trusted root,
	// and trusted root does not taint the untrusted subproject.
	subCLI := cli.WithCWD(untrustedSubDir)
	rootCLI := cli.WithCWD(wsDir)

	subWS, err := subCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("subCLI.GetWorkspace: %v", err)
	}

	if !subWS.IsRestricted {
		t.Fatalf("expected untrusted subproject IsRestricted=true, got false")
	}

	subSbx, err := subCLI.GetSandbox(ctx)
	if err != nil {
		t.Fatalf("subCLI.GetSandbox: %v", err)
	}

	if !subSbx.Restricted {
		t.Fatalf("expected untrusted subproject Sandbox.Restricted=true, got false")
	}

	rootWS, err := rootCLI.GetWorkspace(ctx)
	if err != nil {
		t.Fatalf("rootCLI.GetWorkspace: %v", err)
	}

	if rootWS.IsRestricted {
		t.Fatalf("expected trusted root IsRestricted=false even after untrusted subproject opened first")
	}

	rootSbx, err := rootCLI.GetSandbox(ctx)
	if err != nil {
		t.Fatalf("rootCLI.GetSandbox: %v", err)
	}

	if rootSbx.Restricted {
		t.Fatalf("expected trusted root Sandbox.Restricted=false even after untrusted subproject opened first")
	}

	// Update sandbox settings with allowUnsandboxed=true on trusted root:
	// trusted root keeps allowUnsandboxed=true, untrusted subproject keeps it forced false.
	trueVal := true
	if _, err := rootCLI.UpdateSandbox(ctx, api.UpdateSandboxRequest{
		Scope:    api.ScopeProject,
		Settings: api.SandboxSettings{AllowUnsandboxed: &trueVal},
	}); err != nil {
		t.Fatalf("rootCLI.UpdateSandbox: %v", err)
	}

	_, err = subCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "untrusted-sub"})
	if err != nil {
		t.Fatalf("subCLI.CreateSession: %v", err)
	}

	_, err = rootCLI.CreateSession(ctx, api.CreateSessionRequest{Title: "trusted-root"})
	if err != nil {
		t.Fatalf("rootCLI.CreateSession: %v", err)
	}

	// Reloading root must leave root unrestricted and untrusted subproject restricted.
	if err := rootCLI.ReloadWorkspace(ctx); err != nil {
		t.Fatalf("rootCLI.ReloadWorkspace: %v", err)
	}

	if sbxNow, err := rootCLI.GetSandbox(ctx); err != nil || sbxNow.Restricted {
		t.Fatalf("rootCLI.GetSandbox = (%+v, %v), want Restricted=false", sbxNow, err)
	}

	if subSbxNow, err := subCLI.GetSandbox(ctx); err != nil || !subSbxNow.Restricted {
		t.Fatalf("subCLI.GetSandbox = (%+v, %v), want Restricted=true", subSbxNow, err)
	}
}

func TestSettingsRoundTripAndLiveWorkspaceRefresh(t *testing.T) {
	ctx := context.Background()

	var (
		mu       sync.Mutex
		requests []*llm.Request
	)

	provider := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if len(req.Messages) > 0 && !strings.Contains(req.Messages[0].GetContent().Text(), "title-generator") {
				mu.Lock()
				requests = append(requests, req)
				mu.Unlock()
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: message.Content{&message.TextBlock{Text: "ok"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(provider))
	cli := d.Daemon().Client()

	initial, err := cli.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings initial: %v", err)
	}

	if !initial.Effective.CLI.TipsEnabled() {
		t.Fatalf("expected default cli.tips=true, got %+v", initial.Effective.CLI)
	}

	if !initial.Effective.Prompts.Features["mermaid"] {
		t.Fatalf("expected default mermaid=true, got %+v", initial.Effective.Prompts.Features)
	}

	// Create a live session first to verify UpdateSettings refreshes running sessions.
	sess, err := d.Sessions().Create(t, cli.CWD(), driver.WithTitle("settings-live"))
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	stream, err := d.Sessions().Watch(t, sess.ID)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}

	// Patch global settings and verify the live session picks them up on the next turn.
	falseVal := false

	updated, err := cli.UpdateSettings(ctx, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		Attribution: &api.AttributionPatch{
			Commit: api.PatchSet("Co-Authored-By: Integration <int@example.com>"),
		},
		Prompts: &api.PromptsPatch{
			Features: map[string]*bool{"mermaid": &falseVal},
			Append:   api.PatchSet([]string{"Always verify integration paths."}),
		},
		CLI: &api.CLIPatch{
			Tips: api.PatchSet(false),
		},
	})
	if err != nil {
		t.Fatalf("UpdateSettings global: %v", err)
	}

	if updated.Effective.CLI.TipsEnabled() {
		t.Fatal("expected cli.tips=false after patch")
	}

	if updated.Effective.Prompts.Features["mermaid"] {
		t.Fatal("expected mermaid=false after patch")
	}

	if err := d.Sessions().Send(t, sess.ID, "turn 1"); err != nil {
		t.Fatalf("Send turn 1: %v", err)
	}

	if err := stream.WaitCompleted(t); err != nil {
		t.Fatalf("WaitCompleted turn 1: %v", err)
	}

	mu.Lock()
	if len(requests) < 1 {
		mu.Unlock()
		t.Fatal("expected fake LLM request on turn 1")
	}

	firstReq := requests[0]
	mu.Unlock()

	firstSys := firstReq.Messages[0].GetContent().Text()
	if strings.Contains(firstSys, "fenced `mermaid`") {
		t.Fatalf("expected mermaid guidance omitted after global disable:\n%s", firstSys)
	}

	if !strings.Contains(firstSys, "Always verify integration paths.") {
		t.Fatalf("expected appended instruction in system prompt:\n%s", firstSys)
	}

	var bashDesc string

	for _, tl := range firstReq.Tools {
		if tl.Name == "bash" {
			bashDesc = tl.Description
			break
		}
	}

	if !strings.Contains(bashDesc, "Co-Authored-By: Integration <int@example.com>") {
		t.Fatalf("expected bash tool description updated with live attribution:\n%s", bashDesc)
	}

	// Project scope can override commit to "" and re-enable mermaid without touching global cli.tips.
	trueVal := true

	projUpdated, err := cli.UpdateSettings(ctx, api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		Attribution: &api.AttributionPatch{
			Commit: api.PatchSet(""),
		},
		Prompts: &api.PromptsPatch{
			Features: map[string]*bool{"mermaid": &trueVal},
		},
	})
	if err != nil {
		t.Fatalf("UpdateSettings project: %v", err)
	}

	if projUpdated.Effective.Attribution.Commit == nil || *projUpdated.Effective.Attribution.Commit != "" {
		t.Fatalf("expected project commit disabled, got %+v", projUpdated.Effective.Attribution.Commit)
	}

	if !projUpdated.Effective.Prompts.Features["mermaid"] {
		t.Fatal("expected project override mermaid=true")
	}

	if err := d.Sessions().Send(t, sess.ID, "turn 2"); err != nil {
		t.Fatalf("Send turn 2: %v", err)
	}

	if err := stream.WaitCompleted(t); err != nil {
		t.Fatalf("WaitCompleted turn 2: %v", err)
	}

	mu.Lock()
	if len(requests) < 2 {
		mu.Unlock()
		t.Fatal("expected fake LLM request on turn 2")
	}

	secondSys := requests[1].Messages[0].GetContent().Text()
	mu.Unlock()

	if !strings.Contains(secondSys, "fenced `mermaid`") {
		t.Fatalf("expected mermaid re-enabled on live session after project patch:\n%s", secondSys)
	}
}
