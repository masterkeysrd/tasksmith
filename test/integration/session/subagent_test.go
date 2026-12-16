package session_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"

	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/std"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

func TestSessionParentChildPersistenceAndScan(t *testing.T) {
	ctx := context.Background()
	db, ws, gw, pub, mgr := setupTestEnv(t, nil)
	t.Cleanup(func() { _ = mgr.Close() })

	st, err := session.NewStore(ctx, db)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	rootSess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Root Session",
		WorkDir:     ws.RootDir(),
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Catalog:     nil,
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New root session failed: %v", err)
	}
	t.Cleanup(func() { _ = rootSess.Close() })

	if err := rootSess.CheckpointTo(ctx, st); err != nil {
		t.Fatalf("CheckpointTo failed: %v", err)
	}

	childSess, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Child Session",
		ParentID:    rootSess.ID,
		WorkDir:     ws.RootDir(),
		Parent:      rootSess,
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New child session failed: %v", err)
	}
	t.Cleanup(func() { _ = childSess.Close() })

	if err := childSess.CheckpointTo(ctx, st); err != nil {
		t.Fatalf("CheckpointTo child failed: %v", err)
	}

	// Read child back from store
	loadedChild, err := st.Get(ctx, childSess.ID)
	if err != nil {
		t.Fatalf("st.Get child failed: %v", err)
	}

	if loadedChild.ParentID != rootSess.ID {
		t.Errorf("loadedChild.ParentID = %q, want %q", loadedChild.ParentID, rootSess.ID)
	}

	if loadedChild.WorkDir != ws.RootDir() {
		t.Errorf("loadedChild.WorkDir = %q, want %q", loadedChild.WorkDir, ws.RootDir())
	}

	// Read all from store
	all, err := st.List(ctx, session.ListFilter{})
	if err != nil {
		t.Fatalf("st.List failed: %v", err)
	}

	if len(all) < 2 {
		t.Fatalf("expected at least 2 sessions, got %d", len(all))
	}

	// Filter by parent_id
	children, err := st.List(ctx, session.ListFilter{ParentID: new(rootSess.ID)})
	if err != nil {
		t.Fatalf("st.List with ParentID failed: %v", err)
	}

	if len(children) != 1 || children[0].ID != childSess.ID {
		t.Fatalf("expected 1 child session with id %q, got %d", childSess.ID, len(children))
	}

	roots, err := st.List(ctx, session.ListFilter{ParentID: new("")})
	if err != nil {
		t.Fatalf("st.List with empty ParentID failed: %v", err)
	}

	if len(roots) != 1 || roots[0].ID != rootSess.ID {
		t.Fatalf("expected 1 root session with id %q, got %d", rootSess.ID, len(roots))
	}

	none, err := st.List(ctx, session.ListFilter{ParentID: new("nonexistent")})
	if err != nil {
		t.Fatalf("st.List with nonexistent ParentID failed: %v", err)
	}

	if len(none) != 0 {
		t.Fatalf("expected 0 sessions for nonexistent parent, got %d", len(none))
	}
}

