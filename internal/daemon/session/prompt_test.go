package session_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

type catalogWorkspace struct {
	workspace.View
	catalog *workspace.Catalog
}

func (w catalogWorkspace) Catalog() *workspace.Catalog { return w.catalog }

func testCatalog(t *testing.T, ws workspace.View, entries ...warp.ProviderModel) func() session.ModelCatalog {
	t.Helper()
	reg := warp.NewRegistry(nil)
	p := &warp.ModelProvider{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindModelProvider,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "local"},
		Spec: warp.ModelProviderSpec{
			Type:   "ollama",
			Models: entries,
		},
	}
	reg.Set(p.QualifiedName(), p)
	cat := workspace.NewCatalog(reg, ws.RootDir(), ws.CWD())

	catalog, err := models.Build(cat, nil)
	if err != nil {
		t.Fatal(err)
	}

	return func() session.ModelCatalog { return catalog }
}

func TestResolveConfigRejectsNonCompletionModel(t *testing.T) {
	ws := newStateWorkspace()

	catalog := testCatalog(t, ws,
		warp.ProviderModel{ID: "chat-model"},
		warp.ProviderModel{ID: "embed-model", Capabilities: &warp.ProviderModelCapabilities{
			Completion: new(false),
			Embedding:  new(true),
		}},
	)

	_, _, _, _, err := session.Preview(t.Context(), ws, catalog(), api.SessionConfig{Model: "local/embed-model"})
	switch {
	case err == nil:
		t.Fatal("expected an embedding-only model to be rejected for a chat session")
	case !errors.Is(err, session.ErrInvalidConfig):
		t.Fatalf("expected session.ErrInvalidConfig, got: %v", err)
	case !strings.Contains(err.Error(), "does not support chat completion"):
		t.Fatalf("error should explain the capability gap, got: %v", err)
	}

	resolved, _, _, _, err := session.Preview(t.Context(), ws, catalog(), api.SessionConfig{Model: "local/chat-model"})
	if err != nil {
		t.Fatalf("completion-capable model was rejected: %v", err)
	}

	if resolved.Model != "local/chat-model" {
		t.Fatalf("resolved model = %q, want %q", resolved.Model, "local/chat-model")
	}
}

func TestResolveConfigKeepsUnreportedCompletionCapability(t *testing.T) {
	ws := newStateWorkspace()

	catalog := testCatalog(t, ws, warp.ProviderModel{ID: "silent-model"})

	_, _, _, _, err := session.Preview(t.Context(), ws, catalog(), api.SessionConfig{Model: "local/silent-model"})
	if err != nil {
		t.Fatalf("a model with no reported completion flag must stay selectable, got: %v", err)
	}
}

func TestPreviewRejectsNonCompletionModel(t *testing.T) {
	ctx := context.Background()
	ws := newStateWorkspace()

	catalog := testCatalog(t, ws,
		warp.ProviderModel{ID: "embed-model", Capabilities: &warp.ProviderModelCapabilities{Completion: new(false)}},
	)

	_, _, _, _, err := session.Preview(ctx, ws, catalog(), api.SessionConfig{Model: "local/embed-model"})
	if err == nil {
		t.Fatal("expected Preview to reject an embedding-only model")
	} else if !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf("expected session.ErrInvalidConfig, got: %v", err)
	}
}

func TestResolveConfigRejectsNonCompletionDefaultFromAgent(t *testing.T) {
	ws := newStateWorkspace()

	catalog := testCatalog(
		t,
		ws,
		warp.ProviderModel{
			ID:           "embed-model",
			Capabilities: &warp.ProviderModelCapabilities{Completion: new(false), Embedding: new(true)},
		},
	)

	// With only an embedding-only model available, resolution either declines it
	// or leaves the session unset; it must never hand back that model.
	resolved, _, _, _, err := session.Preview(t.Context(), ws, catalog(), api.SessionConfig{})
	if err != nil {
		t.Logf("resolution declined the only model: %v", err)
		return
	}

	if resolved.Model == "local/embed-model" {
		t.Fatal("resolution selected an embedding-only model for a chat session")
	}
}

