package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/warp"
)

func TestSessionModelDiagnosticsAndRequests(t *testing.T) {
	ctx := context.Background()
	requests := make(chan map[string]any, 4)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			w.WriteHeader(http.StatusNotFound)
			return
		}

		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		requests <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"model","message":{"role":"assistant","content":"done"},"done":true}` + "\n"))
	}))
	defer server.Close()
	db, ws, _, pub, _ := setupTestEnv(t, nil)

	dir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: cold\nspec:\n" +
		"  temperature: 0.0\n---\nYou are helpful.\n"
	if err := os.WriteFile(filepath.Join(dir, "cold.agent.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	gw, err := gateway.New(
		ctx,
		gateway.Config{Providers: []gateway.ProviderConfig{{Name: "local", Type: "ollama", Endpoint: server.URL}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, gw)

	perms, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}
	tempTrue := true
	tempFalse := false
	catalog := testCatalog(
		t,
		ws,
		warp.ProviderModel{
			ID: "supported",
			Capabilities: &warp.ProviderModelCapabilities{
				Temperature: &tempTrue,
				Thinking: []warp.ProviderModelThinkingCapability{
					{Type: "effort", AllowedEfforts: []string{"low", "high"}},
				},
			},
		},
		warp.ProviderModel{ID: "unsupported", Capabilities: &warp.ProviderModelCapabilities{Temperature: &tempFalse}},
	)

	mgr, err := newTestCoordinator(
		session.Config{
			DB:          db,
			Workspace:   ws,
			Gateway:     func() session.Gateway { return gw },
			Publisher:   pub,
			Logger:      log.Default(),
			Permissions: perms,
			Catalog:     catalog,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, mgr)

	sess, _, err := mgr.Create(
		ctx,
		api.CreateSessionRequest{Title: "test", Config: api.SessionConfig{Agent: "cold", Model: "local/unsupported"}},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(sess.Diagnostics) != 1 || sess.Diagnostics[0].Code != "temperature_unsupported" {
		t.Fatalf("diagnostics: %+v", sess.Diagnostics)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "hello"}); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	first := <-requests
	if options, ok := first["options"].(map[string]any); ok {
		if _, exists := options["temperature"]; exists {
			t.Fatalf("unexpected temperature: %#v", first)
		}
	}

	updated, err := mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Model: "local/supported"}},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(updated.Diagnostics) != 0 {
		t.Fatalf("diagnostics not cleared: %+v", updated.Diagnostics)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "hello again"}); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	second := <-requests

	options, ok := second["options"].(map[string]any)
	if !ok || options["temperature"] != float64(0) {
		t.Fatalf("zero temperature missing: %#v", second)
	}

	updated, err = mgr.Update(
		ctx,
		sess.ID,
		api.UpdateSessionRequest{Config: api.SessionConfig{Agent: "main", Model: "local/unsupported"}},
	)
	if err != nil {
		t.Fatal(err)
	}

	if len(updated.Diagnostics) != 1 || updated.Diagnostics[0].Code != "temperature_unsupported" {
		t.Fatalf("agent switch diagnostics: %+v", updated.Diagnostics)
	}

	reopened, err := newTestCoordinator(
		session.Config{
			DB:          db,
			Workspace:   ws,
			Gateway:     func() session.Gateway { return gw },
			Publisher:   pub,
			Logger:      log.Default(),
			Permissions: perms,
			Catalog:     catalog,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, reopened)

	loaded, err := reopened.Get(ctx, sess.ID)
	if err != nil || len(loaded.Diagnostics) != 1 || loaded.Diagnostics[0].Code != "temperature_unsupported" {
		t.Fatalf("reopened diagnostics: %+v, %v", loaded, err)
	}
	mgr.Refresh()

	if len(sess.Diagnostics) != 1 || sess.Harness == nil {
		t.Fatalf("refresh state: %+v, harness=%v", sess.Diagnostics, sess.Harness)
	}
	mgr.cfg.Harness = emptyStream{}
	// The built-in title generator declares spec.models ["@fast", "@default"],
	// so it runs on the workspace tier resolution (here @fast is undeclared and
	// @default resolves to local/supported) instead of the delegating session's
	// model, which keeps title generation off expensive session models.
	for _, tc := range []struct {
		model           string
		wantTemperature bool
	}{
		{"local/supported", true},
		{"local/unsupported", true},
	} {
		titleSession, _, err := mgr.Create(
			ctx,
			api.CreateSessionRequest{Config: api.SessionConfig{Agent: "cold", Model: tc.model}},
		)
		if err != nil {
			t.Fatal(err)
		}

		if err := titleSession.Send(ctx, api.SendRequest{Content: "test title"}); err != nil {
			t.Fatal(err)
		}
		mgr.cfg.WaitGroup.Wait()
		body := <-requests
		options, _ := body["options"].(map[string]any)

		temp, present := options["temperature"]
		if present != tc.wantTemperature {
			t.Fatalf("title request for %s: %#v", tc.model, body)
		}

		if present && (temp.(float64) < 0.099 || temp.(float64) > 0.101) {
			t.Fatalf("title temperature: %v", temp)
		}
	}

	titleManifest := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: title-generator\n" +
		"spec:\n  temperature: 0.0\n  thinking:\n    type: effort\n    effort: high\n---\nGenerate a title.\n"
	if err := os.WriteFile(filepath.Join(dir, "title-generator.agent.md"), []byte(titleManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		model     string
		thinking  *api.ThinkingSetting
		wantThink any
	}{
		{"local/supported", &api.ThinkingSetting{Type: "effort", Effort: "low"}, "high"},
		{"local/unsupported", nil, nil},
	} {
		titleSession, _, err := mgr.Create(
			ctx,
			api.CreateSessionRequest{Config: api.SessionConfig{Agent: "cold", Model: tc.model, Thinking: tc.thinking}},
		)
		if err != nil {
			t.Fatal(err)
		}

		if err := titleSession.Send(ctx, api.SendRequest{Content: "test title"}); err != nil {
			t.Fatal(err)
		}
		mgr.cfg.WaitGroup.Wait()

		body := <-requests
		if body["think"] != tc.wantThink {
			t.Fatalf("title thinking for %s: %#v", tc.model, body)
		}

		options, _ := body["options"].(map[string]any)
		if tc.model == "local/supported" && options["temperature"] != float64(0) {
			t.Fatalf("title agent zero temperature missing: %#v", body)
		}

		if tc.model == "local/unsupported" {
			if _, present := options["temperature"]; present {
				t.Fatalf("unsupported title temperature sent: %#v", body)
			}
		}
	}
}

func TestChildTitleScope(t *testing.T) {
	var got scope.Scope
	_, _, _, _, mgr := setupTestEnv(
		t,
		&fakeProvider{chunkHandler: func(ctx context.Context, _ *llm.Request) ([]message.AssistantChunk, error) {
			got, _ = scope.From(ctx)
			return nil, errors.New("stop after scope capture")
		}},
	)

	mgr.cfg.Harness = emptyStream{}

	child, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}

	child.ParentID = "parent"
	if err := child.Send(t.Context(), api.SendRequest{Content: "inspect"}); err != nil {
		t.Fatal(err)
	}
	mgr.cfg.WaitGroup.Wait()

	if got.SessionID != child.ID || got.ParentSessionID != "parent" || got.Purpose != "title" {
		t.Fatalf("title scope: %+v", got)
	}
}

type emptyStream struct{ harness.Harness }

func (emptyStream) Stream(context.Context, harness.Input) iter.Seq2[any, error] {
	return func(func(any, error) bool) {}
}
