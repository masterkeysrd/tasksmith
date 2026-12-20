package components_test

import (
	"image/color"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/masterkeysrd/kite/term/backend"
	"github.com/masterkeysrd/kite/term/style"
	"github.com/masterkeysrd/tasksmith/internal/tui/components"
	"github.com/masterkeysrd/tasksmith/internal/tui/testutils"
	"github.com/masterkeysrd/tasksmith/internal/ui/theme"
)

func findRuneCoords(text string, target rune) (int, int, bool) {
	for y, line := range strings.Split(text, "\n") {
		x := 0

		for _, r := range line {
			if r == target {
				return x, y, true
			}
			x++
		}
	}

	return 0, 0, false
}

func findSubstringCoords(text, needle string) (int, int, bool) {
	for y, line := range strings.Split(text, "\n") {
		before, _, ok := strings.Cut(line, needle)
		if !ok {
			continue
		}

		x := len([]rune(before))

		return x, y, true
	}

	return 0, 0, false
}

func assertCellForeground(t *testing.T, env *testutils.Env, out string, target rune, want color.Color, label string) {
	t.Helper()

	x, y, ok := findRuneCoords(out, target)
	if !ok {
		t.Fatalf("missing %s rune %q in rendered output:\n%s", label, target, out)
	}

	cell := env.Backend.LastFrame().Surface.CellAt(x, y)
	if cell.Fg != want {
		t.Fatalf("%s cell %q at (%d,%d) fg = %v, want %v\n%s", label, target, x, y, cell.Fg, want, out)
	}
}

func assertArrowCell(t *testing.T, env *testutils.Env, out string, target rune, want color.Color) {
	t.Helper()

	x, y, ok := findRuneCoords(out, target)
	if !ok {
		t.Fatalf("missing arrow rune %q in rendered output:\n%s", target, out)
	}

	cell := env.Backend.LastFrame().Surface.CellAt(x, y)
	if cell.Fg != want {
		t.Fatalf("arrow cell %q at (%d,%d) fg = %v, want %v\n%s", target, x, y, cell.Fg, want, out)
	}

	if cell.Style&backend.CellBold != 0 {
		t.Fatalf("arrow cell %q at (%d,%d) expected non-bold style\n%s", target, x, y, out)
	}
}

func normalizeAlertText(out string) string {
	cleaned := strings.ReplaceAll(out, "┃", " ")

	return strings.Join(strings.Fields(cleaned), " ")
}

func assertCellStyle(
	t *testing.T,
	env *testutils.Env,
	out string,
	needle string,
	wantFg color.Color,
	wantStyle backend.CellStyle,
	label string,
) {
	t.Helper()

	x, y, ok := findSubstringCoords(out, needle)
	if !ok {
		t.Fatalf("missing %s %q in rendered output:\n%s", label, needle, out)
	}

	cell := env.Backend.LastFrame().Surface.CellAt(x, y)
	if cell.Fg != wantFg {
		t.Fatalf("%s %q at (%d,%d) fg = %v, want %v\n%s", label, needle, x, y, cell.Fg, wantFg, out)
	}

	if wantStyle != 0 && cell.Style&wantStyle != wantStyle {
		t.Fatalf("%s %q at (%d,%d) style = %v, want flags %v\n%s", label, needle, x, y, cell.Style, wantStyle, out)
	}

	if wantStyle == 0 && cell.Style&backend.CellItalic != 0 {
		t.Fatalf("%s %q at (%d,%d) unexpectedly italic\n%s", label, needle, x, y, out)
	}
}

func assertNoDetachedUpArrowStub(t *testing.T, out string) {
	t.Helper()

	lines := strings.Split(out, "\n")
	grid := make([][]rune, len(lines))

	for i, line := range lines {
		grid[i] = []rune(line)
	}

	for y := 1; y < len(grid); y++ {
		for x, r := range grid[y] {
			if r != '▲' || x >= len(grid[y-1]) {
				continue
			}

			above := grid[y-1][x]
			if above == '┃' || above == '│' || above == '┆' || above == '┊' {
				t.Fatalf("detached vertical stub %q above ▲ at (%d,%d):\n%s", above, x, y, out)
			}
		}
	}
}

