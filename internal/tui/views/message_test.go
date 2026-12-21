package components

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/mouse"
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

func TestMessageAssistantMedia(t *testing.T) {
	render := renderComponent(t, testStore(t), 80)
	msg := state.Message{Role: api.RoleAssistant}

	for _, media := range []state.MediaPart{
		{BlockType: api.BlockVideo, Media: api.Media{MIMEType: "video/mp4"}},
		{BlockType: api.BlockImage, Media: api.Media{Thought: true}},
		{BlockType: api.BlockAudio, Media: api.Media{Transcript: "Spoken reply"}},
	} {
		msg.Parts = append(msg.Parts, state.MessagePart{
			ID:    string(media.BlockType),
			Type:  state.PartMedia,
			Media: &media,
		})
	}

	got := render(Message.Props(MessageProps{Message: msg}))
	for _, want := range []string{"video (video/mp4)", "thought image", "audio", "Spoken reply"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestMessageAssistantGeneratedImage(t *testing.T) {
	render := renderComponent(t, testStore(t), 120)
	generated := state.MediaPart{
		BlockType: api.BlockImage,
		Media: api.Media{
			SHA256:      "3f9a",
			MIMEType:    "image/png",
			ByteSize:    412 * 1024,
			DisplayName: "logo.png",
			Source:      api.MediaSourceGenerated,
			Path:        "/store/media/3f9a",
		},
	}
	viewed := state.MediaPart{
		BlockType: api.BlockImage,
		Media:     api.Media{SHA256: "b7d2", MIMEType: "image/png", ByteSize: 12 * 1024, DisplayName: "ui.png"},
	}
	thought := state.MediaPart{
		BlockType: api.BlockImage,
		Media:     api.Media{Source: api.MediaSourceGenerated, Thought: true},
	}
	msg := state.Message{Role: api.RoleAssistant}

	for _, media := range []state.MediaPart{generated, viewed, thought} {
		msg.Parts = append(msg.Parts, state.MessagePart{
			ID:    media.Media.SHA256 + media.Media.DisplayName,
			Type:  state.PartMedia,
			Media: &media,
		})
	}

	got := render(Message.Props(MessageProps{Message: msg}))

	for _, want := range []string{
		"● Image generated (412 KB, PNG)",
		"  ⎿ ",
		"  Saved to /store/media/3f9a",
		"ui.png (image/png, 12 KB)",
		"thought image",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}

	if strings.Count(got, "Image generated") != 1 {
		t.Errorf("only the generated image should be announced: %q", got)
	}
}

func TestMessageAssistantGeneratedImageUnsaved(t *testing.T) {
	render := renderComponent(t, testStore(t), 120)
	msg := state.Message{
		Role: api.RoleAssistant,
		Parts: []state.MessagePart{
			{
				ID:   "unsaved",
				Type: state.PartMedia,
				Media: &state.MediaPart{
					BlockType: api.BlockImage,
					Media: api.Media{
						SHA256:   "3f9a",
						MIMEType: "image/jpeg",
						ByteSize: 664 * 1024,
						Source:   api.MediaSourceGenerated,
					},
				},
			},
		},
	}

	got := render(Message.Props(MessageProps{Message: msg}))
	if !strings.Contains(got, "● Image generated (664 KB, JPEG)") {
		t.Errorf("missing header in %q", got)
	}

	if strings.Contains(got, "Saved to") || strings.Contains(got, "⎿") {
		t.Errorf("unsaved image should render only the first row: %q", got)
	}
}

func TestToolDefaultWidgetAnnouncesGeneratedImages(t *testing.T) {
	render := renderComponent(t, testStore(t), 120)
	image := func(name, sha string, source string) api.Block {
		return api.Block{
			Type: api.BlockImage,
			Media: &api.Media{
				SHA256:      sha,
				MIMEType:    "image/png",
				ByteSize:    2048,
				DisplayName: name,
				Source:      source,
				Path:        "/store/media/" + sha,
			},
		}
	}
	tool := func(isError bool, blocks ...api.Block) state.ToolPart {
		return state.ToolPart{
			ID:     "mcp-1",
			Status: state.ToolSucceeded,
			Call:   &api.ToolCall{ID: "mcp-1", Name: "figma__export", Args: map[string]any{"name": "frames"}},
			Response: &api.Message{
				ID:         "resp-1",
				Role:       api.RoleTool,
				ToolCallID: "mcp-1",
				Name:       "figma__export",
				IsError:    isError,
				Content:    blocks,
			},
		}
	}

	t.Run("several images", func(t *testing.T) {
		got := render(MessageTool(MessageToolProps{Tool: tool(
			false,
			api.Block{Type: api.BlockText, Text: "exported"},
			image("frame-1.png", "aa", api.MediaSourceTool),
			image("frame-2.png", "bb", api.MediaSourceTool),
		)}))

		for _, want := range []string{
			"● Called figma__export (frames)",
			"  ├  Image generated (2 KB, PNG)",
			"  │  ",
			"  Saved to /store/media/aa",
			"  ⎿  Image generated (2 KB, PNG)",
			"     ",
			"  Saved to /store/media/bb",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %q", want, got)
			}
		}
	})

	t.Run("untagged images stay quiet", func(t *testing.T) {
		got := render(MessageTool(MessageToolProps{Tool: tool(false, image("ui.png", "cc", ""))}))
		if strings.Contains(got, "Image generated") || strings.Contains(got, "⎿") {
			t.Errorf("untagged image was announced: %q", got)
		}
	})

	t.Run("failed tool stays quiet", func(t *testing.T) {
		got := render(MessageTool(MessageToolProps{Tool: tool(true, image("x.png", "dd", api.MediaSourceTool))}))
		if strings.Contains(got, "Image generated") {
			t.Errorf("failed tool announced an image: %q", got)
		}
	})
}

func TestMessageUserAndSystemLayouts(t *testing.T) {
	for _, test := range []struct {
		role     api.Role
		expected string
	}{
		{api.RoleUser, "> Keep **this** literal."},
		{api.RoleSystem, "[system] Keep **this** literal."},
	} {
		t.Run(string(test.role), func(t *testing.T) {
			render := renderComponent(t, testStore(t), 100)

			message := state.Message{
				ID:   "message",
				Role: test.role,
				Parts: []state.MessagePart{
					{
						ID:   "text",
						Type: state.PartText,
						Text: &state.TextPart{Text: "Keep **this** literal."},
					},
				},
			}
			if got := render(Message.Props(MessageProps{Message: message})); got != test.expected {
				t.Fatalf("message = %q, want %q", got, test.expected)
			}
		})
	}
}

func TestMessageReordersKeyedParts(t *testing.T) {
	render := renderComponent(t, testStore(t), 32)
	text := state.MessagePart{
		ID:   "answer",
		Type: state.PartText,
		Text: &state.TextPart{Text: "Answer"},
	}
	thought := state.MessagePart{
		ID:      "thought",
		Type:    state.PartThought,
		Thought: &state.ThoughtPart{Text: "checking"},
	}
	message := state.Message{
		ID:    "message",
		Role:  api.RoleAssistant,
		Parts: []state.MessagePart{thought, text},
	}

	first := render(Message.Props(MessageProps{Message: message}))
	if got := testutils.TrimmedLinesText(first); got != "● Thought (checking)\nAnswer" {
		t.Fatalf("unexpected initial parts: %q", got)
	}

	message.Parts = []state.MessagePart{text, thought}

	second := render(Message.Props(MessageProps{Message: message}))
	if got := testutils.TrimmedLinesText(second); got != "Answer\n● Thought (checking)" {
		t.Fatalf("unexpected reordered parts: %q", got)
	}
}

func TestMessageSkipsEmptyTextWithoutRenderableCitations(t *testing.T) {
	citation := api.Annotation{Type: api.AnnotationCitation, URL: "https://example.com"}

	for _, tc := range []struct {
		name string
		role api.Role
		ann  api.Annotation
	}{
		{
			name: "assistant generic annotation",
			role: api.RoleAssistant,
			ann:  api.Annotation{Type: "generic", URL: citation.URL},
		},
		{
			name: "assistant blank citation URL",
			role: api.RoleAssistant,
			ann:  api.Annotation{Type: api.AnnotationCitation, URL: " "},
		},
		{
			name: "user citation",
			role: api.RoleUser,
			ann:  citation,
		},
		{
			name: "system citation",
			role: api.RoleSystem,
			ann:  citation,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := state.Message{
				Role: tc.role,
				Parts: []state.MessagePart{{
					Type: state.PartText,
					Text: &state.TextPart{Annotations: []api.Annotation{tc.ann}},
				}},
			}

			if got := testutils.Render(t, Message.Props(MessageProps{Message: message}), 80, 24); got != "" {
				t.Fatalf("rendered %q, want empty output", got)
			}
		})
	}
}

