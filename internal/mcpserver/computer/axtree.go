package computer

import (
	"fmt"
	"strings"

	"github.com/masterkeysrd/kite/x/osdrive"
)

const (
	defaultTreeDepth = 10
	maxTreeChars     = 50_000
)

type refEntry struct {
	windowID uint32
	node     osdrive.Node
}

func isInteractiveRole(role string) bool {
	switch strings.ToLower(role) {
	case "button", "textfield", "textarea", "checkbox", "radiobutton",
		"popupbutton", "combobox", "menu", "menuitem", "menubaritem",
		"tab", "tabgroup", "link", "slider", "incrementor", "disclosuretriangle",
		"cell", "row", "outline", "list", "switch", "toggle":
		return true
	default:
		return false
	}
}

func formatTree(
	tree *osdrive.Tree,
	windowID uint32,
	filter string,
	maxDepth int,
	shot shotState,
	allocRef func(refEntry) string,
) (string, bool) {
	if tree == nil || tree.Root == nil {
		return "(empty accessibility tree)", false
	}

	if maxDepth <= 0 {
		maxDepth = defaultTreeDepth
	}

	onlyInteractive := filter == "interactive"
	truncated := tree.Truncated

	var b strings.Builder

	var visit func(n *osdrive.Node, depth int)
	visit = func(n *osdrive.Node, depth int) {
		if n == nil || depth > maxDepth || b.Len() >= maxTreeChars {
			if b.Len() >= maxTreeChars {
				truncated = true
			}

			return
		}

		interactive := isInteractiveRole(n.Role) || len(n.Actions) > 0
		label := nodeLabel(n)
		include := !onlyInteractive || interactive || label != ""

		nextDepth := depth

		if include {
			ref := allocRef(refEntry{windowID: windowID, node: *n})

			line := formatNodeLine(depth, ref, n, label, shot)
			if b.Len()+len(line)+1 > maxTreeChars {
				truncated = true
				return
			}

			b.WriteString(line)
			b.WriteByte('\n')
			nextDepth = depth + 1
		}

		for _, child := range n.Children {
			visit(child, nextDepth)

			if b.Len() >= maxTreeChars {
				truncated = true
				return
			}
		}
	}

	visit(tree.Root, 0)

	if b.Len() == 0 {
		return "(no matching accessibility nodes)", truncated
	}

	if truncated {
		b.WriteString("… (truncated)\n")
	}

	return strings.TrimRight(b.String(), "\n"), truncated
}

func nodeLabel(n *osdrive.Node) string {
	for _, s := range []string{n.Title, n.Description, n.Value} {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed
		}
	}

	return ""
}

func formatNodeLine(depth int, ref string, n *osdrive.Node, label string, shot shotState) string {
	var b strings.Builder
	b.WriteString(strings.Repeat("  ", depth))
	fmt.Fprintf(&b, "[%s] %s", ref, n.Role)

	if n.Subrole != "" {
		fmt.Fprintf(&b, "(%s)", n.Subrole)
	}

	if label != "" {
		fmt.Fprintf(&b, " %q", label)
	}

	if n.Focused {
		b.WriteString(" [focused]")
	}

	if !n.Enabled {
		b.WriteString(" [disabled]")
	}

	if n.Bounds.Size.Width > 0 && n.Bounds.Size.Height > 0 {
		box := shot.toImage(n.Bounds)
		fmt.Fprintf(&b, " @(%d,%d %dx%d)", box[0], box[1], box[2]-box[0], box[3]-box[1])
	}

	if actions := cleanActions(n.Actions); len(actions) > 0 {
		fmt.Fprintf(&b, " actions=%s", strings.Join(actions, ","))
	}

	return b.String()
}

func cleanActions(raw []string) []string {
	var out []string

	for _, action := range raw {
		if strings.ContainsRune(action, '\n') {
			continue
		}

		if trimmed := strings.TrimSpace(action); trimmed != "" {
			out = append(out, trimmed)
		}
	}

	return out
}
