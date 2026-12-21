package components_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/masterkeysrd/kite/core/clipboard"
	"github.com/masterkeysrd/kite/core/mouse"
	"github.com/masterkeysrd/kite/term"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/backend/headless"
	"github.com/masterkeysrd/kite/term/termtest"
	"github.com/masterkeysrd/kite/term/ui"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
	"github.com/masterkeysrd/tasksmith/test/testutil"
)

func TestMarkdownRenderMath(t *testing.T) {
	for source, want := range map[string]string{
		`(action) $\rightarrow$ output`:          "(action) → output",
		"`deny` $\\to$ `allow` $\\to$ `ask`":     "deny → allow → ask",
		`$1 - H(p)/\ln(2)$; $P \ge 0.95$`:        "1 - H(p)/ln(2); P ≥ 0.95",
		`# \(\alpha\)`:                           "α",
		`- $x_{10}$`:                             "• x₁₀",
		`> $\sqrt{x}$`:                           "√x",
		"| Heading |\n|---|\n| $\\frac{a}{b}$ |": "a/b",
		"before\n$$a^2+b^2=c^2$$\nafter":         "before\n\n  a²+b²=c²\n\nafter",
		"before\n\\[\nx_i\n\\]\nafter":           "before\n\n  xᵢ\n\nafter",
		"before\n$$\nx\ny\n$$\nafter":            "before\n\n  x\n  y\n\nafter",
		"before\n$$\nx^2$$\n\n## Explanation":    "before\n\n  x²\n\nExplanation",
		`Costs $0.01 to $0.05`:                   `Costs $0.01 to $0.05`,
		"Pay $5; use `$` for currency.":          "Pay $5; use $ for currency.",
		`$5+$10`:                                 `$5+$10`,
		`$HOME and $XDG_CONFIG_HOME`:             `$HOME and $XDG_CONFIG_HOME`,
		`\$escaped`:                              `\$escaped`,
		"`$\\rightarrow$`":                       `$\rightarrow$`,
		"```\n$\\rightarrow$\n```":               `$\rightarrow$`,
	} {
		out := testutils.TrimmedLinesText(
			testutils.Render(
				t,
				components.Markdown.Props(components.MarkdownProps{Source: source, PlainCodeBlocks: true}),
				80,
				12,
			),
		)
		if !strings.Contains(out, want) {
			t.Errorf("%q: got %q, want %q", source, out, want)
		}
	}
	env := testutils.NewEnv(t, 50, 4)

	out := env.Render(components.Markdown.Props(components.MarkdownProps{Source: `a$\mathbf{B}\mathtt{C}$ d`}))
	if out != "aBC d" {
		t.Fatalf("styled output: %q", out)
	}

	surface := env.Backend.LastFrame().Surface
	if surface.CellAt(1, 0).Style&backend.CellBold == 0 || surface.CellAt(2, 0).Bg == nil ||
		surface.CellAt(2, 0).Fg == surface.CellAt(0, 0).Fg {
		t.Errorf("missing math styles: %s", env.DumpANSI())
	}
}

func TestMarkdownRenderInlineLeaves(t *testing.T) {
	out := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{
		Source: "Email <user@example.org> and `literal` <i>tag</i>.",
	}), 80, 4)

	if want := "Email user@example.org and literal <i>tag</i>."; out != want {
		t.Errorf("inline text = %q, want %q", out, want)
	}
}