func TestMessageAssistantCitations(t *testing.T) {
	const source = "https://example.com"

	longURL := source + "/" + strings.Repeat("abcdef", 12)
	for _, tc := range []struct {
		name        string
		width       int
		text        string
		annotations []api.Annotation
		want        string
	}{
		{
			name:  "no citations",
			width: 80,
			text:  "**Answer**",
			want:  "Answer",
		},
		{
			name:  "deduplicated with upgraded title",
			width: 80,
			text:  "**Answer**",
			annotations: []api.Annotation{
				{Type: api.AnnotationCitation, URL: source},
				{Type: api.AnnotationCitation, URL: source + "/other"},
				{
					Type:  api.AnnotationCitation,
					URL:   source,
					Title: "Reference",
				},
			},
			want: "Answer\nSources\n[1] Reference · " + source + "\n[2] " + source + "/other",
		},
		{
			name:  "annotation only at narrow width",
			width: 18,
			annotations: []api.Annotation{{
				Type:  api.AnnotationCitation,
				URL:   longURL,
				Title: longURL,
			}},
			want: "Sources[1]" + longURL,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := state.Message{
				Role: api.RoleAssistant,
				Parts: []state.MessagePart{{
					Type: state.PartText,
					Text: &state.TextPart{Text: tc.text, Annotations: tc.annotations},
				}},
			}
			out := testutils.Render(t, Message.Props(MessageProps{Message: message}), tc.width, 24)
			got := testutils.TrimmedLinesText(out)

			if tc.text == "" {
				got = strings.Join(strings.Fields(got), "")
			}

			if got != tc.want {
				t.Fatalf("unexpected render:\n%s\nwant: %q", out, tc.want)
			}
		})
	}
}

func TestMessageAssistantPreservesPartOrder(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)
	message := state.Message{
		ID:   "assistant",
		Role: api.RoleAssistant,
		Parts: []state.MessagePart{
			{
				ID:   "text-1",
				Type: state.PartText,
				Text: &state.TextPart{Text: "**Before** the tool."},
			},
			{
				ID:   "tool",
				Type: state.PartTool,
				Tool: &state.ToolPart{
					ID:     "call",
					Status: state.ToolRunning,
					Call:   &api.ToolCall{ID: "call", Name: "view", Args: map[string]any{"path": "file.go"}},
				},
			},
			{
				ID:   "thought",
				Type: state.PartThought,
				Thought: &state.ThoughtPart{
					Text:      "Checking the output",
					Streaming: true,
					Signature: "not visible",
				},
			},
			{
				ID:   "text-2",
				Type: state.PartText,
				Text: &state.TextPart{Text: "After the tool."},
			},
		},
	}

	before, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	got := render(Message.Props(MessageProps{Message: message}))

	end := 0
	for _, expected := range []string{
		"Before the tool.",
		"○ Reading \ue627 file.go",
		"○ Thinking (Checking the output)",
		"After the tool.",
	} {
		index := strings.Index(got[end:], expected)
		if index < 0 {
			t.Fatalf("missing or reordered %q in %q", expected, got)
		}
		end += index + len(expected)
	}

	if strings.Contains(got, "**") || strings.Contains(got, "not visible") {
		t.Fatalf("markdown markup or thought signature leaked into output: %q", got)
	}

	after, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}

	if string(before) != string(after) {
		t.Fatal("message rendering mutated the view model")
	}
}

