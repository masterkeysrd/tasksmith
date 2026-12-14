package components_test

import (
	"image/color"
	"strings"
	"testing"

	kx "github.com/masterkeysrd/kite/kitex"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/components"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func TestAlertTonesRenderThickBorderWithThemeColor(t *testing.T) {
	colors := theme.Get().Color

	for _, tc := range []struct {
		name       string
		tone       components.Tone
		icon       string
		wantBorder color.Color
		wantAccent color.Color
	}{
		{
			name:       "default",
			tone:       components.ToneDefault,
			icon:       "•",
			wantBorder: colors.Border.Default,
			wantAccent: colors.Text.Primary,
		},
		{
			name:       "muted",
			tone:       components.ToneMuted,
			icon:       "•",
			wantBorder: colors.Border.Subtle,
			wantAccent: colors.Text.Muted,
		},
		{
			name:       "accent",
			tone:       components.ToneAccent,
			icon:       "ℹ",
			wantBorder: colors.Border.Accent,
			wantAccent: colors.Text.Accent,
		},
		{
			name:       "success",
			tone:       components.ToneSuccess,
			icon:       "✔",
			wantBorder: colors.Border.Success,
			wantAccent: colors.Text.Success,
		},
		{
			name:       "warning",
			tone:       components.ToneWarning,
			icon:       "⚠",
			wantBorder: colors.Border.Warning,
			wantAccent: colors.Text.Warning,
		},
		{
			name:       "error",
			tone:       components.ToneError,
			icon:       "✖",
			wantBorder: colors.Border.Error,
			wantAccent: colors.Text.Error,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testutils.NewEnv(t, 40, 6)
			env.Render(components.Alert.Props(components.AlertProps{
				Tone:    tc.tone,
				Icon:    tc.icon,
				Title:   "Heading",
				Message: "Status message",
			}))

			frame := env.Backend.LastFrame().Surface
			if frame == nil {
				t.Fatal("expected rendered surface frame")
			}

			borderCell := frame.CellAt(0, 0)
			if borderCell.Content != "┃" {
				t.Fatalf("cell(0,0) = %q, want thick left bar ┃; output:\n%s", borderCell.Content, env.DumpText())
			}

			if borderCell.Fg != tc.wantBorder {
				t.Fatalf("border fg = %v, want %v", borderCell.Fg, tc.wantBorder)
			}

			iconCell := frame.CellAt(2, 0)
			if iconCell.Content != tc.icon {
				t.Fatalf("cell(2,0) = %q, want icon %q; output:\n%s", iconCell.Content, tc.icon, env.DumpText())
			}

			if iconCell.Fg != tc.wantAccent {
				t.Fatalf("icon fg = %v, want %v", iconCell.Fg, tc.wantAccent)
			}

			titleCell := frame.CellAt(4, 0)
			if titleCell.Content != "H" {
				t.Fatalf("cell(4,0) = %q, want first title char 'H'; output:\n%s", titleCell.Content, env.DumpText())
			}

			if titleCell.Fg != tc.wantAccent {
				t.Fatalf("title fg = %v, want %v", titleCell.Fg, tc.wantAccent)
			}

			msgCell := frame.CellAt(4, 1)
			if msgCell.Content != "S" {
				t.Fatalf("cell(4,1) = %q, want first message char 'S'; output:\n%s", msgCell.Content, env.DumpText())
			}

			if msgCell.Fg != colors.Text.Secondary {
				t.Fatalf("message fg = %v, want neutral secondary %v", msgCell.Fg, colors.Text.Secondary)
			}
		})
	}
}

