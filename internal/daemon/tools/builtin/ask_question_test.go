package builtin_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/tasksmith/internal/daemon/tools/builtin"
)

func TestAskQuestionValidation(t *testing.T) {
	_, container, _, _, _ := setupBuiltinEnv(t, false)
	prepare := func(questions []any) error {
		_, err := container.Prepare(t.Context(), &message.ToolCall{
			Name: builtin.ToolAskQuestion,
			Args: map[string]any{"questions": questions},
		})

		return err
	}

	option := func(id string) map[string]any {
		return map[string]any{"id": id, "label": strings.ToUpper(id)}
	}
	options := []any{option("a"), option("b")}
	valid := map[string]any{
		"type":        "single",
		"question":    "Choose?",
		"description": "Choose an option.",
		"options":     options,
	}

	for _, kind := range []string{"single", "multi", "text", "confirm"} {
		q := maps.Clone(valid)
		q["type"] = kind

		if kind == "text" || kind == "confirm" {
			delete(q, "options")
		}

		if err := prepare([]any{q}); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}

	headroomOption := option("a")
	headroomOption["description"] = strings.Repeat("é", 120)

	if err := prepare([]any{map[string]any{
		"type":        "single",
		"question":    "Choose?",
		"description": strings.Repeat("é", 350),
		"options":     []any{headroomOption, option("b")},
	}}); err != nil {
		t.Errorf("expected headroom lengths to pass, got %v", err)
	}

	choice := func(kind string, options []any) map[string]any {
		q := maps.Clone(valid)
		q["type"] = kind
		q["options"] = options

		return q
	}
	longOption := option("a")
	longOption["description"] = strings.Repeat("é", 151)
	duplicate := option("b")
	duplicate["id"] = "a"

	cases := map[string][]any{
		"empty":               {},
		"too many":            {valid, valid, valid, valid, valid, valid},
		"missing description": {map[string]any{"type": "text", "question": "Why?"}},
		"blank description": {map[string]any{
			"type":        "text",
			"question":    "Why?",
			"description": "   ",
		}},
		"blank question": {map[string]any{
			"type":        "text",
			"question":    "   ",
			"description": "Details",
		}},
		"long description": {map[string]any{
			"type":        "text",
			"question":    "Why?",
			"description": strings.Repeat("é", 401),
		}},
		"too few options": {choice("single", options[:1])},
		"too many options": {
			choice("multi", []any{option("a"), option("b"), option("c"), option("d"), option("e"), option("f")}),
		},
		"duplicate":       {choice("single", []any{option("a"), duplicate})},
		"long option":     {choice("single", []any{longOption, option("b")})},
		"confirm options": {choice("confirm", options)},
		"invalid type":    {map[string]any{"type": "other", "question": "Why?", "description": "Details"}},
	}

	for name, questions := range cases {
		t.Run(name, func(t *testing.T) {
			err := prepare(questions)
			if err == nil {
				t.Fatal("expected validation error")
			}

			switch name {
			case "long description":
				if !strings.Contains(err.Error(), "got 401") {
					t.Fatalf("expected rune count in error, got %v", err)
				}
			case "long option":
				if !strings.Contains(err.Error(), "got 151") {
					t.Fatalf("expected rune count in error, got %v", err)
				}
			}
		})
	}
}
