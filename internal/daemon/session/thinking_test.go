package session

import (
	"context"
	"testing"

	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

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
	mgr := stateCoordinator(t)
	reg := warp.NewRegistry(nil)
	thinker := &warp.Agent{
		Kind:      warp.KindAgent,
		Namespace: warp.NamespaceWorkspace,
		Metadata:  warp.Metadata{Name: "thinker"},
		Spec:      warp.AgentSpec{Thinking: &warp.AgentThinking{Type: "effort", Effort: "high"}},
	}
	reg.Set(thinker.QualifiedName(), thinker)
	ws := stateWorkspace{catalog: workspace.NewCatalog(reg, "/workspace", "/workspace")}
	mgr.cfg.Workspace = ws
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

	mgr.cfg.Catalog = catalog

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "test",
		Config: api.SessionConfig{
			Agent: "thinker",
			Model: "local/unsupported",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	resolved, diagnostics, err := sess.resolveModelConfig(sess.Config)
	if err != nil || resolved.Thinking != nil || len(diagnostics) != 1 ||
		diagnostics[0].Code != "thinking_unsupported" {
		t.Fatalf("agent thinking: %+v, %+v, %v", resolved, diagnostics, err)
	}

	_, err = mgr.Update(ctx, sess.ID, api.UpdateSessionRequest{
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

	cfg := mgr.cfg
	cfg.Catalog = changedCatalog

	reopened, err := coordinatorWithStore(cfg, mgr.store)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, reopened)

	loaded, err := reopened.Get(ctx, sess.ID)
	if err != nil || loaded.Config.Thinking == nil || len(loaded.Diagnostics) != 1 ||
		loaded.Diagnostics[0].Code != "thinking_override_unsupported" {
		t.Fatalf("reopened diagnostics: %+v, %v", loaded, err)
	}

	updated, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Model: "local/unsupported"}},
	)
	if err != nil || updated.Config.Thinking != nil || len(updated.Diagnostics) != 2 ||
		updated.Diagnostics[1].Code != "thinking_override_cleared" {
		t.Fatalf("model change: %+v, %v", updated, err)
	}
	sess.Lock()
	sess.Config.Thinking = &api.ThinkingSetting{Type: "effort", Effort: "high"}
	sess.Unlock()
	mgr.Refresh()

	if sess.Config.Thinking == nil || len(sess.Diagnostics) != 1 ||
		sess.Diagnostics[0].Code != "thinking_override_unsupported" {
		t.Fatalf("reload diagnostics: %+v", sess.Diagnostics)
	}
}
