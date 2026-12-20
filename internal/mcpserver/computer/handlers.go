package computer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/masterkeysrd/kite/x/osdrive"
	"github.com/masterkeysrd/tasksmith/internal/core/imgutils"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}
}

func jsonResult(v any) (*mcp.CallToolResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}

	return textResult(string(data)), nil
}

func (c *computer) ensureHostLock() error {
	if c.hostLock != nil {
		return nil
	}

	f, err := acquireHostLock(c.lockPath)
	if err != nil {
		return err
	}

	c.hostLock = f

	return nil
}

func (c *computer) footer() string {
	app, err := c.driver.Frontmost()
	if err != nil {
		return "[focused: unavailable]"
	}

	wins, err := c.driver.Windows(osdrive.WindowOptions{PID: app.PID})
	if err == nil && len(wins) > 0 {
		w := wins[0]
		return fmt.Sprintf("[window %d] %s — %s", w.ID, app.Name, w.Title)
	}

	return fmt.Sprintf("[pid %d] %s", app.PID, app.Name)
}

func (c *computer) parseDisplayID(raw string) (uint32, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		val = strings.TrimSpace(c.display)
	}

	if val == "" {
		return 0, nil
	}

	id, err := strconv.ParseUint(val, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid display_id %q: expected unsigned integer", val)
	}

	return uint32(id), nil
}

func (c *computer) resolveWindow(windowID uint32, appFilter string) (osdrive.Window, error) {
	wins, err := c.driver.Windows(osdrive.WindowOptions{})
	if err != nil {
		return osdrive.Window{}, err
	}

	if windowID != 0 {
		for _, w := range wins {
			if uint32(w.ID) == windowID {
				return w, nil
			}
		}

		return osdrive.Window{}, fmt.Errorf("window %d: %w", windowID, osdrive.ErrNotFound)
	}

	if trimmed := strings.TrimSpace(appFilter); trimmed != "" {
		needle := strings.ToLower(trimmed)
		for _, w := range wins {
			if strings.Contains(strings.ToLower(w.Owner.Name), needle) ||
				strings.Contains(strings.ToLower(w.Owner.BundleID), needle) {
				return w, nil
			}
		}

		return osdrive.Window{}, fmt.Errorf("no window matching app %q: %w", appFilter, osdrive.ErrNotFound)
	}

	front, err := c.driver.Frontmost()
	if err != nil {
		return osdrive.Window{}, err
	}

	for _, w := range wins {
		if w.Owner.PID == front.PID {
			return w, nil
		}
	}

	return osdrive.Window{}, fmt.Errorf("no visible window for frontmost app %q: %w", front.Name, osdrive.ErrNotFound)
}

func (c *computer) resolveRef(ref string) (refEntry, error) {
	entry, ok := c.refs[strings.TrimSpace(ref)]
	if !ok {
		return refEntry{}, fmt.Errorf("stale or unknown ref %q; call read_window first", ref)
	}

	return entry, nil
}

func visibleCenter(node, win osdrive.Rect) (osdrive.Point, bool) {
	x0 := max(node.Origin.X, win.Origin.X)
	y0 := max(node.Origin.Y, win.Origin.Y)
	x1 := min(node.Origin.X+node.Size.Width, win.Origin.X+win.Size.Width)
	y1 := min(node.Origin.Y+node.Size.Height, win.Origin.Y+win.Size.Height)

	if x1 <= x0 || y1 <= y0 {
		return osdrive.Point{}, false
	}

	return osdrive.Point{X: (x0 + x1) / 2, Y: (y0 + y1) / 2}, true
}