func assertContinuousVerticalElbowStem(t *testing.T, out, label string) {
	t.Helper()

	x, y, ok := findSubstringCoords(out, label)
	if !ok {
		t.Fatalf("missing relocated label %q in output:\n%s", label, out)
	}

	lines := strings.Split(out, "\n")
	row := []rune(lines[y])
	col := -1

	for i := x + len([]rune(label)); i < len(row); i++ {
		if row[i] == '┓' {
			col = i

			break
		}

		if row[i] != ' ' && row[i] != '━' {
			break
		}
	}

	if col < 0 {
		t.Fatalf("expected ┓ elbow corner to the right of %q on row %d:\n%s", label, y, out)
	}

	stemRows := 0
	cy := y + 1

	for cy < len(lines) {
		rRow := []rune(lines[cy])
		if col >= len(rRow) || rRow[col] != '┃' {
			break
		}

		stemRows++
		cy++
	}

	if stemRows == 0 || cy >= len(lines) {
		t.Fatalf("expected continuous ┃ stem below ┓ at col %d (stemRows=%d):\n%s", col, stemRows, out)
	}

	endRow := []rune(lines[cy])
	if col >= len(endRow) || endRow[col] != '┗' {
		t.Fatalf("expected stem at col %d to terminate at ┗ on row %d:\n%s", col, cy, out)
	}
}

