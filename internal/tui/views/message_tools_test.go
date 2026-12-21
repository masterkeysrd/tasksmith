package components

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/mouse"
	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/controller"
	"github.com/masterkeysrd/tasksmith/internal/ui/state"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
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

func TestToolWidgetsClickToExpand(t *testing.T) {
	mustJSON := func(v any) []byte {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}

		return data
	}

	tests := []struct {
		name string
		tool state.ToolPart
		want string
	}{
		{
			name: "bash shows full command and output",
			tool: state.ToolPart{
				ID:     "b-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "b-1",
					Name: "bash",
					Args: map[string]any{
						"description": "List files",
						"command":     "ls -la",
					},
				},
				Response: &api.Message{
					Role:              api.RoleTool,
					StructuredContent: mustJSON(api.BashOutput{Output: "README.md\nmain.go", ExitCode: 0}),
				},
			},
			want: "README.md",
		},
		{
			name: "edit shows diff",
			tool: state.ToolPart{
				ID:     "e-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "e-1",
					Name: "edit",
					Args: map[string]any{"path": "main.go"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.EditOutput{
						Path:      "main.go",
						Additions: 1,
						Diff:      "@@ -1 +1 @@\n-oldLine()\n+newLine()",
					}),
				},
			},
			want: "newLine()",
		},
		{
			name: "write shows content",
			tool: state.ToolPart{
				ID:     "w-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "w-1",
					Name: "write",
					Args: map[string]any{"path": "note.txt", "content": "hello written"},
				},
				Response: &api.Message{
					Role:              api.RoleTool,
					StructuredContent: mustJSON(api.WriteOutput{Path: "note.txt", Additions: 1}),
				},
			},
			want: "hello written",
		},
		{
			name: "grep shows matches",
			tool: state.ToolPart{
				ID:     "g-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "g-1",
					Name: "grep",
					Args: map[string]any{"pattern": "needle"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.GrepOutput{
						Pattern: "needle",
						Matches: []api.GrepMatch{{Path: "a.go", Line: 7, Text: "found needle here"}},
					}),
				},
			},
			want: "a.go:7: found needle here",
		},
		{
			name: "view shows content",
			tool: state.ToolPart{
				ID:     "v-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "v-1",
					Name: "view",
					Args: map[string]any{"path": "a.go"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.ViewOutput{
						Path:       "a.go",
						Content:    "package demo",
						StartLine:  1,
						EndLine:    1,
						TotalLines: 1,
					}),
				},
			},
			want: "package demo",
		},
		{
			name: "invoke_agent shows prompt without json box",
			tool: state.ToolPart{
				ID:     "ia-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "ia-1",
					Name: "invoke_agent",
					Args: map[string]any{
						"agent":  "explore",
						"title":  "Scan router",
						"prompt": "Find all route registrations",
					},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.InvokeAgentOutput{
						SessionID: "sub-1",
						Agent:     "explore",
						Title:     "Scan router",
						WorkDir:   "repo/api",
						Status:    "running",
					}),
				},
			},
			want: "Find all route registrations",
		},
		{
			name: "manage_agents list shows borderless agents",
			tool: state.ToolPart{
				ID:     "ma-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "ma-1",
					Name: "manage_agents",
					Args: map[string]any{"action": "list"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.ManageAgentsOutput{
						Agents: []api.ManageAgentsAgent{{
							SessionID: "sub-1",
							Agent:     "explore",
							Title:     "Scan router",
							Status:    "idle",
						}},
					}),
				},
			},
			want: "@explore Scan router (sub-1, idle)",
		},
		{
			name: "manage_agents status shows markdown output",
			tool: state.ToolPart{
				ID:     "ma-2",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "ma-2",
					Name: "manage_agents",
					Args: map[string]any{"action": "status", "session_id": "sub-1"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.ManageAgentsOutput{
						SessionID: "sub-1",
						Agent:     "explore",
						Status:    "idle",
						Output:    "Found three routes in router.go",
					}),
				},
			},
			want: "Found three routes in router.go",
		},
		{
			name: "tasks list shows borderless tasks",
			tool: state.ToolPart{
				ID:     "tk-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "tk-1",
					Name: "tasks",
					Args: map[string]any{"action": "list"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.TasksOutput{
						Tasks: []api.TasksTask{{
							ID:         "task-7",
							Kind:       "bash",
							Title:      "Run tests",
							Command:    "go test ./...",
							Status:     string(api.TaskStatusCompleted),
							DurationMs: 2500,
						}},
					}),
				},
			},
			want: "task-7 Run tests (completed, 2.5s)",
		},
		{
			name: "tasks status shows borderless output",
			tool: state.ToolPart{
				ID:     "tk-2",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "tk-2",
					Name: "tasks",
					Args: map[string]any{"action": "status", "task_id": "task-7"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.TasksOutput{
						Status:   string(api.TaskStatusFailed),
						ExitCode: 2,
						Output:   "FAIL: TestRouter",
					}),
				},
			},
			want: "FAIL: TestRouter",
		},
		{
			name: "todos shows borderless checklist",
			tool: state.ToolPart{
				ID:     "td-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "td-1",
					Name: "todos",
					Args: map[string]any{
						"todos": []any{
							map[string]any{"content": "Write code", "status": "completed"},
							map[string]any{"content": "Verify tests", "status": "in_progress"},
						},
					},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					StructuredContent: mustJSON(api.TodosOutput{
						Todos: []api.TodoItem{
							{Content: "Write code", Status: "completed"},
							{Content: "Verify tests", Status: "in_progress"},
						},
						Total:      2,
						Completed:  1,
						InProgress: 1,
					}),
				},
			},
			want: "Verify tests",
		},
		{
			name: "default shows args and response",
			tool: state.ToolPart{
				ID:     "d-1",
				Status: state.ToolSucceeded,
				Call: &api.ToolCall{
					ID:   "d-1",
					Name: "custom_tool",
					Args: map[string]any{"flag": "yes"},
				},
				Response: &api.Message{
					Role: api.RoleTool,
					Content: []api.Block{{
						Type: api.BlockText,
						Text: `{"ok":true}`,
					}},
				},
			},
			want: `"flag": "yes"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := headless.New(100, 24)
			app := term.New(b, term.WithMouseMode(term.MouseModeTrack))
			env := termtest.Bind(t, app, b)
			root := ui.CreateRoot(app.Document().Body())
			t.Cleanup(root.Unmount)

			root.Render(TranscriptInteractiveCtx.Provider(true, MessageTool(MessageToolProps{
				Key:  tc.tool.ID,
				Tool: tc.tool,
			})))
			env.Flush()

			if out := env.DumpText(); strings.Contains(out, tc.want) {
				t.Fatalf("expected collapsed tool to hide %q, got:\n%s", tc.want, out)
			}

			click := func() {
				app.ProcessRawEvent(&backend.RawMouseEvent{
					X:      4,
					Y:      0,
					Button: mouse.ButtonLeft,
					Action: mouse.ActionDown,
				})
				app.ProcessRawEvent(&backend.RawMouseEvent{
					X:      4,
					Y:      0,
					Button: mouse.ButtonLeft,
					Action: mouse.ActionUp,
				})
				env.Flush()
			}

			click()

			out := env.DumpText()
			if !strings.Contains(out, tc.want) {
				t.Fatalf("expected expanded tool to show %q, got:\n%s", tc.want, out)
			}

			switch tc.tool.Call.Name {
			case "bash":
				if strings.Count(out, "ls -la") != 1 {
					t.Fatalf("expected expanded bash command shown once, got:\n%s", out)
				}

				if strings.Contains(out, "READONLY") ||
					strings.Contains(out, "COMMAND") ||
					strings.Contains(out, "OUTPUT") {
					t.Fatalf("expected borderless bash expansion without box headers, got:\n%s", out)
				}
			case "grep":
				if strings.Contains(out, "READONLY") {
					t.Fatalf("expected borderless grep expansion without box header, got:\n%s", out)
				}

				surf := b.LastFrame().Surface
				foundBold := false

				for y, line := range strings.Split(out, "\n") {
					if idx := strings.Index(line, "found needle here"); idx >= 0 {
						matchX := idx + len("found ")
						foundBold = surf.CellAt(matchX, y).Style&backend.CellBold != 0

						break
					}
				}

				if !foundBold {
					t.Fatalf("expected grep match 'needle' highlighted in bold:\n%s", out)
				}
			case "view":
				if strings.Contains(out, "READONLY") ||
					strings.Contains(out, "CONTENT") ||
					strings.Contains(out, "LINES 1-1") {
					t.Fatalf("expected borderless view expansion without box header, got:\n%s", out)
				}
			case "invoke_agent", "manage_agents", "tasks", "todos":
				if strings.Contains(out, "ARGS") ||
					strings.Contains(out, "RESPONSE") ||
					strings.Contains(out, "READONLY") {
					t.Fatalf("expected borderless %s expansion without json box, got:\n%s", tc.tool.Call.Name, out)
				}
			case "custom_tool":
				if strings.Contains(out, "READONLY") || strings.Contains(out, "COPY") {
					t.Fatalf("expected borderless default tool expansion without box header, got:\n%s", out)
				}
			case "edit":
				surf := b.LastFrame().Surface

				for y, line := range strings.Split(out, "\n") {
					if strings.Contains(line, "@@ -1 +1 @@") {
						if bg := surf.CellAt(4, y).Bg; bg != nil {
							t.Fatalf("expected hunk header without background, got %v", bg)
						}
					}
				}
			}

			click()

			if out := env.DumpText(); strings.Contains(out, tc.want) {
				t.Fatalf("expected second click to collapse tool and hide %q, got:\n%s", tc.want, out)
			}
		})
	}
}

func TestToolWidgetHeaderHoverVisibleInTransparentMode(t *testing.T) {
	prevClient := theme.GetClient()
	prevTransparent := theme.IsTransparent()
	theme.SetClient(theme.ClientCLI)
	theme.SetTransparent(true)
	t.Cleanup(func() {
		theme.SetClient(prevClient)
		theme.SetTransparent(prevTransparent)
	})

	if got := theme.Get().Color.Surface.Hover; got != nil {
		t.Fatalf("expected Surface.Hover nil in transparent ClientCLI mode, got %v", got)
	}

	tool := state.ToolPart{
		ID:     "hover-1",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "hover-1",
			Name: "view",
			Args: map[string]any{"path": "a.go"},
		},
	}

	b := headless.New(80, 12)
	app := term.New(b, term.WithMouseMode(term.MouseModeTrack))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(TranscriptInteractiveCtx.Provider(true, MessageTool(MessageToolProps{
		Key:  tool.ID,
		Tool: tool,
	})))
	env.Flush()

	if bg := b.LastFrame().Surface.CellAt(2, 0).Bg; bg != nil {
		t.Fatalf("expected nil header background before hover, got %v", bg)
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      2,
		Y:      0,
		Action: mouse.ActionMove,
	})
	env.Flush()

	if bg := b.LastFrame().Surface.CellAt(2, 0).Bg; bg == nil {
		t.Fatalf("expected visible hover background in transparent ClientCLI mode, got nil")
	}
}

func TestUseToolInputAndOutputCache(t *testing.T) {
	type probeProps struct {
		Tool  state.ToolPart
		Frame int
	}

	probe := kx.FC("ToolCacheProbe", func(props probeProps) kx.Node {
		in := useToolInput[api.ViewInput](props.Tool)
		out := useToolOutput[viewHeaderOutput](props.Tool)

		return kx.Textf("%s|%d|%d", in.Path, out.TotalLines, props.Frame)
	})

	call := &api.ToolCall{
		ID:   "c-1",
		Name: "view",
		Args: map[string]any{"path": "first.go"},
	}

	firstJSON, err := json.Marshal(api.ViewOutput{Path: "first.go", TotalLines: 10})
	if err != nil {
		t.Fatal(err)
	}

	resp := &api.Message{
		Role:              api.RoleTool,
		StructuredContent: firstJSON,
	}

	b := headless.New(60, 4)
	app := term.New(b)
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(probe.Props(probeProps{
		Tool:  state.ToolPart{ID: "c-1", Call: call, Response: resp},
		Frame: 1,
	}))
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "first.go|10|1") {
		t.Fatalf("unexpected initial render:\n%s", out)
	}

	// Mutating in place with same pointer and length hits cache.
	call.Args["path"] = "mutated.go"
	root.Render(probe.Props(probeProps{
		Tool:  state.ToolPart{ID: "c-1", Call: call, Response: resp},
		Frame: 2,
	}))
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "first.go|10|2") {
		t.Fatalf("expected cached input on same call pointer & len, got:\n%s", out)
	}

	// Replacing call and StructuredContent invalidates cache.
	nextCall := &api.ToolCall{
		ID:   "c-1",
		Name: "view",
		Args: map[string]any{"path": "second.go"},
	}

	secondJSON, err := json.Marshal(api.ViewOutput{Path: "second.go", TotalLines: 25})
	if err != nil {
		t.Fatal(err)
	}

	nextResp := &api.Message{
		Role:              api.RoleTool,
		StructuredContent: secondJSON,
	}
	root.Render(probe.Props(probeProps{
		Tool:  state.ToolPart{ID: "c-1", Call: nextCall, Response: nextResp},
		Frame: 3,
	}))
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "second.go|25|3") {
		t.Fatalf("expected refreshed input/output after replacement, got:\n%s", out)
	}
}
