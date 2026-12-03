package builtin_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/shellguard"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
)

type resolutionFailureFS struct {
	sandbox.FS
}

func (resolutionFailureFS) ResolvePath(string) (string, error) {
	return "", os.ErrPermission
}

type resolutionFailureSandbox struct {
	sandbox.Sandbox
}

func (resolutionFailureSandbox) FS() sandbox.FS { return resolutionFailureFS{} }

func planTools(t *testing.T, sb sandbox.Sandbox, workDir string, ctrl builtin.PlanController) map[string]tools.Tool {
	t.Helper()

	stdLib, err := std.New(std.Config{
		Sandbox: sb,
		Tracker: std.NewMemoryTracker(),
		Logger:  log.Default(),
	})
	if err != nil {
		t.Fatal(err)
	}

	registered, err := builtin.New(builtin.Config{
		Std:     stdLib,
		Sandbox: sb,
		Guard: shellguard.New(shellguard.Config{
			WorkspaceDir: workDir,
			WriteDirs:    []string{ctrl.PlansDir()},
		}),
		Plans:        ctrl,
		AllowedTools: []string{builtin.ToolEnterPlanMode, builtin.ToolExitPlanMode},
	})
	if err != nil {
		t.Fatal(err)
	}

	byName := make(map[string]tools.Tool)
	for _, tool := range registered {
		byName[tool.Name()] = tool
	}

	return byName
}

func TestExitPlanModePropagatesResolutionFailure(t *testing.T) {
	ctrl := &fakePlanController{plansDir: t.TempDir()}
	tool := planTools(t, resolutionFailureSandbox{}, t.TempDir(), ctrl)[builtin.ToolExitPlanMode]
	call := &message.ToolCall{Name: builtin.ToolExitPlanMode, Args: map[string]any{"path": "plan.md"}}

	if _, err := tool.Prepare(t.Context(), call.Args); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Prepare: got %v, want permission error", err)
	}

	if _, err := tool.Execute(t.Context(), call); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Execute: got %v, want permission error", err)
	}
}

type fakePlanController struct {
	plansDir string
	mode     api.PermissionMode
}

func (f *fakePlanController) PlansDir() string { return f.plansDir }

func (f *fakePlanController) CurrentMode() api.PermissionMode { return f.mode }

func (f *fakePlanController) EnterPlanMode(context.Context) (bool, string, error) {
	if f.mode == api.ModePlan {
		return true, f.plansDir, nil
	}

	f.mode = api.ModePlan

	return false, f.plansDir, nil
}

func (f *fakePlanController) ExitPlanMode(
	_ context.Context,
	_ string,
	nextMode api.PermissionMode,
) (api.PermissionMode, error) {
	f.mode = nextMode

	return nextMode, nil
}

func TestEnterAndExitPlanModeTools(t *testing.T) {
	ctx := t.Context()
	workDir := t.TempDir()
	plansDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "outside-plan.md")
	sessionPlan := filepath.Join(plansDir, "session-plan.md")
	wsPlan := filepath.Join(workDir, "PLAN.md")

	for path, content := range map[string]string{
		outsideFile: "# Outside\n",
		sessionPlan: "# Session Plan\n\nStep 1.\n",
		wsPlan:      "# Workspace Plan\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sbx, err := sandbox.New(sandbox.Config{WorkDir: workDir, Mode: sandbox.ModeLocal})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sbx.Close() })

	ctrl := &fakePlanController{plansDir: plansDir, mode: api.ModeDefault}
	registered := planTools(t, sbx, workDir, ctrl)
	enter := registered[builtin.ToolEnterPlanMode]
	exit := registered[builtin.ToolExitPlanMode]
	enterCall := &message.ToolCall{Name: builtin.ToolEnterPlanMode}

	plan, err := enter.Prepare(ctx, enterCall.Args)
	if err != nil || !plan.ReadOnly || plan.Safety != api.SafetySafe {
		t.Fatalf("enter.Prepare = %+v, %v", plan, err)
	}

	out1 := executePlanTool[api.EnterPlanModeOutput](t, ctx, enter, enterCall)
	if out1.AlreadyActive || out1.Mode != string(api.ModePlan) || out1.PlansDir != plansDir {
		t.Fatalf("enter.Execute (first) = %+v", out1)
	}

	out2 := executePlanTool[api.EnterPlanModeOutput](t, ctx, enter, enterCall)
	if !out2.AlreadyActive {
		t.Fatalf("enter.Execute (idempotent) = %+v", out2)
	}

	for _, path := range []string{"", "missing.md", ".", outsideFile} {
		if _, err := exit.Prepare(ctx, map[string]any{"path": path}); err == nil {
			t.Errorf("expected error for path %q", path)
		}
	}

	wsPrep, err := exit.Prepare(ctx, map[string]any{"path": "PLAN.md"})
	if err != nil ||
		wsPrep.PlanReview == nil ||
		wsPrep.PlanReview.Path != "PLAN.md" ||
		!strings.Contains(wsPrep.PlanReview.Content, "# Workspace Plan") {
		t.Fatalf("wsPrep = %+v, %v", wsPrep, err)
	}

	exitCall := &message.ToolCall{Name: builtin.ToolExitPlanMode, Args: map[string]any{"path": sessionPlan}}

	sessPrep, err := exit.Prepare(ctx, exitCall.Args)
	if err != nil || sessPrep.PlanReview == nil || sessPrep.PlanReview.Path != filepath.ToSlash(sessionPlan) {
		t.Fatalf("sessPrep = %+v, %v", sessPrep, err)
	}

	keep := tools.WithPlanReviewOutcome(ctx, tools.PlanReviewOutcome{Approved: false, Feedback: "Add rollback plan"})

	keepOut := executePlanTool[api.ExitPlanModeOutput](t, keep, exit, exitCall)
	if keepOut.Approved || keepOut.Mode != string(api.ModePlan) || keepOut.Feedback != "Add rollback plan" {
		t.Fatalf("keepOut = %+v", keepOut)
	}

	approve := tools.WithPlanReviewOutcome(ctx, tools.PlanReviewOutcome{Approved: true, Mode: api.ModeAcceptEdits})

	appOut := executePlanTool[api.ExitPlanModeOutput](t, approve, exit, exitCall)
	if !appOut.Approved || appOut.Mode != string(api.ModeAcceptEdits) || ctrl.mode != api.ModeAcceptEdits {
		t.Fatalf("appOut = %+v", appOut)
	}
}

func executePlanTool[T any](t *testing.T, ctx context.Context, tool tools.Tool, call *message.ToolCall) T {
	t.Helper()

	res, err := tool.Execute(ctx, call)
	if err != nil {
		t.Fatalf("execute %s: %v", tool.Name(), err)
	}

	out, ok := res.StructuredContent.(T)
	if !ok {
		t.Fatalf("%s structured output = %T, want %T", tool.Name(), res.StructuredContent, out)
	}

	return out
}
