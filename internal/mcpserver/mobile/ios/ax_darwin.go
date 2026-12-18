//go:build darwin

package ios

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

func number(n int) objc.ID { return send(class("NSNumber"), "numberWithInteger:", n) }

func (dev device) request(ctx context.Context, obj objc.ID, kind int, key string, value objc.ID) (objc.ID, error) {
	const method = "sendAccessibilityRequestAsync:completionQueue:completionHandler:"

	if err := ctx.Err(); err != nil {
		return 0, err
	}

	if obj == 0 ||
		value == 0 ||
		!responds(dev.obj, method) {
		return 0, errors.New("simulator accessibility unavailable")
	}
	req := send(class("AXPTranslatorRequest"), "requestWithTranslation:", obj)

	params := send(class("NSDictionary"), "dictionaryWithObject:forKey:", value, nsString(key))
	if req == 0 || params == 0 {
		return 0, errors.New("cannot construct accessibility request")
	}
	send(req, "setRequestType:", kind)
	send(req, "setClientType:", 0)
	send(req, "setParameters:", params)

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := make(chan objc.ID)

	block := objc.NewBlock(func(_ objc.Block, response objc.ID) {
		send(response, "retain")

		select {
		case done <- response:
		case <-ctx.Done():
			send(response, "release")
		}
	})
	defer block.Release()
	send(dev.obj, method, req, dev.queue, block)

	select {
	case <-ctx.Done():
		return 0, fmt.Errorf("accessibility request: %w", ctx.Err())
	case response := <-done:
		if response == 0 {
			return 0, errors.New("empty accessibility response")
		}
		send(response, "autorelease")

		if code := send(response, "error"); code != 0 {
			return 0, fmt.Errorf("accessibility error %d", code)
		}

		return response, nil
	}
}

func (dev device) frontmost(ctx context.Context) (objc.ID, error) {
	obj := send(class("AXPTranslationObject"), "new")
	defer send(obj, "release")

	response, err := dev.request(ctx, obj, 4, "displayId", number(0))
	if err != nil {
		return 0, err
	}

	root := send(response, "translationResponse")
	if root == 0 {
		return 0, errors.New("no frontmost accessibility application")
	}

	return root, nil
}

func (dev device) attributes(ctx context.Context, obj objc.ID, ids ...int) (map[int]objc.ID, error) {
	list := send(class("NSMutableArray"), "array")
	for _, id := range ids {
		send(list, "addObject:", number(id))
	}

	response, err := dev.request(ctx, obj, 5, "attributes", list)
	if err != nil {
		return nil, err
	}
	data := send(response, "resultData")
	attrs := make(map[int]objc.ID, len(ids))

	switch {
	case responds(data, "objectForKey:"):
		for _, id := range ids {
			attrs[id] = send(data, "objectForKey:", number(id))
		}
	case responds(data, "objectAtIndex:"):
		for i, id := range ids {
			if i >= int(send(data, "count")) {
				break
			}
			attrs[id] = send(data, "objectAtIndex:", i)
		}
	default:
		return nil, errors.New("unexpected accessibility attribute response")
	}

	return attrs, nil
}

func (*simulator) ForegroundApp(ctx context.Context, id string) (string, error) {
	var bundle string

	err := withDevice(ctx, id, func(dev device) error {
		root, err := dev.frontmost(ctx)
		if err != nil {
			return err
		}

		attrs, err := dev.attributes(ctx, root, 6)
		if err != nil {
			return err
		}
		bundle = text(attrs[6])

		return nil
	})
	if err != nil || strings.EqualFold(bundle, "com.apple.springboard") {
		return "", ctx.Err()
	}

	return bundle, nil
}

type identity struct{ pid, object objc.ID }

type tree struct {
	device
	seen map[identity]bool
}

func (t tree) read(ctx context.Context, obj objc.ID, depth int) (*driver.Node, error) {
	if !responds(obj, "objectID") ||
		depth > 64 ||
		len(t.seen) >= 2048 {
		return nil, nil
	}

	key := identity{send(obj, "pid"), send(obj, "objectID")}
	if t.seen[key] {
		return nil, nil
	}
	t.seen[key] = true

	values, err := t.attributes(ctx, obj, 21, 45, 51, 33, 53, 25, 23, 27, 28, 42, 66, 77, 119, 8)
	if err != nil {
		return nil, err
	}
	role := int(send(values[45], "integerValue"))
	sub := int(send(values[51], "integerValue"))
	node := roleNode(role, sub)
	node.Label = text(values[33])
	node.Identifier = text(values[25])
	node.Hint = cmp.Or(text(values[23]), text(values[42]))
	node.Enabled = send(values[27], "boolValue") != 0

	node.Focused = send(values[28], "boolValue") != 0
	if !node.Password {
		node.Value = text(values[53])
	}

	if frame := values[21]; responds(frame, "rectValue") {
		node.Frame = objc.Send[driver.Rect](frame, objc.RegisterName("rectValue"))
		f := node.Frame
		node.Visible = f.Width > 0 &&
			f.Height > 0 &&
			f.X < t.size.Width &&
			f.Y < t.size.Height &&
			f.X+f.Width > 0 &&
			f.Y+f.Height > 0
	}

	children := values[8]
	for i := range min(2048, int(send(children, "count"))) {
		child, err := t.read(ctx, send(children, "objectAtIndex:", i), depth+1)
		if err != nil {
			return nil, err
		}

		if child != nil {
			node.Children = append(node.Children, child)
		}
	}

	return node, nil
}

func (*simulator) ReadTree(ctx context.Context, id string) (*driver.Node, driver.ScreenSize, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var node *driver.Node
	var size driver.ScreenSize
	err := withDevice(ctx, id, func(dev device) error {
		root, err := dev.frontmost(ctx)
		if err != nil {
			return err
		}
		size = dev.size
		t := tree{dev, make(map[identity]bool)}

		node, err = t.read(ctx, root, 0)
		if err == nil && node == nil {
			return errors.New("missing accessibility root")
		}

		return err
	})

	return node, size, err
}
