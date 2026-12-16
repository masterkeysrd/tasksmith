package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
)

func TestRenderSystemPromptSubagentContext(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	rootSess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Root",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New root failed: %v", err)
	}
	t.Cleanup(func() { _ = rootSess.Close() })

	rootPrompt := sentSystemPrompt(t, rootSess, gw.provider, "main")
	if strings.Contains(rootPrompt, "<subagent_context>") {
		t.Errorf("root session prompt should not contain <subagent_context>")
	}

	childSess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Delegated Task",
		Parent:      rootSess,
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New child failed: %v", err)
	}
	t.Cleanup(func() { _ = childSess.Close() })

	childPrompt := sentSystemPrompt(t, childSess, gw.provider, "explore")
	if !strings.Contains(childPrompt, "<subagent_context>") {
		t.Fatalf("child session prompt must contain <subagent_context>, got:\n%s", childPrompt)
	}

	if !strings.Contains(childPrompt, childSess.ID) {
		t.Errorf("child prompt should contain session ID %q", childSess.ID)
	}

	if !strings.Contains(childPrompt, "explore") {
		t.Errorf("child prompt should contain agent name 'explore'")
	}
}

func TestRenderSystemPromptExploreProjectContext(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	// A workspace with an AGENTS.md project context file whose Markdown body
	// populates the Context instructions.
	const agentsMd = "---\napiVersion: warp/v1alpha1\nkind: Context\nmetadata:\n  name: root-context\n---\n" +
		"Use tabs for Go indentation and always run gofmt.\n"
	if err := os.WriteFile(filepath.Join(ws.RootDir(), "AGENTS.md"), []byte(agentsMd), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	rootSess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Root",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New root failed: %v", err)
	}
	t.Cleanup(func() { _ = rootSess.Close() })

	childSess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Delegated Task",
		Parent:      rootSess,
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New child failed: %v", err)
	}
	t.Cleanup(func() { _ = childSess.Close() })

	childPrompt := sentSystemPrompt(t, childSess, gw.provider, "explore")
	if !strings.Contains(childPrompt, "<project_context") {
		t.Fatalf("explore prompt must contain <project_context> block, got:\n%s", childPrompt)
	}

	if !strings.Contains(childPrompt, "Use tabs for Go indentation and always run gofmt.") {
		t.Errorf("explore prompt must contain AGENTS.md instructions, got:\n%s", childPrompt)
	}
}