func TestMessageToolGenericRenderers(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Custom tool running
	tool := state.ToolPart{
		ID:     "custom-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "custom-1",
			Name: "custom_deploy",
			Args: map[string]any{"name": "prod-v2"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "○ Calling custom_deploy (prod-v2)") {
		t.Fatalf("unexpected custom tool running output: %q", got)
	}

	// Custom tool succeeded
	tool.Status = state.ToolSucceeded
	tool.Response = &api.Message{
		ID:         "resp-1",
		Role:       api.RoleTool,
		ToolCallID: "custom-1",
		Name:       "custom_deploy",
	}

	got = render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "● Called custom_deploy (prod-v2)") {
		t.Fatalf("unexpected custom tool completed output: %q", got)
	}
}

func TestWarningNoticeStyle(t *testing.T) {
	st := testStore(t)
	colors := theme.Get().Color

	for _, tc := range []struct {
		name     string
		severity state.NoticeSeverity
		border   bool
	}{
		{name: "warning", severity: state.NoticeSeverityWarning, border: true},
		{name: "notice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testutils.NewEnv(t, 40, 12)
			env.Render(controller.Provider(st, Notice.Props(NoticeProps{
				Text: "Warning: example", Severity: tc.severity,
			})))

			frame := env.Backend.LastFrame().Surface
			if frame == nil || !strings.Contains(env.DumpText(), "Warning: example") {
				t.Fatal("notice was not rendered")
			}

			found := false
			for y := 0; y < frame.Height; y++ {
				for x := 0; x < frame.Width; x++ {
					cell := frame.CellAt(x, y)
					if cell.Content == "┃" {
						found = true

						if cell.Fg != colors.Border.Warning {
							t.Errorf("border color = %v, want %v", cell.Fg, colors.Border.Warning)
						}
					}
				}
			}

			if found != tc.border {
				t.Fatalf("warning border = %v, want %v; output: %q", found, tc.border, env.DumpText())
			}

			if tc.border {
				if !strings.Contains(env.DumpText(), "┃ Warning: example") {
					t.Fatalf("expected warning border gutter without icon, got %q", env.DumpText())
				}

				if strings.Contains(env.DumpText(), "⚠") {
					t.Fatalf("unexpected warning icon in %q", env.DumpText())
				}

				bodyCell := frame.CellAt(2, 0)
				if bodyCell.Content != "W" || bodyCell.Fg != colors.Text.Secondary {
					t.Fatalf(
						"body cell = (%q, %v), want (W, neutral secondary %v)",
						bodyCell.Content,
						bodyCell.Fg,
						colors.Text.Secondary,
					)
				}
			}
		})
	}
}

func TestWarningNoticeWraps(t *testing.T) {
	render := renderComponent(t, testStore(t), 24)

	got := render(
		Notice.Props(
			state.NoticeData{
				Text:     "Warning: temperature is unsupported by this model",
				Severity: state.NoticeSeverityWarning,
			},
		),
	)
	for _, part := range []string{"Warning:", "temperature", "unsupported", "model"} {
		if !strings.Contains(got, part) {
			t.Fatalf("warning lost %q at narrow width: %q", part, got)
		}
	}

	lines := testutils.TrimmedLines(got)
	if len(lines) < 2 {
		t.Fatalf("wrapped warning is missing multiple lines: %q", got)
	}

	for i, line := range lines {
		if !strings.HasPrefix(line, "┃ ") || strings.HasPrefix(line, "┃  ") {
			t.Fatalf("line %d = %q, want padded border prefix %q;\n%s", i, line, "┃ ", got)
		}
	}
}

func TestWarningNoticeMultiline(t *testing.T) {
	st := testStore(t)
	colors := theme.Get().Color

	env := testutils.NewEnv(t, 120, 6)
	env.Render(controller.Provider(st, Notice.Props(NoticeProps{
		Text: "Daemon version v0.0.6 differs from TaskSmith v0.0.0-dev.\n" +
			"Restart the daemon when it is safe to update it: run `tasksmith daemon stop` or press r in /daemon.",
		Severity: state.NoticeSeverityWarning,
	})))

	frame := env.Backend.LastFrame().Surface
	if frame == nil {
		t.Fatal("expected rendered surface frame")
	}

	lines := testutils.TrimmedLines(strings.TrimSpace(env.DumpText()))
	if len(lines) != 2 ||
		lines[0] != "┃ Daemon version v0.0.6 differs from TaskSmith v0.0.0-dev." ||
		lines[1] != "┃ Restart the daemon when it is safe to update it: "+
			"run `tasksmith daemon stop` or press r in /daemon." {
		t.Fatalf("unexpected multiline warning lines=%q:\n%s", lines, env.DumpText())
	}

	for y, wantChar := range []string{"D", "R"} {
		borderCell := frame.CellAt(0, y)
		if borderCell.Content != "┃" || borderCell.Fg != colors.Border.Warning {
			t.Fatalf(
				"row %d border cell = (%q, %v), want (┃, %v)",
				y,
				borderCell.Content,
				borderCell.Fg,
				colors.Border.Warning,
			)
		}

		bodyCell := frame.CellAt(2, y)
		if bodyCell.Content != wantChar || bodyCell.Fg != colors.Text.Secondary {
			t.Fatalf(
				"row %d body cell = (%q, %v), want (%s, %v)",
				y,
				bodyCell.Content,
				bodyCell.Fg,
				wantChar,
				colors.Text.Secondary,
			)
		}
	}
}

