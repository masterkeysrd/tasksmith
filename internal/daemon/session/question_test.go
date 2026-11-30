package session

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/harness"
	"github.com/masterkeysrd/tasksmith/internal/daemon/timeline"
	"github.com/masterkeysrd/warp"
)

func TestQuestionSessionPermissionThenAnswer(t *testing.T) {
	ctx := context.Background()
	step := 0
	provider := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						BaseChunk: message.BaseChunk{ID: uuid.NewString()},
						Model:     req.Model,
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
					BaseChunk: message.BaseChunk{ID: uuid.NewString()},
					Model:     req.Model,
					Content:   []message.Block{&message.TextBlock{Text: "finished"}},
					Done:      true,
				},
			}, nil
		},
	}
	_, _, _, _, mgr := setupTestEnv(t, provider)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Question approval"})
	if err != nil {
		t.Fatal(err)
	}
	sess.PermManager.SetPolicies(&warp.Policies{Tools: &warp.ToolPolicies{Ask: []string{"ask_question"}}})

	if err := sess.Send(ctx, api.SendRequest{Content: "start"}); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	if sess.Status != api.StatusWaitingPermission || len(sess.PendingPermissions) != 1 ||
		len(sess.PendingQuestions) != 0 {
		t.Fatalf("expected permission first: %+v", sess.State)
	}

	if err := sess.Send(
		ctx,
		api.SendRequest{
			Decision: &api.PermissionDecision{RequestID: sess.PendingPermissions[0].ID, Kind: api.DecisionAllowOnce},
		},
	); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	if sess.Status != api.StatusWaitingQuestion || len(sess.PendingQuestions) != 1 ||
		len(sess.PendingPermissions) != 0 {
		t.Fatalf("expected question after approval: %+v", sess.State)
	}

	if err := sess.Send(
		ctx,
		api.SendRequest{
			Question: &api.QuestionResponse{
				RequestID: sess.PendingQuestions[0].ID,
				Answers:   []api.QuestionAnswer{{Question: "Why?", Text: "Because"}},
			},
		},
	); err != nil {
		t.Fatal(err)
	}

	if err := sess.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	if sess.Status != api.StatusIdle || step != 2 {
		t.Fatalf("expected completed session: status=%s model calls=%d", sess.Status, step)
	}
}

func TestQuestionSessionResume(t *testing.T) {
	ctx := context.Background()
	step := 0
	provider := &fakeProvider{
		chunkHandler: func(_ context.Context, req *llm.Request) ([]message.AssistantChunk, error) {
			step++
			if step == 1 {
				return []message.AssistantChunk{
					{
						BaseChunk: message.BaseChunk{ID: uuid.NewString()},
						Model:     req.Model,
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
					BaseChunk: message.BaseChunk{ID: uuid.NewString()},
					Model:     req.Model,
					Content:   []message.Block{&message.TextBlock{Text: "finished"}},
					Done:      true,
				},
			}, nil
		},
	}
	_, _, _, pub, mgr := setupTwoModelEnv(t, provider)

	sess, _, err := mgr.Create(ctx, api.CreateSessionRequest{Title: "Questions"})
	if err != nil {
		t.Fatal(err)
	}

	const override = "fake/fast-model"
	if err := sess.startTurn(
		harness.Input{Message: message.NewUserText("start"), ModelOverride: override},
	); err != nil {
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
