package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/internal/daemon/session"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

// TestSessionSandboxEnvIsolatesProviderAndUserSecrets verifies that configured
// ModelProvider auth.env keys, TaskSmith's global ~/.config/tasksmith/.env, and
// TASKSMITH_* variables stay out of the session sandbox while preserving the
// user's developer shell environment and refreshing live on workspace reload.
func TestSessionSandboxEnvIsolatesProviderAndUserSecrets(t *testing.T) {
	ctx := context.Background()

	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-leak-check")
	t.Setenv("ROTATED_CORP_LLM_KEY", "corp-llm-secret")
	t.Setenv("GH_TOKEN", "ghp_user_cli_token")
	t.Setenv("TASKSMITH_APPNAME", "tasksmith-session-test")

	_, ws, _, _, mgr := setupTestEnv(t, &fakeProvider{})

	userEnvPath, err := xdg.SubConfigDir(".env")
	if err != nil {
		t.Fatalf("xdg.SubConfigDir: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(userEnvPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(userEnvPath, []byte("GLOBAL_SETUP_KEY=from-user-config-env\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	agentsDir := filepath.Join(ws.RootDir(), ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	providerYAML := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: anthropic
spec:
  type: anthropic
  auth:
    type: api-key
    token: "${env:ANTHROPIC_API_KEY}"
  models:
    - id: claude-test
      name: claude-test
`
	if err := os.WriteFile(
		filepath.Join(agentsDir, "anthropic.provider.yaml"),
		[]byte(providerYAML),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(ws.RootDir(), ".env"),
		[]byte("APP_FIXTURE_SECRET=local-test-secret\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}

	if ws.Env()["ANTHROPIC_API_KEY"] != "sk-ant-leak-check" {
		t.Fatal("expected workspace Env() to keep ANTHROPIC_API_KEY for gateway resolution")
	}

	if ws.Env()["GLOBAL_SETUP_KEY"] != "from-user-config-env" {
		t.Fatal("expected workspace Env() to keep ~/.config/tasksmith/.env values")
	}

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "env provenance"})
	if err != nil {
		t.Fatalf("mgr.Create: %v", err)
	}

	env := sess.Sandbox.Env()
	for _, blocked := range []string{"ANTHROPIC_API_KEY", "GLOBAL_SETUP_KEY", "TASKSMITH_APPNAME"} {
		if got, ok := env[blocked]; ok {
			t.Errorf("sandbox env leaked %s=%q to subprocesses", blocked, got)
		}
	}

	if env["GH_TOKEN"] != "ghp_user_cli_token" {
		t.Errorf("sandbox env dropped user GH_TOKEN: %q", env["GH_TOKEN"])
	}

	if env["APP_FIXTURE_SECRET"] != "local-test-secret" {
		t.Errorf("sandbox env dropped trusted project .env APP_FIXTURE_SECRET: %q", env["APP_FIXTURE_SECRET"])
	}

	if env["PATH"] == "" {
		t.Error("sandbox env lost PATH")
	}

	// Before corp.provider.yaml exists, ROTATED_CORP_LLM_KEY is an ordinary host env var.
	if env["ROTATED_CORP_LLM_KEY"] != "corp-llm-secret" {
		t.Fatalf("expected unconfigured host var before reload, got %q", env["ROTATED_CORP_LLM_KEY"])
	}

	// Configure a new provider and update project .env, then reload and refresh the open session.
	corpYAML := `apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: corp
spec:
  type: openai
  endpoint: https://llm.corp.example
  auth:
    type: api-key
    token: "${env:ROTATED_CORP_LLM_KEY}"
  models:
    - id: corp-chat
      name: corp-chat
`
	if err := os.WriteFile(filepath.Join(agentsDir, "corp.provider.yaml"), []byte(corpYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(ws.RootDir(), ".env"),
		[]byte("APP_FIXTURE_SECRET=reloaded-test-secret\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(ctx); err != nil {
		t.Fatalf("ws.Reload after provider update: %v", err)
	}
	sess.Refresh(ctx)

	refreshed := sess.Sandbox.Env()
	if got, ok := refreshed["ROTATED_CORP_LLM_KEY"]; ok {
		t.Errorf("refreshed sandbox env still exposed newly configured provider key ROTATED_CORP_LLM_KEY=%q", got)
	}

	if refreshed["APP_FIXTURE_SECRET"] != "reloaded-test-secret" {
		t.Errorf("refreshed sandbox env did not pick up updated project .env: %q", refreshed["APP_FIXTURE_SECRET"])
	}
}

func TestSessionSandboxModeSelection(t *testing.T) {
	ctx := context.Background()
	wantNative := sandbox.DefaultMode()

	_, _, _, _, mgr := setupTestEnv(t, &fakeProvider{})

	sessDefault, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "default sandbox"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if sessDefault.Sandbox.Mode() != wantNative {
		t.Errorf("default session sandbox mode = %v, want %v", sessDefault.Sandbox.Mode(), wantNative)
	}

	sessLocal, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "local sandbox",
		Config: api.SessionConfig{Sandbox: "local"},
	})
	if err != nil {
		t.Fatalf("Create local: %v", err)
	}

	if sessLocal.Sandbox.Mode() != sandbox.ModeLocal {
		t.Errorf("explicit local request sandbox mode = %v, want %v", sessLocal.Sandbox.Mode(), sandbox.ModeLocal)
	}

	sessNative, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "native sandbox",
		Config: api.SessionConfig{Sandbox: "native"},
	})
	if err != nil {
		t.Fatalf("Create native: %v", err)
	}

	if sessNative.Sandbox.Mode() != wantNative {
		t.Errorf("native request sandbox mode = %v, want %v", sessNative.Sandbox.Mode(), wantNative)
	}

	if _, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "invalid sandbox",
		Config: api.SessionConfig{Sandbox: "docker"},
	}); err == nil {
		t.Error("Create with unknown sandbox backend should error")
	}
}

func TestSessionSandboxModeImmutableAndReported(t *testing.T) {
	ctx := context.Background()
	wantNative := sandbox.DefaultMode()

	_, _, _, _, mgr := setupTestEnv(t, &fakeProvider{})

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "reported sandbox",
		Config: api.SessionConfig{Sandbox: "local"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if sess.Sandbox.Mode() != sandbox.ModeLocal {
		t.Errorf("session sandbox mode = %v, want %v", sess.Sandbox.Mode(), sandbox.ModeLocal)
	}

	if apiSess := session.ToAPISession(sess); apiSess.SandboxMode != sandbox.ModeLocal {
		t.Errorf("api.Session.SandboxMode = %q, want %q", apiSess.SandboxMode, sandbox.ModeLocal)
	}

	other, _, err := mgr.Create(ctx, api.CreateSessionRequest{
		Title:  "reported sandbox",
		Config: api.SessionConfig{Sandbox: "native"},
	})
	if err != nil {
		t.Fatalf("Create conflicting sandbox request: %v", err)
	}

	if other.ID == sess.ID {
		t.Error("differing sandbox requests must not reuse the same session")
	}

	if other.Sandbox.Mode() != wantNative {
		t.Errorf("native request sandbox mode = %v, want %v", other.Sandbox.Mode(), wantNative)
	}

	if err := sess.Update(ctx, api.UpdateSessionRequest{
		Config: api.SessionConfig{Sandbox: "native"},
	}); !errors.Is(err, session.ErrInvalidConfig) {
		t.Errorf("Update sandbox backend error = %v, want ErrInvalidConfig", err)
	}

	if sess.Sandbox.Mode() != sandbox.ModeLocal {
		t.Errorf("session sandbox mode changed after rejected update: %v", sess.Sandbox.Mode())
	}

	if err := sess.Update(ctx, api.UpdateSessionRequest{
		Config: api.SessionConfig{Sandbox: "local"},
	}); err != nil {
		t.Errorf("idempotent local update should succeed, got %v", err)
	}

	implicit, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "implicit sandbox"})
	if err != nil {
		t.Fatalf("Create implicit: %v", err)
	}

	if err := implicit.Update(ctx, api.UpdateSessionRequest{
		Config: api.SessionConfig{Sandbox: wantNative},
	}); err != nil {
		t.Errorf("update matching the effective backend should be a no-op, got %v", err)
	}

	if err := implicit.Update(ctx, api.UpdateSessionRequest{
		Config: api.SessionConfig{Sandbox: "docker"},
	}); !errors.Is(err, session.ErrInvalidConfig) {
		t.Errorf("Update with unknown backend error = %v, want ErrInvalidConfig", err)
	}
}

func TestSubagentSandboxModePersistsAcrossRestore(t *testing.T) {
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
		Title:       "Local parent",
		Session:     api.SessionConfig{Sandbox: "local"},
		DB:          db,
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Permissions: wsPermManager(t, ws),
		Publisher:   pub,
		Logger:      log.Default(),
	})
	if err != nil {
		t.Fatalf("New parent: %v", err)
	}
	t.Cleanup(func() { _ = parent.Close() })

	out, err := parent.InvokeSubagent(ctx, api.InvokeAgentInput{
		Agent:     "explore",
		Title:     "Persisted sandbox child",
		Prompt:    "Find all interfaces",
		Workspace: "inherit",
	})
	if err != nil {
		t.Fatalf("InvokeSubagent: %v", err)
	}

	children := parent.Children()
	if len(children) != 1 || children[0].ID != out.SessionID {
		t.Fatalf("expected one registered child, got %+v", children)
	}
	child := children[0]
	t.Cleanup(func() { _ = child.Close() })

	if child.Config.Sandbox != sandbox.ModeLocal {
		t.Errorf("child persisted Sandbox = %q, want %q", child.Config.Sandbox, sandbox.ModeLocal)
	}

	restored, err := session.Open(
		ctx,
		&session.Session{ID: child.ID, Title: child.Title, Config: child.Config},
		session.Config{
			DB:          db,
			Workspace:   ws,
			Gateway:     func() gateway.Gateway { return gw },
			Permissions: wsPermManager(t, ws),
			Publisher:   pub,
			Logger:      log.Default(),
		},
	)
	if err != nil {
		t.Fatalf("Open restored child: %v", err)
	}
	t.Cleanup(func() { _ = restored.Close() })

	if restored.Sandbox.Mode() != sandbox.ModeLocal {
		t.Errorf(
			"restored child sandbox mode = %v, want %v (parent link absent on restore)",
			restored.Sandbox.Mode(),
			sandbox.ModeLocal,
		)
	}
}

func TestSessionReadOnlyPolicyEnforcement(t *testing.T) {
	ctx := context.Background()

	t.Run("plain workspace stays writable", func(t *testing.T) {
		mgr := newSandboxPolicyCoordinator(t, "", false)

		sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "plain"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		if sess.Sandbox.ReadOnly() {
			t.Error("plain workspace session sandbox should not be read-only")
		}
	})

	t.Run("restricted workspace is read-only", func(t *testing.T) {
		mgr := newSandboxPolicyCoordinator(t, "", true)

		sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "restricted"})
		if err != nil {
			t.Fatalf("Create restricted: %v", err)
		}

		if !sess.Sandbox.ReadOnly() {
			t.Error("restricted workspace session sandbox should be read-only")
		}
	})

	t.Run("workspace policies.tools.readOnly is enforced", func(t *testing.T) {
		mgr := newSandboxPolicyCoordinator(t, "  policies:\n    tools:\n      readOnly: true\n", false)

		sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "ws readonly"})
		if err != nil {
			t.Fatalf("Create ws readonly: %v", err)
		}

		if !sess.Sandbox.ReadOnly() {
			t.Error("workspace policies.tools.readOnly should make session sandbox read-only")
		}
	})

	t.Run("agent policies.tools.readOnly is enforced", func(t *testing.T) {
		mgr := newSandboxPolicyCoordinator(t, "", false)

		sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{
			Title:  "agent readonly",
			Config: api.SessionConfig{Agent: "strict-agent"},
		})
		if err != nil {
			t.Fatalf("Create agent readonly: %v", err)
		}

		if !sess.Sandbox.ReadOnly() {
			t.Error("agent policies.tools.readOnly should make session sandbox read-only")
		}
	})
}

func TestSessionReadOnlyPolicySubagentInheritance(t *testing.T) {
	ctx := context.Background()

	newChild := func(t *testing.T, mgr *testCoordinator, parent *session.Session, agent string) *session.Session {
		t.Helper()

		child, err := session.New(ctx, session.Config{
			Title:       "child " + agent,
			Parent:      parent,
			Session:     api.SessionConfig{Agent: agent, Sandbox: "local"},
			DB:          mgr.cfg.DB,
			Workspace:   mgr.cfg.Workspace,
			Gateway:     mgr.cfg.Gateway,
			Catalog:     mgr.cfg.Catalog,
			Permissions: mgr.cfg.Permissions,
			Publisher:   &testPublisher{},
			Logger:      log.Default(),
		})
		if err != nil {
			t.Fatalf("New child: %v", err)
		}
		t.Cleanup(func() { _ = child.Close() })

		return child
	}

	t.Run("child of read-only parent inherits read-only", func(t *testing.T) {
		mgr := newSandboxPolicyCoordinator(t, "", false)

		parent, _, err := mgr.Create(ctx, api.CreateSessionRequest{
			Title:  "strict parent",
			Config: api.SessionConfig{Agent: "strict-agent"},
		})
		if err != nil {
			t.Fatalf("Create parent: %v", err)
		}

		if !parent.Sandbox.ReadOnly() {
			t.Fatal("strict-agent parent sandbox must be read-only")
		}

		child := newChild(t, mgr, parent, "child-agent")
		if !child.Sandbox.ReadOnly() {
			t.Error("subagent must inherit parent read-only kernel ceiling")
		}
	})

	t.Run("child of writable parent stays writable", func(t *testing.T) {
		mgr := newSandboxPolicyCoordinator(t, "", false)

		parent, _, err := mgr.Create(ctx, api.CreateSessionRequest{
			Title:  "plain parent",
			Config: api.SessionConfig{Agent: "plain-agent"},
		})
		if err != nil {
			t.Fatalf("Create parent: %v", err)
		}

		if parent.Sandbox.ReadOnly() {
			t.Fatal("plain-agent parent sandbox must be writable")
		}

		child := newChild(t, mgr, parent, "child-agent")
		if child.Sandbox.ReadOnly() {
			t.Error("subagent of writable parent must stay writable")
		}
	})
}

func TestInitSessionDefaultsWorkDirToCWD(t *testing.T) {
	ctx := context.Background()
	db, _, gw, pub, _ := setupTestEnv(t, nil)

	rootDir := t.TempDir()

	subDir := filepath.Join(rootDir, "packages", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(rootDir, "WORKSPACE.md"),
		[]byte(
			"---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: mono\nspec:\n"+
				"  projects: [\".\", \"packages/sub\"]\n---\n",
		),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("sub"), 0o644); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(ctx, subDir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	permMgr, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}

	sess, err := session.New(ctx, session.Config{
		DB:          db,
		Workspace:   ws,
		Gateway:     func() gateway.Gateway { return gw },
		Publisher:   pub,
		Logger:      log.Default(),
		Permissions: permMgr,
	})
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if sess.WorkDir != ws.CWD() {
		t.Errorf("sess.WorkDir = %q, want ws.CWD() = %q (ws.RootDir() = %q)", sess.WorkDir, ws.CWD(), ws.RootDir())
	}
}
