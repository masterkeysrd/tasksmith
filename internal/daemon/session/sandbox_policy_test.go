package session_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
)

type discardPublisher struct{}

func (discardPublisher) Publish(string, broker.Event) {}
func (discardPublisher) DeleteTopic(string)           {}

type recordingSandbox struct {
	sandbox.Sandbox
	policy sandbox.NetworkPolicy
}

func (s *recordingSandbox) SetNetworkPolicy(p sandbox.NetworkPolicy) error {
	s.policy = p
	return s.Sandbox.SetNetworkPolicy(p)
}

type policySettings struct {
	sandboxcfg.Manager
	eff sandboxcfg.Effective
}

func (s *policySettings) EffectiveFor(string) (sandboxcfg.Effective, error) { return s.eff, nil }

func TestSandboxNetworkPolicy(t *testing.T) {
	cfg := sessionConfig(t)

	sb := &recordingSandbox{Sandbox: cfg.Sandbox}
	settings := &policySettings{}
	settings.eff.Network.Mode = api.SandboxNetworkAllowlist
	settings.eff.Network.AllowedDomains = []string{"allowed.example"}
	settings.eff.Network.DeniedDomains = []string{"blocked.example"}
	cfg.Sandbox = sb
	cfg.SandboxSettings = settings

	s, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.Refresh(t.Context())

	p := sb.policy
	if !p.AllowLoopback || !p.Allowlist || !slices.Equal(p.AllowedHosts, settings.eff.Network.AllowedDomains) ||
		!slices.Equal(p.BlockedHosts, settings.eff.Network.DeniedDomains) {
		t.Fatalf("allowlist policy = %+v", p)
	}

	settings.eff.Network.Mode = api.SandboxNetworkDisabled
	s.Refresh(t.Context())

	if p := sb.policy; !p.Disabled || p.Allowlist {
		t.Fatalf("disabled policy = %+v", p)
	}
}

func TestSandboxFilesystemPolicyReopenWriteUnder(t *testing.T) {
	testutils.SetupXDG(t, "tasksmith-session-policy-test")

	dataDir, err := xdg.Home(xdg.VarTypeData)
	if err != nil {
		t.Fatal(err)
	}

	wsDataDir := filepath.Join(dataDir, "workspaces", "deadbeef12345678")
	worktreeDir := filepath.Join(wsDataDir, "trees", "child1")
	normalRepo := t.TempDir()

	for _, dir := range []string{worktreeDir, normalRepo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	capturePolicy := func(workDir string, settings sandboxcfg.Manager) sandbox.FilesystemPolicy {
		t.Helper()

		cfg := sessionConfig(t)
		cfg.WorkDir = workDir
		cfg.Sandbox = nil
		cfg.SandboxSettings = settings

		var got sandbox.FilesystemPolicy

		cfg.SandboxFactory = func(sc sandbox.Config) (sandbox.Sandbox, error) {
			got = sc.Filesystem

			return stateSandbox{}, nil
		}

		s, err := session.New(t.Context(), cfg)
		if err != nil {
			t.Fatalf("session.New(%s): %v", workDir, err)
		}
		t.Cleanup(func() { _ = s.Close() })

		return got
	}

	t.Run("managed worktree authorizes dataDir and survives overlay", func(t *testing.T) {
		settings := &policySettings{}
		settings.eff.DeniedWritePaths = []string{filepath.Join(worktreeDir, "vendor")}

		got := capturePolicy(worktreeDir, settings)
		if !slices.Equal(got.ReopenWriteUnder, []string{filepath.Clean(dataDir)}) {
			t.Fatalf("ReopenWriteUnder = %v, want [%s]", got.ReopenWriteUnder, filepath.Clean(dataDir))
		}
	})

	t.Run("workspace data dir directly leaves ReopenWriteUnder empty", func(t *testing.T) {
		got := capturePolicy(wsDataDir, nil)
		if len(got.ReopenWriteUnder) != 0 {
			t.Fatalf("wsDataDir ReopenWriteUnder = %v, want empty", got.ReopenWriteUnder)
		}
	})

	t.Run("normal repo leaves ReopenWriteUnder empty", func(t *testing.T) {
		got := capturePolicy(normalRepo, nil)
		if len(got.ReopenWriteUnder) != 0 {
			t.Fatalf("normalRepo ReopenWriteUnder = %v, want empty", got.ReopenWriteUnder)
		}
	})
}
