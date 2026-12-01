package session_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestSessionAgentToolScopingAndRebuildOnAgentChange(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"OK"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	// Create coder agent
	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	coderContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: coder
spec:
  tools:
    - view
    - ls
    - load_skill
  skills: ["*"]
  policies:
    tools:
      include:
        - view
        - ls
        - load_skill
---
Coder agent.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "coder.agent.md"), []byte(coderContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create reviewer agent with only view
	reviewerContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: reviewer
spec:
  tools:
    - view
  policies:
    tools:
      include:
        - view
---
Reviewer agent.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "reviewer.agent.md"), []byte(reviewerContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Create session configured with coder agent
	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Agent Tool Scoping Test",
		Config: api.SessionConfig{
			Agent: "coder",
		},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// First turn: builds tools for coder
	if err := sess.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// Verify container has view, ls, load_skill
	defs := sess.Tools.Definitions()
	if len(defs) != 3 {
		t.Fatalf("expected 3 tools for coder, got %d: %v", len(defs), defs)
	}

	for _, d := range defs {
		if d.Name != "view" && d.Name != "ls" && d.Name != "load_skill" {
			t.Errorf("unexpected tool in coder definitions: %s", d.Name)
		}
	}

	// 2. Update session to reviewer agent
	_, err = mgr.Update(ctx, sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{
			Agent: "reviewer",
		},
	})
	if err != nil {
		t.Fatalf("mgr.Update: %v", err)
	}

	// Second turn: triggers rebuilding tools for reviewer
	if err := sess.Send(ctx, api.SendRequest{Content: "review now"}); err != nil {
		t.Fatalf("sess.Send 2: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait 2: %v", err)
	}

	// Verify container now ONLY has view
	defsReviewer := sess.Tools.Definitions()
	if len(defsReviewer) != 1 || defsReviewer[0].Name != "view" {
		t.Fatalf("expected 1 tool (view) for reviewer, got %d: %v", len(defsReviewer), defsReviewer)
	}
}

func TestSessionDenyAllAgentHasZeroTools(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"OK"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// deny-all agent: include a non-existent tool so no tool matches the allowlist.
	denyAllContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: deny-all
spec:
  tools: ["*"]
  policies:
    tools:
      include:
        - nonexistent-tool
---
Deny-all agent.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "deny-all.agent.md"), []byte(denyAllContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// full-access agent: no policies, so it keeps every workspace tool.
	fullAccessContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: full-access
spec:
  tools: ["*"]
---
Full-access agent.
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "full-access.agent.md"),
		[]byte(fullAccessContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Deny-all agent must build a container with zero tools (fail-closed).
	sessDeny, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Deny-All Session",
		Config: api.SessionConfig{Agent: "deny-all"},
	})
	if err != nil {
		t.Fatalf("mgr.Create (deny-all): %v", err)
	}

	if err := sessDeny.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatalf("sessDeny.Send: %v", err)
	}

	if err := sessDeny.Wait(ctx); err != nil {
		t.Fatalf("sessDeny.Wait: %v", err)
	}

	if defs := sessDeny.Tools.Definitions(); len(defs) != 0 {
		t.Fatalf("expected 0 tools for deny-all agent, got %d: %v", len(defs), defs)
	}

	// 2. Full-access agent must build a container with the default tool set.
	sessFull, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Full-Access Session",
		Config: api.SessionConfig{Agent: "full-access"},
	})
	if err != nil {
		t.Fatalf("mgr.Create (full-access): %v", err)
	}

	if err := sessFull.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatalf("sessFull.Send: %v", err)
	}

	if err := sessFull.Wait(ctx); err != nil {
		t.Fatalf("sessFull.Wait: %v", err)
	}

	if defs := sessFull.Tools.Definitions(); len(defs) == 0 {
		t.Fatalf("expected >0 tools for full-access agent, got 0")
	}
}

