package session_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"

	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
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
	ws := sessionConfig(t).Workspace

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
	ws := sessionConfig(t).Workspace

	catalog := testCatalog(t, ws, warp.ProviderModel{ID: "silent-model"})

	_, _, _, _, err := session.Preview(t.Context(), ws, catalog(), api.SessionConfig{Model: "local/silent-model"})
	if err != nil {
		t.Fatalf("a model with no reported completion flag must stay selectable, got: %v", err)
	}
}

func TestPreviewRejectsNonCompletionModel(t *testing.T) {
	ctx := context.Background()
	ws := sessionConfig(t).Workspace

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
	ws := sessionConfig(t).Workspace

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
