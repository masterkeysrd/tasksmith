package mobile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const textLimit = 50000
const notice = "\n[truncated]"

type reference struct {
	generation uint64
	node       *driver.Node
	path       []int
}

func stale(ref string) error {
	return fmt.Errorf("stale ref %q; call read_screen or find to refresh", ref)
}

func (d *device) resolve(ctx context.Context, ref string) (reference, error) {
	if _, err := d.currentApp(ctx); err != nil {
		return reference{}, err
	}

	r, ok := d.refs[ref]
	if !ok || r.generation != d.generation {
		return reference{}, stale(ref)
	}

	return r, nil
}

func value(n *driver.Node) string {
	if n.Password {
		return ""
	}

	return n.Value
}

func matches(n *driver.Node, tokens []string) bool {
	fields := strings.ToLower(strings.Join([]string{n.Role, n.Label, value(n), n.Hint, n.Identifier}, " "))
	for _, token := range tokens {
		if !strings.Contains(fields, token) {
			return false
		}
	}

	return true
}

func show(n *driver.Node, filter string) bool {
	if filter == "all" {
		return true
	}

	if !n.Visible {
		return false
	}

	if n.Interactive {
		return true
	}

	if filter == "interactive" {
		return false
	}

	return (n.Role != "group" &&
		n.Role != "") ||
		n.Label != "" ||
		n.Identifier != "" ||
		value(n) != ""
}

func line(n *driver.Node, ref string, indent int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s[%s] %s %q", strings.Repeat("  ", indent), ref, n.Role, n.Label)

	if v := value(n); v != "" && v != n.Label {
		fmt.Fprintf(&b, " value=%q", v)
	}

	if n.Identifier != "" {
		fmt.Fprintf(&b, " id=%q", n.Identifier)
	}

	if n.Hint != "" {
		fmt.Fprintf(&b, " hint=%q", n.Hint)
	}

	if n.Focused {
		b.WriteString(" focused")
	}

	if !n.Enabled {
		b.WriteString(" disabled")
	}

	return b.String() + "\n"
}

func (m *mobile) tree(ctx context.Context, in readScreenInput, query string) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	var scope reference
	if in.Ref != "" {
		scope, err = d.resolve(ctx, in.Ref)
	} else {
		_, err = d.currentApp(ctx)
	}

	if err != nil {
		return nil, err
	}
	d.invalidate()

	root, _, err := d.driver.ReadTree(ctx, d.ID)
	if err != nil {
		return nil, err
	}

	if in.Ref != "" {
		for _, i := range scope.path {
			if i >= len(root.Children) {
				return nil, stale(in.Ref)
			}
			root = root.Children[i]
		}

		if root.Role != scope.node.Role ||
			root.Identifier != scope.node.Identifier ||
			root.Label != scope.node.Label {
			return nil, stale(in.Ref)
		}
	}

	tokens := strings.Fields(strings.ToLower(query))
	var b strings.Builder
	chars := 0
	depth := cmp.Or(in.Depth, 15)
	depthTruncated := false

	var visit func(*driver.Node, []int, int)
	visit = func(n *driver.Node, path []int, indent int) {
		if chars > textLimit || (query != "" && len(d.refs) >= 20) {
			return
		}

		if query == "" && indent > depth {
			depthTruncated = true
			return
		}

		if show(n, in.Filter) &&
			(query == "" ||
				matches(n, tokens)) {
			m.nextRef++
			ref := fmt.Sprintf("e%d", m.nextRef)
			d.refs[ref] = reference{
				generation: d.generation,
				node:       n,
				path:       slices.Clone(path),
			}
			line := line(n, ref, indent)
			chars += utf8.RuneCountInString(line)
			b.WriteString(line)

			if query == "" {
				indent++
			}
		}

		for i, child := range n.Children {
			visit(child, append(path, i), indent)
		}
	}
	visit(root, scope.path, 0)

	text := strings.TrimSuffix(b.String(), "\n")
	if text == "" {
		if depthTruncated {
			text = fmt.Sprintf("(no matching elements within depth %d; pass a higher depth or filter=\"all\")", depth)
		} else {
			text = "(no matching elements)"
		}
	} else if utf8.RuneCountInString(text) > textLimit {
		text = string([]rune(text)[:textLimit-len(notice)]) + notice
	}

	return textResult(text, nil)
}

func (m *mobile) handleReadScreen(ctx context.Context, in readScreenInput) (*mcp.CallToolResult, error) {
	return m.tree(ctx, in, "")
}

func (m *mobile) handleFind(ctx context.Context, in findInput) (*mcp.CallToolResult, error) {
	if strings.TrimSpace(in.Query) == "" {
		return nil, errors.New("query must not be blank")
	}

	return m.tree(ctx, readScreenInput{DeviceID: in.DeviceID, Depth: 1 << 30}, in.Query)
}