func TestSessionUpdateRejectsNonCompletionModel(t *testing.T) {
	ctx := context.Background()
	cfg := sessionConfig(t)
	ws := cfg.Workspace

	catalog := testCatalog(t, ws,
		warp.ProviderModel{ID: "chat-model"},
		warp.ProviderModel{ID: "embed-model", Aliases: []string{"embed"}, Capabilities: &warp.ProviderModelCapabilities{
			Completion: new(false),
			Embedding:  new(true),
		}},
	)

	cfg.Catalog = catalog
	cfg.Session.Model = "local/chat-model"
	sess := openSession(t, cfg)

	for _, ref := range []string{"local/embed-model", "@embed"} {
		if err := sess.Update(ctx, api.UpdateSessionRequest{
			Config: api.SessionConfig{Model: ref},
		}); err == nil {
			t.Fatalf("expected UpdateSession(%q) to reject non-completion model", ref)
		} else if !errors.Is(err, session.ErrInvalidConfig) ||
			!strings.Contains(err.Error(), "does not support chat completion") {
			t.Fatalf("UpdateSession(%q) error = %v", ref, err)
		}
	}
}

func TestSlashPromptDispatch(t *testing.T) {
	for _, tc := range []struct {
		input, server, prompt string
		plain                 bool
	}{
		{input: "mcp:github:list_issues", server: "github", prompt: "list_issues"},
		{input: "MCP:GitHub:List_Issues", server: "GitHub", prompt: "List_Issues"},
		{input: "mcp://github/list", plain: true},
		{input: "mcp:github"},
		{input: "mcp::prompt"},
		{input: "mcp:github:list/issues", plain: true},
		{input: "file:mcp:github:x"},
		{input: "etc/hosts", plain: true},
		{input: "./run.sh", plain: true},
		{input: "../script", plain: true},
		{input: "a/b", plain: true},
		{input: "review"},
		{input: "compact"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			cfg := sessionConfig(t)
			reg := warp.NewRegistry(nil)

			if tc.server != "" {
				def := &warp.MCP{
					Kind:      warp.KindMCP,
					Namespace: warp.NamespaceWorkspace,
					Metadata:  warp.Metadata{Name: tc.server},
				}
				reg.Set(def.QualifiedName(), def)
			}

			cfg.Workspace = catalogWorkspace{
				View:    cfg.Workspace,
				catalog: workspace.NewCatalog(reg, cfg.WorkDir, cfg.WorkDir),
			}

			var input string

			cfg.Harness = scriptedHarness{stream: func(_ context.Context, in harness.Input) iter.Seq2[any, error] {
				return func(yield func(any, error) bool) {
					input = in.Message.GetContent().Text()
					yield(harness.Completed{}, nil)
				}
			}}
			s := openSession(t, cfg)

			err := s.Send(t.Context(), api.SendRequest{Content: "/" + tc.input})
			switch {
			case tc.prompt != "":
				wantMsg := fmt.Sprintf("MCP prompt %q needs a running MCP runtime", tc.prompt)
				if !errors.Is(err, session.ErrInvalidConfig) || !strings.Contains(err.Error(), wantMsg) {
					t.Fatalf("Send = %v", err)
				}
			case tc.plain:
				if err != nil {
					t.Fatal(err)
				}

				if err := s.Wait(t.Context()); err != nil {
					t.Fatal(err)
				}

				if input != "/"+tc.input {
					t.Fatalf("turn input = %q", input)
				}
			default:
				if !errors.Is(err, session.ErrUnknownCommand) {
					t.Fatalf("Send = %v, want unknown command", err)
				}
			}
		})
	}
}