func TestMarkdown(t *testing.T) {
	t.Run("BasicParagraph", func(t *testing.T) {
		node := components.Markdown.Props(components.MarkdownProps{
			Source: "Hello, world! This is markdown.",
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for basic text")
		}
	})

	t.Run("Headers", func(t *testing.T) {
		source := "# Header 1\n## Header 2\n### Header 3"

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for headers")
		}
	})

	t.Run("StyledText", func(t *testing.T) {
		source := "This is **bold** and *italic* text."

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for bold and italic text")
		}
	})

	t.Run("UnorderedList", func(t *testing.T) {
		source := "- Item 1\n- Item 2\n- Item 3"

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for unordered list")
		}
	})

	t.Run("OrderedList", func(t *testing.T) {
		source := "1. First\n2. Second\n3. Third"

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for ordered list")
		}
	})

	t.Run("CodeBlocks", func(t *testing.T) {
		source := "Inline `code` here.\n\n```go\nfmt.Println(\"Hello\")\n```"

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for code blocks")
		}
	})

	t.Run("BlockquoteAndBreak", func(t *testing.T) {
		source := "> To be or not to be\n\n---\nDone."

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for blockquote and break")
		}
	})

	t.Run("Table", func(t *testing.T) {
		source := "| Header 1 | Header 2 |\n|---|---|\n| Row 1 Col 1 | Row 1 Col 2 |\n| Row 2 Col 1 | Row 2 Col 2 |"

		node := components.Markdown.Props(components.MarkdownProps{
			Source: source,
		})
		if node == nil {
			t.Fatal("Markdown component returned nil for table")
		}
	})
}

func TestMarkdownRender_ListPreservesInlineContent(t *testing.T) {
	env := renderMarkdownEnv(t, 80, 8, "- 📁 `internal/tui/components/markdown.go`\n- plain text")

	lines := nonEmptyLines(env.DumpText())
	if len(lines) < 2 {
		t.Fatalf("expected at least two rendered lines, got %q", env.DumpText())
	}

	if !strings.Contains(lines[0], "•") ||
		!strings.Contains(lines[0], "📁") ||
		!strings.Contains(lines[0], "internal/tui/components/markdown.go") {
		t.Fatalf("first list item lost inline content: %q", lines[0])
	}

	if !strings.Contains(lines[1], "• plain text") {
		t.Fatalf("second list item rendered unexpectedly: %q", lines[1])
	}
}

func TestMarkdownRender_ListCodeSpanKeepsInlineStyling(t *testing.T) {
	const codeText = "tasksmith.lock"

	env := renderMarkdownEnv(t, 80, 6, "- prefix `tasksmith.lock` suffix")

	lines := nonEmptyLines(env.DumpText())
	if len(lines) == 0 {
		t.Fatal("expected rendered markdown output")
	}

	idx := firstCellIndex(lines[0], codeText)
	if idx < 0 {
		t.Fatalf("expected inline code %q in rendered line %q", codeText, lines[0])
	}

	frame := env.Backend.LastFrame()
	if frame.Surface == nil {
		t.Fatal("expected a rendered framebuffer")
	}

	for offset := range len(codeText) {
		cell := frame.Surface.CellAt(idx+offset, 0)
		if cell.Bg == nil {
			t.Fatalf("inline code cell %d missing background styling", offset)
		}
	}
}

func TestMarkdownRender_LongUnbreakableWordWraps(t *testing.T) {
	longWord := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

	env := renderMarkdownEnv(t, 20, 8, longWord)

	text := env.DumpText()

	lines := nonEmptyLines(text)
	if len(lines) < 2 {
		t.Fatalf("expected long word to wrap into multiple lines, but got %d lines: %q", len(lines), text)
	}
}

func renderMarkdownEnv(t *testing.T, width, height int, source string) *testutils.Env {
	t.Helper()

	env := testutils.NewEnv(t, width, height)
	env.Render(components.Markdown.Props(components.MarkdownProps{Source: source}))

	return env
}

func nonEmptyLines(text string) []string {
	var lines []string

	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimRight(line, " ")
		if line != "" {
			lines = append(lines, line)
		}
	}

	return lines
}

func firstCellIndex(line, needle string) int {
	before, _, ok := strings.Cut(line, needle)
	if !ok {
		return -1
	}

	return utf8.RuneCountInString(before)
}