func TestAlertInlineAndStackedLayouts(t *testing.T) {
	colors := theme.Get().Color

	t.Run("inline title and message", func(t *testing.T) {
		out := testutils.Render(t, components.Alert.Props(components.AlertProps{
			Tone:    components.ToneError,
			Title:   "Failure",
			Message: "Something broke",
			Inline:  true,
		}), 60, 4)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 1 || lines[0] != "┃ Failure: Something broke" {
			t.Fatalf("unexpected inline alert:\n%q", out)
		}
	})

	t.Run("inline with icon colors title in tone and message in secondary", func(t *testing.T) {
		env := testutils.NewEnv(t, 60, 4)
		env.Render(components.Alert.Props(components.AlertProps{
			Tone:    components.ToneError,
			Icon:    "✖",
			Title:   "Error",
			Message: "Something broke",
			Inline:  true,
		}))

		lines := testutils.TrimmedLines(strings.TrimSpace(env.DumpText()))
		if len(lines) != 1 || lines[0] != "┃ ✖ Error: Something broke" {
			t.Fatalf("unexpected inline icon alert: %q", lines)
		}

		frame := env.Backend.LastFrame().Surface
		if got := frame.CellAt(2, 0).Fg; got != colors.Text.Error {
			t.Fatalf("icon fg = %v, want %v", got, colors.Text.Error)
		}

		if got := frame.CellAt(4, 0).Fg; got != colors.Text.Error {
			t.Fatalf("title fg = %v, want %v", got, colors.Text.Error)
		}

		// "┃ ✖ Error: " is 11 display cells wide (┃=1, ' '=1, ✖=1, ' '=1, "Error: "=7).
		msgCell := frame.CellAt(11, 0)
		if msgCell.Content != "S" {
			t.Fatalf("cell(11,0) = %q, want 'S'; output:\n%s", msgCell.Content, env.DumpText())
		}

		if msgCell.Fg != colors.Text.Secondary {
			t.Fatalf("inline message fg = %v, want neutral secondary %v", msgCell.Fg, colors.Text.Secondary)
		}
	})

	t.Run("inline title only omits colon", func(t *testing.T) {
		out := testutils.Render(t, components.Alert.Props(components.AlertProps{
			Tone:   components.ToneAccent,
			Title:  "Notice",
			Inline: true,
		}), 40, 4)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 1 || lines[0] != "┃ Notice" {
			t.Fatalf("unexpected inline title-only alert:\n%q", out)
		}
	})

	t.Run("stacked title and message", func(t *testing.T) {
		out := testutils.Render(t, components.Alert.Props(components.AlertProps{
			Tone:    components.ToneWarning,
			Title:   "Warning",
			Message: "Check settings",
		}), 60, 6)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 2 || lines[0] != "┃ Warning" || lines[1] != "┃ Check settings" {
			t.Fatalf("unexpected stacked alert lines=%q:\n%s", lines, out)
		}
	})

	t.Run("inline custom children with icon gutter", func(t *testing.T) {
		out := testutils.Render(t, components.Alert.Props(
			components.AlertProps{
				Tone:   components.ToneAccent,
				Icon:   "ℹ",
				Inline: true,
			},
			term.Span(term.SpanProps{}, kx.Text("Tip: ")),
			term.Span(term.SpanProps{}, kx.Text("Run /review")),
		), 60, 4)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 1 || lines[0] != "┃ ℹ Tip: Run /review" {
			t.Fatalf("unexpected inline custom children alert: %q", lines)
		}
	})
}

func TestAlertCustomChildrenAndMarginBottom(t *testing.T) {
	out := testutils.Render(t, term.Box.Style(
		style.S().FlexDirection(style.FlexColumn),
		components.Alert.Props(
			components.AlertProps{
				Tone:         components.ToneAccent,
				Title:        "Ignored when children provided",
				MarginBottom: 1,
			},
			term.Span(term.SpanProps{}, kx.Text("Line one")),
			term.Span(term.SpanProps{}, kx.Text("Line two")),
		),
		term.Span(term.SpanProps{}, kx.Text("After alert")),
	), 50, 8)

	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}

	if len(lines) < 4 {
		t.Fatalf("expected alert lines + blank margin + following line, got %q", lines)
	}

	if lines[0] != "┃ Line one" || lines[1] != "┃ Line two" {
		t.Fatalf("unexpected custom child lines: %q", lines)
	}

	if lines[2] != "" || lines[3] != "After alert" {
		t.Fatalf("expected 1-row bottom margin before following sibling, got %q", lines)
	}

	if strings.Contains(out, "Ignored") {
		t.Fatalf("title/message should not render when children are provided: %q", out)
	}
}

