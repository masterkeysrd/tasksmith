package session

import (
	"errors"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
)

func TestWaitingStatusProtectsResponseHandoff(t *testing.T) {
	mgr := stateCoordinator(t)

	s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{Title: "waiting"})
	if err != nil {
		t.Fatal(err)
	}

	for _, status := range []api.SessionStatus{
		api.StatusWaitingPermission,
		api.StatusWaitingQuestion,
		api.StatusWaitingPlanReview,
	} {
		s.Status = status
		if err := s.startTurn(harness.Input{Compact: &api.CompactRequest{}}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("status %s: compact error %v", status, err)
		}

		if err := s.startTurn(harness.Input{}); err != nil || s.Running || s.Status != status {
			t.Fatalf("status %s: empty turn error %v, state %+v", status, err, s.State)
		}
	}
}
