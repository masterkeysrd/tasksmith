package computer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/masterkeysrd/kite/x/osdrive"
	"github.com/masterkeysrd/tasksmith/internal/core/sys"
	"github.com/masterkeysrd/tasksmith/internal/mcpserver/computer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeSession struct {
	mu      sync.Mutex
	pid     int
	mice    []osdrive.MouseEvent
	scrolls []osdrive.ScrollEvent
	drags   []osdrive.DragOptions
	keys    []struct {
		key    osdrive.Key
		action osdrive.KeyAction
	}
	typed  []string
	closed bool
}

func (s *fakeSession) Mouse(e osdrive.MouseEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mice = append(s.mice, e)

	return nil
}

func (s *fakeSession) Scroll(e osdrive.ScrollEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scrolls = append(s.scrolls, e)

	return nil
}

func (s *fakeSession) Drag(o osdrive.DragOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drags = append(s.drags, o)

	return nil
}

func (s *fakeSession) Key(k osdrive.Key, a osdrive.KeyAction) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, struct {
		key    osdrive.Key
		action osdrive.KeyAction
	}{key: k, action: a})

	return nil
}

func (s *fakeSession) Type(text string, _ osdrive.TypeMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.typed = append(s.typed, text)

	return nil
}

func (s *fakeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true

	return nil
}

type fakeDriver struct {
	mu       sync.Mutex
	perms    osdrive.Permissions
	displays []osdrive.Display
	wins     []osdrive.Window
	front    osdrive.App
	tree     *osdrive.Tree
	readErr  error
	focused  []osdrive.Window
	sessions []*fakeSession
	captures []computer.CaptureRequest
	pngData  []byte
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func (d *fakeDriver) Check() osdrive.Permissions { return d.perms }

func (d *fakeDriver) Displays() ([]osdrive.Display, error) { return d.displays, nil }

func (d *fakeDriver) Windows(opts osdrive.WindowOptions) ([]osdrive.Window, error) {
	if opts.PID == 0 {
		return d.wins, nil
	}

	var out []osdrive.Window

	for _, w := range d.wins {
		if w.Owner.PID == opts.PID {
			out = append(out, w)
		}
	}

	return out, nil
}

func (d *fakeDriver) Frontmost() (osdrive.App, error) { return d.front, nil }

func (d *fakeDriver) Focus(w osdrive.Window) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.focused = append(d.focused, w)

	return nil
}

func (d *fakeDriver) ReadTree(_ osdrive.Window, _ osdrive.ReadOptions) (*osdrive.Tree, error) {
	if d.readErr != nil {
		return nil, d.readErr
	}

	return d.tree, nil
}

func (d *fakeDriver) Capture(_ context.Context, req computer.CaptureRequest) (computer.CaptureResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.captures = append(d.captures, req)

	w, h := 1000, 500
	if req.MaxWidth > 0 && req.MaxWidth < w {
		h = h * req.MaxWidth / w
		w = req.MaxWidth
	}

	return computer.CaptureResult{
		Data:         d.pngData,
		MIMEType:     "image/png",
		Width:        w,
		Height:       h,
		NativeWidth:  1000,
		NativeHeight: 500,
		Scale:        2,
		Bounds: osdrive.Rect{
			Origin: osdrive.Point{X: 0, Y: 0},
			Size:   osdrive.Size{Width: 500, Height: 250},
		},
		DisplayID: req.DisplayID,
		WindowID:  req.WindowID,
	}, nil
}

func (d *fakeDriver) OpenSession(pid int) (computer.InputSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := &fakeSession{pid: pid}
	d.sessions = append(d.sessions, s)

	return s, nil
}

func startTestSession(t *testing.T, drv *fakeDriver, args ...string) (*mcp.ClientSession, func()) {
	t.Helper()
	lockPath := filepath.Join(t.TempDir(), "computer.lock")

	return startTestSessionWithLock(t, drv, lockPath, args...)
}

func startTestSessionWithLock(
	t *testing.T,
	drv *fakeDriver,
	lockPath string,
	args ...string,
) (*mcp.ClientSession, func()) {
	t.Helper()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- computer.RunWithDriver(ctx, args, serverTransport, drv, lockPath)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0.0"}, nil)

	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatalf("client.Connect: %v", err)
	}

	cleanup := func() {
		_ = session.Close()
		cancel()

		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("server exited with error: %v", err)
		}
	}
	t.Cleanup(cleanup)

	return session, cleanup
}

