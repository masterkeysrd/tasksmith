package session_test

import (
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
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