func TestMermaidDiagramFlowchartsAndThemeColors(t *testing.T) {
	scheme := theme.Get()

	t.Run("GraphLR", func(t *testing.T) {
		source := "graph LR\n  A[Client] --> B[Daemon]"
		env := testutils.NewEnv(t, 80, 20)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		if strings.Contains(out, "\x1b") {
			t.Fatalf("rendered output contains raw ANSI escapes:\n%q", out)
		}

		for _, want := range []string{"Client", "Daemon", "┏", "┓", "┗", "┛", "━", "┃", "▶"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in graph LR output:\n%s", want, out)
			}
		}

		assertCellForeground(t, env, out, '┏', scheme.Color.Text.Secondary, "border")
		assertArrowCell(t, env, out, '▶', scheme.Color.Text.Accent)
		assertCellForeground(t, env, out, 'C', scheme.Color.Text.Primary, "text")
	})

	t.Run("FlowchartTD", func(t *testing.T) {
		source := "flowchart TD\n  Start[Start] -->|ok| Done[Done]"
		env := testutils.NewEnv(t, 80, 24)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		for _, want := range []string{"Start", "Done", "ok", "┏", "┓", "┗", "┛", "━", "┃", "▼"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in flowchart TD output:\n%s", want, out)
			}
		}

		assertCellForeground(t, env, out, '┏', scheme.Color.Text.Secondary, "border")
		assertArrowCell(t, env, out, '▼', scheme.Color.Text.Accent)
		assertCellForeground(t, env, out, 'S', scheme.Color.Text.Primary, "text")
		assertCellStyle(t, env, out, "ok", scheme.Color.Text.Secondary, backend.CellItalic, "edge label")
	})

	t.Run("MultiNodeFlowchartWithQuotedEdgeLabels", func(t *testing.T) {
		source := strings.Join([]string{
			"flowchart LR",
			`  UI["Terminal UI / headless CLI / editor"] ` +
				`-->|"HTTP requests over a Unix socket"| Daemon["Local daemon"]`,
			`  Daemon -->|"Live events over SSE"| UI`,
			`  Daemon --> Runtime["Workspace runtime"]`,
			`  Runtime --> Session["Session + Loom agent loop"]`,
			`  Runtime --> SQLite["SQLite journal and file timeline"]`,
			`  Session <-->|"Model requests and responses"| Gateway["Provider gateway"]`,
			`  Session <-->|"Tool calls and results"| Tools["Tools, permissions, sandbox"]`,
		}, "\n")

		env := testutils.NewEnv(t, 240, 24)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		if strings.Contains(out, `"`) {
			t.Fatalf("unexpected literal quote remained on rendered edge labels:\n%s", out)
		}

		expected := []string{
			"Terminal UI / headless CLI / editor",
			"Local daemon",
			"Workspace runtime",
			"Session + Loom agent loop",
			"SQLite journal and file timeline",
			"Provider gateway",
			"Tools, permissions, sandbox",
			"┃━ HTTP requests over a Unix socket ━▶┃",
			" Live events over SSE ",
			"┃◀━ Model requests and responses ━▶┃",
			"━ Tool calls and results ━",
		}

		for _, want := range expected {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in multi-node flowchart output:\n%s", want, out)
			}
		}

		for _, stub := range []string{"┳", "┻", "┣", "┫", "╋"} {
			if strings.Contains(out, stub) {
				t.Fatalf("unexpected outward T-junction stub %q on flowchart box perimeters:\n%s", stub, out)
			}
		}

		for _, bled := range []string{"HTTP━", "Live━", "Model━", "Tool━"} {
			if strings.Contains(out, bled) {
				t.Fatalf("horizontal connector bled into edge label (%q):\n%s", bled, out)
			}
		}

		assertNoDetachedUpArrowStub(t, out)
		assertContinuousVerticalElbowStem(t, out, "━ Tool calls and results ━")

		assertCellForeground(t, env, out, '┏', scheme.Color.Text.Secondary, "box border")
		assertArrowCell(t, env, out, '▶', scheme.Color.Text.Accent)
		assertArrowCell(t, env, out, '◀', scheme.Color.Text.Accent)
		assertArrowCell(t, env, out, '▲', scheme.Color.Text.Accent)

		assertCellStyle(t, env, out, "Terminal UI", scheme.Color.Text.Primary, 0, "node text")
		assertCellStyle(t, env, out, "Local daemon", scheme.Color.Text.Primary, 0, "node text")
		assertCellStyle(
			t,
			env,
			out,
			"HTTP requests over a Unix socket",
			scheme.Color.Text.Secondary,
			backend.CellItalic,
			"edge label",
		)
		assertCellStyle(
			t,
			env,
			out,
			"Live events over SSE",
			scheme.Color.Text.Secondary,
			backend.CellItalic,
			"edge label",
		)
		assertCellStyle(
			t,
			env,
			out,
			"Model requests and responses",
			scheme.Color.Text.Secondary,
			backend.CellItalic,
			"edge label",
		)
		assertCellStyle(
			t,
			env,
			out,
			"Tool calls and results",
			scheme.Color.Text.Secondary,
			backend.CellItalic,
			"edge label",
		)

		assertCellStyle(t, env, out, "━━▶", scheme.Color.Border.Focus, 0, "edge connector")
	})

	t.Run("PreservesNodeLabelQuotesAndPipes", func(t *testing.T) {
		source := strings.Join([]string{
			"%% preserve node labels and ignore comments -->|\"ignored\"|",
			"flowchart LR",
			`  A["Foo | bar"] -->|"first step"| B["Baz"]`,
		}, "\n")

		env := testutils.NewEnv(t, 120, 16)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		if !strings.Contains(out, "Foo | bar") || !strings.Contains(out, "first step") {
			t.Fatalf("expected preserved pipe in node label and unquoted edge label:\n%s", out)
		}

		if strings.Contains(out, `"first step"`) {
			t.Fatalf("edge label retained outer quotes:\n%s", out)
		}

		assertCellStyle(t, env, out, "Foo | bar", scheme.Color.Text.Primary, 0, "node text")
		assertCellStyle(t, env, out, "first step", scheme.Color.Text.Secondary, backend.CellItalic, "edge label")
	})

	t.Run("SubgraphHierarchy", func(t *testing.T) {
		source := strings.Join([]string{
			"flowchart LR",
			"  subgraph SG[Group]",
			"    A[One] --> B[Two]",
			"  end",
		}, "\n")

		env := testutils.NewEnv(t, 80, 20)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		assertCellStyle(t, env, out, "Group", scheme.Color.Text.Primary, 0, "subgraph title")
		assertCellStyle(t, env, out, "One", scheme.Color.Text.Primary, 0, "inner node")
		assertCellStyle(t, env, out, "Two", scheme.Color.Text.Primary, 0, "inner node")
		assertCellStyle(t, env, out, "━━▶", scheme.Color.Border.Focus, 0, "subgraph edge connector")
	})

	t.Run("StripsClassDefANSI", func(t *testing.T) {
		source := "graph LR\n  classDef highlight color:#ff5555\n  A[Alpha]:::highlight --> B[Beta]"
		env := testutils.NewEnv(t, 80, 20)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		if strings.Contains(out, "\x1b") || strings.Contains(out, "[38;2;") {
			t.Fatalf("classDef leaked raw ANSI escape into rendered output:\n%q", out)
		}

		for _, want := range []string{"Alpha", "Beta", "┏", "▶"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q after classDef ANSI stripping:\n%s", want, out)
			}
		}

		assertCellForeground(t, env, out, 'A', scheme.Color.Text.Primary, "text")
	})
}