func TestInvokeSubagentAndManageSubagents(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Subagent answer"}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent Session",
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
	defer closeTestResource(t, parent)

	// InvokeSubagent with validation errors
	_, err = parent.InvokeSubagent(ctx, api.InvokeAgentInput{Title: "Title", Prompt: "Prompt"})
	if err == nil {
		t.Fatal("expected error when agent is empty")
	}

	_, err = parent.InvokeSubagent(ctx, api.InvokeAgentInput{Agent: "explore", Prompt: "Prompt"})
	if err == nil {
		t.Fatal("expected error when title is empty")
	}

	_, err = parent.InvokeSubagent(ctx, api.InvokeAgentInput{Agent: "explore", Title: "Title"})
	if err == nil {
		t.Fatal("expected error when prompt is empty")
	}

	// Invoke valid subagent
	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:     "explore",
		Title:     "Explore codebase",
		Prompt:    "Find all interfaces",
		Workspace: "inherit",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent failed: %v", err)
	}

	if out.SessionID == "" || out.Status != "running" {
		t.Fatalf("unexpected InvokeSubagent output: %+v", out)
	}

	// Child is registered in parent.Children()
	children := parent.Children()
	if len(children) != 1 {
		t.Fatalf("expected 1 child, got %d", len(children))
	}

	child := children[0]
	if child.ID != out.SessionID {
		t.Errorf("child.ID = %q, want %q", child.ID, out.SessionID)
	}

	// Wait for child turn to complete
	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait failed: %v", err)
	}
	// Wait for parent turn processing the completion notification
	_ = parent.Wait(ctx)

	// ManageSubagents: list
	listOut, err := parent.ManageSubagents(ctx, api.ManageAgentsInput{Action: "list"})
	if err != nil {
		t.Fatalf("ManageSubagents list failed: %v", err)
	}

	if len(listOut.Agents) != 1 || listOut.Agents[0].SessionID != child.ID {
		t.Fatalf("unexpected list output: %+v", listOut)
	}

	// ManageSubagents: status
	statusOut, err := parent.ManageSubagents(ctx, api.ManageAgentsInput{Action: "status", SessionID: child.ID})
	if err != nil {
		t.Fatalf("ManageSubagents status failed: %v", err)
	}

	if statusOut.SessionID != child.ID || statusOut.Status != string(api.StatusIdle) {
		t.Errorf("unexpected status output: %+v", statusOut)
	}

	// ManageSubagents: kill
	killOut, err := parent.ManageSubagents(ctx, api.ManageAgentsInput{Action: "kill", SessionID: child.ID})
	if err != nil {
		t.Fatalf("ManageSubagents kill failed: %v", err)
	}

	if killOut.SessionID != child.ID {
		t.Errorf("killOut.SessionID = %q, want %q", killOut.SessionID, child.ID)
	}

	// ManageSubagents: not found
	_, err = parent.ManageSubagents(ctx, api.ManageAgentsInput{Action: "status", SessionID: "unknown"})
	if !errors.Is(err, session.ErrSessionNotFound) {
		t.Errorf("expected ErrSessionNotFound, got %v", err)
	}
}

func TestChildTurnCompletionNotification(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Found 5 components."}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent Session",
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
	defer closeTestResource(t, parent)

	// Spawn subagent
	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Find components",
		Prompt: "List components",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent failed: %v", err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child not found in parent")
	}

	// Wait for child to complete
	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait failed: %v", err)
	}

	// Wait for parent turn to process the completion message
	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait failed: %v", err)
	}

	state, err := parent.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("parent.Harness.LoadState failed: %v", err)
	}

	var foundSubagentCompleted bool

	for _, m := range state.Messages {
		if user, ok := m.(*message.User); ok && harness.SystemKindOf(user) == harness.SystemKindSubagent {
			foundSubagentCompleted = true

			text := user.GetContent().Text()
			if !strings.Contains(text, "<subagent_completed") {
				t.Errorf("expected <subagent_completed> XML tag, got: %s", text)
			}

			if !strings.Contains(text, child.ID) {
				t.Errorf("expected session_id %q in completion text: %s", child.ID, text)
			}

			if !strings.Contains(text, "Found 5 components.") {
				t.Errorf("expected child output in completion text: %s", text)
			}
		}
	}

	if !foundSubagentCompleted {
		t.Fatal("expected parent harness state messages to receive subagent completion message")
	}
}

