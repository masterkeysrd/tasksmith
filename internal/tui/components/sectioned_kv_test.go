package components_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/masterkeysrd/kite/core/key"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
)

func TestSectionedKVLayoutAndSpacing(t *testing.T) {
	sections := []components.KVSection{
		{
			Title: "Posture",
			Rows: []components.SectionRow{
				{Key: "Mode:", Value: "native", Tone: components.ToneSuccess},
				{
					Key:        "Excluded commands:",
					Value:      "1",
					Tone:       components.ToneWarning,
					Suffix:     " (union of scopes)",
					SuffixTone: components.ToneMuted,
				},
				{
					Indent: 2,
					Spans: []components.SectionSpan{
						{Text: "allow ", Tone: components.ToneSuccess},
						{Text: "api.github.com", Tone: components.ToneDefault},
					},
				},
			},
		},
		{
			Title: "Filesystem",
			Rows: []components.SectionRow{
				{Key: "Working directory:", Value: "~/repo", Tone: components.ToneAccent},
				{Text: "/repo/.agents", Tone: components.ToneError, Indent: 2},
			},
		},
	}

	env := testutils.NewEnv(t, 80, 20)
	env.Render(components.SectionedKV.Props(components.SectionedKVProps{
		Sections:      sections,
		MinLabelWidth: 22,
		MaxHeight:     16,
		Standalone:    true,
	}))

	raw := testutils.SurfaceTextKeepBlanks(env.Backend)
	lines := testutils.TrimmedLines(raw)

	// Header immediately followed by first row (no blank line), and single
	// blank line between consecutive sections.
	if lines[0] != "Posture" {
		t.Fatalf("expected Posture heading on line 0, got %q:\n%s", lines[0], raw)
	}

	if !strings.HasPrefix(lines[1], "Mode:") || !strings.Contains(lines[1], "native") {
		t.Fatalf("expected Mode immediately below Posture heading, got %q:\n%s", lines[1], raw)
	}

	if lines[4] != "" || lines[5] != "Filesystem" {
		t.Fatalf("expected single blank line before Filesystem heading, got lines[4]=%q lines[5]=%q:\n%s",
			lines[4], lines[5], raw)
	}

	if !strings.Contains(raw, "  allow api.github.com") || !strings.Contains(raw, "  /repo/.agents") {
		t.Fatalf("missing multi-span or indented rows:\n%s", raw)
	}
}

func TestSectionedKVScrollingAndTruncation(t *testing.T) {
	rows := make([]components.SectionRow, 25)
	for i := range rows {
		rows[i] = components.SectionRow{
			Key:   fmt.Sprintf("Item %02d:", i),
			Value: fmt.Sprintf("value-%02d-with-extra-suffix", i),
			Tone:  components.ToneSuccess,
		}
	}

	env := testutils.NewEnv(t, 40, 14)
	env.Render(components.SectionedKV.Props(components.SectionedKVProps{
		Sections:   []components.KVSection{{Title: "Long", Rows: rows}},
		MaxHeight:  8,
		Width:      30,
		Standalone: true,
	}))

	out := env.Text()
	if !strings.Contains(out, "lines 1-8 of 26") || !strings.Contains(out, "…") {
		t.Fatalf("expected line counter and truncated text:\n%s", out)
	}

	if strings.Contains(out, "Item 24:") {
		t.Fatalf("expected tail row hidden before scrolling:\n%s", out)
	}

	out = env.Press(key.Key{Code: 'G', Text: "G"})
	if !strings.Contains(out, "Item 24:") {
		t.Fatalf("expected tail row visible after G:\n%s", out)
	}

	out = env.Press(key.Key{Code: 'g', Text: "g"})
	if strings.Contains(out, "Item 24:") || !strings.Contains(out, "lines 1-8 of 26") {
		t.Fatalf("expected top restored after g:\n%s", out)
	}
}