func TestMermaidDiagramSequenceAndER(t *testing.T) {
	scheme := theme.Get()

	t.Run("SequenceDiagram", func(t *testing.T) {
		source := strings.Join([]string{
			"sequenceDiagram",
			"  participant U as User",
			"  participant A as Agent",
			"  U->>A: Prompt",
			"  A->>A: Think",
			"  A-->>U: Reply",
		}, "\n")

		env := testutils.NewEnv(t, 80, 30)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		expected := []string{
			"User", "Agent", "Prompt", "Think", "Reply",
			"┏", "┓", "┗", "┛", "━", "┃", "▶", "◀",
		}

		for _, want := range expected {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in sequenceDiagram output:\n%s", want, out)
			}
		}

		if !strings.ContainsAny(out, "╍┅┉") {
			t.Fatalf("expected heavy dashed sequence arrow glyph (╍, ┅, or ┉) distinct from solid ━:\n%s", out)
		}

		if strings.ContainsAny(out, "╌┄┈─│┌┐└┘") {
			t.Fatalf("unexpected light box-drawing glyph remained in sequenceDiagram output:\n%s", out)
		}

		if !strings.Contains(out, "┗━━━━━━┛") || !strings.Contains(out, "┗━━━━━━━┛") {
			t.Fatalf("expected flattened participant bottom walls without ┳:\n%s", out)
		}

		assertCellForeground(t, env, out, '┏', scheme.Color.Text.Secondary, "border")
		assertArrowCell(t, env, out, '▶', scheme.Color.Text.Accent)
		assertArrowCell(t, env, out, '◀', scheme.Color.Text.Accent)
		assertCellStyle(t, env, out, "User", scheme.Color.Text.Primary, 0, "participant")
		assertCellStyle(t, env, out, "Prompt", scheme.Color.Text.Secondary, backend.CellItalic, "message label")
		assertCellStyle(t, env, out, "━━━━▶", scheme.Color.Border.Focus, 0, "message connector")
	})

	t.Run("ERDiagram", func(t *testing.T) {
		source := strings.Join([]string{
			"erDiagram",
			"  CUSTOMER {",
			"    string id PK",
			"    string email",
			"  }",
			"  ORDER {",
			"    string id PK",
			"  }",
			`  CUSTOMER ||--o{ ORDER : "places an order"`,
		}, "\n")

		env := testutils.NewEnv(t, 100, 30)

		out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}))

		expected := []string{
			"CUSTOMER",
			"ORDER",
			"email",
			" places an order ",
			"┏",
			"┓",
			"┗",
			"┛",
			"━",
			"┃",
		}

		for _, want := range expected {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in erDiagram output:\n%s", want, out)
			}
		}

		if strings.Contains(out, `"`) {
			t.Fatalf("unexpected quote in erDiagram output:\n%s", out)
		}

		assertCellForeground(t, env, out, '┏', scheme.Color.Text.Secondary, "border")
		assertCellForeground(t, env, out, '┣', scheme.Color.Text.Secondary, "entity divider")

		if !strings.Contains(out, "┣━━━━━━━━┳━━━━━━━┳━━━━┫") {
			t.Fatalf("expected ER entity internal divider ┣━━━━━━━━┳━━━━━━━┳━━━━┫ intact:\n%s", out)
		}

		if strings.Contains(out, "┳") && strings.Contains(out, "┗━━━━━━━━┳") {
			t.Fatalf("unexpected outward ┳ stub on ER entity bottom wall:\n%s", out)
		}

		for line := range strings.SplitSeq(out, "\n") {
			if strings.HasPrefix(line, "┗") && strings.Contains(line, "┳") {
				t.Fatalf("unexpected outward ┳ stub on ER entity bottom wall %q:\n%s", line, out)
			}
		}

		assertCellStyle(t, env, out, "CUSTOMER", scheme.Color.Text.Primary, 0, "entity title")
		assertCellStyle(t, env, out, "email", scheme.Color.Text.Primary, 0, "entity attribute")
		assertCellStyle(
			t,
			env,
			out,
			"places an order",
			scheme.Color.Text.Secondary,
			backend.CellItalic,
			"relationship label",
		)
		assertCellStyle(t, env, out, "┗||━", scheme.Color.Border.Focus, 0, "relationship connector")
	})
}

