package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
)

func TestDaemonTasksEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var step int
	provider := &driver.FakeLLM{
		Handler: func(_ context.Context, req *llm.Request) (llm.StreamResponse, error) {
			step++

			var content message.Content
			if step == 1 {
				content = message.Content{&message.ToolCall{
					ID:   "bash-call",
					Name: "bash",
					Args: map[string]any{
						"command":           "echo 'hello from task' && sleep 5",
						"run_in_background": true,
					},
				}}
			} else {
				content = message.Content{&message.TextBlock{Text: "Task started."}}
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: content,
					Done:    true,
				}, nil)
			}, nil
		},
	}

	d := driver.New(t, testEnv, driver.WithGatewayPool(provider))
	cli := d.Daemon().Client()

	_, err := cli.AddPermissionRule(ctx, api.PermissionRuleRequest{
		Scope:  api.ScopeGlobal,
		Effect: api.EffectAllow,
		Rule:   "bash(*)",
	})
	if err != nil {
		t.Fatal(err)
	}

	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{
		Title: "Tasks Endpoints",
	})
	if err != nil {
		t.Fatal(err)
	}

	tasks, err := cli.Tasks(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(tasks) != 0 {
		t.Fatalf("expected 0 initial tasks, got %d", len(tasks))
	}

	ready := make(chan struct{})
	doneTurn := make(chan struct{})
	var turnErr error

	go func() {
		for event, err := range cli.EventsWithReady(
			ctx, "", "", func(string) { close(ready) },
			api.SessionStreamTopic(sess.ID),
		) {
			if err != nil {
				return
			}

			if event.Type == api.EventError {
				if ev, ok := event.Payload.(api.ErrorEvent); ok {
					turnErr = fmt.Errorf("stream error: %s", ev.Error)
				} else {
					turnErr = fmt.Errorf("stream error: unknown error payload")
				}
				close(doneTurn)

				return
			}

			if event.Type == api.EventCompleted {
				close(doneTurn)
				return
			}
		}
	}()

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for event stream ready")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	if err := cli.Send(ctx, sess.ID, api.SendRequest{Content: "Run background command."}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-doneTurn:
		if turnErr != nil {
			t.Fatalf("turn failed: %v", turnErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn completion")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	tasks, err = cli.Tasks(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(tasks) != 1 {
		t.Fatalf("expected 1 background task, got %d", len(tasks))
	}

	taskID := tasks[0].ID
	if tasks[0].Status != api.TaskStatusRunning {
		t.Fatalf("task status = %q, want %q", tasks[0].Status, api.TaskStatusRunning)
	}

	// Stream output
	outputCtx, cancelOutput := context.WithTimeout(ctx, 3*time.Second)
	defer cancelOutput()

	var output string

	for chunk, err := range cli.StreamTaskOutput(outputCtx, sess.ID, taskID) {
		if err != nil {
			break
		}

		output += chunk
		if strings.Contains(output, "hello from task") {
			break
		}
	}

	if !strings.Contains(output, "hello from task") {
		t.Fatalf("streamed output does not contain expected text, got %q", output)
	}

	// Kill task
	if err := cli.KillTask(ctx, sess.ID, taskID); err != nil {
		t.Fatalf("kill task: %v", err)
	}

	// Verify task is now canceled or completed/failed
	time.Sleep(100 * time.Millisecond)

	tasks, err = cli.Tasks(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}

	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(tasks))
	}

	if tasks[0].Status != api.TaskStatusCanceled && tasks[0].Status != api.TaskStatusFailed {
		t.Fatalf("killed task status = %q, want canceled or failed", tasks[0].Status)
	}

	// Killing an already finished/canceled task returns conflict (409)
	err = cli.KillTask(ctx, sess.ID, taskID)
	if err == nil {
		t.Fatal("expected error killing already finished task, got nil")
	}

	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindConflict {
		t.Fatalf("expected 409 Conflict, got %v", err)
	}
}

