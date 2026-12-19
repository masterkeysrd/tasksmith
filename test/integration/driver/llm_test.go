package driver_test

import (
	"context"
	"errors"
	"testing"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/test/integration/driver"
)

func TestScriptedTurns(t *testing.T) {
	fake := &driver.FakeLLM{}
	wantErr := errors.New("next turn failed")
	fake.NextTurn().CallTool("view", map[string]any{"path": "README.md"})
	fake.NextTurn().CallTool("view", nil)
	fake.NextTurn().Fail(wantErr)

	req := &llm.Request{Model: "fake/test"}
	for _, id := range []string{"1", "2"} {
		stream, err := fake.Stream(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		count := 0

		for chunk, err := range stream {
			if err != nil {
				t.Fatal(err)
			}

			call := chunk.Content[0].(*message.ToolCall)
			if call.ID != id || call.Name != "view" {
				t.Fatalf("call = %+v, want view with ID %s", call, id)
			}
			count++
		}

		if count != 1 {
			t.Fatalf("got %d chunks, want one", count)
		}
	}

	if _, err := fake.Stream(t.Context(), req); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}

	history := fake.History()
	if len(history) != 3 {
		t.Fatalf("got %d recorded turns, want three", len(history))
	}

	history[0] = "changed"
	if fake.History()[0] == history[0] {
		t.Fatal("history is not a snapshot")
	}
}

func TestDecisionEvaluation(t *testing.T) {
	fake := &driver.FakeLLM{
		DecisionHandler: func(_ context.Context, req *decision.Request) (*decision.Response, error) {
			return &decision.Response{
				Model: req.Model,
				Answers: map[string]decision.Answer{
					"safe": decision.PredicateAnswer{AnswerMeta: decision.AnswerMeta{Name: "safe"}, Probability: 1},
				},
			}, nil
		},
	}

	model, err := fake.Decision(t.Context(), models.Model{ID: "fake/reviewer"}, llm.ModelConfig{})
	if err != nil || model == nil {
		t.Fatalf("decision model: %v", err)
	}

	resp, err := model.Evaluate(t.Context(), decision.Text("review"), decision.Predicate("safe", "Is this safe?"))
	if err != nil {
		t.Fatal(err)
	}

	if got, ok := resp.Predicate("safe"); !ok || got.Probability != 1 {
		t.Fatalf("evaluation: %+v, %v", resp, err)
	}
}