func TestThinkingValidationAndConfig(t *testing.T) {
	prof := &profile.Profile{Capabilities: profile.Capabilities{ReasoningOptions: []profile.ReasoningOption{
		{Type: "effort", Values: []string{"minimal", "high"}},
		{Type: "budget_tokens", Min: 100, Max: 1000},
		{Type: "toggle"},
	}}}
	cases := []struct {
		name    string
		setting api.ThinkingSetting
		valid   bool
	}{
		{"effort", api.ThinkingSetting{Type: "effort", Effort: "minimal"}, true},
		{"invalid effort", api.ThinkingSetting{Type: "effort", Effort: "low"}, false},
		{"budget", api.ThinkingSetting{Type: "budget", Budget: 200}, true},
		{"budget below minimum", api.ThinkingSetting{Type: "budget", Budget: 99}, false},
		{"budget above maximum", api.ThinkingSetting{Type: "budget", Budget: 1001}, false},
		{"toggle off", api.ThinkingSetting{Type: "toggle", Enabled: false}, true},
		{"unknown", api.ThinkingSetting{Type: "other"}, false},
	}
	model := models.Merge("provider/model", "ollama", nil, prof)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, _, err := model.Configure(models.Settings{Thinking: &tc.setting, StrictThinking: true})
			if (err == nil) != tc.valid {
				t.Fatalf("resolve thinking: %v", err)
			}

			if tc.valid && resolved.Thinking == nil {
				t.Fatalf("thinking missing: %+v", resolved)
			}
		})
	}

	if _, _, err := (models.Model{}).Configure(models.Settings{
		Thinking:       &api.ThinkingSetting{Type: "toggle"},
		StrictThinking: true,
	}); err == nil {
		t.Fatal("unknown model must not accept a toggle")
	}

	for _, setting := range []api.ThinkingSetting{
		{Type: "toggle", Enabled: false},
		{Type: "budget", Budget: 200},
		{Type: "effort", Effort: "minimal"},
	} {
		got, _, err := model.Configure(models.Settings{Thinking: &setting, StrictThinking: true})
		if err != nil || got.Thinking == nil || (setting.Type == "toggle" && got.Thinking.Enabled) ||
			(setting.Type == "budget" && got.Thinking.Budget != 200) ||
			(setting.Type == "effort" && got.Thinking.Effort != "minimal") {
			t.Fatalf("thinking setting %+v: %+v, %v", setting, got, err)
		}
	}
}