func TestParentCancelPreservesInvokeAgentSubagents(t *testing.T) {
	ctx := context.Background()
	childStarted := make(chan struct{})
	releaseChild := make(chan struct{})
	parentStarted := make(chan struct{})

	var childOnce sync.Once
	var blockedParent atomic.Bool
	prov := &fakeProvider{
		handler: func(callCtx context.Context, req *llm.Request) ([]string, string, error) {
			var promptText string
			for _, m := range req.Messages {
				promptText += m.GetContent().Text() + "\n"
			}

			if strings.Contains(promptText, "SUBAGENT_BG_WORK") {
				childOnce.Do(func() { close(childStarted) })

				select {
				case <-releaseChild:
					return []string{"Background exploration finished."}, uuid.NewString(), nil
				case <-callCtx.Done():
					return nil, "", callCtx.Err()
				}
			}

			if strings.Contains(promptText, "PARENT_CANCEL_TARGET") &&
				!strings.Contains(promptText, "<subagent_completed") &&
				!blockedParent.Swap(true) {
				close(parentStarted)
				<-callCtx.Done()

				return nil, "", callCtx.Err()
			}

			return []string{"Processed background subagent result."}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent Session",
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
	defer func() { _ = parent.Close() }()

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Explore repo",
		Prompt: "SUBAGENT_BG_WORK",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent failed: %v", err)
	}
	<-childStarted

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child not found in parent")
	}

	if child.IsCommandDelegated() {
		t.Fatal("invoke_agent child must not be marked CommandDelegated")
	}

	if err := parent.Send(ctx, api.SendRequest{Content: "PARENT_CANCEL_TARGET"}); err != nil {
		t.Fatalf("parent.Send: %v", err)
	}
	<-parentStarted

	// Pressing Esc cancels the parent turn, NOT the invoke_agent background subagent.
	if err := parent.Cancel(ctx); err != nil {
		t.Fatalf("parent.Cancel: %v", err)
	}

	child.Lock()
	childRunning := child.Running
	child.Unlock()

	if !childRunning {
		t.Fatal("expected invoke_agent subagent to keep running after parent.Cancel")
	}

	close(releaseChild)

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait: %v", err)
	}

	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait: %v", err)
	}

	state, err := parent.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("parent.Harness.LoadState: %v", err)
	}
	var sawCompleted bool

	for _, m := range state.Messages {
		if u, ok := m.(*message.User); ok && harness.SystemKindOf(u) == harness.SystemKindSubagent &&
			strings.Contains(u.GetContent().Text(), "Background exploration finished.") {
			sawCompleted = true
		}
	}

	if !sawCompleted {
		t.Fatal("expected surviving invoke_agent subagent to deliver <subagent_completed> to parent")
	}
}

func TestChildTurnErrorNotification(t *testing.T) {
	ctx := context.Background()
	var callCount atomic.Int32
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			count := callCount.Add(1)
			if count == 1 {
				return nil, "", errors.New("simulated subagent failure")
			}

			return []string{"Noted subagent failure"}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent Session",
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
	defer closeTestResource(t, parent)

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Failing task",
		Prompt: "This will fail",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent failed: %v", err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child not found in parent")
	}

	// Wait for child to finish with error
	_ = child.Wait(ctx)

	// Wait for parent turn to process the failure notification
	if err := parent.Wait(ctx); err != nil {
		t.Fatalf("parent.Wait failed: %v", err)
	}

	state, err := parent.Harness.LoadState(ctx)
	if err != nil {
		t.Fatalf("parent.Harness.LoadState failed: %v", err)
	}

	var foundSubagentFailed bool

	for _, m := range state.Messages {
		if user, ok := m.(*message.User); ok && harness.SystemKindOf(user) == harness.SystemKindSubagent {
			foundSubagentFailed = true

			text := user.GetContent().Text()
			if !strings.Contains(text, "<subagent_completed") {
				t.Errorf("expected <subagent_completed> XML tag, got: %s", text)
			}

			if !strings.Contains(text, `status="failed"`) {
				t.Errorf("expected status=\"failed\" in completion text: %s", text)
			}

			if !strings.Contains(text, child.ID) {
				t.Errorf("expected session_id %q in completion text: %s", child.ID, text)
			}

			if !strings.Contains(text, "simulated subagent failure") {
				t.Errorf("expected error details in completion text: %s", text)
			}
		}
	}

	if !foundSubagentFailed {
		t.Fatal("expected parent harness state messages to receive subagent error message")
	}
}

