package components

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestToolCardAutoApprovedSucceeded(t *testing.T) {
	st := testStore(t)

	tool := state.ToolPart{
		ID:     "tc-1",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tc-1",
			Name: "bash",
			Args: map[string]any{
				"description": "Clean build dir",
				"command":     "rm -rf build",
			},
		},
		Response: &api.Message{
			ID:                "m-1",
			Role:              api.RoleTool,
			ToolCallID:        "tc-1",
			Name:              "bash",
			StructuredContent: []byte(`{"exit_code":0,"duration_ms":35,"status":"completed"}`),
			PermissionReview: &api.PermissionReview{
				RequestID:     "req-1",
				Source:        "decision_model",
				Verdict:       "approve_once",
				Model:         "typesafe/jev-latest",
				DecisionScope: "system",
				RubricDigest:  "deadbeef",
				Probability:   0.96,
				Threshold:     0.85,
				LatencyMs:     42,
			},
		},
	}

	out := testutils.Render(t, controller.Provider(st, MessageTool(MessageToolProps{Tool: tool})), 120, 24)
	for _, want := range []string{
		"●",
		"Ran",
		"Clean build dir",
		"[Auto-approved]",
		"  ⎿  ",
		"rm -rf build",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in rendered auto-approved card:\n%s", want, out)
		}
	}

	if strings.Contains(out, "Reviewer:") || strings.Contains(out, "  ├  ") {
		t.Fatalf("succeeded bash card must render single ⎿ subline without Reviewer row:\n%s", out)
	}
}

func TestBashCardTruncatesLongCommand(t *testing.T) {
	st := testStore(t)

	command := "cat <<'EOF'\nfirst line\n" + strings.Repeat("payload ", 80) + "\nTAILMARKER\nEOF"
	tool := state.ToolPart{
		ID:     "tc-long",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "tc-long",
			Name: "bash",
			Args: map[string]any{"description": "Write script", "command": command},
		},
	}

	out := testutils.Render(t, controller.Provider(st, MessageTool(MessageToolProps{Tool: tool})), 120, 24)

	if !strings.Contains(out, "first line") || !strings.Contains(out, "…") {
		t.Fatalf("expected a truncated command preview, got:\n%s", out)
	}

	if strings.Contains(out, "TAILMARKER") {
		t.Fatalf("expected the command tail to be hidden, got:\n%s", out)
	}
}

func TestToolCardAutoApprovedFailedKeepsExitStatusBadgeAndTreeConnectors(t *testing.T) {
	st := testStore(t)

	tool := state.ToolPart{
		ID:     "tc-2",
		Status: state.ToolFailed,
		Call: &api.ToolCall{
			ID:   "tc-2",
			Name: "bash",
			Args: map[string]any{
				"description": "Build binary",
				"command":     "go build ./...",
			},
		},
		Response: &api.Message{
			ID:                "m-2",
			Role:              api.RoleTool,
			ToolCallID:        "tc-2",
			Name:              "bash",
			IsError:           true,
			Content:           []api.Block{{Type: api.BlockText, Text: "cmd/main.go:12: undefined: run"}},
			StructuredContent: []byte(`{"exit_code":1,"duration_ms":1200,"status":"failed"}`),
			PermissionReview: &api.PermissionReview{
				RequestID:     "req-2",
				Source:        "decision_model",
				Verdict:       "approve_once",
				Model:         "openai/gpt-5-mini",
				DecisionScope: "workspace",
				RubricDigest:  "abcd1234",
				Probability:   0.97,
				Threshold:     0.85,
				LatencyMs:     65,
			},
		},
	}

	out := testutils.Render(t, controller.Provider(st, MessageTool(MessageToolProps{Tool: tool})), 120, 24)
	for _, want := range []string{
		"● Ran Build binary (exit 1, 1.2s) [Auto-approved]",
		"  ├  ",
		"go build ./...",
		"  ⎿  ✗ cmd/main.go:12: undefined: run",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in failed auto-approved card:\n%s", want, out)
		}
	}

	if strings.Contains(out, "Reviewer:") {
		t.Fatalf("failed card must not render separate Reviewer subline:\n%s", out)
	}
}

