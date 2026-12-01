package session_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/uuid"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestQuestionSessionResume(t *testing.T) {
	ctx := context.Background()
	step := 0
	provider := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						ID:    uuid.NewString(),
						Model: req.Model,
						Content: []message.Block{
							&message.ToolCall{
								ID:   "ask",
								Name: "ask_question",
								Args: map[string]any{
									"questions": []any{
										map[string]any{
											"type":        "text",
											"question":    "Why?",
											"description": "Give a reason.",
										},
									},
								},
							},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:      uuid.NewString(),
					Model:   req.Model,
					Content: []message.Block{&message.TextBlock{Text: "finished"}},
					Done:    true,
				},
			}, nil
		},
	}
	_, ws, _, pub, mgr := setupTwoModelEnv(t, provider)
	installCommand(t, ws, "turn-override", "models: [fast-model]")

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Questions"})
	if err != nil {
		t.Fatal(err)
	}

	const override = "fake/fast-model"

	if err := sess.Send(ctx, api.SendRequest{Content: "/turn-override start"}); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	if sess.Status != api.StatusWaitingQuestion || len(sess.PendingQuestions) != 1 {
		t.Fatalf("unexpected state: %+v", sess.State)
	}
	var requested bool

	for _, event := range pub.recorded() {
		if _, ok := event.(api.QuestionRequestedEvent); ok {
			requested = true
		}
	}

	if !requested {
		t.Fatal("missing question event")
	}

	req := sess.PendingQuestions[0]
	if err := sess.Send(
		ctx,
		api.SendRequest{
			Question: &api.QuestionResponse{
				RequestID: req.ID,
				Answers:   []api.QuestionAnswer{{Question: "Why?", Text: "Because"}},
			},
		},
	); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	for _, turn := range provider.recordedTurns() {
		if turn.model != override {
			t.Fatalf("interrupted turn resumed with model %q", turn.model)
		}
	}

	allEntries, err := sess.Timeline.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var entries []timeline.Entry

	for _, e := range allEntries {
		if e.Kind == api.TimelineKindQuestion {
			entries = append(entries, e)
		}
	}

	if len(entries) != 1 || entries[0].Question.Response.Answers[0].Text != "Because" {
		t.Fatalf("question records: %+v", entries)
	}

	if step != 2 {
		t.Fatalf("expected resumed model, got %d turns", step)
	}
}

func TestTurnOverrideIsolatedFromSessionUpdatesAndQueue(t *testing.T) {
	const base = "fake/fake-default-model"
	const fast = "fake/fast-model"

	for _, update := range []bool{false, true} {
		t.Run(fmt.Sprintf("update=%t", update), func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once

			prov := &fakeProvider{
				handler: func(ctx context.Context, _ *llm.Request) ([]string, string, error) {
					once.Do(func() {
						close(entered)

						select {
						case <-release:
						case <-ctx.Done():
						}
					})

					return []string{"done"}, uuid.NewString(), nil
				},
			}

			_, ws, _, _, mgr := setupTwoModelEnv(t, prov)

			installCommand(t, ws, "turn-override", "models: [fast-model]")
			defer closeTestResource(t, mgr)

			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()

			s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{
				Title: "override",
				Config: api.SessionConfig{
					Agent: "main",
					Model: base,
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			if err := s.Send(t.Context(), api.SendRequest{Content: "/turn-override first"}); err != nil {
				t.Fatal(err)
			}

			<-entered

			if got := s.Clone().Config.Model; got != base {
				t.Fatalf("override changed session model to %q", got)
			}

			want := base
			if update {
				want = fast

				req := api.UpdateSessionRequest{
					Config: api.SessionConfig{Model: want},
					Force:  true,
				}
				if err := s.Update(t.Context(), req); err != nil {
					t.Fatal(err)
				}
			}

			if err := s.Send(t.Context(), api.SendRequest{Content: "queued"}); err != nil {
				t.Fatal(err)
			}

			unblock()

			if err := s.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}

			turns := prov.recordedTurns()
			if len(turns) != 2 || turns[0].model != fast || turns[1].model != want || s.Clone().Config.Model != want {
				t.Fatalf("turns=%+v session=%q", turns, s.Clone().Config.Model)
			}
		})
	}
}

func TestAbandonedInterruptedOverrideRestoresBaseModel(t *testing.T) {
	const base = "fake/fake-default-model"
	const fast = "fake/fast-model"

	var call atomic.Int32
	prov := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			if call.Add(1) == 1 {
				return []message.AssistantChunk{
					{
						ID:    "turn-1",
						Model: req.Model,
						Content: []message.Block{
							&message.ToolCall{
								ID:   "ask-1",
								Name: "ask_question",
								Args: map[string]any{
									"questions": []any{
										map[string]any{
											"type":        "text",
											"question":    "Proceed?",
											"description": "Confirm action.",
										},
									},
								},
							},
						},
						Done: true,
					},
				}, nil
			}

			return []message.AssistantChunk{
				{
					ID:    uuid.NewString(),
					Model: req.Model,
					Content: []message.Block{
						&message.TextBlock{Text: "done"},
					},
					Done: true,
				},
			}, nil
		},
	}

	_, ws, _, _, mgr := setupTwoModelEnv(t, prov)

	installCommand(t, ws, "turn-override", "models: [fast-model]")
	defer closeTestResource(t, mgr)

	s, _, err := mgr.Create(t.Context(), api.CreateSessionRequest{
		Title: "abandoned-override",
		Config: api.SessionConfig{
			Agent: "main",
			Model: base,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	err = s.Send(t.Context(), api.SendRequest{Content: "/turn-override start"})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}

	if s.Status != api.StatusWaitingQuestion {
		t.Fatalf("status = %s, want %s", s.Status, api.StatusWaitingQuestion)
	}

	// Abandon the pending question with a fresh user message.
	if err := s.Send(t.Context(), api.SendRequest{Content: "fresh message"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Follow up with one more normal turn to verify the base model remains restored.
	if err := s.Send(t.Context(), api.SendRequest{Content: "follow up"}); err != nil {
		t.Fatal(err)
	}

	if err := s.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}

	turns := prov.recordedTurns()
	if len(turns) != 3 {
		t.Fatalf("turns = %+v, want 3 calls", turns)
	}

	if turns[0].model != fast || turns[1].model != base || turns[2].model != base {
		t.Fatalf("models = [%s, %s, %s], want [%s, %s, %s]",
			turns[0].model, turns[1].model, turns[2].model, fast, base, base)
	}
}

func installCommand(t *testing.T, ws *workspace.Workspace, name, spec string) {
	t.Helper()

	dir := filepath.Join(ws.RootDir(), ".agents", "commands")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}

	content := "---\napiVersion: warp/v1alpha1\nkind: Command\nmetadata:\n  name: " + name +
		"\nspec:\n  " + spec + "\n---\n{{.RawArguments}}\n"
	if err := os.WriteFile(filepath.Join(dir, name+".command.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	if err := ws.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
}
