package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestUsageWhileRenamingSession(t *testing.T) {
	testutils.SetupXDG(t, "usage-rename")

	d, err := daemon.New(daemon.Config{
		SocketPath:            "brain.sock",
		LockPath:              "brain.lock",
		GatewayPool:           gateway.NewPool(),
		Logger:                log.Default(),
		DisableMCPAutoConnect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(t.Context()) }()

	dir := t.TempDir()
	if err := workspace.TrustFolder(dir, api.TrustScopeFolder); err != nil {
		t.Fatal(err)
	}

	manifest := "---\napiVersion: warp/v1alpha1\nkind: Workspace\nmetadata:\n  name: test\nspec:\n" +
		"  defaultProvider: fake\n  defaultModels:\n    completion: fake-default-model\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "WORKSPACE.md"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	s, _, err := d.CreateSession(t.Context(), dir, api.CreateSessionRequest{Title: "initial"})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)

	go func() {
		for i := range 30 {
			req := api.UpdateSessionRequest{Title: fmt.Sprint(i)}
			if _, err := d.UpdateSession(t.Context(), dir, s.ID, req); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()

	for range 30 {
		if _, err := d.Usage(t.Context(), dir, api.UsageRequest{}); err != nil {
			t.Fatal(err)
		}
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