func (c *computer) resolvePoint(ref string, x, y *float64) (osdrive.Point, uint32, error) {
	if ref != "" {
		entry, err := c.resolveRef(ref)
		if err != nil {
			return osdrive.Point{}, 0, err
		}

		if entry.windowID != 0 {
			win, winErr := c.resolveWindow(entry.windowID, "")
			if winErr == nil && win.Bounds.Size.Width > 0 && win.Bounds.Size.Height > 0 {
				pt, ok := visibleCenter(entry.node.Bounds, win.Bounds)
				if !ok {
					return osdrive.Point{}, 0, fmt.Errorf("ref %q is outside window %d bounds", ref, entry.windowID)
				}

				return pt, entry.windowID, nil
			}
		}

		return entry.node.Center(), entry.windowID, nil
	}

	if x == nil || y == nil {
		return osdrive.Point{}, 0, errors.New("specify either ref or both x and y")
	}

	pt, err := c.shot.toGlobal(*x, *y)
	if err != nil {
		return osdrive.Point{}, 0, err
	}

	return pt, c.shot.windowID, nil
}

func (c *computer) openGuardedSession(windowID uint32) (InputSession, error) {
	if err := c.ensureHostLock(); err != nil {
		return nil, err
	}

	if windowID != 0 {
		win, err := c.resolveWindow(windowID, "")
		if err == nil {
			return c.driver.OpenSession(win.Owner.PID)
		}
	}

	front, err := c.driver.Frontmost()
	if err != nil {
		return nil, err
	}

	return c.driver.OpenSession(front.PID)
}