func TestToolCardHumanApprovedAndLegacyOmitBadge(t *testing.T) {
	st := testStore(t)

	humanApproved := state.ToolPart{
		ID:     "tc-3",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tc-3",
			Name: "write",
			Args: map[string]any{"path": "/tmp/outside.txt"},
		},
		Response: &api.Message{
			ID:         "m-3",
			Role:       api.RoleTool,
			ToolCallID: "tc-3",
			Name:       "write",
		},
	}

	outHuman := testutils.Render(
		t,
		controller.Provider(st, MessageTool(MessageToolProps{Tool: humanApproved})),
		100,
		24,
	)
	if strings.Contains(outHuman, "[Auto-approved]") || strings.Contains(outHuman, "Reviewer:") {
		t.Fatalf("human-approved card must not show auto-approved badge:\n%s", outHuman)
	}

	legacyInFlight := state.ToolPart{
		ID:     "tc-4",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "tc-4",
			Name: "write",
			Args: map[string]any{"path": "foo.txt"},
		},
	}

	outLegacy := testutils.Render(
		t,
		controller.Provider(st, MessageTool(MessageToolProps{Tool: legacyInFlight})),
		100,
		24,
	)
	if strings.Contains(outLegacy, "[Auto-approved]") || strings.Contains(outLegacy, "Reviewer:") {
		t.Fatalf("in-flight/legacy card without response must not show auto-approved badge:\n%s", outLegacy)
	}
}

func TestToolCardAutoApprovedFileToolSingleLine(t *testing.T) {
	st := testStore(t)

	tool := state.ToolPart{
		ID:     "tc-5",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tc-5",
			Name: "remove",
			Args: map[string]any{"path": "stale.txt"},
		},
		Response: &api.Message{
			ID:         "m-5",
			Role:       api.RoleTool,
			ToolCallID: "tc-5",
			Name:       "remove",
			PermissionReview: &api.PermissionReview{
				RequestID:     "req-5",
				Source:        "decision_model",
				Verdict:       "approve_once",
				Model:         "typesafe/jev-latest",
				DecisionScope: "system",
				RubricDigest:  "cafebabe",
				Probability:   0.96,
				Threshold:     0.85,
				LatencyMs:     30,
			},
		},
	}

	out := strings.TrimRight(
		testutils.Render(t, controller.Provider(st, MessageTool(MessageToolProps{Tool: tool})), 110, 24),
		"\n",
	)
	if strings.Contains(out, "\n") || strings.Contains(out, "⎿") || strings.Contains(out, "├") {
		t.Fatalf("auto-approved file tool should stay on a single line:\n%s", out)
	}

	if !strings.Contains(out, "[Auto-approved]") {
		t.Fatalf("missing [Auto-approved] badge:\n%s", out)
	}
}

func TestTimelineNoticeHostAccessAutoApproved(t *testing.T) {
	st := testStore(t)

	entry := api.TimelineEntry{
		ID:   "tl-net-1",
		Kind: api.TimelineKindPermission,
		Permission: &api.PermissionRecord{
			Request: api.PermissionRequest{
				ID:       "perm-net-1",
				ToolName: "net",
				Action:   api.ActionNet,
				Target:   "registry.npmjs.org",
			},
			Decision: api.PermissionDecision{RequestID: "perm-net-1", Kind: api.DecisionAllowOnce},
			Review: &api.PermissionReview{
				RequestID:     "perm-net-1",
				Source:        "decision_model",
				Verdict:       "approve_once",
				Model:         "typesafe/jev-latest",
				DecisionScope: "system",
				Probability:   0.98,
				Threshold:     0.85,
			},
		},
	}

	out := testutils.Render(t, controller.Provider(st, TimelineEvent.Props(entry)), 100, 10)
	if !strings.Contains(out, "Host access auto-approved · registry.npmjs.org (typesafe/jev-latest)") {
		t.Fatalf("unexpected net auto-approval notice:\n%s", out)
	}

	// Regular permission entries without net+review render nothing.
	humanEntry := api.TimelineEntry{
		ID:   "tl-perm-human",
		Kind: api.TimelineKindPermission,
		Permission: &api.PermissionRecord{
			Request:  api.PermissionRequest{ID: "p-h", ToolName: "bash"},
			Decision: api.PermissionDecision{RequestID: "p-h", Kind: api.DecisionAllowOnce},
		},
	}

	outHuman := testutils.Render(t, controller.Provider(st, TimelineEvent.Props(humanEntry)), 100, 10)
	if strings.TrimSpace(outHuman) != "" {
		t.Fatalf("human permission entry should render empty, got:\n%s", outHuman)
	}
}

