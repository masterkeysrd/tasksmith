package providers

import (
	"testing"

	loomcopilot "github.com/masterkeysrd/loom/providers/copilot"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
)

func TestCopilotToolOutputDefaults(t *testing.T) {
	var cfg loomcopilot.Config

	for _, option := range copilotOptions(auth.VendorCLI{WorkDir: "workspace"}) {
		option(&cfg)
	}

	if cfg.SkipLargeOutputProcessing == nil || !*cfg.SkipLargeOutputProcessing {
		t.Fatal("Copilot must not spill large tool results into temporary files")
	}

	if cfg.WorkingDir != "workspace" || cfg.EnableHostHooks == nil || *cfg.EnableHostHooks {
		t.Fatal("expected workspace isolation with host hooks disabled")
	}
}