func defaultFakeDriver(t *testing.T) *fakeDriver {
	t.Helper()

	return &fakeDriver{
		perms: osdrive.Permissions{
			Accessibility:   true,
			ScreenRecording: true,
			Unlocked:        true,
		},
		displays: []osdrive.Display{
			{
				ID:     1,
				Main:   true,
				Bounds: osdrive.Rect{Size: osdrive.Size{Width: 500, Height: 250}},
				Scale:  2,
			},
		},
		front: osdrive.App{PID: 42, Name: "Notes", BundleID: "com.apple.Notes"},
		wins: []osdrive.Window{
			{
				ID:       7,
				Owner:    osdrive.App{PID: 42, Name: "Notes", BundleID: "com.apple.Notes"},
				Title:    "Draft",
				Bounds:   osdrive.Rect{Size: osdrive.Size{Width: 500, Height: 250}},
				OnScreen: true,
				Display:  1,
			},
		},
		tree: &osdrive.Tree{
			Root: &osdrive.Node{
				Role:  "window",
				Title: "Draft",
				Children: []*osdrive.Node{
					{
						Ref:     "ax1",
						Role:    "button",
						Title:   "Save",
						Enabled: true,
						Actions: []string{"AXPress", "Name:Move next\nTarget:0x0\nSelector:(null)"},
						Bounds: osdrive.Rect{
							Origin: osdrive.Point{X: 100, Y: 50},
							Size:   osdrive.Size{Width: 80, Height: 20},
						},
					},
				},
			},
		},
		pngData: makeTestPNG(t, 1000, 500),
	}
}

func callTool(
	t *testing.T,
	s *mcp.ClientSession,
	name string,
	args map[string]any,
) *mcp.CallToolResult {
	t.Helper()

	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}

	return res
}

func firstText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()

	if len(res.Content) == 0 {
		t.Fatal("empty tool result")
	}

	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}

	return tc.Text
}

func TestComputerToolInventoryAndAnnotations(t *testing.T) {
	session, _ := startTestSession(t, defaultFakeDriver(t))

	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	wantDestructive := map[string]bool{
		"status":       false,
		"list_windows": false,
		"read_window":  false,
		"screenshot":   false,
		"zoom":         false,
		"focus_window": false,
		"click":        true,
		"move":         false,
		"drag":         true,
		"type":         true,
		"key":          true,
		"scroll":       true,
		"wait":         false,
	}

	if len(listed.Tools) != len(wantDestructive) {
		t.Fatalf("got %d tools, want %d", len(listed.Tools), len(wantDestructive))
	}

	for _, tool := range listed.Tools {
		want, ok := wantDestructive[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}

		if tool.Annotations == nil || tool.Annotations.DestructiveHint == nil || tool.Annotations.OpenWorldHint == nil {
			t.Fatalf("tool %q missing explicit annotations: %+v", tool.Name, tool.Annotations)
		}

		if *tool.Annotations.DestructiveHint != want {
			t.Errorf("tool %q DestructiveHint = %v, want %v", tool.Name, *tool.Annotations.DestructiveHint, want)
		}
	}
}

func TestComputerObserveAndActFlow(t *testing.T) {
	drv := defaultFakeDriver(t)
	session, _ := startTestSession(t, drv, "--max-width", "500")

	status := callTool(t, session, "status", nil)
	if !strings.Contains(firstText(t, status), `"accessibility": true`) {
		t.Fatalf("unexpected status: %s", firstText(t, status))
	}

	wins := callTool(t, session, "list_windows", map[string]any{"app": "notes"})

	winsText := firstText(t, wins)
	if !strings.Contains(winsText, `"title": "Draft"`) ||
		!strings.Contains(winsText, `"width": 500`) ||
		strings.Contains(winsText, `"Origin"`) {
		t.Fatalf("unexpected windows: %s", winsText)
	}

	shot := callTool(t, session, "screenshot", map[string]any{"format": "png"})
	if len(shot.Content) != 2 {
		t.Fatalf("expected metadata + image, got %d blocks", len(shot.Content))
	}

	zoom := callTool(t, session, "zoom", map[string]any{"region": []int{0, 0, 100, 50}})
	if zoom.IsError || len(zoom.Content) != 2 {
		t.Fatalf("unexpected zoom result: isError=%v content=%d", zoom.IsError, len(zoom.Content))
	}

	// Zooming after a window-scoped screenshot must re-capture that same window ID.
	callTool(t, session, "screenshot", map[string]any{"window_id": 7, "format": "png"})

	winZoom := callTool(t, session, "zoom", map[string]any{"region": []int{0, 0, 50, 25}})
	if winZoom.IsError || len(winZoom.Content) != 2 {
		t.Fatalf("unexpected window zoom result: isError=%v content=%d", winZoom.IsError, len(winZoom.Content))
	}

	if last := drv.captures[len(drv.captures)-1]; last.WindowID != 7 || last.DisplayID != 0 {
		t.Fatalf("expected zoom to preserve window_id=7 with display_id=0, got %+v", last)
	}

	tree := callTool(t, session, "read_window", map[string]any{"filter": "interactive"})

	treeText := firstText(t, tree)
	if !strings.Contains(treeText, `"Save"`) ||
		!strings.Contains(treeText, "actions=AXPress") ||
		strings.Contains(treeText, "Target:0x0") {
		t.Fatalf("unexpected tree:\n%s", treeText)
	}

	// Screenshot scaled 500x250 native -> 500x250 image space. Clicking (250, 125) maps to global (250, 125).
	callTool(t, session, "click", map[string]any{"x": 250, "y": 125, "button": "right", "clicks": 2})
	callTool(t, session, "move", map[string]any{"ref": "e2"})
	callTool(t, session, "drag", map[string]any{"from_x": 10, "from_y": 20, "to_x": 30, "to_y": 40})
	callTool(t, session, "type", map[string]any{"text": "hi", "ref": "e2"})
	callTool(t, session, "key", map[string]any{"key": "cmd+a", "repeat": 2})
	callTool(t, session, "scroll", map[string]any{"direction": "down", "amount": 4})
	callTool(t, session, "focus_window", map[string]any{"app": "Notes"})
	callTool(t, session, "wait", map[string]any{"duration_ms": 1})

	if len(drv.focused) != 1 || drv.focused[0].ID != 7 {
		t.Fatalf("expected window 7 focused, got %+v", drv.focused)
	}

	if len(drv.sessions) != 6 {
		t.Fatalf("expected 6 guarded sessions, got %d", len(drv.sessions))
	}

	clickEv := drv.sessions[0].mice[0]
	if clickEv.Position.X != 250 ||
		clickEv.Position.Y != 125 ||
		clickEv.Button != osdrive.Right ||
		clickEv.Count != 2 {
		t.Fatalf("unexpected click event: %+v", clickEv)
	}

	scrollEv := drv.sessions[5].scrolls[0]
	if scrollEv.DeltaY != -4 || scrollEv.DeltaX != 0 {
		t.Fatalf("expected scroll down 4 to send DeltaY=-4, got %+v", scrollEv)
	}

	for i, s := range drv.sessions {
		if !s.closed {
			t.Errorf("session %d was not closed", i)
		}
	}
}