// TestSessionRenderSystemPromptDeferredTools verifies that renderSystemPrompt
// renders the tool_search section and <deferred_tools> directory when the agent
// has deferred custom and MCP tools, and omits it when the agent has none.
func TestSessionRenderSystemPromptDeferredTools(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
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

	// deferred-agent extends main so it renders the main template; eager-tool is
	// eager while linter + the two MCP tools are deferred.
	deferredAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: deferred-agent
spec:
  extends: main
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
	// all-eager-agent extends main but declares no MCP tools and loads every
	// custom tool eagerly, so nothing is deferred.
	allEagerAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: all-eager-agent
spec:
  extends: main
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
	for _, a := range []struct {
		name    string
		content string
	}{
		{"deferred-agent", deferredAgent},
		{"all-eager-agent", allEagerAgent},
	} {
		if err := os.WriteFile(filepath.Join(agentsDir, a.name+".agent.md"), []byte(a.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Deferred Tools",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer closeTestResource(t, sess)

	// 1. The deferred agent renders the tool_search section and the
	//    <deferred_tools> directory listing linter and the github MCP server.
	prompt := sentSystemPrompt(t, sess, gw.provider, "deferred-agent")
	if !strings.Contains(prompt, "### `tool_search` tool") {
		t.Errorf("expected tool_search section in prompt, got:\n%s", prompt)
	}

	if !strings.Contains(prompt, "<deferred_tools>") || !strings.Contains(prompt, "</deferred_tools>") {
		t.Errorf("expected <deferred_tools> block in prompt, got:\n%s", prompt)
	}

	if !strings.Contains(prompt, "linter") {
		t.Errorf("expected deferred tool 'linter' in prompt, got:\n%s", prompt)
	}

	if !strings.Contains(prompt, "github") || !strings.Contains(prompt, "github__*") {
		t.Errorf("expected github MCP server summary (github__*) in prompt, got:\n%s", prompt)
	}

	if !strings.Contains(prompt, "(tools: `create_issue`, `list_prs`)") {
		t.Errorf("expected formatted github tools list in prompt, got:\n%s", prompt)
	}

	// 2. The all-eager agent has no deferred tools, so the tool_search section
	//    and <deferred_tools> block are omitted.
	eagerPrompt := sentSystemPrompt(t, sess, gw.provider, "all-eager-agent")
	if strings.Contains(eagerPrompt, "### `tool_search` tool") {
		t.Errorf("did not expect tool_search section for all-eager agent, got:\n%s", eagerPrompt)
	}

	if strings.Contains(eagerPrompt, "<deferred_tools>") {
		t.Errorf("did not expect <deferred_tools> for all-eager agent, got:\n%s", eagerPrompt)
	}
}

// TestSessionRenderSystemPromptRules verifies that renderSystemPrompt appends a
// <workspace_rules> block for always-active rules and renders the
// <available_rules> directory for conditional rules, and omits both when the
// agent has no rules.
func TestSessionRenderSystemPromptRules(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	agentsDir := filepath.Join(ws.RootDir(), ".agents")

	rulesDir := filepath.Join(agentsDir, "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// An always-active rule (injected into <workspace_rules>) and a conditional
	// rule (surfaced in <available_rules> for on-demand loading).
	rules := []struct {
		file    string
		content string
	}{
		{
			"security-baseline.rule.md",
			`---
apiVersion: warp/v1alpha1
kind: Rule
metadata:
  name: security-baseline
  description: Security guardrails
spec:
  priority: 100
  triggers:
    always: true
---
Never log secrets or credentials.
`,
		},
		{
			"go-error-handling.rule.md",
			`---
apiVersion: warp/v1alpha1
kind: Rule
metadata:
  name: go-error-handling
  description: Go error handling
spec:
  priority: 50
  triggers:
    globs: ["**/*.go"]
    keywords: ["error", "fmt"]
---
Always wrap and propagate errors in Go.
`,
		},
	}
	for _, r := range rules {
		if err := os.WriteFile(filepath.Join(rulesDir, r.file), []byte(r.content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// rules-agent extends main so it renders the main template and resolves the
	// workspace rules.
	rulesAgent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: rules-agent
spec:
  extends: main
---
Rules agent.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "rules-agent.agent.md"), []byte(rulesAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Rules",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// 1. The always-active rule is statically appended in <workspace_rules>.
	prompt := sentSystemPrompt(t, sess, gw.provider, "rules-agent")
	if !strings.Contains(prompt, "<workspace_rules>") || !strings.Contains(prompt, "</workspace_rules>") {
		t.Errorf("expected <workspace_rules> block in prompt, got:\n%s", prompt)
	}

	if !strings.Contains(prompt, "security-baseline") || !strings.Contains(prompt, "Never log secrets") {
		t.Errorf("expected always rule 'security-baseline' in <workspace_rules>, got:\n%s", prompt)
	}

	// 2. The conditional rule is surfaced in <available_rules>.
	if !strings.Contains(prompt, "<available_rules>") || !strings.Contains(prompt, "</available_rules>") {
		t.Errorf("expected <available_rules> block in prompt, got:\n%s", prompt)
	}

	if !strings.Contains(prompt, "go-error-handling") {
		t.Errorf("expected conditional rule 'go-error-handling' in <available_rules>, got:\n%s", prompt)
	}

	// 3. The conditional rule must not be statically injected into
	//    <workspace_rules> (only always-active rules belong there). The agent
	//    template's rules_and_guidelines prose mentions `<workspace_rules>` in
	//    backticks, so anchor on the rendered block signature (opening tag
	//    followed by a newline) to isolate the appended block.
	if wsStart := strings.Index(prompt, "<workspace_rules>\n"); wsStart >= 0 {
		if wsEnd := strings.Index(prompt[wsStart:], "</workspace_rules>"); wsEnd >= 0 {
			block := prompt[wsStart : wsStart+wsEnd]
			if strings.Contains(block, "go-error-handling") {
				t.Errorf("conditional rule 'go-error-handling' should not appear in <workspace_rules>: %q", block)
			}
		}
	}

	// 4. The "no blocks" case is covered by TestSessionRenderSystemPromptNoRules,
	//    which uses a rule-free workspace. Always-active rules are attached to
	//    every agent in scope regardless of the agent's `rules` field, so a
	//    `rules: []` agent in this workspace would still receive the always-active
	//    security-baseline rule.
}

// TestSessionRenderSystemPromptNoRules verifies that when a workspace has no
// rules at all, the system prompt omits both the <workspace_rules> and
// <available_rules> blocks.
func TestSessionRenderSystemPromptNoRules(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	sess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "NoRules",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = sess.Close() }()

	prompt := sentSystemPrompt(t, sess, gw.provider, "")
	if strings.Contains(prompt, "<workspace_rules>") {
		t.Errorf("did not expect <workspace_rules> for rule-free workspace, got:\n%s", prompt)
	}

	if strings.Contains(prompt, "<available_rules>") {
		t.Errorf("did not expect <available_rules> for rule-free workspace, got:\n%s", prompt)
	}
}

func sentSystemPrompt(t *testing.T, s *session.Session, p *fakeProvider, agent string) string {
	t.Helper()

	if agent != "" && agent != s.Config.Agent {
		if err := s.Update(t.Context(), api.UpdateSessionRequest{Config: api.SessionConfig{Agent: agent}}); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.Send(t.Context(), api.SendRequest{Content: "test prompt"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}

	turns := p.recordedTurns()
	for _, m := range turns[len(turns)-1].messages {
		if m.Role() == message.RoleSystem {
			return msgText(m)
		}
	}
	t.Fatal("no system prompt in model request")

	return ""
}
