package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestSubprojectSessionRestoreFromSQLite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	isolated := driver.IsolateXDG(t)

	ws := testutil.NewWorkspace(t)
	wsDir := ws.Dir()

	subDir := filepath.Join(wsDir, "packages", "sub")
	if err := os.MkdirAll(filepath.Join(wsDir, ".agents", "providers"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(subDir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}

	wsManifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: restore-mono\n" +
		"spec:\n  projects: [\".\", \"packages/sub\"]\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(wsManifest), 0o644); err != nil {
		t.Fatal(err)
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
	if err := os.WriteFile(
		filepath.Join(wsDir, ".agents", "providers", "fake.yaml"),
		[]byte(provYAML),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	rootAgentMD := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: main\nspec:\n" +
		"  models: [\"fake/root-model\"]\n  thinking:\n    type: effort\n    effort: high\n---\n" +
		"Root agent.\n{{if .Context}}<project_context " +
		"path=\"{{.Context.Path}}\">{{.Context.Instructions}}</project_context>{{end}}\n"
	if err := os.WriteFile(filepath.Join(wsDir, ".agents", "main.agent.md"), []byte(rootAgentMD), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(wsDir, "AGENTS.md"), []byte("Root context."), 0o644); err != nil {
		t.Fatal(err)
	}

	subAgentMD := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: main\nspec:\n" +
		"  tools: [\"bash\"]\n  models: [\"fake/sub-model\"]\n  thinking:\n    type: effort\n" +
		"    effort: low\n---\nSubagent restored.\n" +
		"{{if .Context}}<project_context " +
		"path=\"{{.Context.Path}}\">{{.Context.Instructions}}</project_context>{{end}}\n"
	if err := os.WriteFile(filepath.Join(subDir, ".agents", "main.agent.md"), []byte(subAgentMD), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(subDir, "AGENTS.md"),
		[]byte("Subproject restored context."),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(subDir, ".env"),
		[]byte("SUBPROJECT_RESTORE_ENV=sub-env-ok\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(subDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	startDaemon := func(prov *driver.FakeLLM) (*daemon.Daemon, *client.Client) {
		d := driver.New(t, testEnv, driver.WithWorkspace(ws), isolated, driver.WithGatewayPool(prov))
		return d.Daemon().Raw(), d.Daemon().Client().WithCWD(wsDir)
	}

	srv1, cli1 := startDaemon(&driver.FakeLLM{})

	rootSess, err := cli1.WithCWD(wsDir).CreateSession(ctx, api.CreateSessionRequest{Title: "root"})
	if err != nil {
		t.Fatalf("cli1 root CreateSession: %v", err)
	}

	subSess, err := cli1.WithCWD(subDir).CreateSession(ctx, api.CreateSessionRequest{
		Title:  "sub",
		Config: api.SessionConfig{Mode: api.ModeAuto},
	})
	if err != nil {
		t.Fatalf("cli1 sub CreateSession: %v", err)
	}

	if err := srv1.Close(ctx); err != nil {
		t.Fatalf("srv1.Close: %v", err)
	}

	var (
		mu             sync.Mutex
		restoredPrompt string
		step           int
	)
	prov2 := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if len(req.Messages) > 0 {
				sysText := req.Messages[0].GetContent().Text()
				if !strings.Contains(sysText, "title-generator") {
					mu.Lock()
					restoredPrompt = sysText
					step++
					cur := step
					mu.Unlock()

					var content message.Content

					if cur == 1 {
						bashCmd := "pwd && printf '%s' \"$SUBPROJECT_RESTORE_ENV\""
						if runtime.GOOS == "windows" {
							bashCmd = "(Get-Location).Path; $env:SUBPROJECT_RESTORE_ENV"
						}

						content = message.Content{&message.ToolCall{
							ID:   "bash-env",
							Name: "bash",
							Args: map[string]any{"command": bashCmd},
						}}
					} else {
						content = message.Content{&message.TextBlock{Text: "Restored."}}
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

	_, cli2 := startDaemon(prov2)

	rootCLI2 := cli2.WithCWD(wsDir)
	subCLI2 := cli2.WithCWD(subDir)

	// Open root workspace FIRST in srv2 so owner is rootDir, then restore subSess via SQLite.
	if _, err := rootCLI2.GetWorkspace(ctx); err != nil {
		t.Fatalf("rootCLI2.GetWorkspace: %v", err)
	}

	restored, err := rootCLI2.GetSession(ctx, subSess.ID)
	if err != nil {
		t.Fatalf("rootCLI2.GetSession(subSess): %v", err)
	}

	if restored.WorkDir != subDir {
		t.Errorf("restored.WorkDir = %q, want %q", restored.WorkDir, subDir)
	}

	if restored.Config.Model != "fake/sub-model" {
		t.Errorf("restored.Config.Model = %q, want fake/sub-model", restored.Config.Model)
	}

	if restored.Model == nil || restored.Model.ThinkingDefault == nil ||
		restored.Model.ThinkingDefault.Effort != "low" {
		t.Errorf("restored.Model = %+v, want ThinkingDefault.Effort='low'", restored.Model)
	}

	// Verify LatestSession scoping after cold restart
	if latestRoot, err := rootCLI2.LatestSession(ctx); err != nil || latestRoot == nil || latestRoot.ID != rootSess.ID {
		t.Errorf("rootCLI2.LatestSession = (%+v, %v), want %q", latestRoot, err, rootSess.ID)
	}

	if latestSub, err := subCLI2.LatestSession(ctx); err != nil || latestSub == nil || latestSub.ID != subSess.ID {
		t.Errorf("subCLI2.LatestSession = (%+v, %v), want %q", latestSub, err, subSess.ID)
	}

	// Verify restored session executes tools in subDir with subproject .env and AGENTS.md
	ready := make(chan struct{})
	doneTurn := make(chan struct{})
	var bashMsg api.Message
	var turnErr error

	go func() {
		for event, err := range subCLI2.EventsWithReady(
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
					bashMsg = *ev.Entry.Message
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

	if err := subCLI2.Send(
		ctx,
		subSess.ID,
		api.SendRequest{Content: "Verify restored subproject env and pwd"},
	); err != nil {
		t.Fatalf("subCLI2.Send: %v", err)
	}

	select {
	case <-doneTurn:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if turnErr != nil {
		t.Fatalf("restored turn error: %v", turnErr)
	}

	mu.Lock()
	gotPrompt := restoredPrompt
	mu.Unlock()

	if !strings.Contains(gotPrompt, "Subagent restored.") ||
		!strings.Contains(gotPrompt, "Subproject restored context.") {
		t.Errorf("restored system prompt missing subproject agent/AGENTS.md: %q", gotPrompt)
	}

	if strings.Contains(gotPrompt, "Root agent.") || strings.Contains(gotPrompt, "Root context.") {
		t.Errorf("restored system prompt leaked root agent/AGENTS.md: %q", gotPrompt)
	}

	var bashOut api.BashOutput
	if err := json.Unmarshal(bashMsg.StructuredContent, &bashOut); err != nil {
		t.Fatalf("decode bash output: %v (msg=%+v)", err, bashMsg)
	}

	if !strings.Contains(bashOut.Output, subDir) || !strings.Contains(bashOut.Output, "sub-env-ok") {
		t.Errorf("restored bash output = %q, want %q and sub-env-ok", bashOut.Output, subDir)
	}
}

func TestCreateSessionExplicitIDColdSQLiteNoDeadlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	isolated := driver.IsolateXDG(t)

	ws := testutil.NewWorkspace(t)
	wsDir := ws.Dir()

	subDir := filepath.Join(wsDir, "packages", "sub")
	if err := os.MkdirAll(filepath.Join(subDir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(wsDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	if err := workspace.TrustFolder(subDir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(wsDir, "WORKSPACE.md"),
		[]byte(
			"---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: cold-id\nspec:\n"+
				"  projects: [\".\", \"packages/sub\"]\n  defaultProvider: fake\n  defaultModels:\n"+
				"    completion: fake-default-model\n---\n",
		),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("cold id subproject"), 0o644); err != nil {
		t.Fatal(err)
	}

	newDaemon := func() (*daemon.Daemon, *client.Client) {
		d := driver.New(t, testEnv, driver.WithWorkspace(ws), isolated)
		return d.Daemon().Raw(), d.Daemon().Client().WithCWD(subDir)
	}

	srv1, cli1 := newDaemon()
	explicitID := uuid.NewString()

	created, err := cli1.CreateSession(ctx, api.CreateSessionRequest{
		ID:    explicitID,
		Title: "persisted-id",
	})
	if err != nil {
		t.Fatalf("cli1.CreateSession: %v", err)
	}

	if created.WorkDir != subDir {
		t.Fatalf("created.WorkDir = %q, want %q", created.WorkDir, subDir)
	}

	if err := srv1.Close(ctx); err != nil {
		t.Fatal(err)
	}

	_, cli2 := newDaemon()

	// Calling CreateSession with the same explicit ID against a cold SQLite store must
	// return the persisted session without deadlocking on owner.createMu.
	reused, err := cli2.CreateSession(ctx, api.CreateSessionRequest{
		ID:    explicitID,
		Title: "persisted-id",
	})
	if err != nil {
		t.Fatalf("cli2.CreateSession(explicitID): %v", err)
	}

	if reused.ID != explicitID || reused.WorkDir != subDir {
		t.Errorf("reused = (%q, %q), want (%q, %q)", reused.ID, reused.WorkDir, explicitID, subDir)
	}
}
