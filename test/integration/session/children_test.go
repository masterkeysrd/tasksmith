package session_test

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"

	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
)

func TestSessionChildManagement(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New parent failed: %v", err)
	}
	t.Cleanup(func() { _ = parent.Close() })

	child1, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Child 1",
		Parent:      parent,
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New child1 failed: %v", err)
	}
	t.Cleanup(func() { _ = child1.Close() })

	// Check shared PermManager state with isolated AgentPolicies view.
	if child1.PermManager == nil {
		t.Fatalf("expected non-nil child.PermManager")
	}

	if child1.PermManager == parent.PermManager {
		t.Errorf("expected child.PermManager to be a scoped ForSubagent view, got identical pointer")
	}

	if err := parent.PermManager.AddAllow("bash(go test *)"); err != nil {
		t.Fatalf("parent.PermManager.AddAllow: %v", err)
	}

	if got := child1.PermManager.Permissions().Allow; len(got) != 1 || got[0] != "bash(go test *)" {
		t.Errorf("expected child.PermManager to share session allow rules with parent, got %v", got)
	}

	parent.AddChild(child1)

	if len(parent.Children()) != 1 {
		t.Fatalf("expected 1 child, got %d", len(parent.Children()))
	}

	retrieved, ok := parent.Child(child1.ID)
	if !ok || retrieved.ID != child1.ID {
		t.Fatalf("Child(%q) not found or mismatch", child1.ID)
	}

	if child1.Parent() != parent {
		t.Errorf("child1.Parent() != parent")
	}

	if child1.ParentID != parent.ID {
		t.Errorf("child1.ParentID = %q, want %q", child1.ParentID, parent.ID)
	}

	// Remove child
	parent.RemoveChild(child1.ID)

	if len(parent.Children()) != 0 {
		t.Fatalf("expected 0 children after remove, got %d", len(parent.Children()))
	}
}

func TestSubagentStatusWithoutStreamEvents(t *testing.T) {
	for _, spawn := range []string{"invoke_agent", "delegated command"} {
		t.Run(spawn, func(t *testing.T) {
			ctx := t.Context()

			_, ws, _, pub, mgr := setupTestEnv(t, &fakeProvider{})
			defer closeTestResource(t, mgr)

			installCommand(t, ws, "silent-child", "context: clean")
			cfg := mgr.cfg
			cfg.OnUpdate = func(_ context.Context, child *session.Session) error {
				if child.ParentID != "" {
					child.Harness = silentChildHarness{child.Harness}
				}

				return nil
			}
			cfg.Title = "Parent"

			parent, err := session.New(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer closeTestResource(t, parent)

			if spawn == "invoke_agent" {
				_, err = parent.InvokeSubagent(ctx, api.InvokeAgentInput{
					Agent: "explore", Title: "Explore", Prompt: "Find interfaces",
				})
			} else {
				err = parent.Send(ctx, api.SendRequest{Content: "/silent-child"})
			}

			if err != nil {
				t.Fatal(err)
			}

			children := parent.Children()
			if len(children) != 1 {
				t.Fatalf("got %d children, want 1", len(children))
			}
			child := children[0]
			assertUpdates := func(want api.SessionStatus) {
				t.Helper()
				var globalStatus, parentStatus api.SessionStatus

				for _, rec := range pub.recordedRecords() {
					ev, ok := rec.event.(api.SessionUpdatedEvent)
					if !ok {
						continue
					}

					switch rec.topic {
					case api.TopicSessions:
						if ev.Session.ID == child.ID {
							globalStatus = ev.Session.Status
						}
					case api.SessionStreamTopic(parent.ID):
						if ev.Session.ID == parent.ID && len(ev.Session.Subagents) == 1 &&
							ev.Session.Subagents[0].ID == child.ID {
							parentStatus = ev.Session.Subagents[0].Status
						}
					}
				}

				if globalStatus != want || parentStatus != want {
					t.Errorf(
						"global status = %q, parent snapshot status = %q; want %q",
						globalStatus,
						parentStatus,
						want,
					)
				}
			}
			assertUpdates(api.StatusThinking)
			pub.reset()

			if err := child.Cancel(ctx); err != nil {
				t.Fatal(err)
			}
			assertUpdates(api.StatusIdle)
		})
	}
}

func TestUserIntentPreservedAcrossSlashCommandAndSubagent(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	cmdDir := filepath.Join(ws.RootDir(), ".agents", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cmdManifest := "---\napiVersion: warp/v1alpha1\nkind: Command\nmetadata:\n  name: ship\n" +
		"  description: Commit staged work\nspec:\n  context: clean\n---\n" +
		"Expanded instructions body that should not replace user_intent.\n"
	if err := os.WriteFile(filepath.Join(cmdDir, "ship.command.md"), []byte(cmdManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent Session",
		Session:     api.SessionConfig{Mode: api.ModeAuto},
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New parent: %v", err)
	}
	defer func() { _ = parent.Close() }()

	// 1. Slash command execution stamps raw human "/ship ..." invocation instead of rendered body.
	if err := parent.Send(ctx, api.SendRequest{Content: "/ship"}); err != nil {
		t.Fatal(err)
	}

	cmdChild := parent.Children()[0]
	if err := cmdChild.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	st, err := cmdChild.Harness.LoadState(ctx)
	if err != nil || st.LastUserIntentText() != "/ship — Commit staged work" {
		t.Fatalf("command intent = %q, %v", st.LastUserIntentText(), err)
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	// 2. Parent human prompt propagates to an invoke_agent subagent instead of the LLM's subagent prompt.
	if err := parent.Send(ctx, api.SendRequest{Content: "Format and verify the repository"}); err != nil {
		t.Fatalf("parent.Send: %v", err)
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	inv, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "general",
		Title:  "Run helper task",
		Prompt: "Internal delegated instructions written by parent LLM",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent: %v", err)
	}

	child, ok := parent.Child(inv.SessionID)
	if !ok {
		t.Fatal("child session not registered")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}
	_ = parent.Wait(ctx)

	st, err = child.Harness.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if got := st.LastUserIntentText(); got != "Format and verify the repository" {
		t.Fatalf("child lastTurnUserIntent = %q, want parent human prompt", got)
	}
}

type silentChildHarness struct {
	harness.Harness
}

func (silentChildHarness) Stream(ctx context.Context, _ harness.Input) iter.Seq2[any, error] {
	return func(func(any, error) bool) { <-ctx.Done() }
}
