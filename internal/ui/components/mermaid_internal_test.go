package components

import (
	"strings"
	"testing"
)

func TestNormalizeVerticalArrowStubs(t *testing.T) {
	t.Run("AttachesUpArrowBelowBoxBottomBorder", func(t *testing.T) {
		raw := []string{
			"┌───────┐",
			"│ Node  │",
			"└───┬───┘",
			"    │    ",
			"    ▲    ",
			"    └────",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		normalizeVerticalArrowStubs(grid, boxes)

		got := gridToString(grid)
		want := strings.Join([]string{
			"┌───────┐",
			"│ Node  │",
			"└───┬───┘",
			"    ▲    ",
			"    │    ",
			"    └────",
		}, "\n")

		if got != want {
			t.Fatalf("up-arrow stub normalization mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("AttachesDownArrowAboveBoxTopBorder", func(t *testing.T) {
		raw := []string{
			"    ┌────",
			"    ▼    ",
			"    │    ",
			"┌───┴───┐",
			"│ Node  │",
			"└───────┘",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		normalizeVerticalArrowStubs(grid, boxes)

		got := gridToString(grid)
		want := strings.Join([]string{
			"    ┌────",
			"    │    ",
			"    ▼    ",
			"┌───┴───┐",
			"│ Node  │",
			"└───────┘",
		}, "\n")

		if got != want {
			t.Fatalf("down-arrow stub normalization mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})
}

func TestFlattenBoxPerimeterJunctions(t *testing.T) {
	t.Run("FlattensLeafBoxOutwardJunctions", func(t *testing.T) {
		raw := []string{
			"    │    ",
			"┌───┴───┐",
			"┤ Node  ├",
			"└───┬───┘",
			"    │    ",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		flattenBoxPerimeterJunctions(grid, boxes)

		got := gridToString(grid)
		want := strings.Join([]string{
			"    │    ",
			"┌───────┐",
			"│ Node  │",
			"└───────┘",
			"    │    ",
		}, "\n")

		if got != want {
			t.Fatalf("leaf box flattening mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("PreservesERInternalDividersWhileFlatteningOutwardLegs", func(t *testing.T) {
		raw := []string{
			"┌─────────────────┐",
			"│    CUSTOMER     │",
			"├─────┬──────┬────┼",
			"│ str │ id   │ PK │",
			"└─────┴──┬───┼────┘",
			"         │   │     ",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		flattenBoxPerimeterJunctions(grid, boxes)

		got := gridToString(grid)
		want := strings.Join([]string{
			"┌─────────────────┐",
			"│    CUSTOMER     │",
			"├─────┬──────┬────┤",
			"│ str │ id   │ PK │",
			"└─────┴──────┴────┘",
			"         │   │     ",
		}, "\n")

		if got != want {
			t.Fatalf("ER divider preservation mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("PreservesSubgraphOuterCrossings", func(t *testing.T) {
		raw := []string{
			"┌───────────────────┐          ",
			"│       Group       │          ",
			"│ ┌─────┐   ┌─────┐ │ ┌───────┐",
			"│ │ One ├──►│ Two ├─┼►│ Three │",
			"│ └─────┘   └─────┘ │ └───────┘",
			"└───────────────────┘          ",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		flattenBoxPerimeterJunctions(grid, boxes)

		got := gridToString(grid)
		want := strings.Join([]string{
			"┌───────────────────┐          ",
			"│       Group       │          ",
			"│ ┌─────┐   ┌─────┐ │ ┌───────┐",
			"│ │ One │──►│ Two │─┼►│ Three │",
			"│ └─────┘   └─────┘ │ └───────┘",
			"└───────────────────┘          ",
		}, "\n")

		if got != want {
			t.Fatalf("subgraph outer crossing mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})
}

func TestFlipGraphDirection(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
		wantOK bool
	}{
		{
			name:   "FlowchartLR",
			source: "flowchart LR\n  A --> B",
			want:   "flowchart TD\n  A --> B",
			wantOK: true,
		},
		{
			name:   "GraphRLWithSemicolonAndComments",
			source: "---\ntitle: Flow\n---\n%% comment\n  graph   RL;\n  A --> B",
			want:   "---\ntitle: Flow\n---\n%% comment\n  graph   BT;\n  A --> B",
			wantOK: true,
		},
		{
			name:   "FlowchartTDUnchanged",
			source: "flowchart TD\n  A --> B",
			wantOK: false,
		},
		{
			name:   "BareGraphUnchanged",
			source: "graph\n  A --> B",
			wantOK: false,
		},
		{
			name:   "SequenceDiagramUnchanged",
			source: "sequenceDiagram\n  A->>B: hi",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := flipGraphDirection(tc.source)
			if ok != tc.wantOK {
				t.Fatalf("flipGraphDirection ok = %v, want %v (got=%q)", ok, tc.wantOK, got)
			}

			if tc.wantOK && got != tc.want {
				t.Fatalf("flipGraphDirection mismatch:\ngot:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestUnquoteAndPadGraphEdgeLabels(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   `  UI["Client"] -->|"HTTP requests"| Daemon["Daemon"]`,
			want: `  UI["Client"] -->| HTTP requests | Daemon["Daemon"]`,
		},
		{
			in:   `  A -->|raw label| B`,
			want: `  A -->| raw label | B`,
		},
		{
			in:   `  A -->| already padded | B`,
			want: `  A -->| already padded | B`,
		},
		{
			in:   `  A["Foo | bar"] <-->|"Model | IO"| B["Baz"]`,
			want: `  A["Foo | bar"] <-->| Model | IO | B["Baz"]`,
		},
	}

	for _, tc := range cases {
		if got := unquoteGraphLineEdgeLabels(tc.in); got != tc.want {
			t.Fatalf("unquoteGraphLineEdgeLabels(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRelocateSeveredVerticalEdgeLabels(t *testing.T) {
	t.Run("RelocatesToTopHorizontalSegment", func(t *testing.T) {
		raw := []string{
			"   ▲                       ",
			"   └─────────────────────┐ ",
			"                         │ ",
			"                  tool call",
			"                         └────►",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		relocateSeveredVerticalEdgeLabels(grid, boxes, mermaidDiagramGraph)

		got := gridToString(grid)
		want := strings.Join([]string{
			"   ▲                           ",
			"   └───── tool call ─────┐     ",
			"                         │     ",
			"                         │     ",
			"                         └────►",
		}, "\n")

		if got != want {
			t.Fatalf("top horizontal relocation mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("RelocatesToBottomHorizontalSegmentWhenLonger", func(t *testing.T) {
		raw := []string{
			"       ▲                       ",
			"       └─────────┐             ",
			"                 │             ",
			"               calls           ",
			"                 └────────────►",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		relocateSeveredVerticalEdgeLabels(grid, boxes, mermaidDiagramGraph)

		got := gridToString(grid)
		want := strings.Join([]string{
			"       ▲                       ",
			"       └─────────┐             ",
			"                 │             ",
			"                 │             ",
			"                 └── calls ───►",
		}, "\n")

		if got != want {
			t.Fatalf("bottom horizontal relocation mismatch:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("SideShiftsBesideStemWhenHorizontalSegmentsTooShort", func(t *testing.T) {
		t.Run("ShiftsRightWhenSpaceAvailable", func(t *testing.T) {
			raw := []string{
				"   ▲         ",
				"   └──┐      ",
				"     ok      ",
				"      └──►   ",
			}

			grid := buildMermaidCellGrid(raw)
			boxes := detectMermaidBoxes(grid)

			relocateSeveredVerticalEdgeLabels(grid, boxes, mermaidDiagramGraph)

			got := gridToString(grid)
			want := strings.Join([]string{
				"   ▲         ",
				"   └──┐      ",
				"      │ ok   ",
				"      └──►   ",
			}, "\n")

			if got != want {
				t.Fatalf("right side-shift mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
		})

		t.Run("ShiftsLeftWhenRightBlocked", func(t *testing.T) {
			raw := []string{
				"       ▲     ┌───┐",
				"       └──┐  │ X │",
				"         ok  │   │",
				"          └─►└───┘",
			}

			grid := buildMermaidCellGrid(raw)
			boxes := detectMermaidBoxes(grid)

			relocateSeveredVerticalEdgeLabels(grid, boxes, mermaidDiagramGraph)

			got := gridToString(grid)
			want := strings.Join([]string{
				"       ▲     ┌───┐",
				"       └──┐  │ X │",
				"       ok │  │   │",
				"          └─►└───┘",
			}, "\n")

			if got != want {
				t.Fatalf("left side-shift mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	})

	t.Run("LeavesStraightVerticalEdgeCentered", func(t *testing.T) {
		raw := []string{
			"┌───────┐",
			"│ Start │",
			"└───────┘",
			"    │    ",
			"   ok    ",
			"    │    ",
			"    ▼    ",
			"┌───────┐",
			"│ Done  │",
			"└───────┘",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		relocateSeveredVerticalEdgeLabels(grid, boxes, mermaidDiagramGraph)

		got := gridToString(grid)
		want := strings.Join(raw, "\n")

		if got != want {
			t.Fatalf("straight vertical edge unexpectedly modified:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("NoOpWhenNeitherHorizontalNorSideSpaceFits", func(t *testing.T) {
		raw := []string{
			"┌───┐  ▲      ┌───┐",
			"│ A │  └──┐   │ B │",
			"│   │  long   │   │",
			"└───┘     └─► └───┘",
		}

		grid := buildMermaidCellGrid(raw)
		boxes := detectMermaidBoxes(grid)

		relocateSeveredVerticalEdgeLabels(grid, boxes, mermaidDiagramGraph)

		got := gridToString(grid)
		want := strings.Join(raw, "\n")

		if got != want {
			t.Fatalf("expected no-op when no horizontal or side space fits:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})
}

func gridToString(grid [][]rune) string {
	lines := make([]string, len(grid))

	for y, row := range grid {
		var b strings.Builder

		for _, r := range row {
			if r != mermaidWidePad {
				b.WriteRune(r)
			}
		}

		lines[y] = b.String()
	}

	return strings.Join(lines, "\n")
}