func TestThinkingDiagnostics(t *testing.T) {
	ctx := context.Background()
	cfg := sessionConfig(t)
	reg := warp.NewRegistry(nil)
	thinker := &warp.Agent{
		Kind:      warp.KindAgent,
		Namespace: warp.NamespaceWorkspace,
		Metadata:  warp.Metadata{Name: "thinker"},
		Spec:      warp.AgentSpec{Thinking: &warp.AgentThinking{Type: "effort", Effort: "high"}},
	}
	reg.Set(thinker.QualifiedName(), thinker)
	ws := catalogWorkspace{View: cfg.Workspace, catalog: workspace.NewCatalog(reg, cfg.WorkDir, cfg.WorkDir)}
	cfg.Workspace = ws
	catalog := testCatalog(t, ws,
		warp.ProviderModel{
			ID: "supported",
			Capabilities: &warp.ProviderModelCapabilities{
				Thinking: []warp.ProviderModelThinkingCapability{
					{Type: "effort", AllowedEfforts: []string{"high"}},
				},
			},
		},
		warp.ProviderModel{ID: "unsupported", Capabilities: &warp.ProviderModelCapabilities{}},
	)

	cfg.Catalog = func() session.ModelCatalog { return catalog() }
	cfg.Session.Agent = "thinker"
	cfg.Session.Model = "local/unsupported"
	cfg.Harness = scriptedHarness{}
	sess := openSession(t, cfg)

	_, thinking, found := sess.ResolvedModel()
	if !found || thinking != nil || len(sess.Diagnostics) != 1 || sess.Diagnostics[0].Code != "thinking_unsupported" {
		t.Fatalf("agent thinking: %+v, %+v", thinking, sess.Diagnostics)
	}

	err := sess.Update(ctx, api.UpdateSessionRequest{
		Config: api.SessionConfig{
			Model:    "local/supported",
			Thinking: &api.ThinkingSetting{Type: "effort", Effort: "high"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	changedCatalog := testCatalog(t, ws, warp.ProviderModel{
		ID:           "supported",
		Capabilities: &warp.ProviderModelCapabilities{},
	})

	snapshot := sess.Clone()
	original := catalog
	catalog = changedCatalog
	sess.Refresh(ctx)

	if sess.Config.Thinking == nil ||
		len(sess.Diagnostics) != 1 ||
		sess.Diagnostics[0].Code != "thinking_override_unsupported" {
		t.Fatalf("reload diagnostics: %+v", sess.Diagnostics)
	}

	loaded, err := session.Open(ctx, snapshot, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, loaded)

	if loaded.Config.Thinking == nil ||
		len(loaded.Diagnostics) != 1 ||
		loaded.Diagnostics[0].Code != "thinking_override_unsupported" {
		t.Fatalf("reopened diagnostics: %+v", loaded.Diagnostics)
	}

	catalog = original

	err = sess.Update(ctx, api.UpdateSessionRequest{Config: api.SessionConfig{Model: "local/unsupported"}})
	if err != nil ||
		sess.Config.Thinking != nil ||
		len(sess.Diagnostics) != 2 ||
		sess.Diagnostics[1].Code != "thinking_override_cleared" {
		t.Fatalf("model change: %+v, %v", sess.Diagnostics, err)
	}
}

func TestSlashCommandAndSkillReceiveRuntimeEnvAndLimits(t *testing.T) {
	ctx := t.Context()
	cfg := sessionConfig(t)
	reg := warp.NewRegistry(nil)

	sk := &warp.Skill{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindSkill,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "env-skill", Description: "Env skill"},
		Spec: warp.SkillSpec{
			Instructions: "skill-cwd={{.Environment.CWD}} " +
				"skill-rg={{.Environment.RgAvailable}} skill-ctx={{.Limits.ContextTokens}}",
		},
	}
	rl := &warp.Rule{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindRule,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "env-rule", Description: "Env rule"},
		Spec: warp.RuleSpec{
			Instructions: "rule-gh={{.Environment.GhAvailable}} rule-lines={{.Limits.OutputMaxLines}}",
		},
	}
	cmd := &warp.Command{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindCommand,
		Namespace:  warp.NamespaceWorkspace,
		Metadata:   warp.Metadata{Name: "env-cmd", Description: "Env command"},
		Spec: warp.CommandSpec{
			Skills: []string{"env-skill"},
			Rules:  []string{"env-rule"},
			Instructions: "cmd-git={{.Environment.GitAvailable}} " +
				"cmd-out={{.Limits.OutputTokens}} arg={{.RawArguments}}",
		},
	}

	reg.Set(sk.QualifiedName(), sk)
	reg.Set(rl.QualifiedName(), rl)
	reg.Set(cmd.QualifiedName(), cmd)

	cat := workspace.NewCatalog(reg, cfg.WorkDir, cfg.WorkDir)
	cat.SetRuntimeEnv(workspace.RuntimeEnv{
		CWD:          cfg.WorkDir,
		GitAvailable: true,
		RgAvailable:  true,
		GhAvailable:  false,
	})

	ws := catalogWorkspace{View: cfg.Workspace, catalog: cat}
	cfg.Workspace = ws
	cfg.Catalog = testCatalog(t, ws, warp.ProviderModel{
		ID: "sized",
		Limits: warp.ProviderModelLimits{
			Context: 128000,
			Output:  8192,
		},
	})
	cfg.Session.Model = "local/sized"

	var delivered []string

	cfg.Harness = scriptedHarness{stream: func(_ context.Context, in harness.Input) iter.Seq2[any, error] {
		return func(yield func(any, error) bool) {
			delivered = append(delivered, in.Message.GetContent().Text())
			yield(harness.Completed{}, nil)
		}
	}}

	sess := openSession(t, cfg)

	if err := sess.Send(ctx, api.SendRequest{Content: "/env-cmd hello"}); err != nil {
		t.Fatalf("Send(/env-cmd): %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait(/env-cmd): %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "/env-skill"}); err != nil {
		t.Fatalf("Send(/env-skill): %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait(/env-skill): %v", err)
	}

	if len(delivered) != 2 {
		t.Fatalf("delivered %d turns, want 2", len(delivered))
	}

	wantCWD := "skill-cwd=" + filepath.Clean(cfg.WorkDir)

	cmdText := delivered[0]
	for _, want := range []string{
		wantCWD,
		"skill-rg=true",
		"skill-ctx=128000",
		"rule-gh=false",
		"rule-lines=500",
		"cmd-git=true",
		"cmd-out=8192",
		"arg=hello",
	} {
		if !strings.Contains(cmdText, want) {
			t.Errorf("command turn missing %q in:\n%s", want, cmdText)
		}
	}

	skillText := delivered[1]
	for _, want := range []string{
		wantCWD,
		"skill-rg=true",
		"skill-ctx=128000",
	} {
		if !strings.Contains(skillText, want) {
			t.Errorf("skill turn missing %q in:\n%s", want, skillText)
		}
	}
}

type promptCaptureProvider struct {
	llm.Provider
	mu           sync.Mutex
	systemPrompt string
}

func (*promptCaptureProvider) Name() string                    { return "local" }
func (*promptCaptureProvider) ListProfiles() []profile.Profile { return nil }
func (*promptCaptureProvider) GetProfile(string) (profile.Profile, bool) {
	return profile.Profile{}, false
}

func (p *promptCaptureProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	if len(req.Messages) > 0 && req.Messages[0].Role() == message.RoleSystem {
		p.systemPrompt = req.Messages[0].GetContent().Text()
	}
	p.mu.Unlock()

	return func(yield func(message.AssistantChunk, error) bool) {
		yield(message.AssistantChunk{
			Content: message.Content{&message.TextBlock{Text: "ok"}},
			Done:    true,
		}, nil)
	}, nil
}

func (p *promptCaptureProvider) lastSystemPrompt() string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.systemPrompt
}

type promptCaptureGateway struct {
	session.Gateway
	provider *promptCaptureProvider
}

func (g promptCaptureGateway) LLM(_ context.Context, m models.Model, c llm.ModelConfig) (*llm.Model, error) {
	return llm.NewModel(g.provider, string(m.ID), &c)
}

func captureSystemPrompt(
	t *testing.T,
	ws *workspace.Workspace,
	agentName string,
	parent *session.Session,
	restored bool,
) string {
	t.Helper()

	prov := &promptCaptureProvider{}

	cfg := sessionConfig(t)
	cfg.DB = childSessionDB(t)
	cfg.Root = t.TempDir()
	cfg.Timeline = nil
	cfg.Journal = nil
	cfg.MediaStore = nil
	cfg.Harness = nil
	cfg.WorkDir = ws.CWD()
	cfg.Workspace = ws
	cfg.Catalog = testCatalog(t, ws, warp.ProviderModel{ID: "chat-model"})
	cfg.Session.Model = "local/chat-model"
	cfg.Session.Agent = agentName
	cfg.Parent = parent
	cfg.Gateway = func() session.Gateway { return promptCaptureGateway{provider: prov} }

	var (
		sess *session.Session
		err  error
	)

	if restored {
		dbSess := &session.Session{
			ID:      uuid.NewString(),
			Title:   "Restored session",
			WorkDir: ws.CWD(),
			Config:  cfg.Session,
		}
		sess, err = session.Open(t.Context(), dbSess, cfg)
	} else {
		sess, err = session.New(t.Context(), cfg)
	}

	if err != nil {
		t.Fatalf("open session(%q): %v", agentName, err)
	}

	if parent == nil {
		t.Cleanup(func() { closeTestResource(t, sess) })
	} else {
		t.Cleanup(func() { _ = sess.Close() })
	}

	if err := sess.Send(t.Context(), api.SendRequest{Content: "ping"}); err != nil {
		t.Fatalf("Send(%q): %v", agentName, err)
	}

	if err := sess.Wait(t.Context()); err != nil {
		t.Fatalf("Wait(%q): %v", agentName, err)
	}

	return prov.lastSystemPrompt()
}

func TestSystemPromptCapabilitiesAndUserInstructions(t *testing.T) {
	testutils.SetupXDG(t, "session-prompt-features")
	dir := t.TempDir()

	agentsDir := filepath.Join(dir, ".agents", "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	customAgent := "---\n" +
		"apiVersion: warp/v1alpha1\n" +
		"kind: Agent\n" +
		"metadata:\n" +
		"  name: custom\n" +
		"  description: Custom human-facing agent\n" +
		"spec:\n" +
		"  triggers:\n" +
		"    - human\n" +
		"---\n" +
		"You are a custom standalone agent.\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "custom.agent.md"), []byte(customAgent), 0o600); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	// 1. Default settings inject <output_capabilities> (mermaid + math) for main and custom agents.
	for _, agentName := range []string{workspace.AgentNameMain, "custom"} {
		prompt := captureSystemPrompt(t, ws, agentName, nil, false)

		if !strings.Contains(prompt, "<output_capabilities>\n") ||
			!strings.Contains(prompt, "mermaid") ||
			!strings.Contains(prompt, "LaTeX math") {
			t.Errorf("agent %q missing default <output_capabilities>:\n%s", agentName, prompt)
		}

		if strings.Contains(prompt, "<user_instructions>\n") {
			t.Errorf("agent %q unexpectedly included <user_instructions>:\n%s", agentName, prompt)
		}
	}

	// 2. Disabling mermaid in settings.json omits mermaid even on main (proving no hardcoded line),
	// keeps math, and injects prompts.append into <user_instructions>.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	settingsJSON := "{\n" +
		"  \"prompts\": {\n" +
		"    \"features\": {\n" +
		"      \"mermaid\": false\n" +
		"    },\n" +
		"    \"append\": [\n" +
		"      \"Prefer standard library solutions.\"\n" +
		"    ]\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(globalPath, []byte(settingsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, agentName := range []string{workspace.AgentNameMain, "custom"} {
		prompt := captureSystemPrompt(t, ws, agentName, nil, false)

		if strings.Contains(prompt, "mermaid") {
			t.Errorf("agent %q still contains mermaid when disabled:\n%s", agentName, prompt)
		}

		if !strings.Contains(prompt, "<output_capabilities>\n") || !strings.Contains(prompt, "LaTeX math") {
			t.Errorf("agent %q missing math in <output_capabilities>:\n%s", agentName, prompt)
		}

		if !strings.Contains(
			prompt,
			"<user_instructions>\n- Prefer standard library solutions.\n</user_instructions>",
		) {
			t.Errorf("agent %q missing <user_instructions>:\n%s", agentName, prompt)
		}
	}

	// 3. Delegated subagents and title-generator never receive <output_capabilities> or <user_instructions>.
	parentCfg := sessionConfig(t)
	parentCfg.DB = childSessionDB(t)
	parentCfg.WorkDir = dir
	parentCfg.Workspace = ws
	parentCfg.Catalog = testCatalog(t, ws, warp.ProviderModel{ID: "chat-model"})
	parentCfg.Session.Model = "local/chat-model"
	parentCfg.Gateway = func() session.Gateway { return childGateway{} }
	parentCfg.Harness = scriptedHarness{
		stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
			return func(func(any, error) bool) {}
		},
	}
	parent := openSession(t, parentCfg)

	subPrompt := captureSystemPrompt(t, ws, "custom", parent, false)
	if !strings.Contains(subPrompt, "<subagent_context>") {
		t.Fatalf("expected <subagent_context> in subagent prompt:\n%s", subPrompt)
	}

	if strings.Contains(subPrompt, "<output_capabilities>") || strings.Contains(subPrompt, "<user_instructions>") {
		t.Fatalf("delegated subagent must not receive capabilities or user instructions:\n%s", subPrompt)
	}

	titlePrompt := captureSystemPrompt(t, ws, workspace.AgentNameTitleGenerator, nil, true)
	if strings.Contains(titlePrompt, "<output_capabilities>") || strings.Contains(titlePrompt, "<user_instructions>") {
		t.Fatalf("title-generator must not receive capabilities or user instructions:\n%s", titlePrompt)
	}
}

// TestScratchpadPromptBlock verifies the daemon-managed <scratchpad> block:
// injected for sessions with filesystem or shell tools, listing the parent's
// read-only directories for delegated subagents, and omitted for the
// title-generator and tool-less agents.
func TestScratchpadPromptBlock(t *testing.T) {
	testutils.SetupXDG(t, "session-prompt-scratchpad")
	dir := t.TempDir()

	agentsDir := filepath.Join(dir, ".agents", "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	customAgent := "---\n" +
		"apiVersion: warp/v1alpha1\n" +
		"kind: Agent\n" +
		"metadata:\n" +
		"  name: custom\n" +
		"  description: Custom human-facing agent\n" +
		"spec:\n" +
		"  triggers:\n" +
		"    - human\n" +
		"---\n" +
		"You are a custom standalone agent.\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "custom.agent.md"), []byte(customAgent), 0o600); err != nil {
		t.Fatal(err)
	}

	// The tool-less agent declares no filesystem or shell tools and restricts
	// the rest through its policy ceiling.
	noToolsAgent := "---\n" +
		"apiVersion: warp/v1alpha1\n" +
		"kind: Agent\n" +
		"metadata:\n" +
		"  name: notool\n" +
		"  description: Agent without filesystem or shell tools\n" +
		"spec:\n" +
		"  triggers:\n" +
		"    - human\n" +
		"  tools:\n" +
		"    - tasks\n" +
		"  policies:\n" +
		"    tools:\n" +
		"      include: [tasks]\n" +
		"---\n" +
		"You have no tools.\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "notool.agent.md"), []byte(noToolsAgent), 0o600); err != nil {
		t.Fatal(err)
	}

	wildcardAgent := "---\n" +
		"apiVersion: warp/v1alpha1\n" +
		"kind: Agent\n" +
		"metadata:\n" +
		"  name: wildcard\n" +
		"  description: Wildcard tool agent\n" +
		"spec:\n" +
		"  triggers:\n" +
		"    - human\n" +
		"  tools:\n" +
		"    - \"*\"\n" +
		"---\n" +
		"You have all tools.\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "wildcard.agent.md"), []byte(wildcardAgent), 0o600); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	// 1. Top-level sessions with filesystem or shell tools (explicit or
	// wildcard) name their own scratchpad directory.
	for _, agentName := range []string{workspace.AgentNameMain, "wildcard"} {
		prompt := captureSystemPrompt(t, ws, agentName, nil, false)

		if !strings.Contains(prompt, "<scratchpad>\n") {
			t.Fatalf("agent %q missing <scratchpad> block:\n%s", agentName, prompt)
		}

		if !strings.Contains(prompt, "$TASKSMITH_SCRATCHPAD") {
			t.Errorf("agent %q scratchpad block missing $TASKSMITH_SCRATCHPAD:\n%s", agentName, prompt)
		}

		if strings.Contains(prompt, "Parent scratchpad") {
			t.Errorf("top-level agent %q must not list parent directories:\n%s", agentName, prompt)
		}
	}

	// 2. Delegated subagents also list the parent's read-only directories.
	parentCfg := sessionConfig(t)
	parentCfg.DB = childSessionDB(t)
	parentCfg.WorkDir = dir
	parentCfg.Workspace = ws
	parentCfg.Catalog = testCatalog(t, ws, warp.ProviderModel{ID: "chat-model"})
	parentCfg.Session.Model = "local/chat-model"
	parentCfg.Session.Agent = workspace.AgentNameMain
	parentCfg.Gateway = func() session.Gateway { return childGateway{} }
	parentCfg.Harness = scriptedHarness{
		stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
			return func(func(any, error) bool) {}
		},
	}
	parent := openSession(t, parentCfg)

	subPrompt := captureSystemPrompt(t, ws, workspace.AgentNameMain, parent, false)

	if !strings.Contains(subPrompt, "<scratchpad>\n") {
		t.Fatalf("subagent missing <scratchpad> block:\n%s", subPrompt)
	}

	if !strings.Contains(subPrompt, "- Parent scratchpad: ") ||
		!strings.Contains(subPrompt, "- Parent plans: ") {
		t.Errorf("subagent scratchpad block missing parent directories:\n%s", subPrompt)
	}

	if !strings.Contains(subPrompt, parent.ScratchpadDir()) {
		t.Errorf("subagent scratchpad block missing parent scratchpad path %q:\n%s",
			parent.ScratchpadDir(), subPrompt)
	}

	if !strings.Contains(subPrompt, parent.PlansDir()) {
		t.Errorf("subagent scratchpad block missing parent plans path %q:\n%s",
			parent.PlansDir(), subPrompt)
	}

	// 3. The title-generator and tool-less agents never receive the block.
	titlePrompt := captureSystemPrompt(t, ws, workspace.AgentNameTitleGenerator, nil, true)
	if strings.Contains(titlePrompt, "<scratchpad>\n") {
		t.Fatalf("title-generator must not receive <scratchpad>:\n%s", titlePrompt)
	}

	noToolsPrompt := captureSystemPrompt(t, ws, "notool", nil, false)
	if strings.Contains(noToolsPrompt, "<scratchpad>\n") {
		t.Fatalf("tool-less agent must not receive <scratchpad>:\n%s", noToolsPrompt)
	}

	customPrompt := captureSystemPrompt(t, ws, "custom", nil, false)
	if strings.Contains(customPrompt, "<scratchpad>\n") {
		t.Fatalf("agent without filesystem or shell tools must not receive <scratchpad>:\n%s", customPrompt)
	}
}