func TestToolCardReadsToolPartPermissionReview(t *testing.T) {
	st := testStore(t)

	tool := state.ToolPart{
		ID:     "tc-plan-1",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tc-plan-1",
			Name: "exit_plan_mode",
			Args: map[string]any{"path": "plans/feat.md"},
		},
		PermissionReview: &api.PermissionReview{
			RequestID:     "req-plan-1",
			Source:        "decision_model",
			Verdict:       "approve_once",
			Model:         "typesafe/jev-latest",
			DecisionScope: "system",
			RubricDigest:  "faceb00c",
			Probability:   0.95,
			Threshold:     0.85,
			LatencyMs:     1500,
		},
		Response: &api.Message{
			ID:                "m-plan-1",
			Role:              api.RoleTool,
			ToolCallID:        "tc-plan-1",
			Name:              "exit_plan_mode",
			StructuredContent: []byte(`{"approved":true,"mode":"accept_edits","plan_path":"plans/feat.md"}`),
		},
	}

	out := testutils.Render(t, controller.Provider(st, MessageTool(MessageToolProps{Tool: tool})), 120, 24)
	for _, want := range []string{
		"Approved plan plans/feat.md [Auto-approved]",
		"  ⎿  Switched to accept_edits mode",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in plan tool output:\n%s", want, out)
		}
	}

	if strings.Contains(out, "Reviewer:") {
		t.Fatalf("plan tool must not render separate Reviewer subline:\n%s", out)
	}
}

func TestToolCardsRenderTheSameAfterTranscriptCompaction(t *testing.T) {
	huge := strings.Repeat("line of output\n", 2*state.MaxRetainedToolText)

	structured := func(t *testing.T, v any) json.RawMessage {
		t.Helper()

		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	matches := make([]map[string]any, 400)
	for i := range matches {
		matches[i] = map[string]any{"path": "internal/app.go", "line": i + 1, "text": huge[:200]}
	}

	for _, tc := range []struct {
		name string
		tool state.ToolPart
	}{
		{
			name: "view",
			tool: state.ToolPart{
				ID:     "view-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "view-1",
					Name: "view",
					Args: map[string]any{"path": "internal/app.go"},
				},
				Response: &api.Message{
					ID:      "view-r",
					Role:    api.RoleTool,
					Content: []api.Block{{Type: api.BlockText, Text: huge}},
					StructuredContent: structured(t, map[string]any{
						"path":        "internal/app.go",
						"content":     huge,
						"start_line":  1,
						"end_line":    2000,
						"total_lines": 9000,
					}),
				},
			},
		},
		{
			name: "bash failure",
			tool: state.ToolPart{
				ID:     "bash-1",
				Status: state.ToolFailed,
				Call: &api.ToolCall{
					ID:   "bash-1",
					Name: "bash",
					Args: map[string]any{"description": "Run tests", "command": "go test ./... " + huge},
				},
				Response: &api.Message{
					ID:      "bash-r",
					Role:    api.RoleTool,
					IsError: true,
					Content: []api.Block{{Type: api.BlockText, Text: "FAIL: TestThing\n" + huge}},
					StructuredContent: structured(t, map[string]any{
						"output":      huge,
						"exit_code":   1,
						"duration_ms": 1234,
					}),
				},
			},
		},
		{
			name: "grep",
			tool: state.ToolPart{
				ID:     "grep-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "grep-1",
					Name: "grep",
					Args: map[string]any{"pattern": "func ", "path": "internal"},
				},
				Response: &api.Message{
					ID:   "grep-r",
					Role: api.RoleTool,
					StructuredContent: structured(t, map[string]any{
						"pattern":   "func ",
						"matches":   matches,
						"truncated": true,
					}),
				},
			},
		},
		{
			name: "write",
			tool: state.ToolPart{
				ID:     "write-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "write-1",
					Name: "write",
					Args: map[string]any{"path": "internal/app.go", "content": huge},
				},
				Response: &api.Message{
					ID:   "write-r",
					Role: api.RoleTool,
					StructuredContent: structured(t, map[string]any{
						"path":      "internal/app.go",
						"additions": 120,
						"deletions": 4,
					}),
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := testStore(t)

			original := state.Message{
				ID:    "m-1",
				Role:  api.RoleAssistant,
				Parts: []state.MessagePart{{ID: "m-1:0", Type: state.PartTool, Tool: &tc.tool}},
			}
			compacted := state.CompactMessage(original)

			render := func(msg state.Message) string {
				return testutils.Render(t, controller.Provider(st, Message.Props(MessageProps{Message: msg})), 120, 24)
			}

			want := render(original)
			got := render(compacted)

			if want == "" {
				t.Fatal("original card rendered empty")
			}

			if got != want {
				t.Fatalf("compacted card differs from original\nwant:\n%s\ngot:\n%s", want, got)
			}
		})
	}
}
