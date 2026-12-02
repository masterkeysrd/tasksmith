package session_test

import (
	"context"
	"errors"
	"iter"
	"slices"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/session"
)

type scriptedHarness struct {
	harness.Harness
	stream func(context.Context, harness.Input) iter.Seq2[any, error]
}

func (h scriptedHarness) Stream(ctx context.Context, in harness.Input) iter.Seq2[any, error] {
	return h.stream(ctx, in)
}

func (scriptedHarness) LoadState(context.Context) (harness.State, error) { return harness.State{}, nil }

func openSession(t *testing.T, cfg session.Config) *session.Session {
	t.Helper()

	s, err := session.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	return s
}

func TestSessionForkRejectsRunningSession(t *testing.T) {
	cfg := sessionConfig(t)
	started := make(chan struct{})
	cfg.Harness = scriptedHarness{stream: func(ctx context.Context, _ harness.Input) iter.Seq2[any, error] {
		return func(yield func(any, error) bool) {
			close(started)
			<-ctx.Done()
			yield(nil, ctx.Err())
		}
	}}
	s := openSession(t, cfg)

	if err := s.Send(t.Context(), api.SendRequest{Content: "start"}); err != nil {
		t.Fatal(err)
	}
	<-started

	if _, err := s.Fork(t.Context(), ""); !errors.Is(err, session.ErrSessionRunning) {
		t.Fatalf("Fork while running = %v", err)
	}
}

func TestSessionForkRejectsWaitingSession(t *testing.T) {
	for status, event := range map[api.SessionStatus]harness.Interrupted{
		api.StatusWaitingPermission: {Permissions: []api.PermissionRequest{{ID: "permission"}}},
		api.StatusWaitingQuestion:   {Questions: []api.QuestionRequest{{ID: "question"}}},
		api.StatusWaitingPlanReview: {PlanReviews: []api.PlanReviewRequest{{ID: "plan"}}},
	} {
		t.Run(string(status), func(t *testing.T) {
			cfg := sessionConfig(t)
			cfg.Harness = scriptedHarness{stream: func(context.Context, harness.Input) iter.Seq2[any, error] {
				return func(yield func(any, error) bool) { yield(event, nil) }
			}}
			s := openSession(t, cfg)

			if err := s.Send(t.Context(), api.SendRequest{Content: "start"}); err != nil {
				t.Fatal(err)
			}

			if err := s.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}

			if got := s.Clone().Status; got != status {
				t.Fatalf("status = %s, want %s", got, status)
			}

			if _, err := s.Fork(t.Context(), ""); !errors.Is(err, session.ErrSessionRunning) {
				t.Fatalf("Fork while waiting = %v", err)
			}
		})
	}
}

func TestForkCopiesTitleAndPermissions(t *testing.T) {
	cfg := sessionConfig(t)
	cfg.DB = childSessionDB(t)
	cfg.WorkDir = t.TempDir()
	cfg.Timeline = nil
	cfg.Title = "Source"
	cfg.InitialPermissions.Allow = []string{"bash:git status"}
	s := openSession(t, cfg)

	for title, want := range map[string]string{"  Exploration branch  ": "Exploration branch", "": "Source (fork)"} {
		child, err := s.Fork(t.Context(), title)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = child.Close() })

		if child.Title != want || !slices.Equal(child.Permissions.Allow, cfg.InitialPermissions.Allow) {
			t.Fatalf("fork title %q or grants %v", child.Title, child.Permissions.Allow)
		}

		if err := child.PermManager.Clear(); err != nil {
			t.Fatal(err)
		}

		if len(child.Permissions.Allow) != 0 {
			t.Fatalf("cleared fork grants = %v", child.Permissions.Allow)
		}

		if !slices.Equal(s.Permissions.Allow, []string{"bash:git status"}) {
			t.Fatalf("fork changed source grants: %v", s.Permissions.Allow)
		}
	}
}
