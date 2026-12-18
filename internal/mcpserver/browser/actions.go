package browser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

func modifiers(names []string) (int, error) {
	mask := 0

	for _, name := range names {
		switch strings.ToLower(name) {
		case "alt", "option":
			mask |= 1
		case "control", "ctrl":
			mask |= 2
		case "meta", "cmd", "command":
			mask |= 4
		case "shift":
			mask |= 8
		default:
			return 0, fmt.Errorf("unknown modifier %q", name)
		}
	}

	return mask, nil
}

type point struct{ x, y float64 }

func (p *page) point(ctx context.Context, ref string, x, y *float64) (point, error) {
	if ref != "" {
		bounds, err := p.box(ctx, ref)
		if err != nil {
			return point{}, err
		}

		return point{(bounds[0] + bounds[4]) / 2, (bounds[1] + bounds[5]) / 2}, nil
	}

	if x == nil || y == nil {
		return point{}, errors.New("supply a ref or both x and y")
	}

	return point{*x, *y}, nil
}

func (p *page) mouseEvent(ctx context.Context, kind string, at point, mask int, event params) error {
	event["type"] = kind
	event["modifiers"] = mask
	event["x"] = at.x
	event["y"] = at.y

	return p.call(ctx, "Input.dispatchMouseEvent", event, nil)
}

func (p *page) click(ctx context.Context, input clickInput) (string, error) {
	mask, err := modifiers(input.Modifiers)
	if err != nil {
		return "", err
	}

	from, err := p.point(ctx, input.Ref, input.X, input.Y)
	if err != nil {
		return "", err
	}

	button := cmp.Or(input.Button, "left")
	for i := 1; i <= cmp.Or(input.Clicks, 1); i++ {
		event := params{"button": button, "clickCount": i}
		if err := p.mouseEvent(ctx, "mousePressed", from, mask, event); err != nil {
			return "", err
		}

		if err := p.mouseEvent(ctx, "mouseReleased", from, mask, event); err != nil {
			return "", err
		}
	}

	return fmt.Sprintf("click (%g,%g)", from.x, from.y), nil
}

func (p *page) hover(ctx context.Context, input hoverInput) (string, error) {
	from, err := p.point(ctx, input.Ref, input.X, input.Y)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("hover (%g,%g)", from.x, from.y), p.mouseEvent(ctx, "mouseMoved", from, 0, params{})
}

func (p *page) drag(ctx context.Context, input dragInput) (string, error) {
	mask, err := modifiers(input.Modifiers)
	if err != nil {
		return "", err
	}

	from, err := p.point(ctx, input.FromRef, input.FromX, input.FromY)
	if err != nil {
		return "", err
	}

	to, err := p.point(ctx, input.ToRef, input.ToX, input.ToY)
	if err != nil {
		return "", err
	}

	if err := p.mouseEvent(ctx, "mouseMoved", from, mask, params{}); err != nil {
		return "", err
	}

	event := params{"button": "left", "clickCount": 1}
	if err := p.mouseEvent(ctx, "mousePressed", from, mask, event); err != nil {
		return "", err
	}

	move := params{"button": "left", "buttons": 1}
	moveErr := p.mouseEvent(ctx, "mouseMoved", to, mask, move)
	releaseErr := p.mouseEvent(ctx, "mouseReleased", to, mask, event)

	return fmt.Sprintf("drag (%g,%g) to (%g,%g)", from.x, from.y, to.x, to.y), errors.Join(moveErr, releaseErr)
}

func (p *page) scroll(ctx context.Context, input scrollInput) (string, error) {
	if input.IntoView {
		element, err := p.resolve(input.Ref)
		if err != nil {
			return "", err
		}

		if err := p.call(ctx, "DOM.scrollIntoViewIfNeeded", params{"backendNodeId": element.backend}, nil); err != nil {
			return "", err
		}

		return p.position(ctx)
	}

	if input.Ref == "" &&
		input.X == nil &&
		input.Y == nil {
		input.X = new(float64(p.owner.width) / 2)
		input.Y = new(float64(p.owner.height) / 2)
	}

	from, err := p.point(ctx, input.Ref, input.X, input.Y)
	if err != nil {
		return "", err
	}

	delta := cmp.Or(input.Amount, 1) * 100
	var dx, dy int

	switch input.Direction {
	case "up":
		dy = -delta
	case "left":
		dx = -delta
	case "right":
		dx = delta
	default:
		dy = delta
	}

	if err := p.mouseEvent(ctx, "mouseWheel", from, 0, params{"deltaX": dx, "deltaY": dy}); err != nil {
		return "", err
	}

	return p.position(ctx)
}