func TestMermaidDiagramFallbacks(t *testing.T) {
	t.Run("NarrowMaxWidthOverride", func(t *testing.T) {
		source := "graph LR\n  A[VeryLongUpstreamNode] --> B[VeryLongDownstreamNode]"

		out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source:   source,
			MaxWidth: 20,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}), 90, 14)

		if !strings.Contains(out, "MERMAID") || !strings.Contains(out, "VeryLongUpstreamNode") ||
			strings.Contains(out, "▶") {
			t.Fatalf("expected raw CodeBlock fallback when MaxWidth=20:\n%s", out)
		}

		if !strings.Contains(out, "┃ Mermaid diagram needs at least 24 columns (current: 20) — showing source.") {
			t.Fatalf("expected width fallback Alert notice reporting min 24 cols at current: 20:\n%s", out)
		}

		if strings.Contains(out, "└\n\n┃") {
			t.Fatalf("expected Alert directly below CodeBlock without blank row:\n%s", out)
		}
	})

	t.Run("CompactPaddingRescuesLR", func(t *testing.T) {
		source := "flowchart LR\n  A[Alpha] --> B[Beta] --> C[Gamma]"

		out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source:   source,
			MaxWidth: 28,
			Fallback: components.CodeBlockProps{
				Code: source,
				Lang: "mermaid",
			},
		}), 60, 12)

		if strings.Contains(out, "MERMAID") || !strings.Contains(out, "▶") || strings.Contains(out, "▼") {
			t.Fatalf("expected compact padding to rescue flowchart LR while keeping horizontal layout:\n%s", out)
		}

		for _, want := range []string{"Alpha", "Beta", "Gamma", "┏━━━━━┓"} {
			if !strings.Contains(out, want) {
				t.Fatalf("missing %q in compact LR output:\n%s", want, out)
			}
		}
	})

	t.Run("OrientationFlipRescuesLRAndRL", func(t *testing.T) {
		t.Run("SixNodeFlowchartLRAt80Columns", func(t *testing.T) {
			source := strings.Join([]string{
				"flowchart LR",
				`  A["Client UI"] -->|"requests"| B["Local daemon"]`,
				`  B --> C["Workspace runtime"]`,
				`  C --> D["Session loop"]`,
				`  D <-->|"model"| E["Gateway"]`,
				`  D <-->|"tools"| F["Tools"]`,
			}, "\n")

			out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
				Source: source,
				Fallback: components.CodeBlockProps{
					Code: source,
					Lang: "mermaid",
				},
			}), 80, 40)

			if strings.Contains(out, "MERMAID") || !strings.Contains(out, "▼") || strings.Contains(out, "▶") {
				t.Fatalf("expected LR -> TD flip to render 6-node diagram at 80 columns:\n%s", out)
			}

			wantLabels := []string{
				"Client UI",
				"Local daemon",
				"Workspace runtime",
				"Session loop",
				"Gateway",
				"Tools",
			}

			for _, want := range wantLabels {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in flipped TD output:\n%s", want, out)
				}
			}
		})

		t.Run("SevenNodeArchitectureFlowchartLRAt110Columns", func(t *testing.T) {
			source := strings.Join([]string{
				"flowchart LR",
				`  UI["Terminal UI / headless CLI / editor"] ` +
					`-->|"HTTP requests over a Unix socket"| Daemon["Local daemon"]`,
				`  Daemon -->|"Live events over SSE"| UI`,
				`  Daemon --> Runtime["Workspace runtime"]`,
				`  Runtime --> Session["Session + Loom agent loop"]`,
				`  Runtime --> SQLite["SQLite journal and file timeline"]`,
				`  Session <-->|"Model requests and responses"| Gateway["Provider gateway"]`,
				`  Session <-->|"Tool calls and results"| Tools["Tools, permissions, sandbox"]`,
			}, "\n")

			out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
				Source: source,
				Fallback: components.CodeBlockProps{
					Code: source,
					Lang: "mermaid",
				},
			}), 110, 44)

			if strings.Contains(out, "MERMAID") || !strings.Contains(out, "▼") {
				t.Fatalf("expected LR -> TD flip to render wide 7-node diagram at 110 columns:\n%s", out)
			}

			for _, want := range []string{
				"Terminal UI / headless CLI / editor",
				"Provider gateway",
				"Tools, permissions, sandbox",
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in flipped architecture output:\n%s", want, out)
				}
			}
		})

		t.Run("FlowchartRLFlipsToBT", func(t *testing.T) {
			source := "flowchart RL\n  " +
				"A[UpstreamService] --> B[MiddleWorker] --> C[DownstreamStore] --> D[AuditArchive]"

			out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
				Source: source,
				Fallback: components.CodeBlockProps{
					Code: source,
					Lang: "mermaid",
				},
			}), 40, 32)

			if strings.Contains(out, "MERMAID") || !strings.Contains(out, "▼") || strings.Contains(out, "▶") {
				t.Fatalf("expected RL -> BT flip to render vertically at 40 columns:\n%s", out)
			}

			for _, want := range []string{"UpstreamService", "MiddleWorker", "DownstreamStore", "AuditArchive"} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in flipped BT output:\n%s", want, out)
				}
			}
		})
	})

	t.Run("NarrowViewportMarginCalculation", func(t *testing.T) {
		source := "graph LR\n  A[ClientServiceArchitectureLayer] --> " +
			"B[DaemonBackgroundRuntimeManagerOrchestratorWorker]"

		env := testutils.NewEnv(t, 50, 12)
		env.Rerender(components.MermaidDiagram.Props(components.MermaidDiagramProps{
			Source: source,
			Fallback: components.CodeBlockProps{
				Code:       source,
				Lang:       "mermaid",
				HideHeader: true,
				Compact:    true,
				Style:      style.S().PaddingLeft(2),
			},
			Style: style.S().MarginBottom(1).PaddingLeft(2),
		}))

		out := env.DumpText()
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")

		if len(lines) < 3 {
			t.Fatalf("expected code lines plus alert line:\n%s", out)
		}

		if !strings.HasPrefix(lines[0], "  graph LR") || strings.HasPrefix(lines[0], "    graph LR") {
			t.Fatalf("expected single 2-space indent on compact fallback code, got %q:\n%s", lines[0], out)
		}

		if !strings.HasPrefix(lines[2], "┃ Mermaid diagram needs at least ") {
			t.Fatalf("expected Alert flush at column 0 directly under code, got %q:\n%s", lines[2], out)
		}

		normalized := normalizeAlertText(out)
		if !strings.Contains(normalized, "needs at least 54 columns (current: 50) — showing source.") {
			t.Fatalf("expected accurate min 54 cols and current 50 viewport width in fallback notice:\n%s", out)
		}
	})

	t.Run("NarrowViewportBailoutForSequenceAndER", func(t *testing.T) {
		cases := []struct {
			name   string
			source string
			marker string
		}{
			{
				name: "sequenceDiagram",
				source: strings.Join([]string{
					"sequenceDiagram",
					"  Alice->>Bob: Long request payload",
					"  Bob-->>Alice: Long response payload",
				}, "\n"),
				marker: "Alice->>Bob",
			},
			{
				name: "erDiagram",
				source: strings.Join([]string{
					"erDiagram",
					"  CUSTOMER ||--o{ ORDER : places",
				}, "\n"),
				marker: "CUSTOMER ||--o{",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
					Source: tc.source,
					Fallback: components.CodeBlockProps{
						Code: tc.source,
						Lang: "mermaid",
					},
				}), 24, 18)

				if !strings.Contains(out, "MERMAID") || !strings.Contains(out, tc.marker) ||
					strings.Contains(out, "▶") {
					t.Fatalf("expected CodeBlock fallback at viewport width 24:\n%s", out)
				}

				normalized := normalizeAlertText(out)
				if !strings.Contains(normalized, "Mermaid diagram needs at least ") ||
					!strings.Contains(normalized, "(current: 24) — showing source.") {
					t.Fatalf("expected width Alert notice for %s at width 24:\n%s", tc.name, out)
				}
			})
		}
	})

	t.Run("UnsupportedAndMalformedFallbacks", func(t *testing.T) {
		cases := []struct {
			name   string
			source string
			marker string
		}{
			{
				name:   "gantt",
				source: "gantt\n  title Schedule\n  section Work\n  Task :a1, 2026-01-01, 3d",
				marker: "title Schedule",
			},
			{
				name:   "pie",
				source: "pie title Pets\n  \"Dogs\" : 50\n  \"Cats\" : 50",
				marker: "pie title Pets",
			},
			{
				name:   "classDiagram",
				source: "classDiagram\n  Animal <|-- Duck",
				marker: "Animal <|-- Duck",
			},
			{
				name:   "midstreamDanglingArrow",
				source: "graph TD\n  A -->",
				marker: "A -->",
			},
			{
				name:   "midstreamUnclosedBracket",
				source: "graph LR\n  A[Streaming",
				marker: "A[Streaming",
			},
			{
				name:   "malformedSequence",
				source: "sequenceDiagram\n  Alice->>",
				marker: "Alice->>",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				out := testutils.Render(t, components.MermaidDiagram.Props(components.MermaidDiagramProps{
					Source: tc.source,
					Fallback: components.CodeBlockProps{
						Code: tc.source,
						Lang: "mermaid",
					},
				}), 80, 14)

				if !strings.Contains(out, "MERMAID") || !strings.Contains(out, tc.marker) {
					t.Fatalf("expected CodeBlock fallback for %s:\n%s", tc.name, out)
				}

				if !strings.Contains(out, "┃ Mermaid diagram cannot be rendered — showing source.") {
					t.Fatalf("expected unsupported/malformed Alert notice for %s:\n%s", tc.name, out)
				}
			})
		}
	})
}