func TestInvokeSubagentWorktree(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Worktree subagent completed"}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	// Initialize git repo in workspace root so git worktree add succeeds
	wsDir := ws.RootDir()

	cmds := [][]string{
		{"git", "-C", wsDir, "init"},
		{"git", "-C", wsDir, "config", "user.name", "Test"},
		{"git", "-C", wsDir, "config", "user.email", "test@example.com"},
		{"git", "-C", wsDir, "add", "."},
		{"git", "-C", wsDir, "commit", "-m", "initial commit"},
	}
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("command %v failed: %v: %s", args, err, string(out))
		}
	}

	cfg := session.Config{
		ID:          uuid.NewString(),
		Title:       "Parent Session",
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	}

	parent, err := session.New(ctx, cfg)
	if err != nil {
		t.Fatalf("New parent failed: %v", err)
	}
	defer closeTestResource(t, parent)

	t.Run("failed registration", func(t *testing.T) {
		store, err := session.NewStore(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		var treeDir, root, id string

		failedConfig := cfg
		failedConfig.OnUpdate = func(_ context.Context, child *session.Session) error {
			treeDir, root, id = child.WorkDir, child.Root, child.ID
			if err := child.CheckpointTo(ctx, store); err != nil {
				return err
			}

			return errors.New("registration failed")
		}

		parent, err := session.New(ctx, failedConfig)
		if err != nil {
			t.Fatal(err)
		}
		defer closeTestResource(t, parent)

		_, err = parent.InvokeSubagent(ctx, api.InvokeAgentInput{
			Agent:     "explore",
			Title:     "failed",
			Prompt:    "fail",
			Workspace: "worktree",
		})
		if err == nil || treeDir == "" || len(parent.Children()) != 0 {
			t.Fatalf("unexpected registration result: %v", err)
		}

		if _, err := store.Get(ctx, id); !errors.Is(err, session.ErrSessionNotFound) {
			t.Fatalf("persisted child after rollback: %v", err)
		}

		for _, path := range []string{treeDir, root} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("rollback left %q: %v", path, err)
			}
		}

		out, err := exec.CommandContext(ctx, "git", "-C", wsDir, "worktree", "list", "--porcelain").Output()
		if err != nil || strings.Contains(string(out), treeDir) {
			t.Fatalf("git registry after rollback: %s, %v", out, err)
		}
	})

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:     "explore",
		Title:     "Worktree Task",
		Prompt:    "Perform git task",
		Workspace: "worktree",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent worktree failed: %v", err)
	}

	if out.WorkDir == wsDir {
		t.Fatalf("expected isolated worktree dir, got workspace root %s", out.WorkDir)
	}

	if !strings.Contains(out.WorkDir, "trees") {
		t.Fatalf("expected worktree path to contain 'trees', got %s", out.WorkDir)
	}

	if fi, err := os.Stat(out.WorkDir); err != nil || !fi.IsDir() {
		t.Fatalf("worktree dir %s does not exist or is not a dir: %v", out.WorkDir, err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child not found in parent")
	}

	if child.WorkDir != out.WorkDir {
		t.Errorf("child.WorkDir = %s, want %s", child.WorkDir, out.WorkDir)
	}

	_ = child.Wait(ctx)
	_ = parent.Wait(ctx)
}

func TestInvokeSubagentWorktreeAutoAcceptsEdits(t *testing.T) {
	ctx := context.Background()

	var step atomic.Int32
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			if step.Add(1) == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.ToolCall{
								ID:   "tc-worktree-write",
								Name: "write",
								Args: map[string]any{
									"path":    "notes/hello.txt",
									"content": "from worktree\n",
								},
							},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "Wrote notes/hello.txt"},
					},
					Done: true,
				},
			}, nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	wsDir := ws.RootDir()
	runSessionTestGit(t, wsDir, "init", "-b", "main")
	runSessionTestGit(t, wsDir, "add", ".")
	runSessionTestGit(t, wsDir, "commit", "-m", "initial commit")

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Accept Edits Parent",
		Session:     api.SessionConfig{Agent: "main", Mode: api.ModeAcceptEdits},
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
	defer closeTestResource(t, parent)

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:     "general",
		Title:     "Worktree Write Task",
		Prompt:    "Write notes/hello.txt inside the worktree",
		Workspace: "worktree",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent worktree failed: %v", err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child not found in parent")
	}

	if err := child.Wait(ctx); err != nil {
		t.Fatalf("child.Wait failed: %v", err)
	}

	if child.Status == api.StatusWaitingPermission || len(child.PendingPermissions) != 0 {
		t.Fatalf(
			"worktree write should auto-run in accept_edits without prompting, status=%s pending=%+v",
			child.Status,
			child.PendingPermissions,
		)
	}

	got, err := os.ReadFile(filepath.Join(out.WorkDir, "notes", "hello.txt"))
	if err != nil || string(got) != "from worktree\n" {
		t.Fatalf("expected worktree file written by subagent, got %q (err=%v)", string(got), err)
	}

	plan, err := child.Tools.Prepare(ctx, &message.ToolCall{
		ID:   "tc-prepare-safe",
		Name: "write",
		Args: map[string]any{"path": "notes/second.txt", "content": "ok\n"},
	})
	if err != nil {
		t.Fatalf("Prepare worktree write: %v", err)
	}

	if plan.Safety != api.SafetySafe ||
		plan.InsideWorkspace == nil ||
		!*plan.InsideWorkspace ||
		plan.ProtectedPath {
		t.Fatalf("unexpected worktree write plan posture: %+v", plan)
	}

	if dec, _, err := child.PermManager.Evaluate(plan); err != nil || dec != tools.AccessAllow {
		t.Fatalf("Evaluate worktree write = (%v, %v), want AccessAllow", dec, err)
	}

	for _, unsafePath := range []string{".agents/evil.md", "../../permissions.json"} {
		unsafePlan, err := child.Tools.Prepare(ctx, &message.ToolCall{
			ID:   "tc-prepare-unsafe",
			Name: "write",
			Args: map[string]any{"path": unsafePath, "content": "nope\n"},
		})
		if err != nil {
			t.Fatalf("Prepare(%q): %v", unsafePath, err)
		}

		if unsafePlan.Safety != api.SafetyUnsafe || !unsafePlan.ProtectedPath {
			t.Fatalf("expected %q to stay SafetyUnsafe and ProtectedPath, got %+v", unsafePath, unsafePlan)
		}
	}

	_ = parent.Wait(ctx)
}