func TestMarkdownTablePathsAndProse(t *testing.T) {
	paths := []string{
		"term/element/", "term/style/", "term/backend/headless/", "term/backend/uv/", "term/error_boundary_test.go",
		"term/scheduler_lifecycle_test.go",
	}
	prose := strings.Repeat("The renderer should preserve readable paths alongside a long explanation. ", 4)

	source := "| Path | Description |\n| --- | --- |\n"
	for _, path := range paths {
		source += "| `" + path + "` | " + prose + "`style_test.go`: Optional checks. |\n"
	}

	for _, width := range []int{100, 120} {
		out := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{Source: source}), width, 60)
		for _, path := range paths {
			if !strings.Contains(out, " "+path+" ") {
				t.Errorf("broken path %q at width %d:\n%s", path, width, out)
			}
		}

		lines := nonEmptyLines(out)
		if len(lines) < 3 || strings.Count(lines[1], "─") != width-1 || strings.Count(lines[1], "┼") != 1 {
			t.Fatalf("expected one full-width header divider:\n%s", out)
		}

		if strings.ContainsAny(out, "┌┐└┘├┤┬┴") || strings.Count(out, "style_test.go:") != len(paths) {
			t.Fatalf("unexpected border or broken punctuation:\n%s", out)
		}

		for i, line := range lines {
			if i == 1 {
				continue
			}

			left, right, ok := strings.Cut(strings.TrimSpace(line), "│")
			if !ok || strings.Contains(right, "│") || right == "" || utf8.RuneCountInString(line) > width {
				t.Fatalf("invalid column divider at width %d: %q", width, line)
			}

			if i == 0 && left == "" {
				t.Fatalf("unexpected left border: %q", line)
			}
		}
	}
}

func TestMarkdownTableAlignment(t *testing.T) {
	source := "| Lefty | Middle | Right |\n| :--- | :---: | ---: |\n| L | CC | R |"

	out := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{Source: source}), 70, 8)

	want := "Lefty │ Middle │ Right\n───────┼────────┼───────\n L     │   CC   │     R"
	if testutils.TrimmedLinesText(out) != want {
		t.Fatalf("misaligned cells:\n%s", out)
	}
}

func TestMarkdownTableLongTokenSharesWidth(t *testing.T) {
	token := strings.Repeat("x", 105)
	source := "| File | Notes |\n| --- | --- |\n| `" + token + "` | Keeps the prose readable on multiple lines. |\n" +
		"| short | Next row |"
	env := renderMarkdownEnv(t, 48, 16, source)
	out := env.DumpText()

	if strings.Count(out, "x") != len(token)+1 || !strings.Contains(out, "Keeps the prose") {
		t.Fatalf("token clipped or prose crushed:\n%s", out)
	}

	var nextRow int

	for i, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "Next row") {
			nextRow = i
		}
	}

	surface := env.Backend.LastFrame().Surface
	header := surface.CellAt(1, 0)
	divider := surface.CellAt(1, 1)

	if header.Bg != nil || divider.Fg != theme.Get().Color.Text.Muted {
		t.Fatalf("unexpected header background %v or divider foreground %v", header.Bg, divider.Fg)
	}

	code := surface.CellAt(1, 2)
	if code.Bg != nil || code.Fg != theme.Get().Color.Text.Accent {
		t.Fatalf("table code should have only an accent foreground: %+v", code)
	}

	dividerX := firstCellIndex(strings.Split(out, "\n")[0], "│")
	if dividerX < 0 || surface.CellAt(dividerX, 0).Fg != divider.Fg || surface.CellAt(dividerX, 2).Fg != divider.Fg {
		t.Fatalf("expected muted vertical dividers in header and body:\n%s", out)
	}

	if nextRow <= 3 || header.Style&backend.CellBold == 0 || surface.CellAt(1, nextRow).Bg != nil {
		t.Fatalf("expected bold header and unfilled body row: row=%d header=%+v:\n%s", nextRow, header, out)
	}
}