func TestMermaidLexerAndFallbackSyntaxColors(t *testing.T) {
	if lexers.Get("mermaid") == nil {
		t.Fatal("expected mermaid chroma lexer to be registered")
	}

	if lexers.Get("mmd") == nil {
		t.Fatal("expected mmd alias to resolve to mermaid chroma lexer")
	}

	scheme := theme.Get()
	source := strings.Join([]string{
		"%% architecture flow",
		"graph LR",
		`  A["Client"] --> B[Daemon]`,
	}, "\n")

	env := testutils.NewEnv(t, 80, 16)
	out := env.Render(components.MermaidDiagram.Props(components.MermaidDiagramProps{
		Source:   source,
		MaxWidth: 6,
		Fallback: components.CodeBlockProps{
			Code: source,
			Lang: "mermaid",
		},
	}))

	surface := env.Backend.LastFrame().Surface

	checkTokenColor := func(needle string, want color.Color, wantBold bool, label string) {
		t.Helper()

		x, y, ok := findSubstringCoords(out, needle)
		if !ok {
			t.Fatalf("missing %s %q in rendered fallback:\n%s", label, needle, out)
		}

		cell := surface.CellAt(x, y)
		if cell.Fg != want {
			t.Fatalf("%s %q fg = %v, want %v\n%s", label, needle, cell.Fg, want, out)
		}

		if wantBold && cell.Style&backend.CellBold == 0 {
			t.Fatalf("%s %q expected bold cell style\n%s", label, needle, out)
		}
	}

	checkTokenColor("%% architecture flow", scheme.Color.Syntax.Comment, false, "comment")
	checkTokenColor("graph", scheme.Color.Syntax.Keyword, true, "keyword")
	checkTokenColor("LR", scheme.Color.Syntax.Type, false, "direction type")
	checkTokenColor(`"Client"`, scheme.Color.Syntax.String, false, "string")
	checkTokenColor("-->", scheme.Color.Syntax.Operator, false, "arrow operator")
}
