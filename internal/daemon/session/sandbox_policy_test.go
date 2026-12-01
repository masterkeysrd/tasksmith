package session

import (
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandboxcfg"
)

func TestSandboxNetworkPolicy(t *testing.T) {
	var eff sandboxcfg.Effective
	eff.Network.Mode = api.SandboxNetworkAllowlist
	eff.Network.AllowedDomains = []string{"allowed.example"}
	eff.Network.DeniedDomains = []string{"blocked.example"}

	p := sandboxNetworkPolicy(&eff)
	if !p.AllowLoopback || !p.Allowlist || !slices.Equal(p.AllowedHosts, eff.Network.AllowedDomains) ||
		!slices.Equal(p.BlockedHosts, eff.Network.DeniedDomains) {
		t.Fatalf("allowlist policy = %+v", p)
	}

	eff.Network.Mode = api.SandboxNetworkDisabled
	if p := sandboxNetworkPolicy(&eff); !p.Disabled || p.Allowlist {
		t.Fatalf("disabled policy = %+v", p)
	}
}