func (p *page) position(ctx context.Context) (string, error) {
	value, err := p.evaluate(ctx, `({x:window.scrollX,y:window.scrollY})`)

	return "scroll " + value.String(), err
}

func pause(ctx context.Context, ms int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Duration(ms) * time.Millisecond):
		return nil
	}
}

func (p *page) key(ctx context.Context, chord string, hold int) error {
	parts := strings.Split(chord, "+")
	key := parts[len(parts)-1]

	mask, err := modifiers(parts[:len(parts)-1])
	if err != nil {
		return err
	}

	if key == "" {
		return errors.New("missing key")
	}
	codes := map[string]int{
		"Enter":      13,
		"Backspace":  8,
		"Tab":        9,
		"Escape":     27,
		"ArrowLeft":  37,
		"ArrowRight": 39,
		"ArrowUp":    38,
		"ArrowDown":  40,
		"Delete":     46,
		"Home":       36,
		"End":        35,
		" ":          32,
	}

	args := params{
		"type":                  "keyDown",
		"key":                   key,
		"modifiers":             mask,
		"windowsVirtualKeyCode": codes[key],
	}
	if key == "Enter" {
		args["text"] = "\r"
	}

	if utf8.RuneCountInString(key) == 1 {
		if len(key) == 1 {
			args["windowsVirtualKeyCode"] = int(strings.ToUpper(key)[0])
		}

		if mask&7 == 0 {
			args["text"] = key
		}
	}

	if err := p.call(ctx, "Input.dispatchKeyEvent", args, nil); err != nil {
		return err
	}

	if hold > 0 {
		err = pause(ctx, hold)
	}
	delete(args, "text")
	args["type"] = "keyUp"

	release, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()

	return errors.Join(err, p.call(release, "Input.dispatchKeyEvent", args, nil))
}

func (p *page) typeText(ctx context.Context, input typeInput) (string, error) {
	secret := false

	if input.Ref != "" {
		element, err := p.resolve(input.Ref)
		if err != nil {
			return "", err
		}

		secret = strings.EqualFold(element.role, "password")
		if err := p.call(ctx, "DOM.focus", params{"backendNodeId": element.backend}, nil); err != nil {
			return "", err
		}
	}

	value, err := p.evaluate(
		ctx,
		`document.activeElement?.type === 'password' || document.activeElement?.role === 'password'`,
	)
	if err != nil {
		return "", err
	}
	secret = secret || value.String() != "false"

	if input.Clear {
		const selectAll = `document.activeElement.select ?
			document.activeElement.select() : document.execCommand('selectAll')`
		if _, err := p.evaluate(ctx, selectAll); err != nil {
			return "", err
		}

		if err := p.key(ctx, "Backspace", 0); err != nil {
			return "", err
		}
	}

	if err := p.call(ctx, "Input.insertText", params{"text": input.Text}, nil); err != nil {
		return "", err
	}

	if input.Submit {
		if err := p.key(ctx, "Enter", 0); err != nil {
			return "", err
		}
	}

	if secret {
		return "typed [redacted]", nil
	}

	return fmt.Sprintf("typed %d characters", utf8.RuneCountInString(input.Text)), nil
}

func (p *page) wait(ctx context.Context, input waitInput) (string, error) {
	start := time.Now()

	checkText := input.Text != "" || input.TextGone != ""

	if input.Timeout == 0 && checkText {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}

	if err := pause(ctx, input.Duration); err != nil {
		return "", err
	}

	for checkText {
		value, err := p.evaluate(ctx, `document.body?.innerText || ''`)
		if err != nil {
			return "", err
		}

		text := value.String()
		textGone := input.TextGone == "" || !strings.Contains(text, input.TextGone)

		if strings.Contains(text, input.Text) && textGone {
			break
		}

		if err := pause(ctx, 100); err != nil {
			return "", err
		}
	}

	return fmt.Sprintf(
		"matched text=%q text_gone=%q after %d ms",
		input.Text,
		input.TextGone,
		time.Since(start).Milliseconds(),
	), nil
}

func (p *page) upload(ctx context.Context, input uploadFileInput) (string, error) {
	element, err := p.resolve(input.Ref)
	if err != nil {
		return "", err
	}

	names := make([]string, len(input.Paths))
	for i, path := range input.Paths {
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}

		info, err := os.Stat(abs)
		if err != nil {
			return "", err
		}

		if !info.Mode().IsRegular() {
			return "", errors.New("upload requires a regular file")
		}
		names[i] = fmt.Sprintf("%s (%d bytes)", info.Name(), info.Size())
		input.Paths[i] = abs
	}
	args := params{"backendNodeId": element.backend, "files": input.Paths}

	return strings.Join(names, ", "), p.call(ctx, "DOM.setFileInputFiles", args, nil)
}
