package session

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
)

func TestSessionForkRejectsRunningSession(t *testing.T) {
	ctx := context.Background()
	blocked := make(chan struct{})
	release := make(chan struct{})
	mgr := stateCoordinator(t)

	mgr.cfg.Harness = streamHarness{run: func(context.Context) error { close(blocked); <-release; return nil }}
	defer func() { _ = mgr.Close() }()
	defer close(release)

	source, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Busy"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := source.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-blocked

	if _, err := source.Fork(ctx, ""); !errors.Is(err, ErrSessionRunning) {
		t.Fatalf("Fork while running = %v, want ErrSessionRunning", err)
	}
}

func TestSessionForkRejectsWaitingSession(t *testing.T) {
	ctx := context.Background()

	mgr := stateCoordinator(t)
	defer func() { _ = mgr.Close() }()

	source, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Waiting"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	for _, status := range []api.SessionStatus{
		api.StatusWaitingPermission,
		api.StatusWaitingQuestion,
		api.StatusWaitingPlanReview,
	} {
		source.Lock()
		source.Status = status
		source.Unlock()

		if _, err := source.Fork(ctx, ""); !errors.Is(err, ErrSessionRunning) {
			t.Fatalf("Fork in status %s = %v, want ErrSessionRunning", status, err)
		}
	}
}

func TestForkConfigCopiesTitleAndPermissions(t *testing.T) {
	mgr := stateCoordinator(t)

	s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{Title: "Source"})
	if err != nil {
		t.Fatal(err)
	}
	s.Lock()
	defer s.Unlock()
	s.Permissions.Allow = []string{"bash:git status"}

	cfg := s.forkConfigLocked("  Exploration branch  ")
	if cfg.Title != "Exploration branch" || !slices.Equal(cfg.InitialPermissions.Allow, s.Permissions.Allow) {
		t.Fatalf("fork title %q or grants %v", cfg.Title, cfg.InitialPermissions)
	}

	cfg.InitialPermissions.Allow[0] = "changed"
	if s.Permissions.Allow[0] != "bash:git status" {
		t.Fatal("fork mutated source grant")
	}

	if got := s.forkConfigLocked("").Title; got != "Source (fork)" {
		t.Fatalf("default title = %q", got)
	}
}
