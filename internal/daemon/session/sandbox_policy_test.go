package session_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/sqlite"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/broker"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

type discardPublisher struct{}

func (discardPublisher) Publish(string, broker.Event) {}
func (discardPublisher) DeleteTopic(string)           {}

func sessionConfig(t *testing.T) session.Config {
	t.Helper()
	testutils.SetupXDG(t, "session-test")

	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ws, err := workspace.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	perms, err := permissions.New(permissions.Config{Workspace: ws})
	if err != nil {
		t.Fatal(err)
	}

	return session.Config{
		Title:       "Test session",
		DB:          db,
		Workspace:   ws,
		WorkDir:     ws.RootDir(),
		Permissions: perms,
		Gateway:     func() session.Gateway { return nil },
		Logger:      log.Default(),
		Publisher:   discardPublisher{},
		Session:     api.SessionConfig{Sandbox: api.SandboxLocal},
		Harness:     struct{ harness.Harness }{},
	}
}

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

	backend, err := sandbox.New(sandbox.Config{ID: "policy", WorkDir: cfg.WorkDir, Mode: sandbox.ModeLocal})
	if err != nil {
		t.Fatal(err)
	}

	sb := &recordingSandbox{Sandbox: backend}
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
