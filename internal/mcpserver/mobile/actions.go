package mobile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type point struct{ x, y float64 }

func (d *device) point(ctx context.Context, ref string, x, y *float64) (point, error) {
	if ref != "" &&
		x == nil &&
		y == nil {
		r, err := d.resolve(ctx, ref)
		if err != nil {
			return point{}, err
		}

		f := r.node.Frame
		if f.Width <= 0 || f.Height <= 0 {
			return point{}, errors.New("element has no frame")
		}

		return point{f.X + f.Width/2, f.Y + f.Height/2}, nil
	}

	if ref != "" ||
		x == nil ||
		y == nil {
		return point{}, errors.New("expected a ref or both coordinates")
	}

	if *x < 0 || *y < 0 {
		return point{}, errors.New("negative coordinates")
	}

	return point{*x, *y}, nil
}

func (m *mobile) handleTap(ctx context.Context, in tapInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	p, err := d.point(ctx, in.Ref, in.X, in.Y)
	if err != nil {
		return nil, err
	}
	err = d.driver.Tap(ctx, d.ID, p.x, p.y, cmp.Or(in.Clicks, 1), in.Hold)

	return d.actionResult(ctx, fmt.Sprintf("tapped %g,%g", p.x, p.y), err)
}

func (d *device) swipePoints(ctx context.Context, in swipeInput) (point, point, error) {
	if in.Direction == "" {
		if in.Distance != 0 {
			return point{}, point{}, errors.New("distance requires direction")
		}

		from, err := d.point(ctx, in.FromRef, in.FromX, in.FromY)
		if err != nil {
			return point{}, point{}, err
		}
		to, err := d.point(ctx, in.ToRef, in.ToX, in.ToY)

		return from, to, err
	}

	if in.FromRef != "" ||
		in.ToRef != "" ||
		in.FromX != nil ||
		in.FromY != nil ||
		in.ToX != nil ||
		in.ToY != nil {
		return point{}, point{}, errors.New("specify direction or endpoints, not both")
	}

	_, size, err := d.driver.ReadTree(ctx, d.ID)
	if err != nil {
		return point{}, point{}, err
	}

	x := size.Width / 2
	y := size.Height / 2
	distance := cmp.Or(in.Distance, 0.6)
	var dx, dy float64

	switch in.Direction {
	case "up":
		dy = -min(y*distance, y-1)
	case "down":
		dy = min(y*distance, y-1)
	case "left":
		dx = -min(x*distance, x-1)
	case "right":
		dx = min(x*distance, x-1)
	}

	return point{x - dx, y - dy}, point{x + dx, y + dy}, nil
}

func (m *mobile) handleSwipe(ctx context.Context, in swipeInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	from, to, err := d.swipePoints(ctx, in)
	if err != nil {
		return nil, err
	}
	err = d.driver.Swipe(ctx, d.ID, from.x, from.y, to.x, to.y, cmp.Or(in.Duration, 300))

	return d.actionResult(ctx, fmt.Sprintf("swiped %g,%g to %g,%g", from.x, from.y, to.x, to.y), err)
}

func focusedPassword(n *driver.Node) bool {
	if n.Password && n.Focused {
		return true
	}

	return slices.ContainsFunc(n.Children, focusedPassword)
}

func (m *mobile) handleType(ctx context.Context, in typeInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}
	var password bool

	if in.Ref != "" {
		p, err := d.point(ctx, in.Ref, nil, nil)
		if err != nil {
			return nil, err
		}

		password = d.refs[in.Ref].node.Password
		if err := d.driver.Tap(ctx, d.ID, p.x, p.y, 1, 0); err != nil {
			return nil, err
		}
	} else {
		root, _, err := d.driver.ReadTree(ctx, d.ID)
		if err != nil {
			return nil, err
		}
		password = focusedPassword(root)
	}

	text := fmt.Sprintf("typed %d characters", utf8.RuneCountInString(in.Text))
	if password {
		text = "typed [redacted]"
	}
	err = d.driver.Type(ctx, d.ID, in.Text, in.Clear, in.Submit)

	return d.actionResult(ctx, text, err)
}

func (m *mobile) handleKey(ctx context.Context, in keyInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	for range cmp.Or(in.Repeat, 1) {
		if err := d.driver.Key(ctx, d.ID, in.Key); err != nil {
			return nil, err
		}
	}

	if in.Key == "home" || in.Key == "back" {
		d.invalidate()
	}

	return d.actionResult(ctx, "pressed "+in.Key, nil)
}

func contains(n *driver.Node, text string) bool {
	if n.Visible && (strings.Contains(n.Label, text) ||
		strings.Contains(value(n), text) ||
		strings.Contains(n.Hint, text)) {
		return true
	}

	for _, child := range n.Children {
		if contains(child, text) {
			return true
		}
	}

	return false
}

func (m *mobile) handleWait(ctx context.Context, in waitInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}
	start := time.Now()

	if err := driver.Pause(ctx, time.Duration(in.Duration)*time.Millisecond); err != nil {
		return nil, err
	}

	condition := "duration"

	if in.Text != "" || in.TextGone != "" {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(cmp.Or(in.Timeout, 30000))*time.Millisecond)
		defer cancel()
		condition = fmt.Sprintf("text=%q text_gone=%q", in.Text, in.TextGone)
		for {
			root, _, err := d.driver.ReadTree(ctx, d.ID)
			if err != nil {
				return nil, err
			}

			if (in.Text == "" || contains(root, in.Text)) && (in.TextGone == "" || !contains(root, in.TextGone)) {
				break
			}

			if err := driver.Pause(ctx, 150*time.Millisecond); err != nil {
				return nil, err
			}
		}
	}

	return textResult(fmt.Sprintf("matched %s in %dms", condition, time.Since(start).Milliseconds()), nil)
}