func TestNoticeAndErrorBannerAndCommandOutput(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Notice
	got := render(Notice.Props(state.NoticeData{Text: "Switched workspace"}))
	if !strings.Contains(got, "Switched workspace") {
		t.Fatalf("unexpected notice output: %q", got)
	}

	// ErrorBanner
	got = render(ErrorBanner.Props(state.ErrorData{Title: "Failure", Message: "Something broke"}))
	if !strings.Contains(got, "┃ ✖ Failure: Something broke") {
		t.Fatalf("unexpected error banner output: %q", got)
	}

	// CommandOutput
	got = render(CommandOutput.Props(state.CommandData{Command: "/mode", Output: "Switched to plan"}))
	if !strings.Contains(got, "> /mode") || !strings.Contains(got, "⎿") || !strings.Contains(got, "Switched to plan") {
		t.Fatalf("unexpected command output: %q", got)
	}

	// TimelineEvent
	got = render(TimelineEvent.Props(api.TimelineEntry{
		Kind: api.TimelineKindMode,
		Mode: &api.ModeChange{From: api.ModeDefault, To: api.ModePlan},
	}))
	if !strings.Contains(got, "Mode set to plan") {
		t.Fatalf("unexpected timeline event output: %q", got)
	}

	got = render(TimelineEvent.Props(api.TimelineEntry{
		Kind:  api.TimelineKindAgent,
		Agent: &api.AgentChange{To: "coder"},
	}))
	if !strings.Contains(got, "Agent set to coder") {
		t.Fatalf("unexpected agent timeline event output: %q", got)
	}

	got = render(TimelineEvent.Props(api.TimelineEntry{
		Kind: api.TimelineKindInterrupted,
	}))
	if !strings.Contains(got, "Interrupted by user") {
		t.Fatalf("unexpected interrupted timeline event output: %q", got)
	}
}

func TestViewToolWidgetSucceededAndNarrowTruncation(t *testing.T) {
	viewOut := api.ViewOutput{
		Path:       "internal/repl/components/message_tools.go",
		StartLine:  10,
		EndLine:    29,
		TotalLines: 100,
	}

	outData, err := json.Marshal(viewOut)
	if err != nil {
		t.Fatal(err)
	}

	tool := state.ToolPart{
		ID:     "view-1",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "view-1",
			Name: "view",
			Args: map[string]any{"path": "internal/repl/components/message_tools.go"},
		},
		Response: &api.Message{
			ID:                "resp-1",
			Role:              api.RoleTool,
			ToolCallID:        "view-1",
			Name:              "view",
			StructuredContent: outData,
		},
	}

	// 1. Wide render (width 120): full path and suffix visible
	renderWide := renderComponent(t, testStore(t), 120)

	gotWide := renderWide(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(gotWide, "● Read") {
		t.Fatalf("expected '● Read', got %q", gotWide)
	}

	if !strings.Contains(gotWide, "internal/repl/components/message_tools.go") {
		t.Fatalf("expected full path, got %q", gotWide)
	}

	if !strings.Contains(gotWide, "(lines 10-29 of 100)") {
		t.Fatalf("expected line range suffix, got %q", gotWide)
	}

	// 2. Narrow render (width 60): directory prefix truncated with ellipsis, filename & suffix intact
	renderNarrow := renderComponent(t, testStore(t), 60)

	gotNarrow := renderNarrow(MessageTool(MessageToolProps{
		Tool: tool,
	}))
	if !strings.Contains(gotNarrow, "● Read") {
		t.Fatalf("expected '● Read', got %q", gotNarrow)
	}

	if !strings.Contains(gotNarrow, "/message_tools.go") {
		t.Fatalf("expected filename '/message_tools.go' to remain intact, got %q", gotNarrow)
	}

	if !strings.Contains(gotNarrow, "(lines 10-29 of 100)") {
		t.Fatalf("expected suffix '(lines 10-29 of 100)' to remain intact, got %q", gotNarrow)
	}

	if !strings.Contains(gotNarrow, "…") {
		t.Fatalf("expected ellipsis '…' in truncated directory prefix, got %q", gotNarrow)
	}
}

func TestLsToolWidgetRunningAndSucceeded(t *testing.T) {
	// 1. Running state with recursive=true
	toolRunning := state.ToolPart{
		ID:     "ls-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "ls-1",
			Name: "ls",
			Args: map[string]any{"path": "src", "recursive": true},
		},
	}
	render := renderComponent(t, testStore(t), 100)

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Listing") || !strings.Contains(got, "src") || !strings.Contains(got, "(recursive)") {
		t.Fatalf("unexpected ls running output: %q", got)
	}

	// 2. Succeeded state with 11 entries, recursive, truncated
	lsOut := api.LsOutput{
		Path:      "src",
		Entries:   make([]api.LsEntry, 11),
		Truncated: true,
	}

	outData, err := json.Marshal(lsOut)
	if err != nil {
		t.Fatal(err)
	}
	toolSucceeded := state.ToolPart{
		ID:     "ls-2",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "ls-2",
			Name: "ls",
			Args: map[string]any{"path": "src", "recursive": true},
		},
		Response: &api.Message{
			ID:                "resp-2",
			Role:              api.RoleTool,
			ToolCallID:        "ls-2",
			Name:              "ls",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Listed") || !strings.Contains(got, "(11 entries, recursive, truncated)") {
		t.Fatalf("unexpected ls succeeded output: %q", got)
	}
}

func updatedToolResponse(t *testing.T, previous *api.Message, output any) *api.Message {
	t.Helper()

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}

	response := *previous
	response.StructuredContent = data

	return &response
}

func TestGlobToolWidget(t *testing.T) {
	globOut := api.GlobOutput{
		Matches: []string{"a.go", "b.go", "c.go"},
	}

	outData, err := json.Marshal(globOut)
	if err != nil {
		t.Fatal(err)
	}

	tool := state.ToolPart{
		ID:     "glob-1",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "glob-1",
			Name: "glob",
			Args: map[string]any{"pattern": "*.go", "path": "src"},
		},
		Response: &api.Message{
			ID:                "resp-glob",
			Role:              api.RoleTool,
			ToolCallID:        "glob-1",
			Name:              "glob",
			StructuredContent: outData,
		},
	}
	render := renderComponent(t, testStore(t), 100)

	got := render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "● Matched *.go in") || !strings.Contains(got, "src") ||
		!strings.Contains(got, "(3 files)") {
		t.Fatalf("unexpected glob output: %q", got)
	}

	// Single file match
	globOutSingle := api.GlobOutput{Matches: []string{"a.go"}}
	tool.Response = updatedToolResponse(t, tool.Response, globOutSingle)

	got = render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "(1 file)") {
		t.Fatalf("expected '(1 file)', got %q", got)
	}
}

