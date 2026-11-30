package components

import (
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func TestLoadSkillToolWidget(t *testing.T) {
	call := &api.ToolCall{
		Name: "load_skill",
		Args: map[string]any{
			"skill":     "postgres-migrations",
			"arguments": map[string]any{"token": "secret-argument"},
		},
	}
	response := &api.Message{
		Name: "load_skill",
		StructuredContent: []byte(
			`{"skill":"postgres-migrations","path":".agents/skills/postgres-migrations",` +
				`"instructions":"secret-instructions"}`,
		),
	}
	failure := &api.Message{
		Name: "load_skill", IsError: true,
		Content: []api.Block{{Type: api.BlockText, Text: "skill is not accessible\nadditional details"}},
	}

	for _, tc := range []struct {
		name      string
		tool      state.ToolPart
		want      string
		forbidden []string
	}{
		{
			"receiving",
			state.ToolPart{Call: call, Status: state.ToolReceiving},
			"○ Loading Skill postgres-migrations",
			nil,
		},
		{"pending", state.ToolPart{Call: call, Status: state.ToolPending}, "○ Loading Skill postgres-migrations", nil},
		{"running", state.ToolPart{Call: call, Status: state.ToolRunning}, "○ Loading Skill postgres-migrations", nil},
		{
			"waiting",
			state.ToolPart{Call: call, Status: state.ToolWaitingPermission},
			"○ Loading Skill postgres-migrations (waiting for permission)",
			nil,
		},
		{
			"interrupted",
			state.ToolPart{Call: call, Status: state.ToolInterrupted},
			"○ Loading Skill postgres-migrations (interrupted)",
			nil,
		},
		{
			"succeeded",
			state.ToolPart{Call: call, Response: response, Status: state.ToolSucceeded},
			"● Loaded Skill postgres-migrations",
			[]string{".agents/", "secret-instructions"},
		},
		{
			"truncated",
			state.ToolPart{
				Call: call,
				Response: &api.Message{
					Name: "load_skill",
					StructuredContent: []byte(
						`{"skill":"postgres-migrations","instructions":"head","truncated":true}`,
					),
				},
				Status: state.ToolSucceeded,
			},
			"● Loaded Skill postgres-migrations\n  ⎿  ⚠ Skill exceeds size limit (500 lines / 32 KB) and was truncated",
			nil,
		},
		{
			"failed",
			state.ToolPart{Call: call, Response: failure, Status: state.ToolFailed},
			"● Failed to load Skill postgres-migrations\n  ⎿  ✗ skill is not accessible",
			[]string{"additional details"},
		},
		{
			"error response",
			state.ToolPart{Call: call, Response: failure, Status: state.ToolSucceeded},
			"● Failed to load Skill postgres-migrations\n  ⎿  ✗ skill is not accessible",
			nil,
		},
		{
			"missing name",
			state.ToolPart{Call: &api.ToolCall{Name: "load_skill"}, Status: state.ToolRunning},
			"○ Loading Skill",
			nil,
		},
		{
			"response only",
			state.ToolPart{Response: response, Status: state.ToolSucceeded},
			"● Loaded Skill postgres-migrations",
			nil,
		},
		{
			"malformed output",
			state.ToolPart{
				Call:     call,
				Response: &api.Message{Name: "load_skill", StructuredContent: []byte(`{`)},
				Status:   state.ToolSucceeded,
			},
			"● Loaded Skill postgres-migrations",
			nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			render := renderComponent(t, testStore(t), 100)
			got := render(MessageTool(MessageToolProps{Tool: tc.tool}))

			lines := strings.Split(got, "\n")
			for i := range lines {
				lines[i] = strings.TrimRight(lines[i], " ")
			}

			got = strings.Join(lines, "\n")
			if got != tc.want {
				t.Fatalf("rendered %q, want %q", got, tc.want)
			}

			for _, value := range append(tc.forbidden, "secret-argument") {
				if strings.Contains(got, value) {
					t.Fatalf("unexpected %q in %q", value, got)
				}
			}
		})
	}
}

func TestLoadSkillToolWidgetNarrow(t *testing.T) {
	render := renderComponent(t, testStore(t), 28)
	tool := state.ToolPart{
		Call:   &api.ToolCall{Name: "load_skill", Args: map[string]any{"skill": "a-very-long-skill-name-for-testing"}},
		Status: state.ToolSucceeded,
	}

	got := render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "● Loaded Skill") || strings.Contains(got, "a-very-long-skill-name-for-testing") ||
		strings.Contains(got, "\n") {
		t.Fatalf("unexpected narrow output: %q", got)
	}
}

func TestLoadSkillToolInTranscript(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)
	tool := &state.ToolPart{
		Call: &api.ToolCall{Name: "load_skill", Args: map[string]any{"skill": "postgres-migrations"}},
		Response: &api.Message{
			Name:              "load_skill",
			StructuredContent: []byte(`{"skill":"postgres-migrations","instructions":"hidden"}`),
		},
		Status: state.ToolSucceeded,
	}
	item := state.TranscriptItem{Kind: state.TranscriptKindMessage, Data: state.Message{
		ID: "assistant", Role: api.RoleAssistant,
		Parts: []state.MessagePart{{ID: "skill", Type: state.PartTool, Tool: tool}},
	}}

	got := render(renderTranscriptItem(item, 0))
	if !strings.Contains(got, "● Loaded Skill postgres-migrations") || strings.Contains(got, "hidden") {
		t.Fatalf("unexpected transcript output: %q", got)
	}
}