func wsPermManager(t *testing.T, ws *workspace.Workspace) permissions.Manager {
	t.Helper()

	m, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatalf("permissions.New: %v", err)
	}

	return m
}

func TestInvokeSubagentDoesNotLeakAgentPoliciesToParent(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"Exploration finished"}, uuid.NewString(), nil
		},
	}

	db, ws, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Main Parent Session",
		Session:     api.SessionConfig{Agent: "main", Mode: api.ModeAuto},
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
	defer func() { _ = parent.Close() }()

	bashPlan := &tools.Plan{ToolName: "bash", Action: api.ActionExec, Safety: api.SafetySafe, Target: "go version"}
	invokePlan := &tools.Plan{
		ToolName: "invoke_agent",
		Action:   api.ActionRead,
		Safety:   api.SafetySafe,
		Target:   "general",
		ReadOnly: true,
	}

	if dec, _, err := parent.PermManager.Evaluate(bashPlan); err != nil || dec != tools.AccessAllow {
		t.Fatalf("expected parent to allow bash before spawning explore, got %v (err=%v)", dec, err)
	}

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Explore workspace",
		Prompt: "Inspect files",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent failed: %v", err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child session %q not found", out.SessionID)
	}
	_ = child.Wait(ctx)
	_ = parent.Wait(ctx)

	// Child (explore) must deny bash due to explore's agent policy ceiling.
	if dec, _, err := child.PermManager.Evaluate(bashPlan); err != nil || dec != tools.AccessDeny {
		t.Fatalf("expected explore child to deny bash, got %v (err=%v)", dec, err)
	}

	// Parent (main) must still allow bash and invoke_agent after spawning explore.
	if dec, _, err := parent.PermManager.Evaluate(bashPlan); err != nil || dec != tools.AccessAllow {
		t.Fatalf("expected parent to still allow bash after spawning explore, got %v (err=%v)", dec, err)
	}

	if dec, _, err := parent.PermManager.Evaluate(invokePlan); err != nil || dec != tools.AccessAllow {
		t.Fatalf("expected parent to still allow invoke_agent after spawning explore, got %v (err=%v)", dec, err)
	}
}