func TestGrepToolWidget(t *testing.T) {
	grepOut := api.GrepOutput{
		Matches:   make([]api.GrepMatch, 8),
		Truncated: true,
	}

	outData, err := json.Marshal(grepOut)
	if err != nil {
		t.Fatal(err)
	}

	tool := state.ToolPart{
		ID:     "grep-1",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "grep-1",
			Name: "grep",
			Args: map[string]any{"pattern": "TODO", "include": "*.go", "path": "pkg"},
		},
		Response: &api.Message{
			ID:                "resp-grep",
			Role:              api.RoleTool,
			ToolCallID:        "grep-1",
			Name:              "grep",
			StructuredContent: outData,
		},
	}
	render := renderComponent(t, testStore(t), 100)

	got := render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "● Searched \"TODO\" (*.go) in") || !strings.Contains(got, "pkg") ||
		!strings.Contains(got, "(8 matches, truncated)") {
		t.Fatalf("unexpected grep output: %q", got)
	}

	// 0 matches
	grepOutZero := api.GrepOutput{Matches: []api.GrepMatch{}}
	tool.Response = updatedToolResponse(t, tool.Response, grepOutZero)

	got = render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "(0 matches)") {
		t.Fatalf("expected '(0 matches)', got %q", got)
	}
}

func TestFailedToolCallErrorSubline(t *testing.T) {
	tool := state.ToolPart{
		ID:     "view-fail",
		Status: state.ToolFailed,
		Call: &api.ToolCall{
			ID:   "view-fail",
			Name: "view",
			Args: map[string]any{"path": "missing.txt"},
		},
		Response: &api.Message{
			ID:         "resp-fail",
			Role:       api.RoleTool,
			ToolCallID: "view-fail",
			Name:       "view",
			IsError:    true,
			Content: []api.Block{
				{Type: api.BlockText, Text: "open missing.txt: no such file or directory\ngoroutine stack trace..."},
			},
		},
	}
	render := renderComponent(t, testStore(t), 100)

	got := render(MessageTool(MessageToolProps{Tool: tool}))
	if !strings.Contains(got, "● Read") || !strings.Contains(got, "missing.txt") {
		t.Fatalf("expected header line, got %q", got)
	}

	if !strings.Contains(got, "  ⎿  ✗ open missing.txt: no such file or directory") {
		t.Fatalf("expected error sub-line, got %q", got)
	}

	if strings.Contains(got, "goroutine stack trace") {
		t.Fatalf("expected only first line of error in sub-line, got %q", got)
	}
}

func TestWriteToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running
	toolRunning := state.ToolPart{
		ID:     "write-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "write-1",
			Name: "write",
			Args: map[string]any{"path": "pkg/newfile.go"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Writing") || !strings.Contains(got, "newfile.go") {
		t.Fatalf("unexpected write running output: %q", got)
	}

	// Succeeded (+15 -3)
	out := api.WriteOutput{
		Path:      "pkg/newfile.go",
		Additions: 15,
		Deletions: 3,
	}
	outData, _ := json.Marshal(out)
	toolSucceeded := state.ToolPart{
		ID:     "write-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-w",
			Role:              api.RoleTool,
			ToolCallID:        "write-2",
			Name:              "write",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Wrote") || !strings.Contains(got, "(+15 -3)") {
		t.Fatalf("unexpected write succeeded output: %q", got)
	}

	// Succeeded additions only (+42)
	outAdd := api.WriteOutput{Path: "pkg/newfile.go", Additions: 42}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outAdd)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(+42)") {
		t.Fatalf("expected '(+42)', got %q", got)
	}

	// Succeeded deletions only (-7)
	outDel := api.WriteOutput{Path: "pkg/newfile.go", Deletions: 7}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outDel)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(-7)") {
		t.Fatalf("expected '(-7)', got %q", got)
	}
}

func TestEditToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running
	toolRunning := state.ToolPart{
		ID:     "edit-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "edit-1",
			Name: "edit",
			Args: map[string]any{"path": "src/main.go"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Editing") || !strings.Contains(got, "main.go") {
		t.Fatalf("unexpected edit running output: %q", got)
	}

	// Succeeded (+3 -2) with 1 replacement
	outSingle := api.EditOutput{
		Path:         "src/main.go",
		Replacements: 1,
		Additions:    3,
		Deletions:    2,
	}
	outData, _ := json.Marshal(outSingle)
	toolSucceeded := state.ToolPart{
		ID:     "edit-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-e",
			Role:              api.RoleTool,
			ToolCallID:        "edit-2",
			Name:              "edit",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Edited") || !strings.Contains(got, "(+3 -2)") ||
		strings.Contains(got, "replacements") {
		t.Fatalf("unexpected single replacement output: %q", got)
	}

	// Succeeded (+10 -5, 4 replacements)
	outMulti := api.EditOutput{
		Path:         "src/main.go",
		Replacements: 4,
		Additions:    10,
		Deletions:    5,
	}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outMulti)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(+10 -5, 4 replacements)") {
		t.Fatalf("expected '(+10 -5, 4 replacements)', got %q", got)
	}

	// Replacements only without line count changes
	outReplOnly := api.EditOutput{
		Path:         "src/main.go",
		Replacements: 3,
	}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outReplOnly)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(3 replacements)") {
		t.Fatalf("expected '(3 replacements)', got %q", got)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	homeOutput := api.EditOutput{
		Path:         home + "/Projects/tasksmith/internal/cli/components/permission_prompt.go",
		Replacements: 1,
	}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, homeOutput)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))

	wantShort := "~/Projects/tasksmith/internal/cli/components"
	if strings.Contains(got, home) || !strings.Contains(got, wantShort) {
		t.Fatalf("expected shortened home path in edit receipt, got %q", got)
	}
}

func TestRemoveToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running
	toolRunning := state.ToolPart{
		ID:     "rm-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "rm-1",
			Name: "remove",
			Args: map[string]any{"path": "temp.txt"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Removing") || !strings.Contains(got, "temp.txt") {
		t.Fatalf("unexpected remove running output: %q", got)
	}

	// Succeeded (-25)
	out := api.RemoveOutput{
		Path:      "temp.txt",
		Deletions: 25,
	}
	outData, _ := json.Marshal(out)
	toolSucceeded := state.ToolPart{
		ID:     "rm-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-rm",
			Role:              api.RoleTool,
			ToolCallID:        "rm-2",
			Name:              "remove",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Removed") || !strings.Contains(got, "(-25)") {
		t.Fatalf("unexpected remove succeeded output: %q", got)
	}
}

func TestBashToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running with Description and Dir
	toolRunning := state.ToolPart{
		ID:     "bash-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "bash-1",
			Name: "bash",
			Args: map[string]any{
				"command":     "npm test",
				"description": "Run frontend tests",
				"dir":         "frontend",
			},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Running Run frontend tests") {
		t.Fatalf("expected running header with description, got %q", got)
	}

	if !strings.Contains(got, "⎿") || !strings.Contains(got, "npm test") || !strings.Contains(got, "(in frontend)") {
		t.Fatalf("expected command line with dir, got %q", got)
	}

	// Succeeded with duration (1.5s)
	outSucc := api.BashOutput{
		DurationMs: 1500,
		ExitCode:   0,
		Status:     "completed",
	}
	outData, _ := json.Marshal(outSucc)
	toolSucceeded := state.ToolPart{
		ID:     "bash-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-b",
			Role:              api.RoleTool,
			ToolCallID:        "bash-2",
			Name:              "bash",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Ran Run frontend tests") || !strings.Contains(got, "(1.5s)") {
		t.Fatalf("unexpected bash succeeded output: %q", got)
	}

	// Failed exit code (exit 1, 250ms)
	outFail := api.BashOutput{
		DurationMs: 250,
		ExitCode:   1,
		Status:     "failed",
	}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outFail)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(exit 1, 250ms)") {
		t.Fatalf("expected exit code and duration, got %q", got)
	}

	// Background task running
	outBg := api.BashOutput{
		TaskID: "task-bg-123",
		Status: "running",
	}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outBg)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "○ Running Run frontend tests") || !strings.Contains(got, "(background: task-bg-123)") {
		t.Fatalf("expected background task output, got %q", got)
	}

	// Multi-line description and command sanitization
	toolMultiline := state.ToolPart{
		ID:     "bash-3",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "bash-3",
			Name: "bash",
			Args: map[string]any{
				"command":     "echo 1\necho 2",
				"description": "Multi\nline desc",
			},
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolMultiline}))
	if !strings.Contains(got, "○ Running Multi line desc") {
		t.Fatalf("expected sanitized multi-line description, got %q", got)
	}

	if !strings.Contains(got, "echo 1 echo 2") {
		t.Fatalf("expected sanitized multi-line command, got %q", got)
	}
}

func TestWebFetchToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running
	toolRunning := state.ToolPart{
		ID:     "wf-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "wf-1",
			Name: "web_fetch",
			Args: map[string]any{"url": "https://example.com/api/data"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Fetching") || !strings.Contains(got, "https://example.com/api/data") {
		t.Fatalf("unexpected web_fetch running output: %q", got)
	}

	// Succeeded with status and content-type
	out := api.WebFetchOutput{
		URL:         "https://example.com/api/data",
		StatusCode:  200,
		ContentType: "application/json",
	}
	outData, _ := json.Marshal(out)
	toolSucceeded := state.ToolPart{
		ID:     "wf-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-wf",
			Role:              api.RoleTool,
			ToolCallID:        "wf-2",
			Name:              "web_fetch",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Fetched") || !strings.Contains(got, "(200, application/json)") {
		t.Fatalf("unexpected web_fetch succeeded output: %q", got)
	}

	// Status code only
	outCodeOnly := api.WebFetchOutput{StatusCode: 204}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outCodeOnly)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(204)") {
		t.Fatalf("expected '(204)', got %q", got)
	}

	// HTTP 404 (error status)
	outErr := api.WebFetchOutput{StatusCode: 404}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outErr)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(404)") {
		t.Fatalf("expected '(404)', got %q", got)
	}

	// Content-type with charset stripped
	outCharset := api.WebFetchOutput{
		StatusCode:  200,
		ContentType: "text/html; charset=utf-8",
	}
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, outCharset)

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(200, text/html)") {
		t.Fatalf("expected '(200, text/html)', got %q", got)
	}
}

func TestWebSearchToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running
	toolRunning := state.ToolPart{
		ID:     "ws-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "ws-1",
			Name: "web_search",
			Args: map[string]any{"query": "go generics"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Searching") || !strings.Contains(got, "go generics") {
		t.Fatalf("unexpected web_search running output: %q", got)
	}

	if strings.Contains(got, "results)") {
		t.Fatalf("running web_search should not show a result count: %q", got)
	}

	// Succeeded with results
	out := api.WebSearchOutput{
		Query: "go generics",
		Results: []api.WebSearchResult{
			{Title: "Go Generics", URL: "https://go.dev/blog/generics"},
			{Title: "Proposal", URL: "https://github.com/golang/proposal"},
		},
	}
	outData, _ := json.Marshal(out)
	toolSucceeded := state.ToolPart{
		ID:     "ws-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-ws",
			Role:              api.RoleTool,
			ToolCallID:        "ws-2",
			Name:              "web_search",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Searched") || !strings.Contains(got, "(2 results)") {
		t.Fatalf("unexpected web_search succeeded output: %q", got)
	}

	// Empty result set
	toolSucceeded.Response = updatedToolResponse(t, toolSucceeded.Response, api.WebSearchOutput{Query: "go generics"})

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "(0 results)") {
		t.Fatalf("expected '(0 results)', got %q", got)
	}

	// Failed call renders with the normalized output query
	failed := state.ToolPart{
		ID:     "ws-3",
		Status: state.ToolFailed,
		Call: &api.ToolCall{
			ID:   "ws-3",
			Name: "web_search",
			Args: map[string]any{"query": "  go   generics  "},
		},
		Response: &api.Message{
			ID:         "resp-ws-fail",
			Role:       api.RoleTool,
			ToolCallID: "ws-3",
			Name:       "web_search",
			IsError:    true,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: failed}))
	if !strings.Contains(got, "● Searched") || !strings.Contains(got, "go   generics") {
		t.Fatalf("unexpected failed web_search output: %q", got)
	}
}

func TestDownloadToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Running
	toolRunning := state.ToolPart{
		ID:     "dl-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "dl-1",
			Name: "download",
			Args: map[string]any{"path": "build/binary.tar.gz"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Downloading") || !strings.Contains(got, "binary.tar.gz") {
		t.Fatalf("unexpected download running output: %q", got)
	}

	// Succeeded
	out := api.DownloadOutput{
		Path:         "build/binary.tar.gz",
		BytesWritten: 2 * 1024 * 1024,
	}
	outData, _ := json.Marshal(out)
	toolSucceeded := state.ToolPart{
		ID:     "dl-2",
		Status: state.ToolSucceeded,
		Call:   toolRunning.Call,
		Response: &api.Message{
			ID:                "resp-dl",
			Role:              api.RoleTool,
			ToolCallID:        "dl-2",
			Name:              "download",
			StructuredContent: outData,
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolSucceeded}))
	if !strings.Contains(got, "● Downloaded") || !strings.Contains(got, "(2 MB)") {
		t.Fatalf("unexpected download succeeded output: %q", got)
	}
}

func TestTasksToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// Action "list" - running & succeeded
	toolList := state.ToolPart{
		ID:     "tasks-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "tasks-1",
			Name: "tasks",
			Args: map[string]any{"action": "list"},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolList}))
	if !strings.Contains(got, "○ Listing tasks") {
		t.Fatalf("expected '○ Listing tasks', got %q", got)
	}

	outList := api.TasksOutput{Tasks: make([]api.TasksTask, 3)}
	outData, _ := json.Marshal(outList)
	toolList.Status = state.ToolSucceeded
	toolList.Response = &api.Message{
		ID:                "resp-t-1",
		Role:              api.RoleTool,
		ToolCallID:        "tasks-1",
		Name:              "tasks",
		StructuredContent: outData,
	}

	got = render(MessageTool(MessageToolProps{Tool: toolList}))
	if !strings.Contains(got, "● Listed tasks (3 tasks)") {
		t.Fatalf("expected '● Listed tasks (3 tasks)', got %q", got)
	}

	// Action "status"
	toolStatus := state.ToolPart{
		ID:     "tasks-2",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tasks-2",
			Name: "tasks",
			Args: map[string]any{"action": "status", "task_id": "t-101"},
		},
		Response: &api.Message{
			ID:                "resp-t-2",
			Role:              api.RoleTool,
			ToolCallID:        "tasks-2",
			Name:              "tasks",
			StructuredContent: []byte(`{"status":"running"}`),
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolStatus}))
	if !strings.Contains(got, "● Checked task t-101 (running)") {
		t.Fatalf("expected checked task output, got %q", got)
	}

	// Action "kill"
	toolKill := state.ToolPart{
		ID:     "tasks-3",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tasks-3",
			Name: "tasks",
			Args: map[string]any{"action": "kill", "task_id": "t-101"},
		},
		Response: &api.Message{
			ID:                "resp-t-3",
			Role:              api.RoleTool,
			ToolCallID:        "tasks-3",
			Name:              "tasks",
			StructuredContent: []byte(`{"status":"canceled"}`),
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolKill}))
	if !strings.Contains(got, "● Killed task t-101 (canceled)") {
		t.Fatalf("expected killed task output, got %q", got)
	}

	// Action "send_input"
	toolInput := state.ToolPart{
		ID:     "tasks-4",
		Status: state.ToolSucceeded,
		Call: &api.ToolCall{
			ID:   "tasks-4",
			Name: "tasks",
			Args: map[string]any{"action": "send_input", "task_id": "t-101"},
		},
		Response: &api.Message{
			ID:         "resp-t-4",
			Role:       api.RoleTool,
			ToolCallID: "tasks-4",
			Name:       "tasks",
		},
	}

	got = render(MessageTool(MessageToolProps{Tool: toolInput}))
	if !strings.Contains(got, "● Sent input to t-101") {
		t.Fatalf("expected sent input output, got %q", got)
	}
}

func TestTodosToolWidget(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)

	// 1. Running state
	toolRunning := state.ToolPart{
		ID:     "todos-1",
		Status: state.ToolRunning,
		Call: &api.ToolCall{
			ID:   "todos-1",
			Name: "todos",
			Args: map[string]any{
				"todos": []any{
					map[string]any{"content": "T1", "status": "completed"},
					map[string]any{"content": "T2", "status": "in_progress"},
					map[string]any{"content": "T3", "status": "pending"},
				},
			},
		},
	}

	got := render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "○ Updating todos (1 done, 1 in progress, 1 pending)") {
		t.Fatalf("expected '○ Updating todos (1 done, 1 in progress, 1 pending)', got %q", got)
	}

	// 2. Succeeded state
	out := api.TodosOutput{
		Total:      3,
		Completed:  1,
		InProgress: 1,
		Pending:    1,
	}
	outData, _ := json.Marshal(out)
	toolRunning.Status = state.ToolSucceeded
	toolRunning.Response = &api.Message{
		ID:                "resp-todos-1",
		Role:              api.RoleTool,
		ToolCallID:        "todos-1",
		Name:              "todos",
		StructuredContent: outData,
	}

	got = render(MessageTool(MessageToolProps{Tool: toolRunning}))
	if !strings.Contains(got, "● Updated todos (1 done, 1 in progress, 1 pending)") {
		t.Fatalf("expected '● Updated todos (1 done, 1 in progress, 1 pending)', got %q", got)
	}
}