// TestScratchpadSessionEndToEnd exercises the scratchpad wiring end to end:
// TASKSMITH_SCRATCHPAD reaches the sandbox environment, the session's own
// scratchpad is lazily created on write and readable back, and a delegated
// subagent writes its own scratchpad while reading the parent's scratchpad
// and plans read-only.
func TestScratchpadSessionEndToEnd(t *testing.T) {
	testutils.SetupXDG(t, "session-scratchpad-e2e")
	ws := newStateWorkspace()

	cfg := sessionConfig(t)
	cfg.DB = childSessionDB(t)
	cfg.Root = t.TempDir()
	cfg.WorkDir = ws.CWD()
	cfg.Workspace = ws
	cfg.Catalog = testCatalog(t, ws, warp.ProviderModel{ID: "chat-model"})
	cfg.Session.Model = "local/chat-model"
	cfg.Session.Agent = workspace.AgentNameMain
	cfg.Session.Sandbox = api.SandboxLocal
	cfg.Gateway = func() session.Gateway { return promptCaptureGateway{provider: &promptCaptureProvider{}} }
	cfg.WorkDir = t.TempDir()
	cfg.Sandbox = nil
	cfg.Harness = nil

	parent := openSession(t, cfg)
	defer func() { _ = parent.Close() }()

	if got := parent.ScratchpadDir(); got != filepath.Join(cfg.Root, "scratchpad") {
		t.Fatalf("ScratchpadDir() = %q, want %q", got, filepath.Join(cfg.Root, "scratchpad"))
	}

	if got := parent.Sandbox.Env()["TASKSMITH_SCRATCHPAD"]; got != parent.ScratchpadDir() {
		t.Errorf("sandbox env TASKSMITH_SCRATCHPAD = %q, want %q", got, parent.ScratchpadDir())
	}

	if _, err := os.Stat(parent.ScratchpadDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("scratchpad must not be pre-created: stat err = %v", err)
	}

	if err := parent.Sandbox.FS().MkdirAll(t.Context(), parent.ScratchpadDir(), 0o755); err != nil {
		t.Fatalf("mkdir scratchpad: %v", err)
	}

	note := filepath.Join(parent.ScratchpadDir(), "notes.txt")
	if err := parent.Sandbox.FS().WriteFile(t.Context(), note, []byte("parent note"), 0o644); err != nil {
		t.Fatalf("write scratchpad note: %v", err)
	}

	data, err := parent.Sandbox.FS().ReadFile(t.Context(), note)
	if err != nil {
		t.Fatalf("read scratchpad note: %v", err)
	}

	if string(data) != "parent note" {
		t.Errorf("scratchpad note = %q, want %q", data, "parent note")
	}

	plan := filepath.Join(parent.PlansDir(), "plan.md")
	if err := parent.Sandbox.FS().MkdirAll(t.Context(), parent.PlansDir(), 0o755); err != nil {
		t.Fatalf("mkdir plans: %v", err)
	}

	if err := parent.Sandbox.FS().WriteFile(t.Context(), plan, []byte("parent plan"), 0o644); err != nil {
		t.Fatalf("write parent plan: %v", err)
	}

	subCfg := sessionConfig(t)
	subCfg.DB = childSessionDB(t)
	subCfg.Root = t.TempDir()
	subCfg.WorkDir = t.TempDir()
	subCfg.Sandbox = nil
	subCfg.Harness = nil
	subCfg.Workspace = ws
	subCfg.Catalog = testCatalog(t, ws, warp.ProviderModel{ID: "chat-model"})
	subCfg.Session.Model = "local/chat-model"
	subCfg.Session.Agent = workspace.AgentNameMain
	subCfg.Session.Sandbox = api.SandboxLocal

	subCfg.Parent = parent
	subCfg.Gateway = func() session.Gateway { return childGateway{} }
	subCfg.Session.Sandbox = api.SandboxLocal

	child := openSession(t, subCfg)

	if got := child.Sandbox.Env()["TASKSMITH_SCRATCHPAD"]; got != child.ScratchpadDir() {
		t.Errorf("child TASKSMITH_SCRATCHPAD = %q, want %q", got, child.ScratchpadDir())
	}

	own := filepath.Join(child.ScratchpadDir(), "draft.txt")
	if err := child.Sandbox.FS().MkdirAll(t.Context(), child.ScratchpadDir(), 0o755); err != nil {
		t.Fatalf("child mkdir scratchpad: %v", err)
	}

	if err := child.Sandbox.FS().WriteFile(t.Context(), own, []byte("child draft"), 0o644); err != nil {
		t.Fatalf("child write own scratchpad: %v", err)
	}

	if _, err := child.Sandbox.FS().ReadFile(t.Context(), note); err != nil {
		t.Errorf("child read parent scratchpad note: %v", err)
	}

	if _, err := child.Sandbox.FS().ReadFile(t.Context(), plan); err != nil {
		t.Errorf("child read parent plan: %v", err)
	}

	if err := child.Sandbox.FS().WriteFile(t.Context(), note, []byte("tampered"), 0o644); err == nil {
		t.Error("child must not write parent scratchpad")
	}

	if err := child.Sandbox.FS().WriteFile(t.Context(), plan, []byte("tampered"), 0o644); err == nil {
		t.Error("child must not write parent plans")
	}
}