func TestAlertWrapsInNarrowViewport(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tone   components.Tone
		icon   string
		title  string
		inline bool
		words  []string
	}{
		{
			name:   "stacked",
			tone:   components.ToneWarning,
			inline: false,
			words:  []string{"Warning:", "temperature", "unsupported", "model"},
		},
		{
			name:   "stacked with hanging icon gutter",
			tone:   components.ToneWarning,
			icon:   "⚠",
			inline: false,
			words:  []string{"Warning:", "temperature", "unsupported", "model"},
		},
		{
			name:   "inline",
			tone:   components.ToneWarning,
			inline: true,
			words:  []string{"Warning:", "temperature", "unsupported", "model"},
		},
		{
			name:   "inline with title",
			tone:   components.ToneError,
			title:  "Error",
			inline: true,
			words:  []string{"Error:", "temperature", "unsupported", "model"},
		},
		{
			name:   "inline with icon and title hanging indent",
			tone:   components.ToneError,
			icon:   "✖",
			title:  "Error",
			inline: true,
			words:  []string{"Error:", "temperature", "unsupported", "model"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := testutils.Render(t, components.Alert.Props(components.AlertProps{
				Tone:    tc.tone,
				Icon:    tc.icon,
				Title:   tc.title,
				Inline:  tc.inline,
				Message: "Warning: temperature is unsupported by this model",
			}), 24, 10)

			for _, word := range tc.words {
				if !strings.Contains(out, word) {
					t.Fatalf("wrapped alert lost %q:\n%s", word, out)
				}
			}

			lines := testutils.TrimmedLines(out)
			if len(lines) < 2 {
				t.Fatalf("expected wrapped alert across multiple lines:\n%s", out)
			}

			if tc.icon != "" {
				wantFirst := "┃ " + tc.icon + " "
				if !strings.HasPrefix(lines[0], wantFirst) {
					t.Fatalf("line 0 = %q, want prefix %q;\n%s", lines[0], wantFirst, out)
				}

				for i, line := range lines[1:] {
					if !strings.HasPrefix(line, "┃   ") {
						t.Fatalf("line %d = %q, want hanging indent prefix %q;\n%s", i+1, line, "┃   ", out)
					}

					if strings.HasPrefix(line, "┃    ") {
						t.Fatalf("line %d = %q, over-indented past hanging gutter;\n%s", i+1, line, out)
					}
				}
			} else {
				for i, line := range lines {
					if !strings.HasPrefix(line, "┃ ") || strings.HasPrefix(line, "┃  ") {
						t.Fatalf("line %d = %q, want padded border prefix %q;\n%s", i, line, "┃ ", out)
					}
				}
			}
		})
	}
}

func TestAlertMultilineMessagePreservesNewlines(t *testing.T) {
	t.Run("renders explicit lines on distinct rows under thick border", func(t *testing.T) {
		out := testutils.Render(t, components.Alert.Props(components.AlertProps{
			Tone:    components.ToneWarning,
			Message: "First sentence.\nSecond sentence continues here.",
		}), 80, 6)

		lines := testutils.TrimmedLines(out)
		if len(lines) != 2 ||
			lines[0] != "┃ First sentence." ||
			lines[1] != "┃ Second sentence continues here." {
			t.Fatalf("unexpected multiline alert lines=%q:\n%s", lines, out)
		}
	})

	t.Run("wraps each explicit line cleanly in narrow viewport", func(t *testing.T) {
		out := testutils.Render(t, components.Alert.Props(components.AlertProps{
			Tone:    components.ToneWarning,
			Message: "Alpha beta gamma\nDelta epsilon zeta",
		}), 16, 8)

		lines := testutils.TrimmedLines(out)
		if len(lines) < 4 {
			t.Fatalf("expected two explicit lines to wrap onto 4+ rows, got %q:\n%s", lines, out)
		}

		if !strings.HasPrefix(lines[0], "┃ Alpha") {
			t.Fatalf("line 0 = %q, want prefix %q:\n%s", lines[0], "┃ Alpha", out)
		}

		deltaRow := -1

		for i, line := range lines {
			if !strings.HasPrefix(line, "┃ ") || strings.HasPrefix(line, "┃  ") {
				t.Fatalf("line %d = %q, want padded border prefix %q:\n%s", i, line, "┃ ", out)
			}

			if strings.HasPrefix(line, "┃ Delta") {
				deltaRow = i
			}
		}

		if deltaRow < 2 {
			t.Fatalf("expected second explicit line to start on row >= 2, got %d in %q", deltaRow, lines)
		}
	})
}