func (c *computer) handleStatus(_ context.Context, _ statusInput) (*mcp.CallToolResult, error) {
	perms := c.driver.Check()

	type displayInfo struct {
		ID     uint32  `json:"id"`
		Main   bool    `json:"main"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
		Scale  float64 `json:"scale"`
	}

	var displayErr string
	var displayList []displayInfo

	displays, err := c.driver.Displays()
	if err != nil {
		displayErr = err.Error()
	} else {
		displayList = make([]displayInfo, len(displays))
		for i, d := range displays {
			displayList[i] = displayInfo{
				ID:     uint32(d.ID),
				Main:   d.Main,
				Width:  d.Bounds.Size.Width,
				Height: d.Bounds.Size.Height,
				Scale:  d.Scale,
			}
		}
	}

	payload := struct {
		OS              string        `json:"os"`
		Displays        []displayInfo `json:"displays"`
		DisplayError    string        `json:"display_error,omitempty"`
		Accessibility   bool          `json:"accessibility"`
		ScreenRecording bool          `json:"screen_recording"`
		Unlocked        bool          `json:"unlocked"`
		Hints           []string      `json:"hints,omitempty"`
		LockHeld        bool          `json:"lock_held"`
		LockPath        string        `json:"lock_path"`
	}{
		OS:              runtime.GOOS,
		Displays:        displayList,
		DisplayError:    displayErr,
		Accessibility:   perms.Accessibility,
		ScreenRecording: perms.ScreenRecording,
		Unlocked:        perms.Unlocked,
		Hints:           permissionHints(perms),
		LockHeld:        c.hostLock != nil,
		LockPath:        c.lockPath,
	}

	return jsonResult(payload)
}

func (c *computer) handleListWindows(_ context.Context, in listWindowsInput) (*mcp.CallToolResult, error) {
	wins, err := c.driver.Windows(osdrive.WindowOptions{})
	if err != nil {
		return nil, err
	}

	front, _ := c.driver.Frontmost()
	needle := strings.ToLower(strings.TrimSpace(in.App))

	type boundsInfo struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	}

	type windowInfo struct {
		WindowID uint32     `json:"window_id"`
		App      string     `json:"app"`
		BundleID string     `json:"bundle_id,omitempty"`
		Title    string     `json:"title"`
		PID      int        `json:"pid"`
		Bounds   boundsInfo `json:"bounds"`
		Focused  bool       `json:"focused"`
	}

	out := make([]windowInfo, 0, len(wins))

	for _, w := range wins {
		if needle != "" &&
			!strings.Contains(strings.ToLower(w.Owner.Name), needle) &&
			!strings.Contains(strings.ToLower(w.Owner.BundleID), needle) {
			continue
		}

		out = append(out, windowInfo{
			WindowID: uint32(w.ID),
			App:      w.Owner.Name,
			BundleID: w.Owner.BundleID,
			Title:    w.Title,
			PID:      w.Owner.PID,
			Bounds: boundsInfo{
				X:      w.Bounds.Origin.X,
				Y:      w.Bounds.Origin.Y,
				Width:  w.Bounds.Size.Width,
				Height: w.Bounds.Size.Height,
			},
			Focused: front.PID > 0 && w.Owner.PID == front.PID,
		})
	}

	return jsonResult(out)
}

func (c *computer) handleReadWindow(_ context.Context, in readWindowInput) (*mcp.CallToolResult, error) {
	win, err := c.resolveWindow(in.WindowID, "")
	if err != nil {
		return nil, err
	}

	depth := in.Depth
	if depth <= 0 {
		depth = defaultTreeDepth
	}

	tree, err := c.driver.ReadTree(win, osdrive.ReadOptions{MaxDepth: depth})
	if err != nil {
		return nil, fmt.Errorf("read_window: %w", err)
	}

	c.refs = make(map[string]refEntry)
	c.nextRef = 0

	allocRef := func(entry refEntry) string {
		c.nextRef++
		id := fmt.Sprintf("e%d", c.nextRef)
		c.refs[id] = entry

		return id
	}

	filter := cmp.Or(in.Filter, "interactive")
	body, _ := formatTree(tree, uint32(win.ID), filter, depth, c.shot, allocRef)
	header := fmt.Sprintf("[window %d] %s — %s\n", win.ID, win.Owner.Name, win.Title)

	return textResult(header + body), nil
}

func (c *computer) handleScreenshot(ctx context.Context, in screenshotInput) (*mcp.CallToolResult, error) {
	displayID, err := c.parseDisplayID(in.DisplayID)
	if err != nil {
		return nil, err
	}

	format := cmp.Or(strings.ToLower(strings.TrimSpace(in.Format)), "png")
	if format != "png" && format != "jpeg" {
		return nil, fmt.Errorf("invalid format %q: expected png or jpeg", in.Format)
	}

	res, err := c.driver.Capture(ctx, CaptureRequest{
		DisplayID: displayID,
		WindowID:  in.WindowID,
		Mode:      "window",
		Format:    format,
		MaxWidth:  c.maxWidth,
	})
	if err != nil {
		return nil, err
	}

	c.shot = shotState{
		displayID:    res.DisplayID,
		windowID:     res.WindowID,
		bounds:       res.Bounds,
		width:        res.Width,
		height:       res.Height,
		nativeWidth:  res.NativeWidth,
		nativeHeight: res.NativeHeight,
		coordScale:   float64(res.Width) / math.Max(1, float64(res.NativeWidth)),
		displayScale: res.Scale,
	}

	meta := fmt.Sprintf(
		"%dx%d native=%dx%d bounds=(%g,%g %gx%g) scale=%g",
		res.Width,
		res.Height,
		res.NativeWidth,
		res.NativeHeight,
		res.Bounds.Origin.X,
		res.Bounds.Origin.Y,
		res.Bounds.Size.Width,
		res.Bounds.Size.Height,
		res.Scale,
	)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: meta},
			&mcp.ImageContent{Data: res.Data, MIMEType: res.MIMEType},
		},
	}, nil
}

func (c *computer) handleZoom(ctx context.Context, in zoomInput) (*mcp.CallToolResult, error) {
	if in.Region[0] >= in.Region[2] || in.Region[1] >= in.Region[3] {
		return nil, fmt.Errorf("empty or reversed zoom region %v", in.Region)
	}

	if !c.shot.valid() {
		return nil, errors.New("no active screenshot; call screenshot before zoom")
	}

	req := CaptureRequest{
		Format:   "png",
		MaxWidth: 0,
	}

	switch {
	case strings.TrimSpace(in.DisplayID) != "":
		displayID, err := c.parseDisplayID(in.DisplayID)
		if err != nil {
			return nil, err
		}

		req.DisplayID = displayID
	case c.shot.windowID != 0:
		req.WindowID = c.shot.windowID
		req.Mode = "window"
	default:
		req.DisplayID = c.shot.displayID
	}

	// Capture native resolution without downscaling, then crop using image-space coords.
	res, err := c.driver.Capture(ctx, req)
	if err != nil {
		return nil, err
	}

	scale := float64(c.shot.width) / math.Max(1, float64(res.NativeWidth))

	cropped, err := imgutils.CropRegion(res.Data, "png", in.Region, scale, 0)
	if err != nil {
		return nil, err
	}

	meta := fmt.Sprintf(
		"zoom %v -> %dx%d (native=%dx%d)",
		in.Region,
		cropped.Width,
		cropped.Height,
		cropped.NativeWidth,
		cropped.NativeHeight,
	)

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: meta},
			&mcp.ImageContent{Data: cropped.Data, MIMEType: cropped.MIMEType},
		},
	}, nil
}

func (c *computer) handleFocusWindow(_ context.Context, in focusWindowInput) (*mcp.CallToolResult, error) {
	if err := c.ensureHostLock(); err != nil {
		return nil, err
	}

	win, err := c.resolveWindow(in.WindowID, in.App)
	if err != nil {
		return nil, err
	}

	if err := c.driver.Focus(win); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("focused [window %d] %s — %s", win.ID, win.Owner.Name, win.Title)), nil
}

func (c *computer) handleClick(_ context.Context, in clickInput) (*mcp.CallToolResult, error) {
	btn, err := parseButton(in.Button)
	if err != nil {
		return nil, err
	}

	clicks := cmp.Or(in.Clicks, 1)
	if clicks < 1 || clicks > 3 {
		return nil, fmt.Errorf("invalid clicks %d: expected 1..3", clicks)
	}

	mod, err := parseModifiers(in.Modifiers)
	if err != nil {
		return nil, err
	}

	pt, winID, err := c.resolvePoint(in.Ref, in.X, in.Y)
	if err != nil {
		return nil, err
	}

	sess, err := c.openGuardedSession(winID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Mouse(osdrive.MouseEvent{
		Position: pt,
		Button:   btn,
		Action:   osdrive.Click,
		Mod:      mod,
		Count:    clicks,
	}); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("clicked (%g, %g) button=%s clicks=%d\n%s",
		pt.X, pt.Y, cmp.Or(in.Button, "left"), clicks, c.footer())), nil
}

func (c *computer) handleMove(_ context.Context, in moveInput) (*mcp.CallToolResult, error) {
	pt, winID, err := c.resolvePoint(in.Ref, in.X, in.Y)
	if err != nil {
		return nil, err
	}

	sess, err := c.openGuardedSession(winID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Mouse(osdrive.MouseEvent{
		Position: pt,
		Action:   osdrive.Move,
	}); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("moved to (%g, %g)", pt.X, pt.Y)), nil
}

func (c *computer) handleDrag(_ context.Context, in dragInput) (*mcp.CallToolResult, error) {
	mod, err := parseModifiers(in.Modifiers)
	if err != nil {
		return nil, err
	}

	from, fromWin, err := c.resolvePoint(in.FromRef, in.FromX, in.FromY)
	if err != nil {
		return nil, err
	}

	to, _, err := c.resolvePoint(in.ToRef, in.ToX, in.ToY)
	if err != nil {
		return nil, err
	}

	sess, err := c.openGuardedSession(fromWin)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Drag(osdrive.DragOptions{
		From:   from,
		To:     to,
		Button: osdrive.Left,
		Mod:    mod,
	}); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("dragged (%g, %g) -> (%g, %g)\n%s",
		from.X, from.Y, to.X, to.Y, c.footer())), nil
}

func (c *computer) handleType(_ context.Context, in typeInput) (*mcp.CallToolResult, error) {
	var winID uint32
	var focusPt *osdrive.Point

	if in.Ref != "" {
		pt, id, err := c.resolvePoint(in.Ref, nil, nil)
		if err != nil {
			return nil, err
		}

		winID = id
		focusPt = &pt
	}

	sess, err := c.openGuardedSession(winID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	if focusPt != nil {
		if err := sess.Mouse(osdrive.MouseEvent{
			Position: *focusPt,
			Button:   osdrive.Left,
			Action:   osdrive.Click,
			Count:    1,
		}); err != nil {
			return nil, err
		}
	}

	if err := sess.Type(in.Text, osdrive.Unicode); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("typed %d character(s)\n%s", len([]rune(in.Text)), c.footer())), nil
}

func (c *computer) handleKey(ctx context.Context, in keyInput) (*mcp.CallToolResult, error) {
	parsed, err := osdrive.ParseKey(in.Key)
	if err != nil {
		return nil, err
	}

	repeat := cmp.Or(in.Repeat, 1)
	if repeat < 1 || repeat > 100 {
		return nil, fmt.Errorf("invalid repeat %d: expected 1..100", repeat)
	}

	if in.HoldMS < 0 || in.HoldMS > 30000 {
		return nil, fmt.Errorf("invalid hold_ms %d: expected 0..30000", in.HoldMS)
	}

	sess, err := c.openGuardedSession(0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	for range repeat {
		if in.HoldMS > 0 {
			if err := sess.Key(parsed, osdrive.Down); err != nil {
				return nil, err
			}

			timer := time.NewTimer(time.Duration(in.HoldMS) * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				_ = sess.Key(parsed, osdrive.Up)

				return nil, ctx.Err()
			}

			if err := sess.Key(parsed, osdrive.Up); err != nil {
				return nil, err
			}
		} else if err := sess.Key(parsed, osdrive.Press); err != nil {
			return nil, err
		}
	}

	return textResult(fmt.Sprintf("pressed %q x%d\n%s", in.Key, repeat, c.footer())), nil
}

func (c *computer) handleScroll(_ context.Context, in scrollInput) (*mcp.CallToolResult, error) {
	amount := cmp.Or(in.Amount, 3)
	if amount < 1 || amount > 20 {
		return nil, fmt.Errorf("invalid amount %d: expected 1..20", amount)
	}

	mod, err := parseModifiers(in.Modifiers)
	if err != nil {
		return nil, err
	}

	var dx, dy int

	// osdrive.ScrollEvent moves content right/down for positive deltas, so
	// viewport scrolling flips the signs.
	switch strings.ToLower(strings.TrimSpace(in.Direction)) {
	case "up":
		dy = amount
	case "down":
		dy = -amount
	case "left":
		dx = amount
	case "right":
		dx = -amount
	default:
		return nil, fmt.Errorf("invalid direction %q: expected up, down, left, or right", in.Direction)
	}

	var pt osdrive.Point
	var winID uint32

	if in.Ref != "" || (in.X != nil && in.Y != nil) {
		pt, winID, err = c.resolvePoint(in.Ref, in.X, in.Y)
		if err != nil {
			return nil, err
		}
	} else {
		win, err := c.resolveWindow(0, "")
		if err != nil {
			return nil, err
		}

		winID = uint32(win.ID)
		pt = osdrive.Point{
			X: win.Bounds.Origin.X + win.Bounds.Size.Width/2,
			Y: win.Bounds.Origin.Y + win.Bounds.Size.Height/2,
		}
	}

	sess, err := c.openGuardedSession(winID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Scroll(osdrive.ScrollEvent{
		Position: pt,
		DeltaX:   dx,
		DeltaY:   dy,
		Unit:     osdrive.Lines,
		Mod:      mod,
	}); err != nil {
		return nil, err
	}

	return textResult(fmt.Sprintf("scrolled %s %d at (%g, %g)\n%s",
		in.Direction, amount, pt.X, pt.Y, c.footer())), nil
}

func (c *computer) handleWait(ctx context.Context, in waitInput) (*mcp.CallToolResult, error) {
	if in.DurationMS < 1 || in.DurationMS > 30000 {
		return nil, fmt.Errorf("invalid duration_ms %d: expected 1..30000", in.DurationMS)
	}

	start := time.Now()

	timer := time.NewTimer(time.Duration(in.DurationMS) * time.Millisecond)
	defer timer.Stop()

	select {
	case <-timer.C:
		return textResult(fmt.Sprintf("waited %dms", time.Since(start).Milliseconds())), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
