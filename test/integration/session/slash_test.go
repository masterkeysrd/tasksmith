package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
)

// TestSessionSlashCommandActivatesDeferredSkillTools verifies that invoking a
// /skill-name slash command activates the skill's deferred tools into the
// expanded user message via tool-reference blocks, while policy-denied tools are
// not activated and remain denied by the permission gate.
func TestSessionSlashCommandActivatesDeferredSkillTools(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Skill acknowledged."}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	wsDir := ws.RootDir()

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// The skill declares view (deferred) and bash (policy-denied).
	skillDir := filepath.Join(agentsDir, "skills", "slash-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	skillContent := `---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: slash-skill
  description: A skill that activates deferred tools
spec:
  tools:
    - view
    - bash
---
Follow these skill instructions.`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Agent: load_skill is eager (in spec.tools); view is policy-allowed but not
	// in spec.tools (deferred); bash is excluded by the agent policy ceiling.
	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: slash-agent
spec:
  skills:
    - slash-skill
  tools:
    - load_skill
  policies:
    tools:
      include:
        - view
        - load_skill
      exclude:
        - bash
---
Slash agent.`
	if err := os.WriteFile(filepath.Join(agentsDir, "slash-agent.agent.md"), []byte(agentContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Slash Skill Deferred Tools",
		Config: api.SessionConfig{Agent: "slash-agent"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	// Resolve the /slash-skill slash invocation.
	rendered, err := commandMessage(ctx, sess, "/slash-skill do something")
	if err != nil {
		t.Fatalf("resolveSlashCommand: %v", err)
	}

	// The expanded user message must contain the skill text and a
	// ToolReferenceBlock for the deferred view tool, but no reference for the
	// policy-denied bash tool.
	var hasText, hasViewRef, hasBashRef bool

	for _, b := range rendered.GetContent() {
		switch blk := b.(type) {
		case *message.TextBlock:
			if strings.Contains(blk.Text, "Follow these skill instructions.") {
				hasText = true
			}
		case *message.ToolReferenceBlock:
			switch blk.ToolName {
			case "view":
				hasViewRef = true
			case "bash":
				hasBashRef = true
			}
		}
	}

	if !hasText {
		t.Errorf("expected skill text instructions in expanded message, got %+v", rendered.GetContent())
	}

	if !hasViewRef {
		t.Errorf("expected ToolReferenceBlock for deferred view, got %+v", rendered.GetContent())
	}

	if hasBashRef {
		t.Errorf("did not expect ToolReferenceBlock for policy-denied bash, got %+v", rendered.GetContent())
	}

	// The permission gate continues to deny the excluded bash tool.
	decision, _, err := sess.PermManager.Evaluate(
		&tools.Plan{ToolName: "bash", Action: api.ActionExec, Safety: api.SafetyUnsafe},
	)
	if err != nil {
		t.Fatalf("PermManager.Evaluate: %v", err)
	}

	if decision != tools.AccessDeny {
		t.Errorf("expected PermManager to deny bash, got %v", decision)
	}
}

// TestSessionSlashCommandRichTemplate verifies that a /command template can
// reference {{.Agent.*}}, {{.Command.Name}}, and {{len .Command.Tools}} and that
// those values render accurately once the command is resolved through
// Catalog.ResolveCommand.
func TestSessionSlashCommandRichTemplate(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	wsDir := ws.RootDir()

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	// rich-agent enables rich-cmd and grants view + write.
	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: rich-agent
spec:
  commands:
    - rich-cmd
  tools:
    - view
    - write
---
Rich agent.`
	if err := os.WriteFile(filepath.Join(agentsDir, "rich-agent.agent.md"), []byte(agentContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// rich-cmd references the executing agent, its own name, and the count of
	// its resolved (policy-filtered) tools.
	cmdContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: rich-cmd
  description: A rich command
spec:
  arguments:
    - name: target
      required: true
  tools:
    - view
    - write
---
Agent: {{.Agent.Name}}, Command: {{.Command.Name}}, Tools: {{len .Command.Tools}}`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "rich-cmd.command.md"),
		[]byte(cmdContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Rich Template",
		Config: api.SessionConfig{Agent: "rich-agent"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if _, err := commandMessage(ctx, sess, "/rich-cmd"); !errs.IsKind(err, errs.Invalid) {
		t.Fatalf("missing required command argument: got %v, want Invalid", err)
	}

	rendered, err := commandMessage(ctx, sess, "/rich-cmd repo")
	if err != nil {
		t.Fatalf("resolveSlashCommand: %v", err)
	}

	text := msgText(rendered)
	if !strings.Contains(text, "Agent: rich-agent") {
		t.Errorf("expected {{.Agent.Name}} to render as rich-agent, got: %s", text)
	}

	if !strings.Contains(text, "Command: rich-cmd") {
		t.Errorf("expected {{.Command.Name}} to render as rich-cmd, got: %s", text)
	}

	if !strings.Contains(text, "Tools: 2") {
		t.Errorf("expected {{len .Command.Tools}} to render as 2, got: %s", text)
	}
}

func TestSessionSlashCommandGrillMe(t *testing.T) {
	ctx := t.Context()
	_, ws, _, _, mgr := setupTestEnv(t, nil)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Design interview"})
	if err != nil {
		t.Fatal(err)
	}

	const topic = "Should retries use retry=3  or \"adaptive backoff\"?\nConsider reconnects and $timeouts."
	for _, tt := range []struct {
		name, input, want, absent string
	}{
		{"explicit topic", "/grill-me " + topic, topic, "Infer the interview subject"},
		{"bare", "/grill-me", "Infer the interview subject", "Interview topic supplied by the user:"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rendered, err := commandMessage(ctx, sess, tt.input)
			if err != nil {
				t.Fatal(err)
			}

			if len(sess.Children()) != 0 {
				t.Fatalf("expected inline grill-me execution, got children %+v", sess.Children())
			}

			text := msgText(rendered)
			if !strings.Contains(text, tt.want) || strings.Contains(text, tt.absent) ||
				!strings.Contains(text, "ask_question") {
				t.Fatalf("unexpected interview prompt:\n%s", text)
			}
		})
	}

	commandDir := filepath.Join(ws.RootDir(), ".agents", "commands")
	if err := os.MkdirAll(commandDir, 0o755); err != nil {
		t.Fatal(err)
	}

	const override = `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: grill-me
---
Local interview: {{.RawArguments}}`
	if err := os.WriteFile(filepath.Join(commandDir, "grill-me.command.md"), []byte(override), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	rendered, err := commandMessage(ctx, sess, "/grill-me "+topic)
	if err != nil || msgText(rendered) != "Local interview: "+topic {
		t.Fatalf("workspace override did not resolve, err = %v, prompt = %q", err, msgText(rendered))
	}
}

// TestSessionSlashCommandEmbedsSkillsAndActivatesTools verifies that a /command
// declaring spec.skills, spec.rules, and spec.tools embeds the skill's and
// rule's rendered instructions as <embedded_skill> and <embedded_rule> blocks and
// activates the command's deferred tools via ToolReferenceBlocks (including tools
// declared by the command's skills), while omitting tools denied by the agent's
// policy ceiling.
func TestSessionSlashCommandEmbedsSkillsAndActivatesTools(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	wsDir := ws.RootDir()

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(agentsDir, "skills", "my-skill"), 0o755); err != nil {
		t.Fatal(err)
	}

	// my-skill declares view (deferred, policy-allowed) and bash (policy-denied).
	skillContent := `---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: my-skill
  description: A skill that activates deferred tools
spec:
  tools:
    - view
    - bash
---
Follow my-skill instructions.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "skills", "my-skill", "SKILL.md"),
		[]byte(skillContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// my-rule is eagerly embedded as a constraint when the command runs.
	ruleContent := `---
apiVersion: warp/v1alpha1
kind: Rule
metadata:
  name: my-rule
  description: A rule embedded by the command
spec:
  triggers:
    always: true
---
Follow my-rule constraints.`

	if err := os.MkdirAll(filepath.Join(agentsDir, "rules"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(agentsDir, "rules", "my-rule.rule.md"),
		[]byte(ruleContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// cmd-embed enables my-skill and my-rule and declares view; the agent's
	// policy allows view + load_skill but excludes bash.
	cmdContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: cmd-embed
  description: A command that embeds a skill and a rule
spec:
  skills:
    - my-skill
  rules:
    - my-rule
  tools:
    - view
---
Run the embedded skill.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "cmd-embed.command.md"),
		[]byte(cmdContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: embed-agent
spec:
  skills:
    - my-skill
  commands:
    - cmd-embed
  tools:
    - load_skill
  policies:
    tools:
      include:
        - view
        - load_skill
      exclude:
        - bash
---
Embed agent.`
	if err := os.WriteFile(filepath.Join(agentsDir, "embed-agent.agent.md"), []byte(agentContent), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Embed Skills",
		Config: api.SessionConfig{Agent: "embed-agent"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	rendered, err := commandMessage(ctx, sess, "/cmd-embed do something")
	if err != nil {
		t.Fatalf("resolveSlashCommand: %v", err)
	}

	// The expanded user message must embed the skill's and rule's instructions
	// and activate the deferred view tool, but not the policy-denied bash tool.
	var hasSkillEmbed, hasRuleEmbed, hasViewRef, hasBashRef bool

	for _, b := range rendered.GetContent() {
		switch blk := b.(type) {
		case *message.TextBlock:
			if strings.Contains(blk.Text, `<embedded_skill name="my-skill"`) {
				hasSkillEmbed = true
			}

			if strings.Contains(blk.Text, `<embedded_rule name="my-rule"`) {
				hasRuleEmbed = true
			}
		case *message.ToolReferenceBlock:
			switch blk.ToolName {
			case "view":
				hasViewRef = true
			case "bash":
				hasBashRef = true
			}
		}
	}

	if !hasSkillEmbed {
		t.Errorf("expected <embedded_skill name=\"my-skill\"...> in expanded message, got %+v", rendered.GetContent())
	}

	if !hasRuleEmbed {
		t.Errorf("expected <embedded_rule name=\"my-rule\"...> in expanded message, got %+v", rendered.GetContent())
	}

	if !hasViewRef {
		t.Errorf(
			"expected ToolReferenceBlock for deferred view (from spec.tools + skill), got %+v",
			rendered.GetContent(),
		)
	}

	if hasBashRef {
		t.Errorf("did not expect ToolReferenceBlock for policy-denied bash, got %+v", rendered.GetContent())
	}
}

// TestSessionSlashCommandRejectsUnenabled verifies that a /command that is not
// enabled for the active agent (and declares no explicit spec.agent override) is
// rejected with an error by resolveSlashCommand.
func TestSessionSlashCommandRejectsUnenabled(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"ok"}, uuid.NewString(), nil
		},
	}
	_, ws, _, _, mgr := setupTestEnv(t, prov)

	wsDir := ws.RootDir()

	agentsDir := filepath.Join(wsDir, ".agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}

	// restricted-agent enables only allowed-cmd.
	agentContent := `---
apiVersion: warp/v1alpha1
kind: Agent
metadata:
  name: restricted-agent
spec:
  commands:
    - allowed-cmd
---
Restricted agent.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "restricted-agent.agent.md"),
		[]byte(agentContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	// allowed-cmd is enabled; forbidden-cmd is not and declares no agent override.
	allowedContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: allowed-cmd
---
Allowed.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "allowed-cmd.command.md"),
		[]byte(allowedContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	forbiddenContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: forbidden-cmd
---
Forbidden.`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "commands", "forbidden-cmd.command.md"),
		[]byte(forbiddenContent),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "Reject Unenabled",
		Config: api.SessionConfig{Agent: "restricted-agent"},
	})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	if _, err := commandMessage(ctx, sess, "/forbidden-cmd"); err == nil {
		t.Fatal("expected error resolving command not enabled for the agent, got nil")
	}
}

func commandMessage(ctx context.Context, s *session.Session, content string) (message.Message, error) {
	if err := s.Send(ctx, api.SendRequest{Content: content}); err != nil {
		return nil, err
	}

	if err := s.Wait(ctx); err != nil {
		return nil, err
	}

	st, err := s.Harness.LoadState(ctx)
	if err != nil {
		return nil, err
	}

	for _, m := range slices.Backward(st.Messages) {
		if _, ok := m.(*message.User); ok {
			return m, nil
		}
	}

	return nil, errors.New("missing command message")
}