func TestWorkspaceCommandsAndSkillsEndpointsAndExecution(t *testing.T) {
	ctx := context.Background()
	var (
		promptMu   sync.Mutex
		lastPrompt string
	)
	getPrompt := func() string {
		promptMu.Lock()
		defer promptMu.Unlock()

		return lastPrompt
	}
	prov := &driver.FakeLLM{
		Handler: func(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
			if len(req.Messages) > 0 {
				var chunk strings.Builder

				for _, b := range req.Messages[len(req.Messages)-1].GetContent() {
					if tb, ok := b.(*message.TextBlock); ok && tb != nil {
						chunk.WriteString(tb.Text)
					}
				}
				promptMu.Lock()
				lastPrompt += chunk.String()
				promptMu.Unlock()
			}

			return func(yield func(message.AssistantChunk, error) bool) {
				yield(message.AssistantChunk{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "Command executed"}},
					Done:    true,
				}, nil)
			}, nil
		},
	}
	d := driver.New(t, testEnv, driver.WithGatewayPool(prov))
	cli := d.Daemon().Client()
	wsDir := cli.CWD()

	// Create command manifest
	cmdsDir := filepath.Join(wsDir, ".agents", "commands")
	if err := os.MkdirAll(cmdsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cmdContent := `---
apiVersion: warp/v1alpha1
kind: Command
metadata:
  name: review
  displayName: Review PR
  description: Review a pull request
spec:
  argumentHint: "Usage: /review <pr_number> [branch]"
  arguments:
    - name: pr_number
      required: true
    - name: branch
      default: main
---
Reviewing PR #{{.pr_number}} on branch {{.branch}}.
`
	if err := os.WriteFile(filepath.Join(cmdsDir, "review.command.md"), []byte(cmdContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create skill manifest
	skillsDir := filepath.Join(wsDir, ".agents", "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	skillContent := `---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: deploy
  displayName: Deploy App
  description: Deployment instructions
spec:
  argumentHint: "Usage: /deploy <target>"
  arguments:
    - name: target
      required: true
---
Deploying to environment {{.target}}.
`
	if err := os.WriteFile(filepath.Join(skillsDir, "deploy.skill.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. ListCommands
	commands, err := cli.ListCommands(ctx)
	if err != nil {
		t.Fatalf("ListCommands: %v", err)
	}
	var reviewCmd *api.Command

	for i := range commands {
		if commands[i].Name == "review" {
			reviewCmd = &commands[i]
			break
		}
	}

	if reviewCmd == nil {
		t.Fatalf("expected review command in ListCommands: %+v", commands)
	}

	if len(reviewCmd.Arguments) != 2 || reviewCmd.Arguments[0].Name != "pr_number" || !reviewCmd.Arguments[0].Required {
		t.Errorf("unexpected command arguments: %+v", reviewCmd.Arguments)
	}

	// 2. GetCommand (found & 404)
	cmd, err := cli.GetCommand(ctx, "review")
	if err != nil {
		t.Fatalf("GetCommand: %v", err)
	}

	if cmd.Name != "review" || cmd.ArgumentHint != "Usage: /review <pr_number> [branch]" {
		t.Errorf("unexpected cmd: %+v", cmd)
	}

	var apiErr *api.Error
	if _, err := cli.GetCommand(ctx, "nonexistent"); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindNotFound {
		t.Errorf("GetCommand non-existent = %v, want 404 APIError", err)
	}

	// 3. ListSkills
	skills, err := cli.ListSkills(ctx)
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}

	foundSkills := map[string]bool{}
	for _, skill := range skills {
		foundSkills[skill.Name] = true
	}

	if !foundSkills["deploy"] || !foundSkills["tasksmith-customizations"] {
		t.Fatalf("unexpected ListSkills: %+v", skills)
	}

	// 4. GetSkill (found & 404)
	sk, err := cli.GetSkill(ctx, "deploy")
	if err != nil {
		t.Fatalf("GetSkill: %v", err)
	}

	if sk.Name != "deploy" || sk.ArgumentHint != "Usage: /deploy <target>" {
		t.Errorf("unexpected sk: %+v", sk)
	}

	if _, err := cli.GetSkill(ctx, "nonexistent"); !errors.As(err, &apiErr) || apiErr.Kind != api.ErrKindNotFound {
		t.Errorf("GetSkill non-existent = %v, want 404 APIError", err)
	}

	// 5. Execution: Create session and run command with positional args and defaulted arg
	sess, err := cli.CreateSession(ctx, api.CreateSessionRequest{Title: "Cmd Test"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	stream, err := d.Sessions().Watch(t, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitForPrompt := func(substr string) {
		t.Helper()

		if err := stream.WaitCompleted(t); err != nil {
			t.Fatal(err)
		}

		if prompt := getPrompt(); !strings.Contains(prompt, substr) {
			t.Errorf("expected rendered prompt containing %q, got: %q", substr, prompt)
		}
	}

	if err := cli.Send(ctx, sess.ID, api.SendRequest{Content: "/review 456"}); err != nil {
		t.Fatalf("Send /review 456: %v", err)
	}
	waitForPrompt("Reviewing PR #456 on branch main.")

	// 6. Execution: Missing required argument returns 400 Bad Request
	if err := cli.Send(
		ctx,
		sess.ID,
		api.SendRequest{Content: "/review"},
	); !errors.As(err, &apiErr) ||
		apiErr.Kind != api.ErrKindInvalid {
		t.Errorf("expected 400 Bad Request on missing required argument, got: %v", err)
	}

	// 7. Execution: Run skill via slash command
	if err := cli.Send(ctx, sess.ID, api.SendRequest{Content: "/deploy staging"}); err != nil {
		t.Fatalf("Send /deploy staging: %v", err)
	}
	waitForPrompt("Deploying to environment staging.")
}