// TestSessionDeferredToolsAndToolSearch verifies eager vs. deferred tool
// resolution, automatic tool_search activation, and the >20 eager-tools
// diagnostic.
func TestSessionDeferredToolsAndToolSearch(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"OK"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// all-eager: every policy-allowed tool is in spec.tools, so nothing is
	// deferred and tool_search is not activated.
	allEager := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: all-eager
spec:
  tools:
    - view
  policies:
    tools:
      include:
        - view
---
All-eager agent.
`
	// some-deferred: view is eager; ls and grep are policy-allowed but not in
	// spec.tools, so they load as deferred and tool_search is activated.
	someDeferred := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: some-deferred
spec:
  tools:
    - view
  policies:
    tools:
      include:
        - view
        - ls
        - grep
---
Some-deferred agent.
`
	// many-tools: loads every effective tool eagerly (> MaxRecommendedEagerTools).
	manyTools := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: many-tools
spec:
  tools: ["*"]
---
Many-tools agent.
`
	for _, a := range []struct{ name, content string }{
		{"all-eager", allEager},
		{"some-deferred", someDeferred},
		{"many-tools", manyTools},
	} {
		if err := os.WriteFile(filepath.Join(agentsDir, a.name+".agent.md"), []byte(a.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Inject enough custom tools to push many-tools over the eager threshold.
	toolsDir := filepath.Join(agentsDir, "tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for i := range 10 {
		name := fmt.Sprintf("ctool%02d", i)

		manifest := fmt.Sprintf(`---
apiVersion: warp/v1alpha1
kind: Tool
metadata:
  name: %s
  description: Custom tool %s
spec:
  command: ["sh", "-c"]
---
Custom tool.
`, name, name)
		if err := os.WriteFile(filepath.Join(toolsDir, name+".tool.md"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. All policy-allowed tools eager => tool_search is not registered.
	sessAll, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "All Eager",
		Config: api.SessionConfig{Agent: "all-eager"},
	})
	if err != nil {
		t.Fatalf("mgr.Create (all-eager): %v", err)
	}

	if err := sessAll.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatalf("sessAll.Send: %v", err)
	}

	if err := sessAll.Wait(ctx); err != nil {
		t.Fatalf("sessAll.Wait: %v", err)
	}

	for _, d := range sessAll.Tools.Definitions() {
		if d.Name == "tool_search" {
			t.Fatalf("expected tool_search NOT in all-eager definitions, got %v", sessAll.Tools.Definitions())
		}
	}

	// 2. Deferred tools => tool_search is eager and discovers deferred tools.
	sessDef, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Some Deferred",
		Config: api.SessionConfig{Agent: "some-deferred"},
	})
	if err != nil {
		t.Fatalf("mgr.Create (some-deferred): %v", err)
	}

	if err := sessDef.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatalf("sessDef.Send: %v", err)
	}

	if err := sessDef.Wait(ctx); err != nil {
		t.Fatalf("sessDef.Wait: %v", err)
	}

	// view eager, tool_search eager, ls and grep deferred.
	defs := sessDef.Tools.Definitions()
	checkTool := func(name string, wantDefer bool) {
		t.Helper()

		for _, d := range defs {
			if d.Name == name {
				if d.DeferLoading != wantDefer {
					t.Errorf("tool %q: DeferLoading = %v, want %v", name, d.DeferLoading, wantDefer)
				}

				return
			}
		}
		t.Errorf("expected tool %q in definitions, got %v", name, defs)
	}
	checkTool("view", false)
	checkTool("tool_search", false)
	checkTool("ls", true)
	checkTool("grep", true)

	// tool_search.Prepare returns a non-nil, read-only safe plan and the
	// permission gate allows it.
	plan, err := sessDef.Tools.Prepare(ctx, &message.ToolCall{
		Name: "tool_search",
		Args: map[string]any{"query": "grep"},
	})
	if err != nil {
		t.Fatalf("tool_search prepare: %v", err)
	}

	if plan == nil {
		t.Fatalf("expected non-nil plan from tool_search prepare")
	}

	decision, _, err := sessDef.PermManager.Evaluate(plan)
	if err != nil {
		t.Fatalf("PermManager.Evaluate: %v", err)
	}

	if decision != tools.AccessAllow {
		t.Errorf("expected tool_search plan to be allowed, got %v", decision)
	}

	// Executing tool_search with "grep" returns a reference to the grep tool.
	res, err := sessDef.Tools.Execute(ctx, &message.ToolCall{
		Name: "tool_search",
		Args: map[string]any{"query": "grep"},
	})
	if err != nil {
		t.Fatalf("tool_search execute: %v", err)
	}
	var foundGrep bool

	for _, b := range res.Content {
		if ref, ok := b.(*message.ToolReferenceBlock); ok && ref.ToolName == "grep" {
			foundGrep = true
		}
	}

	if !foundGrep {
		t.Errorf("expected tool_search to return a ToolReferenceBlock for grep, got %+v", res.Content)
	}

	// 3. > 20 eager tools => too_many_eager_tools diagnostic.
	sessMany, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Many Tools",
		Config: api.SessionConfig{Agent: "many-tools"},
	})
	if err != nil {
		t.Fatalf("mgr.Create (many-tools): %v", err)
	}
	var hasDiag bool

	for _, d := range sessMany.Diagnostics {
		if d.Code == "too_many_eager_tools" {
			hasDiag = true
		}
	}

	if !hasDiag {
		t.Errorf("expected too_many_eager_tools diagnostic, got %+v", sessMany.Diagnostics)
	}
}

func TestSessionSlashCommandSkillResolution(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Skill acknowledged."}, uuid.NewString(), nil
		},
	}
	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	_ = db
	_ = gw
	_ = pub

	wsDir := ws.RootDir()

	skillDir := filepath.Join(wsDir, ".agents", "skills", "test-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	skillContent := `---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: test-skill
  description: A test skill
spec:
  title: Test Skill
---
Follow these instructions carefully.`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title: "Slash Command Skill Test",
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "/test-skill help me do something"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	hist, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(hist) < 1 {
		t.Fatalf("expected at least 1 message in history, got %d", len(hist))
	}
	firstMsg := hist[0]

	text := msgText(firstMsg)
	if !strings.Contains(text, `name="test-skill"`) {
		t.Errorf("expected skill name attribute in: %s", text)
	}

	if !strings.Contains(text, `path=".agents/skills/test-skill"`) {
		t.Errorf("expected skill path attribute in: %s", text)
	}

	if !strings.Contains(
		text,
		`Supporting assets and files for this skill are located in ".agents/skills/test-skill".`,
	) {
		t.Errorf("expected supporting assets note in: %s", text)
	}
}

// TestSessionCommandInlineModelOverride verifies that a command declaring
// spec.models runs its turn on the resolved model and restores the session's
// original model when the turn exits.
func TestSessionCommandInlineModelOverride(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"done"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTwoModelEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	// model-cmd runs inline but declares a distinct model via spec.models.
	cmdContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: model-cmd
spec:
  context: inline
  models:
    - fast-model
---
Run with the fast model.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "model-cmd.command.md"),
		[]byte(cmdContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Model Override",
		Config: api.SessionConfig{Agent: "main", Model: "fake/fake-default-model"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "/model-cmd"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("sess.Wait: %v", err)
	}

	// The turn must have executed on the command's model.
	turns := prov.recordedTurns()
	if len(turns) == 0 {
		t.Fatal("expected at least one recorded LLM turn")
	}

	if turns[len(turns)-1].model != "fake/fast-model" {
		t.Errorf("expected turn to run on fake/fast-model, got %q", turns[len(turns)-1].model)
	}

	// The session's configured model must be restored after the turn exits.
	sess.Lock()
	restored := sess.Config.Model
	sess.Unlock()

	if restored != "fake/fake-default-model" {
		t.Errorf("expected session model restored to fake/fake-default-model, got %q", restored)
	}
}

// TestSessionCommandCleanContextSpawnsSubagent verifies that a command declaring
// context: clean runs in a forked child session with an empty conversation
// history and the parent's agent.
func TestSessionCommandCleanContextSpawnsSubagent(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	cleanContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: clean-cmd
spec:
  context: clean
---
Run in a clean subagent.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "clean-cmd.command.md"),
		[]byte(cleanContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Clean Context",
		Config: api.SessionConfig{Agent: "main"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Seed the parent with a prior conversation turn that must NOT leak into
	// the clean child.
	if err := sess.Send(ctx, api.SendRequest{Content: "hello parent"}); err != nil {
		t.Fatalf("parent Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent Wait: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "/clean-cmd"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	// The command runs in a child session; the parent itself should not have
	// started a turn.
	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent sess.Wait: %v", err)
	}

	var child *session.Session

	for _, c := range sess.Children() {
		if c.ParentID == sess.ID {
			child = c
			break
		}
	}

	if child == nil {
		t.Fatal("expected a child subagent session for context: clean command")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	// The child must start with an empty conversation history (clean slate):
	// the only non-assistant message should be the command itself, with no
	// trace of the parent's prior history.
	state, err := child.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("child.Harness.LoadState: %v", err)
	}

	for _, m := range state.Messages {
		if m.Role() == message.RoleUser && msgText(m) == "hello parent" {
			t.Fatalf("clean child leaked parent history message %q", msgText(m))
		}
	}

	if child.Config.Agent != "main" {
		t.Errorf("expected child agent to inherit main, got %q", child.Config.Agent)
	}
}

// TestSessionCommandSubagentRecordsInvocationOnParent verifies that delegating a
// slash command to a subagent still records the caller's message on the invoking
// session's timeline, so the thread stays complete and clients can confirm the
// message they sent. The child's copy of the prompt gets its own ID because
// timeline IDs are unique across sessions.
func TestSessionCommandSubagentRecordsInvocationOnParent(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	content := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: record-cmd
spec:
  context: clean
---
Run in a clean subagent.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "record-cmd.command.md"),
		[]byte(content),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Delegating Parent",
		Config: api.SessionConfig{Agent: "main"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	msgID := uuid.NewString()
	if err := sess.Send(ctx, api.SendRequest{ID: msgID, Content: "/record-cmd"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent sess.Wait: %v", err)
	}

	var child *session.Session

	for _, c := range sess.Children() {
		if c.ParentID == sess.ID {
			child = c
			break
		}
	}

	if child == nil {
		t.Fatal("expected a child subagent session for the delegated command")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	parentEntries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("parent Timeline.List: %v", err)
	}
	var confirmed bool

	for _, e := range parentEntries {
		if e.Kind != api.TimelineKindMessage || e.Message == nil {
			continue
		}

		if e.Message.Role() == message.RoleUser && e.Message.GetID() == msgID {
			confirmed = true
		}
	}

	if !confirmed {
		t.Fatalf(
			"expected the invoking message %q recorded on the parent timeline, got %d entries",
			msgID,
			len(parentEntries),
		)
	}

	childEntries, err := child.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("child Timeline.List: %v", err)
	}

	for _, e := range childEntries {
		if e.Message != nil && e.Message.GetID() == msgID {
			t.Fatalf("child reused the parent message ID %q; timeline IDs must stay unique across sessions", msgID)
		}
	}
}

// TestSessionCommandForkContextSpawnsSubagent verifies that a command declaring
// context: fork runs in a child session pre-populated with the parent's prior
// conversation history.
func TestSessionCommandForkContextSpawnsSubagent(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	forkContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: fork-cmd
spec:
  context: fork
---
Run in a forked subagent.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "fork-cmd.command.md"),
		[]byte(forkContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Fork Context",
		Config: api.SessionConfig{Agent: "main"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Seed the parent with a prior conversation turn.
	if err := sess.Send(ctx, api.SendRequest{Content: "hello parent"}); err != nil {
		t.Fatalf("parent Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent Wait: %v", err)
	}

	parentState, err := sess.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("parent.Harness.LoadState: %v", err)
	}

	if len(parentState.Messages) == 0 {
		t.Fatal("expected parent to have prior conversation history")
	}

	// Invoke the fork command.
	if err := sess.Send(ctx, api.SendRequest{Content: "/fork-cmd"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent sess.Wait: %v", err)
	}

	var child *session.Session

	for _, c := range sess.Children() {
		if c.ParentID == sess.ID {
			child = c
			break
		}
	}

	if child == nil {
		t.Fatal("expected a child subagent session for context: fork command")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	// The child must be pre-populated with the parent's prior history plus the
	// command message.
	childState, err := child.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("child.Harness.LoadState: %v", err)
	}

	if len(childState.Messages) < len(parentState.Messages)+1 {
		t.Fatalf(
			"expected child to have parent history + command (>= %d messages), got %d",
			len(parentState.Messages)+1,
			len(childState.Messages),
		)
	}
	// The first message must be the parent's prior user message.
	if childState.Messages[0].Role() != message.RoleUser || msgText(childState.Messages[0]) != "hello parent" {
		t.Errorf(
			"expected first child message to be parent's prior user message, got %s %q",
			childState.Messages[0].Role(),
			msgText(childState.Messages[0]),
		)
	}
}

// TestSessionCommandAgentOverrideSpawnsSubagent verifies that a command declaring
// spec.agent different from the session's agent runs in a forked child session
// targeting that agent.
func TestSessionCommandAgentOverrideSpawnsSubagent(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	// explore is a builtin agent available to all sessions.
	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: explore
spec:
  commands:
    - explore-cmd
---
Explore agent.`
	if err := os.WriteFile(filepath.Join(agentsDir, "explore.agent.md"), []byte(agentContent), 0o644); err != nil {
		t.Fatal(err)
	}

	agentCmdContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: explore-cmd
spec:
  agent: explore
---
Run on the explore agent.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "explore-cmd.command.md"),
		[]byte(agentCmdContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Agent Override",
		Config: api.SessionConfig{Agent: "main"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Seed the parent with a prior conversation turn that must NOT leak into
	// the agent-override child.
	if err := sess.Send(ctx, api.SendRequest{Content: "hello parent"}); err != nil {
		t.Fatalf("parent Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent Wait: %v", err)
	}

	if err := sess.Send(ctx, api.SendRequest{Content: "/explore-cmd"}); err != nil {
		t.Fatalf("sess.Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("parent sess.Wait: %v", err)
	}

	var child *session.Session

	for _, c := range sess.Children() {
		if c.ParentID == sess.ID {
			child = c
			break
		}
	}

	if child == nil {
		t.Fatal("expected a child subagent session for spec.agent override command")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	if child.Config.Agent != "explore" {
		t.Errorf("expected child agent to be explore, got %q", child.Config.Agent)
	}
	// A spec.agent override runs on a clean slate (no fork of parent history).
	state, err := child.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("child.Harness.LoadState: %v", err)
	}

	for _, m := range state.Messages {
		if m.Role() == message.RoleUser && msgText(m) == "hello parent" {
			t.Fatalf("agent-override child leaked parent history message %q", msgText(m))
		}
	}
}

// TestPreviewResolvesModelAlias verifies that passing an alias or
// provider/@alias shorthand in SessionConfig.Model resolves to the canonical
// provider/model-id qualified ID through the session resolution path.
func TestPreviewResolvesModelAlias(t *testing.T) {
	ctx := context.Background()

	testutils.SetupXDG(t, "tasksmith-session-alias-test")

	wsDir := t.TempDir()

	manifest := `---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: alias-test
spec:
  defaultProvider: fake
  modelAliases:
    fast: fake/fake-default-model
    default: fake/fake-default-model
---
`
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fakeProvider := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: fake
spec:
  type: fake
  models:
    - id: fake-default-model
      name: fake-default-model
      aliases:
        - fast
      capabilities:
        completion: true
`
	if err := os.WriteFile(filepath.Join(provDir, "fake.yaml"), []byte(fakeProvider), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, wsDir, workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	catalog, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build: %v", err)
	}

	for _, ref := range []string{"@fast", "@default", "fake/@fast"} {
		cfg, model, _, found, err := session.Preview(ctx, ws, catalog, api.SessionConfig{Agent: "main", Model: ref})
		if err != nil {
			t.Fatalf("Preview(%q) error: %v", ref, err)
		}

		if !found || model.ID != "fake/fake-default-model" {
			t.Errorf("Preview(%q) resolved model = %s, found=%v; want fake/fake-default-model", ref, model.ID, found)
		}

		if cfg.Model != "fake/fake-default-model" {
			t.Errorf("Preview(%q) resolved config.Model = %q, want fake/fake-default-model", ref, cfg.Model)
		}
	}
}

// TestHumanAgentTriggerEnforcement verifies that top-level human sessions may
// not select or invoke agents whose triggers exclude "human" (such as the
// built-in "explore" agent, which sets triggers: [agent]), while subagent
// sessions are exempt from the restriction.
func TestHumanAgentTriggerEnforcement(t *testing.T) {
	ctx := context.Background()
	_, ws, _, _, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	// The built-in "explore" agent must be loaded and restricted to the
	// "agent" trigger so the enforcement below is meaningful.
	if snap, ok := ws.Catalog().GetAgent("explore"); ok {
		if snap.CanHumanTrigger() {
			t.Fatalf("expected built-in explore agent to exclude the human trigger, got triggers %v", snap.Triggers)
		}
	} else {
		t.Fatalf("expected built-in explore agent to be present in the catalog")
	}

	// 1. Creating a top-level session with a restricted agent fails.
	if _, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Restricted",
		Config: api.SessionConfig{Agent: "explore"},
	}); !errors.Is(err, session.ErrInvalidConfig) {
		t.Errorf("Create with restricted agent err = %v, want ErrInvalidConfig", err)
	}

	// 2. Previewing a session with a restricted agent fails.
	if _, _, _, _, err := mgr.Preview(
		ctx,
		api.SessionConfig{Agent: "explore"},
	); !errors.Is(
		err,
		session.ErrInvalidConfig,
	) {
		t.Errorf("Preview with restricted agent err = %v, want ErrInvalidConfig", err)
	}

	// 3. Updating an existing top-level session to a restricted agent fails.
	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Mutable"})
	if err != nil {
		t.Fatalf("Create base session err: %v", err)
	}

	if _, err := mgr.Update(ctx, sess.ID, api.UpdateSessionRequest{
		Config: api.SessionConfig{Agent: "explore"},
	}); !errors.Is(err, session.ErrInvalidConfig) {
		t.Errorf("Update to restricted agent err = %v, want ErrInvalidConfig", err)
	}
	// The session agent must remain unchanged after the rejected update.
	if got := sess.Config.Agent; got == "explore" {
		t.Errorf("expected session agent to remain unchanged after rejected update, got %q", got)
	}

	// 4. Spawning "explore" as a subagent (with a parent) succeeds.
	parent, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Parent"})
	if err != nil {
		t.Fatalf("Create parent session err: %v", err)
	}

	child, err := session.New(ctx, session.Config{
		Title:       "Child",
		ParentID:    parent.ID,
		Parent:      parent,
		Session:     api.SessionConfig{Agent: "explore"},
		DB:          mgr.cfg.DB,
		Workspace:   ws,
		Gateway:     mgr.cfg.Gateway,
		Permissions: mgr.cfg.Permissions,
		Publisher:   mgr.cfg.Publisher,
		Logger:      mgr.cfg.Logger,
	})
	if err != nil {
		t.Fatalf("New subagent with restricted agent err = %v, want nil", err)
	}
	defer closeTestResource(t, child)

	if child.Config.Agent != "explore" {
		t.Errorf("expected subagent agent %q, got %q", "explore", child.Config.Agent)
	}
}

// TestSessionRuleLoadedStreamIntegration drives a full turn where a tool call
// touches a file matching a conditional rule, verifying the harness RuleLoaded
// event is persisted as a TimelineKindRule entry, published as an
// EntryAddedEvent, and that the injected <system_reminders> message reaches the
// model without appearing as a timeline message entry.
func TestSessionRuleLoadedStreamIntegration(t *testing.T) {
	ctx := context.Background()

	var turnCount int
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			turnCount++
			if turnCount == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.ToolCall{
								ID:   "tc-rule-view",
								Name: "view",
								Args: map[string]any{"path": "main.go"},
							},
						},
						Done: true,
					},
				}, nil
			}
			// Turn 2: the rule reminder must be visible to the model even though
			// it never surfaces as a visible timeline message.
			var sawReminder bool

			for _, m := range req.Messages {
				if u, ok := m.(*message.User); ok && strings.Contains(u.GetContent().Text(), "<system_reminders>") &&
					strings.Contains(u.GetContent().Text(), "go-globs") {
					sawReminder = true
					break
				}
			}

			if !sawReminder {
				return nil, errors.New("expected <system_reminders> rule message in second LLM turn")
			}

			return []message.AssistantChunk{
				{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "Done."}},
					Done:    true,
				},
			}, nil
		},
	}

	_, ws, _, pub, mgr := setupTestEnv(t, prov)

	if err := os.WriteFile(filepath.Join(ws.RootDir(), "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("WriteFile main.go: %v", err)
	}

	rulesDir := filepath.Join(ws.RootDir(), ".agents", "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatalf("MkdirAll rules: %v", err)
	}

	ruleManifest := `---
apiVersion: warp/v1alpha1
kind: Rule
metadata:
  name: go-globs
  description: Go file conventions
spec:
  priority: 20
  triggers:
    globs: ["**/*.go"]
---
Always wrap and propagate errors in Go.
`
	if err := os.WriteFile(filepath.Join(rulesDir, "go-globs.rule.md"), []byte(ruleManifest), 0o644); err != nil {
		t.Fatalf("WriteFile rule: %v", err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Rule Stream"})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}
	defer func() { _ = sess.Close() }()

	pub.reset()

	if err := sess.Send(ctx, api.SendRequest{Content: "Read main.go"}); err != nil {
		t.Fatalf("Send: %v", err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Wait: %v", err)
	}

	// 1. The timeline holds exactly one rule entry describing the glob trigger.
	entries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatalf("Timeline.List: %v", err)
	}
	var ruleEntries []timeline.Entry
	var messageEntries int

	for _, e := range entries {
		switch e.Kind {
		case api.TimelineKindRule:
			ruleEntries = append(ruleEntries, e)
		case api.TimelineKindMessage:
			messageEntries++
		}
	}

	if len(ruleEntries) != 1 {
		t.Fatalf("expected 1 TimelineKindRule entry, got %d (%+v)", len(ruleEntries), entries)
	}

	rec := ruleEntries[0].Rule
	if rec == nil || rec.Rule != "go-globs" || rec.Trigger != "glob" || rec.Matched != "main.go" {
		t.Fatalf("unexpected rule record: %+v", rec)
	}

	// 2. A matching EntryAddedEvent was published for the rule entry.
	var sawPublished bool

	for _, ev := range pub.recorded() {
		if eae, ok := ev.(api.EntryAddedEvent); ok && eae.Entry.Kind == api.TimelineKindRule &&
			eae.Entry.Rule != nil && eae.Entry.Rule.Rule == "go-globs" {
			sawPublished = true
			break
		}
	}

	if !sawPublished {
		t.Fatal("expected published EntryAddedEvent with go-globs rule record")
	}

	// 3. The hidden reminder must not leak into the visible timeline messages.
	//    Expected visible messages: User, Assistant(ToolCall), Tool, Assistant.
	history, err := sess.Timeline.Messages(ctx)
	if err != nil {
		t.Fatalf("Timeline.Messages: %v", err)
	}

	if len(history) != 4 {
		t.Fatalf("expected 4 visible history messages, got %d: %+v", len(history), history)
	}

	for _, m := range history {
		if u, ok := m.(*message.User); ok && harness.SystemKindOf(u) != "" {
			t.Errorf("hidden %q reminder leaked into timeline messages", harness.SystemKindOf(u))
		}
	}

	if messageEntries != 4 {
		t.Errorf("expected 4 message timeline entries, got %d", messageEntries)
	}
}