func TestTimelineEventBashCommand(t *testing.T) {
	t.Run("SuccessZeroExit", func(t *testing.T) {
		render := renderComponent(t, testStore(t), 100)
		entry := api.TimelineEntry{
			ID:   "cmd-1",
			Kind: api.TimelineKindCommand,
			Command: &api.CommandRecord{
				Command:  "echo hello",
				ExitCode: 0,
				Output:   "hello",
			},
		}

		got := render(TimelineEvent.Props(entry))
		if !strings.Contains(got, "! echo hello") {
			t.Fatalf("expected header '! echo hello', got %q", got)
		}

		if !strings.Contains(got, "⎿  hello") {
			t.Fatalf("expected body with prefix '⎿  hello', got %q", got)
		}

		if strings.Contains(got, "exit") {
			t.Fatalf("did not expect exit code for exit_code=0, got %q", got)
		}
	})

	t.Run("FailureNonZeroExit", func(t *testing.T) {
		render := renderComponent(t, testStore(t), 100)
		entry := api.TimelineEntry{
			ID:   "cmd-2",
			Kind: api.TimelineKindCommand,
			Command: &api.CommandRecord{
				Command:  "ls /nonexistent",
				ExitCode: 1,
				Output:   "ls: /nonexistent: No such file or directory",
			},
		}

		got := render(TimelineEvent.Props(entry))
		if !strings.Contains(got, "! ls /nonexistent (exit 1)") {
			t.Fatalf("expected header '! ls /nonexistent (exit 1)', got %q", got)
		}

		if !strings.Contains(got, "⎿  ls: /nonexistent: No such file or directory") {
			t.Fatalf("expected output body, got %q", got)
		}
	})

	t.Run("NonZeroExitEmptyOutput", func(t *testing.T) {
		render := renderComponent(t, testStore(t), 100)
		entry := api.TimelineEntry{
			ID:   "cmd-3",
			Kind: api.TimelineKindCommand,
			Command: &api.CommandRecord{
				Command:  "false",
				ExitCode: 1,
				Output:   "",
			},
		}

		got := render(TimelineEvent.Props(entry))
		if !strings.Contains(got, "! false (exit 1)") {
			t.Fatalf("expected header '! false (exit 1)', got %q", got)
		}

		if !strings.Contains(got, "⎿  (no output)") {
			t.Fatalf("expected '(no output)', got %q", got)
		}
	})
}

func TestMessageUserWithAttachmentsRendersPills(t *testing.T) {
	render := renderComponent(t, testStore(t), 100)
	msg := state.Message{
		ID:   "user-with-atts",
		Role: api.RoleUser,
		Parts: []state.MessagePart{
			{
				ID:   "text-1",
				Type: state.PartText,
				Text: &state.TextPart{Text: "Inspect @composer.go please"},
			},
		},
		Attachments: []api.Attachment{
			{
				Kind:   api.AttachmentFile,
				Ref:    "@composer.go",
				Target: "internal/cli/components/composer.go",
			},
		},
	}

	got := render(Message.Props(MessageProps{Message: msg}))
	if !strings.Contains(got, "composer.go") {
		t.Fatalf("expected rendered attachment pill label 'composer.go', got %q", got)
	}

	if strings.Contains(got, "@composer.go") {
		t.Fatalf("expected raw @composer.go to be replaced with pill in %q", got)
	}
}

func TestMessageThoughtClickExpandsAndHighlights(t *testing.T) {
	b := headless.New(80, 12)
	app := term.New(b, term.WithMouseMode(term.MouseModeTrack))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(TranscriptInteractiveCtx.Provider(true, MessageThought.Props(MessageThoughtProps{
		Key:  "th-1",
		Text: "First thought line.\nSecond thought detail.",
	})))
	env.Flush()

	if out := env.DumpText(); !strings.Contains(out, "● Thought (First thought line...)") ||
		strings.Contains(out, "Second thought detail.") {
		t.Fatalf("expected collapsed thought with ● icon, got:\n%s", out)
	}

	surf := b.LastFrame().Surface
	idleFG := surf.CellAt(2, 0).Fg

	// Hover turns header text white.
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      2,
		Y:      0,
		Action: mouse.ActionMove,
	})
	env.Flush()

	hoverFG := b.LastFrame().Surface.CellAt(2, 0).Fg
	if hoverFG == idleFG {
		t.Fatalf("expected header FG to highlight on hover (stayed %v)", hoverFG)
	}

	// Click expands and keeps the ● icon with white header.
	click := func() {
		app.ProcessRawEvent(&backend.RawMouseEvent{
			X:      2,
			Y:      0,
			Button: mouse.ButtonLeft,
			Action: mouse.ActionDown,
		})
		app.ProcessRawEvent(&backend.RawMouseEvent{
			X:      2,
			Y:      0,
			Button: mouse.ButtonLeft,
			Action: mouse.ActionUp,
		})
		env.Flush()
	}

	click()

	out := env.DumpText()
	if !strings.Contains(out, "● Thought") || !strings.Contains(out, "Second thought detail.") {
		t.Fatalf("expected expanded thought keeping ● icon, got:\n%s", out)
	}

	if got := b.LastFrame().Surface.CellAt(2, 0).Fg; got != hoverFG {
		t.Fatalf("expected expanded header FG %v, got %v", hoverFG, got)
	}

	// Second click collapses back.
	click()

	if out := env.DumpText(); strings.Contains(out, "Second thought detail.") {
		t.Fatalf("expected second click to collapse thought, got:\n%s", out)
	}
}