func TestMarkdownTableCards(t *testing.T) {
	source := "| One | Two | Three | Four | Five |\n|---|---|---|---|---|\n| A | B | C | D | E |\n| F | G | H | I | J |"
	node := components.Markdown.Props(components.MarkdownProps{Source: source})

	out := testutils.Render(t, node, 45, 30)
	for _, entry := range []string{"One: A", "Two: B", "Three: C", "Four: D", "Five: E", "One: F", "Five: J"} {
		if !strings.Contains(out, entry) {
			t.Fatalf("missing card entry %q:\n%s", entry, out)
		}
	}

	if strings.ContainsAny(out, "│─┌┐└┘") || !strings.Contains(testutils.TrimmedLinesText(out), "Five: E\n\n") {
		t.Fatalf("expected two spaced cards:\n%s", out)
	}

	wide := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{Source: source}), 60, 20)
	if !strings.Contains(wide, "───") || strings.Contains(wide, "One: A") {
		t.Fatalf("expected grid at breakpoint:\n%s", wide)
	}
}

func TestMarkdownAttachmentContext(t *testing.T) {
	env := testutils.NewEnv(t, 60, 4)
	for _, label := range []string{"first", "second", "first"} {
		out := env.Render(components.Markdown.Props(components.MarkdownProps{
			Source:      "@ref",
			Attachments: []api.Attachment{{Kind: api.AttachmentSkill, Ref: "@ref", Target: label}},
		}))
		if !strings.Contains(out, label) {
			t.Fatalf("expected %s in %q", label, out)
		}
	}
}

func TestMarkdownMermaidBlock(t *testing.T) {
	source := "Here is a flow:\n\n```mermaid\ngraph LR\n  A[Client] --> B[BackgroundDaemonService]\n```\n"

	wide := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{
		Source: source,
	}), 80, 16)

	if !strings.Contains(wide, "Client") ||
		!strings.Contains(wide, "Daemon") ||
		!strings.Contains(wide, "┏") ||
		!strings.Contains(wide, "▶") ||
		strings.Contains(wide, "READONLY") {
		t.Fatalf("expected rendered mermaid diagram at wide width:\n%s", wide)
	}

	narrow := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{
		Source: source,
	}), 24, 20)

	if !strings.Contains(narrow, "graph LR") ||
		!strings.Contains(narrow, "A[Client] -->") ||
		strings.Contains(narrow, "▶") {
		t.Fatalf("expected CodeBlock fallback at narrow width:\n%s", narrow)
	}

	if normalized := normalizeAlertText(narrow); !strings.Contains(normalized, "Mermaid diagram needs at least") ||
		!strings.Contains(normalized, "(current: 24) — showing source.") {
		t.Fatalf("expected width fallback Alert notice at narrow width:\n%s", narrow)
	}

	plainNarrow := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{
		Source:          source,
		PlainCodeBlocks: true,
	}), 24, 16)

	if !strings.Contains(plainNarrow, "  graph LR") ||
		strings.Contains(plainNarrow, "    graph LR") ||
		!strings.Contains(plainNarrow, "\n┃ Mermaid diagram") {
		t.Fatalf("expected plain CodeBlock fallback with Alert at narrow width:\n%s", plainNarrow)
	}
}