func TestComputerUnsupportedAndLockContention(t *testing.T) {
	drv := defaultFakeDriver(t)
	drv.readErr = osdrive.ErrUnsupported

	lockPath := filepath.Join(t.TempDir(), "computer.lock")

	held, err := sys.AcquireLock(lockPath)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}

	defer func() { _ = sys.ReleaseLock(held) }()

	session, _ := startTestSessionWithLock(t, drv, lockPath)

	res := callTool(t, session, "read_window", nil)
	if !res.IsError || !strings.Contains(firstText(t, res), osdrive.ErrUnsupported.Error()) {
		t.Fatalf("expected unsupported error, got isError=%v text=%q", res.IsError, firstText(t, res))
	}

	res = callTool(t, session, "focus_window", map[string]any{"window_id": 7})
	if !res.IsError || !strings.Contains(firstText(t, res), "host lock unavailable") {
		t.Fatalf("expected host lock contention error, got isError=%v text=%q", res.IsError, firstText(t, res))
	}
}

func TestRunCaptureValidationErrors(t *testing.T) {
	var out bytes.Buffer

	err := computer.RunCapture([]string{"-display", "1", "-window", "2", "-out", "x.png"}, &out)
	if err == nil {
		t.Fatal("expected error when both -display and -window are set")
	}

	var payload map[string]any
	if jsonErr := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &payload); jsonErr != nil {
		t.Fatalf("expected JSON error line, got %q: %v", out.String(), jsonErr)
	}

	if payload["kind"] != "usage" {
		t.Fatalf("expected kind=usage, got %+v", payload)
	}
}

func TestComputerRefClampedToWindowBounds(t *testing.T) {
	drv := defaultFakeDriver(t)
	drv.tree = &osdrive.Tree{
		Root: &osdrive.Node{
			Role:  "window",
			Title: "Draft",
			Children: []*osdrive.Node{
				{
					// Extends well below window bottom (y=250).
					Role:    "outline",
					Title:   "list",
					Enabled: true,
					Bounds: osdrive.Rect{
						Origin: osdrive.Point{X: 100, Y: 50},
						Size:   osdrive.Size{Width: 200, Height: 900},
					},
				},
				{
					// Entirely outside the window.
					Role:    "button",
					Title:   "Hidden",
					Enabled: true,
					Bounds: osdrive.Rect{
						Origin: osdrive.Point{X: 100, Y: 600},
						Size:   osdrive.Size{Width: 80, Height: 20},
					},
				},
			},
		},
	}

	session, _ := startTestSession(t, drv)
	callTool(t, session, "read_window", map[string]any{"filter": "interactive"})

	// Ref e2 (tall outline) clamps to y=[50..250] -> center (200, 150), not (200, 500).
	callTool(t, session, "scroll", map[string]any{"ref": "e2", "direction": "down", "amount": 3})

	got := drv.sessions[0].scrolls[0].Position
	if got.X != 200 || got.Y != 150 {
		t.Fatalf("expected clamped scroll position (200, 150), got %+v", got)
	}

	// Ref e3 (fully outside window) returns a clear error.
	res := callTool(t, session, "click", map[string]any{"ref": "e3"})
	if !res.IsError || !strings.Contains(firstText(t, res), "outside window") {
		t.Fatalf("expected outside-window error, got isError=%v text=%q", res.IsError, firstText(t, res))
	}
}