// setupTierTestEnv builds a workspace whose fake provider declares the
// standard tier aliases (@fast, @balanced) plus a project subagent with a
// narrow spec.models allowlist, alongside the built-in explore (@fast,
// @inherit) and general (@inherit, *) subagents.
func setupTierTestEnv(t *testing.T) (*workspace.Workspace, *models.Catalog) {
	t.Helper()

	testutils.SetupXDG(t, "tasksmith-tier-test")

	wsDir := t.TempDir()

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: tiers\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake/fake-balanced-model\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	prov := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: fake
spec:
  type: fake
  defaultModels:
    completion: fake-balanced-model
  models:
    - id: fake-fast-model
      label: Fake Fast
      aliases: [fast, smart]
      capabilities:
        completion: true
    - id: fake-balanced-model
      label: Fake Balanced
      aliases: [balanced]
      capabilities:
        completion: true
`
	if err := os.WriteFile(filepath.Join(provDir, "fake.provider.yaml"), []byte(prov), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(context.Background(), wsDir, workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	cat, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build: %v", err)
	}

	return ws, cat
}

func TestInvokeSubagentAppliesResolvedModel(t *testing.T) {
	ctx := context.Background()
	prov := &fakeProvider{
		handler: func(_ context.Context, _ *llm.Request) ([]string, string, error) {
			return []string{"done"}, uuid.NewString(), nil
		},
	}

	db, _, gw, pub, mgr := setupTestEnv(t, prov)
	t.Cleanup(func() { _ = mgr.Close() })

	ws, cat := setupTierTestEnv(t)

	parent, err := session.New(ctx, session.Config{
		ID:          uuid.NewString(),
		Title:       "Tier Parent",
		Session:     api.SessionConfig{Agent: "main", Model: "fake/fake-balanced-model"},
		DB:          db,
		Workspace:   ws,
		Gateway:     func() session.Gateway { return gw },
		Catalog:     func() session.ModelCatalog { return cat },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New parent: %v", err)
	}
	defer func() { _ = parent.Close() }()

	// Default delegation routes explore onto its @fast tier model.
	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Fast exploration",
		Prompt: "Find all interfaces",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent: %v", err)
	}

	child, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child %q not registered", out.SessionID)
	}

	if got := session.ToAPISession(
		child,
	); got.Config.Model != out.Model || got.Model == nil || got.Model.ID != out.Model ||
		got.Model.Label != out.ModelLabel {
		t.Errorf(
			"child model = %q (%+v), output model = %q (%q)",
			got.Config.Model,
			got.Model,
			out.Model,
			out.ModelLabel,
		)
	}

	if out.Model != "fake/fake-fast-model" || out.ModelLabel != "Fake Fast" {
		t.Errorf("output model = %q (%q), want fake/fake-fast-model (Fake Fast)", out.Model, out.ModelLabel)
	}
	_ = child.Wait(ctx)

	// @inherit runs the child on the parent's model.
	out, err = parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Inherited exploration",
		Prompt: "Find all interfaces",
		Model:  "@inherit",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent(@inherit): %v", err)
	}

	child2, ok := parent.Child(out.SessionID)
	if !ok {
		t.Fatalf("child %q not registered", out.SessionID)
	}

	if child2.Config.Model != "fake/fake-balanced-model" {
		t.Errorf("inherited child model = %q, want fake/fake-balanced-model", child2.Config.Model)
	}

	if out.Model != "fake/fake-balanced-model" || out.ModelLabel != "Fake Balanced" {
		t.Errorf("output model = %q (%q), want fake/fake-balanced-model (Fake Balanced)", out.Model, out.ModelLabel)
	}
	_ = child2.Wait(ctx)

	// A tier outside explore's allowlist is rejected without spawning a child.
	before := len(parent.Children())
	if _, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:  "explore",
		Title:  "Rejected tier",
		Prompt: "Find all interfaces",
		Model:  "@balanced",
	}); !errors.Is(err, session.ErrInvalidConfig) {
		t.Fatalf("InvokeSubagent(@balanced) err = %v, want ErrInvalidConfig", err)
	}

	if after := len(parent.Children()); after != before {
		t.Fatalf("rejected invoke spawned a child: %d -> %d children", before, after)
	}
}

func TestMainAgentPromptSurfacesSubagentModelTiers(t *testing.T) {
	ws, _ := setupTierTestEnv(t)

	cat := ws.Catalog()

	resolved, err := cat.ResolveAgent("main")
	if err != nil {
		t.Fatalf("ResolveAgent(main): %v", err)
	}

	prompt, err := resolved.Agent.Render(&warp.AgentRenderOptions{
		Workspace: cat.WorkspaceSpec(),
		Project:   cat.Project(),
		Resolved:  resolved,
		Globals:   cat.AgentRenderGlobals(resolved),
	})
	if err != nil {
		t.Fatalf("Render(main): %v", err)
	}

	if !strings.Contains(prompt, "<default_model>@fast</default_model>") {
		t.Errorf("main prompt missing explore default_model:\n%s", prompt)
	}

	if !strings.Contains(prompt, "<allowed_models> @fast @inherit</allowed_models>") {
		t.Errorf("main prompt missing explore allowed_models:\n%s", prompt)
	}

	if strings.Contains(prompt, "### `invoke_agent` tool") || strings.Contains(prompt, "### `manage_agents` tool") {
		t.Errorf("main prompt should not duplicate subagent tool mechanics already on *.tool.md")
	}

	invokeTool, ok := cat.GetTool("invoke_agent")
	if !ok || !strings.Contains(invokeTool.Spec.Instructions, "Model Routing") {
		t.Errorf("invoke_agent.tool.md missing Model Routing guidance: %+v", invokeTool)
	}

	manageTool, ok := cat.GetTool("manage_agents")
	if !ok || !strings.Contains(manageTool.Spec.Instructions, `action: "models"`) {
		t.Errorf("manage_agents.tool.md missing models discovery guidance: %+v", manageTool)
	}
}

// setupMultiTierTestEnv builds a workspace with two providers that both
// declare the standard tier aliases, so a bare "@fast" resolves once per
// provider and provider-scoped references must match allowlist entries across
// both providers.
func setupMultiTierTestEnv(t *testing.T) (*workspace.Workspace, *models.Catalog) {
	t.Helper()

	testutils.SetupXDG(t, "tasksmith-multitier-test")

	wsDir := t.TempDir()

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: multitiers\nspec:\n" +
		"  defaultProvider: alpha\n  modelAliases:\n    code-reviewer: alpha/alpha-fast-model\n" +
		"    smart: beta/beta-fast-model\n  defaultModels:\n    completion: alpha/alpha-balanced-model\n---\n"
	if err := os.WriteFile(filepath.Join(wsDir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	provDir := filepath.Join(wsDir, ".agents", "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}

	prov := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: %s
spec:
  type: fake
  defaultModels:
    completion: %s-balanced-model
  models:
    - id: %s-fast-model
      aliases: [fast]
      capabilities:
        completion: true
    - id: %s-balanced-model
      aliases: [balanced]
      capabilities:
        completion: true
`
	for _, name := range []string{"alpha", "beta"} {
		body := fmt.Sprintf(prov, name, name, name, name)
		if err := os.WriteFile(filepath.Join(provDir, name+".provider.yaml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	agentsDir := filepath.Join(wsDir, ".agents", "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	globAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: globalpha\nspec:\n" +
		"  triggers: [agent]\n  models: [\"alpha/*\"]\n---\nglob alpha\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "globalpha.agent.md"), []byte(globAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	anyAgent := "---\napiVersion: warp/v1alpha1\nkind: Agent\nmetadata:\n  name: anymodel\nspec:\n" +
		"  triggers: [agent]\n---\nany model\n"
	if err := os.WriteFile(filepath.Join(agentsDir, "anymodel.agent.md"), []byte(anyAgent), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(context.Background(), wsDir, workspace.WithBuiltinFS(builtin.FS()))
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	cat, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build: %v", err)
	}

	return ws, cat
}

// TestManageSubagentsModelsDiscovery verifies the manage_agents "models"
// action: full listing, provider filtering, fuzzy query ranking, intersection
// with a subagent's spec.models allowlist, bounded limit, and unknown-agent
// rejection.
func TestManageSubagentsModelsDiscovery(t *testing.T) {
	ws, cat := setupMultiTierTestEnv(t)

	_, _, _, _, mgr := setupTestEnv(t, nil)
	cfg := mgr.cfg
	cfg.Workspace = ws
	cfg.Catalog = func() session.ModelCatalog { return cat }
	cfg.Session.Model = "beta/beta-balanced-model"

	parent, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, parent)

	modelIDs := func(out api.ManageAgentsOutput) map[string]bool {
		set := make(map[string]bool, len(out.Models))
		for _, m := range out.Models {
			set[m.ID] = true
		}

		return set
	}

	t.Run("list all", func(t *testing.T) {
		out, err := parent.ManageSubagents(context.Background(), api.ManageAgentsInput{Action: "models"})
		if err != nil {
			t.Fatalf("models list: %v", err)
		}

		if len(out.Models) != 4 {
			t.Fatalf("models = %d, want 4: %+v", len(out.Models), out.Models)
		}

		if out.Message != "Found 4 models" {
			t.Errorf("message = %q, want %q", out.Message, "Found 4 models")
		}

		for _, m := range out.Models {
			if m.Provider == "" || m.ID == "" {
				t.Errorf("summary missing id/provider: %+v", m)
			}
		}
	})

	t.Run("provider filter", func(t *testing.T) {
		out, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Provider: "beta"},
		)
		if err != nil {
			t.Fatalf("models provider filter: %v", err)
		}

		if len(out.Models) != 2 {
			t.Fatalf("models = %d, want 2: %+v", len(out.Models), out.Models)
		}

		for _, m := range out.Models {
			if m.Provider != "beta" {
				t.Errorf("model %q outside provider filter", m.ID)
			}
		}
	})

	t.Run("fuzzy query matches aliases", func(t *testing.T) {
		out, err := parent.ManageSubagents(context.Background(), api.ManageAgentsInput{Action: "models", Query: "fast"})
		if err != nil {
			t.Fatalf("models query: %v", err)
		}

		got := modelIDs(out)
		if !got["alpha/alpha-fast-model"] || !got["beta/beta-fast-model"] {
			t.Fatalf("fast-tier models missing: %+v", out.Models)
		}

		if len(out.Models) != 2 {
			t.Fatalf("models = %d, want 2: %+v", len(out.Models), out.Models)
		}

		if !strings.Contains(out.Message, `matching "fast"`) {
			t.Errorf("message = %q, want matching query", out.Message)
		}
	})

	t.Run("agent allowlist intersection", func(t *testing.T) {
		out, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Agent: "explore"},
		)
		if err != nil {
			t.Fatalf("models agent filter: %v", err)
		}

		got := modelIDs(out)
		if !got["alpha/alpha-fast-model"] || !got["beta/beta-fast-model"] || !got["beta/beta-balanced-model"] {
			t.Fatalf("allowlisted models missing: %+v", out.Models)
		}

		if got["alpha/alpha-balanced-model"] {
			t.Fatalf("alpha/alpha-balanced-model outside explore allowlist: %+v", out.Models)
		}
	})

	t.Run("agent with wildcard spec.models", func(t *testing.T) {
		out, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Agent: "general"},
		)
		if err != nil {
			t.Fatalf("models general agent: %v", err)
		}

		if len(out.Models) != 4 {
			t.Fatalf("models = %d, want 4 (general allows @inherit + \"*\"): %+v", len(out.Models), out.Models)
		}
	})

	t.Run("agent with glob-only spec.models", func(t *testing.T) {
		out, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Agent: "globalpha"},
		)
		if err != nil {
			t.Fatalf("models glob agent: %v", err)
		}

		if len(out.Models) != 2 {
			t.Fatalf("models = %d, want 2 (alpha/* only): %+v", len(out.Models), out.Models)
		}

		for _, m := range out.Models {
			if m.Provider != "alpha" {
				t.Errorf("model %q outside alpha/* glob", m.ID)
			}
		}
	})

	t.Run("agent with empty spec.models allows all", func(t *testing.T) {
		out, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Agent: "anymodel"},
		)
		if err != nil {
			t.Fatalf("models empty-allowlist agent: %v", err)
		}

		if len(out.Models) != 4 {
			t.Fatalf("models = %d, want 4 (empty spec.models allows any): %+v", len(out.Models), out.Models)
		}
	})

	t.Run("aliases returned as @refs", func(t *testing.T) {
		out, err := parent.ManageSubagents(context.Background(), api.ManageAgentsInput{Action: "models", Query: "fast"})
		if err != nil {
			t.Fatalf("models query: %v", err)
		}

		for _, m := range out.Models {
			for _, alias := range m.Aliases {
				if !strings.HasPrefix(alias, "@") {
					t.Errorf("model %q alias %q missing @ prefix", m.ID, alias)
				}
			}
		}
	})

	t.Run("specific query does not over-match aliases", func(t *testing.T) {
		out, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Query: "deepseek-fast-coder"},
		)
		if err != nil {
			t.Fatalf("models specific query: %v", err)
		}

		if len(out.Models) != 0 {
			t.Fatalf("models = %+v, want no matches (query must not match via reverse containment)", out.Models)
		}
	})

	t.Run("bounded limit", func(t *testing.T) {
		out, err := parent.ManageSubagents(context.Background(), api.ManageAgentsInput{Action: "models", Limit: 1})
		if err != nil {
			t.Fatalf("models limit: %v", err)
		}

		if len(out.Models) != 1 {
			t.Fatalf("models = %d, want 1: %+v", len(out.Models), out.Models)
		}

		if !strings.Contains(out.Message, "(showing first 1)") {
			t.Errorf("message = %q, want truncation notice", out.Message)
		}
	})

	t.Run("unknown agent rejected", func(t *testing.T) {
		if _, err := parent.ManageSubagents(
			context.Background(),
			api.ManageAgentsInput{Action: "models", Agent: "nope"},
		); !errors.Is(
			err,
			std.ErrInvalidArgument,
		) {
			t.Fatalf("unknown agent err = %v, want ErrInvalidArgument", err)
		}
	})
}