func TestMarkdownMermaidQuotedEdgeLabels(t *testing.T) {
	source := strings.Join([]string{
		"```mermaid",
		"flowchart LR",
		`  UI["Client UI"] -->|"HTTP over Unix socket"| Daemon["Local daemon"]`,
		`  Daemon -->|"Live events over SSE"| UI`,
		"```",
	}, "\n")

	env := testutils.NewEnv(t, 120, 18)
	out := env.Render(components.Markdown.Props(components.MarkdownProps{
		Source: source,
	}))

	if strings.Contains(out, `"`) {
		t.Fatalf("expected outer edge-label quotes stripped in markdown mermaid block:\n%s", out)
	}

	for _, want := range []string{
		"Client UI",
		"Local daemon",
		"┃━ HTTP over Unix socket ━▶┃",
		" Live events over SSE ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in markdown mermaid output:\n%s", want, out)
		}
	}

	if strings.Contains(out, "HTTP━") || strings.Contains(out, "Live━") {
		t.Fatalf("horizontal connector bled through edge-label spaces:\n%s", out)
	}

	foundLabel := false

	for y, line := range strings.Split(out, "\n") {
		if x := firstCellIndex(line, "HTTP over Unix socket"); x >= 0 {
			cell := env.Backend.LastFrame().Surface.CellAt(x, y)
			if cell.Style&backend.CellItalic == 0 {
				t.Fatalf("expected italic edge label in markdown mermaid block:\n%s", out)
			}

			foundLabel = true

			break
		}
	}

	if !foundLabel {
		t.Fatalf("did not locate edge label coordinates in markdown mermaid output:\n%s", out)
	}
}

func TestMarkdownRender_CodeBlockWrapsLongLines(t *testing.T) {
	cmd := "open --stderr ~/kite-ime-open.log " +
		"/private/tmp/claude-501/workspace-session-work/a2589b5e-e123-4567/KiteIME.app"
	source := "```sh\n" + cmd + "\n```"

	for _, plain := range []bool{false, true} {
		out := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{
			Source:          source,
			PlainCodeBlocks: plain,
		}), 60, 12)

		lines := nonEmptyLines(out)
		if len(lines) < 2 {
			t.Fatalf("plain=%v: expected wrapped code block across multiple lines, got:\n%s", plain, out)
		}

		if !strings.Contains(out, "open --stderr") || !strings.Contains(out, "KiteIME.app") {
			t.Fatalf("plain=%v: expected full command preserved after wrapping, got:\n%s", plain, out)
		}
	}
}

func TestMarkdownRender_ListCodeBlockWrapsLongLines(t *testing.T) {
	source := "- Run this:\n\n  ```\n  /very/long/unbroken/path/segment/alpha/beta/gamma/delta/target.app\n  ```"

	out := testutils.Render(t, components.Markdown.Props(components.MarkdownProps{
		Source:          source,
		PlainCodeBlocks: true,
	}), 40, 12)

	if !strings.Contains(out, "• Run this:") || !strings.Contains(out, "target.app") {
		t.Fatalf("expected wrapped list code block to preserve tail, got:\n%s", out)
	}
}

func TestMarkdownLinkClickCopiesURL(t *testing.T) {
	clip := clipboard.NewMemory(clipboard.AllFormats)
	b := headless.New(60, 6)
	app := term.New(b, term.WithClipboard(clip))
	env := termtest.Bind(t, app, b)
	root := ui.CreateRoot(app.Document().Body())
	t.Cleanup(root.Unmount)

	root.Render(components.Markdown.Props(components.MarkdownProps{
		Source: "See [docs](https://example.com/guide) for details.",
	}))
	env.Flush()

	linkX, linkY := -1, -1

	for y, line := range strings.Split(env.DumpText(), "\n") {
		if idx := strings.Index(line, "docs"); idx >= 0 {
			linkX, linkY = idx+1, y
			break
		}
	}

	if linkY < 0 {
		t.Fatalf("missing link label in:\n%s", env.DumpText())
	}

	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      linkX,
		Y:      linkY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionDown,
	})
	app.ProcessRawEvent(&backend.RawMouseEvent{
		X:      linkX,
		Y:      linkY,
		Button: mouse.ButtonLeft,
		Action: mouse.ActionUp,
	})
	env.Flush()

	if !testutil.WaitUntil(2*time.Second, func() bool {
		env.Flush()
		return len(clip.RawItems()) == 1
	}) {
		t.Fatalf("timed out waiting for clipboard write; items = %v", clip.RawItems())
	}

	items := clip.RawItems()
	if string(items[0]["text/plain"]) != "https://example.com/guide" {
		t.Fatalf("clipboard items = %v, want %q", items, "https://example.com/guide")
	}
}
